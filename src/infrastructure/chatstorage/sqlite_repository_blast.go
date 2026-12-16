package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func (r *SQLRepository) CreateBlast(b *domain.Blast, rows []domain.BlastRecipient) error {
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
	_, err = r.bind(`INSERT INTO blasts (id,device_id,account,name,message_type,asset_json,request_hash,
		interval_seconds,scheduled_at,created_at,updated_at,pending)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`).exec(tx, b.ID, b.DeviceID, b.Account, b.Name, b.MessageType, b.AssetJSON, b.RequestHash,
		b.IntervalSeconds, formatMessageTime(scheduled), formatMessageTime(created), formatMessageTime(created), len(rows))
	if err != nil {
		return err
	}
	// Stream the CSV rows through lib/pq in the same transaction. A separate
	// network round trip per recipient would make large imports impractical.
	var query sqlTemplate = `INSERT INTO blast_recipients (blast_id,row_num,phone,message) VALUES (?,?,?,?)`
	if r.postgres {
		query = `COPY blast_recipients (blast_id,row_num,phone,message) FROM STDIN`
	}
	insert, err := r.bind(query).prepare(context.Background(), tx)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, row := range rows {
		if _, err := insert.Exec(b.ID, row.Row, row.Phone, row.Message); err != nil {
			return fmt.Errorf("insert blast row %d: %w", row.Row, err)
		}
	}
	if r.postgres {
		// COPY reports buffered errors on the final no-argument Exec.
		if _, err := insert.Exec(); err != nil {
			return fmt.Errorf("copy blast recipients: %w", err)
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
		&b.IntervalSeconds, scanTime(&b.ScheduledAt), scanTime(&b.CreatedAt), scanTime(&b.UpdatedAt), &b.Status, &b.LastError,
		&b.Pending, &b.Sending, &b.Sent, &b.Failed, &b.Unknown, &b.Cancelled)
	b.Total = b.Pending + b.Sending + b.Sent + b.Failed + b.Unknown + b.Cancelled
	return b, err
}

func scanBlastRecipient(s blastScanner) (domain.BlastRecipient, error) {
	var row domain.BlastRecipient
	err := s.Scan(&row.Row, &row.Phone, &row.Message, &row.Status, &row.MessageID, &row.LastError, scanTime(&row.SentAt))
	return row, err
}

func (r *SQLRepository) GetBlast(deviceID, id string) (*domain.Blast, error) {
	b, err := scanBlast(r.bind("SELECT "+blastColumns+" FROM blasts WHERE device_id=? AND id=?").row(r.db, deviceID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// Read the count and page from one snapshot while the worker changes statuses.
func blastPage[T any](r *SQLRepository, columns, from, order sqlTemplate, args []any, limit, offset int, scan func(blastScanner) (T, error)) ([]T, int, error) {
	tx, err := r.readSnapshot(context.Background())
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int
	if err := r.bind("SELECT COUNT(*) "+from).row(tx, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.bind("SELECT "+columns+" "+from+" ORDER BY "+order+" LIMIT ? OFFSET ?").query(tx, append(args, limit, offset)...)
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

func (r *SQLRepository) ListBlasts(deviceID, status string, limit, offset int) ([]domain.Blast, int, error) {
	return blastPage(r, blastColumns, `FROM blasts WHERE device_id=?1 AND (?2='' OR status=?2)`,
		"created_at DESC,id", []any{deviceID, status}, limit, offset, scanBlast)
}

func (r *SQLRepository) ListBlastRecipients(deviceID, id, status string, limit, offset int) ([]domain.BlastRecipient, int, error) {
	var from sqlTemplate = `FROM blast_recipients WHERE blast_id=(SELECT id FROM blasts WHERE device_id=? AND id=?)`
	args := []any{deviceID, id}
	if status != "" {
		from += " AND status=?"
		args = append(args, status)
	}
	return blastPage(r, blastRecipientColumns, from, "row_num", args, limit, offset, scanBlastRecipient)
}

func (r *SQLRepository) ChangeBlastStatus(deviceID, id, action string) (bool, error) {
	var change sqlTemplate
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
	result, err := r.bind("UPDATE blasts SET updated_at=?,"+change).exec(tx, formatMessageTime(time.Now()), deviceID, id)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if action == "cancel" {
		if _, err := r.bind("UPDATE blast_recipients SET status='cancelled' WHERE blast_id=? AND status='pending'").exec(tx, id); err != nil {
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

var errBlastPausePending = errors.New("blast pause write still pending")

type blastPause struct {
	reason  string // next restriction, including arrivals during a write
	writing bool
}

func (r *SQLRepository) blastPausePending(account string) bool {
	r.blastPauseMu.Lock()
	defer r.blastPauseMu.Unlock()
	return r.blastPauses[account] != nil
}

// WhatsApp events must not wait on a database writer. The claim checks this
// same map, including candidates that were selected before the event.
func (r *SQLRepository) QueueBlastPause(account, reason string) {
	r.blastPauseMu.Lock()
	defer r.blastPauseMu.Unlock()
	if r.blastPauses == nil {
		r.blastPauses = make(map[string]*blastPause)
	}
	if p := r.blastPauses[account]; p == nil {
		r.blastPauses[account] = &blastPause{reason: reason}
	} else if p.reason == "" {
		p.reason = reason
	}
}

func (r *SQLRepository) PauseBlastsByAccount(account, reason string) error {
	r.QueueBlastPause(account, reason)
	return r.writeBlastPause(context.Background(), account)
}

func (r *SQLRepository) writeBlastPause(ctx context.Context, account string) error {
	r.blastPauseMu.Lock()
	p := r.blastPauses[account]
	if p == nil || p.writing {
		r.blastPauseMu.Unlock()
		return nil
	}
	reason := p.reason
	p.writing, p.reason = true, ""
	r.blastPauseMu.Unlock()

	_, err := r.bind(pauseAccountBlasts).execContext(ctx, r.db, reason, formatMessageTime(time.Now()), account)

	// A resume and another restriction may both have happened after commit
	// but before ExecContext returned. Never drop that second request.
	r.blastPauseMu.Lock()
	defer r.blastPauseMu.Unlock()
	p.writing = false
	if err != nil {
		p.reason = reason
	} else if p.reason == "" {
		delete(r.blastPauses, account)
	}
	return err
}

// Snapshot only keys. Each write claims the current request under the mutex,
// so a stale scan cannot replay a completed pause after a manual resume.
func (r *SQLRepository) FlushBlastPauses(ctx context.Context) error {
	r.blastPauseMu.Lock()
	accounts := slices.Collect(maps.Keys(r.blastPauses))
	r.blastPauseMu.Unlock()
	var result error
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return errors.Join(result, err)
		}
		result = errors.Join(result, r.writeBlastPause(ctx, account))
	}
	// During shutdown a writer can still own an account, or a new request
	// can have arrived during the flush. Let the final drain retry both.
	r.blastPauseMu.Lock()
	defer r.blastPauseMu.Unlock()
	if result == nil && len(r.blastPauses) != 0 {
		return errBlastPausePending
	}
	return result
}

func (r *SQLRepository) LiveBlastIDs() ([]string, error) {
	return scanSendIDs(r.db.Query(`SELECT id FROM blasts WHERE status IN ('queued','running','paused') OR sending=1`))
}
