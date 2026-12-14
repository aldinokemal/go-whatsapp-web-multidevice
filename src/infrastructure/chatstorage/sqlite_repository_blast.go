package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func (r *SQLiteRepository) CreateBlast(b *domain.Blast, rows []domain.BlastRecipient) error {
	if b == nil || b.ID == "" || b.DeviceID == "" || b.Account == "" || len(rows) == 0 {
		return errors.New("blast requires an id, slot, account and recipients")
	}
	created := b.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	scheduled := b.ScheduledAt
	if scheduled.IsZero() {
		scheduled = created
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO blasts (id,device_id,account,name,message_type,asset_json,request_hash,
		interval_seconds,scheduled_at,created_at,updated_at,pending)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, b.ID, b.DeviceID, b.Account, b.Name, b.MessageType, b.AssetJSON, b.RequestHash,
		b.IntervalSeconds, formatMessageTime(scheduled), formatMessageTime(created), formatMessageTime(created), len(rows))
	if err != nil {
		return err
	}
	insert, err := tx.Prepare(`INSERT INTO blast_recipients (blast_id,row_num,phone,message) VALUES (?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, row := range rows {
		if _, err := insert.Exec(b.ID, row.Row, row.Phone, row.Message); err != nil {
			return fmt.Errorf("insert blast row %d: %w", row.Row, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	b.ScheduledAt, b.CreatedAt, b.UpdatedAt = scheduled, created, created
	b.Status, b.Total, b.Pending = "queued", len(rows), len(rows)
	return nil
}

const blastColumns = `id,device_id,account,name,message_type,asset_json,request_hash,
	interval_seconds,scheduled_at,created_at,updated_at,status,last_error,
	pending,sending,sent,failed,unknown,cancelled`
const blastRecipientColumns = `row_num,phone,message,status,message_id,last_error,sent_at`

type blastScanner interface{ Scan(...any) error }

func scanBlast(s blastScanner) (domain.Blast, error) {
	var b domain.Blast
	err := s.Scan(&b.ID, &b.DeviceID, &b.Account, &b.Name, &b.MessageType, &b.AssetJSON, &b.RequestHash,
		&b.IntervalSeconds, &b.ScheduledAt, &b.CreatedAt, &b.UpdatedAt, &b.Status, &b.LastError,
		&b.Pending, &b.Sending, &b.Sent, &b.Failed, &b.Unknown, &b.Cancelled)
	b.Total = b.Pending + b.Sending + b.Sent + b.Failed + b.Unknown + b.Cancelled
	return b, err
}

func scanBlastRecipient(s blastScanner) (domain.BlastRecipient, error) {
	var row domain.BlastRecipient
	err := s.Scan(&row.Row, &row.Phone, &row.Message, &row.Status, &row.MessageID, &row.LastError, &row.SentAt)
	return row, err
}

func (r *SQLiteRepository) GetBlast(deviceID, id string) (*domain.Blast, error) {
	b, err := scanBlast(r.db.QueryRow("SELECT "+blastColumns+" FROM blasts WHERE device_id=? AND id=?", deviceID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// Read the count and page from one snapshot while the worker changes statuses.
func blastPage[T any](db *sql.DB, columns, from, order string, args []any, limit, offset int, scan func(blastScanner) (T, error)) ([]T, int, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int
	if err := tx.QueryRow("SELECT COUNT(*) "+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := tx.Query("SELECT "+columns+" "+from+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	data := make([]T, 0)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		data = append(data, item)
	}
	return data, total, rows.Err()
}

func (r *SQLiteRepository) ListBlasts(deviceID, status string, limit, offset int) ([]domain.Blast, int, error) {
	return blastPage(r.db, blastColumns, `FROM blasts WHERE device_id=?1 AND (?2='' OR status=?2)`,
		"created_at DESC,id", []any{deviceID, status}, limit, offset, scanBlast)
}

func (r *SQLiteRepository) ListBlastRecipients(deviceID, id, status string, limit, offset int) ([]domain.BlastRecipient, int, error) {
	from := `FROM blast_recipients WHERE blast_id=(SELECT id FROM blasts WHERE device_id=? AND id=?)`
	args := []any{deviceID, id}
	if status != "" {
		from += " AND status=?"
		args = append(args, status)
	}
	return blastPage(r.db, blastRecipientColumns, from, "row_num", args, limit, offset, scanBlastRecipient)
}

func (r *SQLiteRepository) ChangeBlastStatus(deviceID, id, action string) (bool, error) {
	var change string
	switch action {
	case "pause":
		change = `status='paused' WHERE device_id=? AND id=? AND status IN ('queued','running')`
	case "resume":
		change = `status='queued',last_error='' WHERE device_id=? AND id=? AND status='paused'`
	case "cancel":
		change = `status='cancelled',cancelled=cancelled+pending,pending=0
			WHERE device_id=? AND id=? AND status IN ('queued','running','paused')`
	default:
		return false, errors.New("invalid blast action")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE blasts SET updated_at=?,"+change, formatMessageTime(time.Now()), deviceID, id)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if action == "cancel" {
		if _, err := tx.Exec("UPDATE blast_recipients SET status='cancelled' WHERE blast_id=? AND status='pending'", id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

const pauseAccountBlasts = `UPDATE blasts SET status='paused',last_error=?,updated_at=?
	WHERE account=? AND status IN ('queued','running')`

// WhatsApp events must not wait on a SQLite writer. The claim checks this
// same map, including candidates that were selected before the event.
func (r *SQLiteRepository) QueueBlastPause(account, reason string) {
	r.blastPauses.LoadOrStore(account, reason)
}

func (r *SQLiteRepository) PauseBlastsByAccount(account, reason string) error {
	if prior, loaded := r.blastPauses.Swap(account, nil); loaded && prior == nil {
		return nil
	}
	return r.writeBlastPause(context.Background(), account, reason)
}

func (r *SQLiteRepository) writeBlastPause(ctx context.Context, account, reason string) error {
	_, err := r.db.ExecContext(ctx, pauseAccountBlasts, reason, formatMessageTime(time.Now()), account)
	if err != nil {
		r.blastPauses.Store(account, reason)
	} else {
		r.blastPauses.Delete(account)
	}
	return err
}

// The worker flushes queued pauses on each tick and REST flushes once more
// after producers drain. Claim each write once so a retry cannot undo resume.
func (r *SQLiteRepository) FlushBlastPauses(ctx context.Context) error {
	var result error
	r.blastPauses.Range(func(account, reason any) bool {
		if reason != nil && r.blastPauses.CompareAndSwap(account, reason, nil) {
			result = errors.Join(result, r.writeBlastPause(ctx, account.(string), reason.(string)))
		}
		return ctx.Err() == nil
	})
	return result
}

func (r *SQLiteRepository) LiveBlastIDs() ([]string, error) {
	return scanSendIDs(r.db.Query(`SELECT id FROM blasts WHERE status IN ('queued','running','paused') OR sending=1`))
}
