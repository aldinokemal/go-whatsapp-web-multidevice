package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
)

// A started blast keeps its slot across pause and resume even if another
// creation commits late. Keep this ordering aligned with idx_blasts_queue.
const eligibleBlast = `b.status IN ('queued','running') AND b.pending>0 AND b.scheduled_at<=?
	AND b.id=(SELECT head.id FROM blasts head
		WHERE head.device_id=b.device_id AND head.status IN ('queued','running','paused')
		ORDER BY (head.sending+head.sent+head.failed+head.unknown>0) DESC,
			head.scheduled_at,head.created_at,head.id LIMIT 1)
	AND NOT EXISTS (SELECT 1 FROM blasts busy WHERE busy.account=b.account AND busy.sending=1)
	AND NOT EXISTS (SELECT 1 FROM blast_cooldowns recent WHERE recent.account=b.account AND recent.next_at>?)`

func (r *SQLRepository) DueBlasts(now time.Time) ([]domain.Blast, error) {
	if err := r.FlushBlastPauses(context.Background()); err != nil && err != errBlastPausePending {
		logrus.WithError(err).Warn("blast account pause pending, keeping affected claims blocked")
	}
	stamp := formatMessageTime(now)
	// The worker reloads the full job under its slot gate before claiming.
	rows, err := r.bind("SELECT id,device_id,account FROM blasts b WHERE "+eligibleBlast+" ORDER BY scheduled_at,created_at,id").query(r.db, stamp, stamp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []domain.Blast
	for rows.Next() {
		var b domain.Blast
		if err := rows.Scan(&b.ID, &b.DeviceID, &b.Account); err != nil {
			return nil, err
		}
		if !r.blastPausePending(b.Account) {
			jobs = append(jobs, b)
		}
	}
	return jobs, rows.Err()
}

func (r *SQLRepository) ClaimBlastRecipient(deviceID, id, messageID string, now time.Time) (*domain.BlastRecipient, error) {
	if messageID == "" {
		return nil, errors.New("blast message id required")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if r.postgres {
		// Sibling slots update different rows. Serialize their claims by account
		// before taking a fresh snapshot of active sends and cooldowns.
		var locked bool
		err := r.bind(`SELECT pg_try_advisory_xact_lock(hashtextextended('gowa:blast:' || current_schema() || ':' || account, 0))
			FROM blasts WHERE device_id=? AND id=?`).row(tx, deviceID, id).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !locked) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	stamp := formatMessageTime(now)
	var account string
	err = r.bind(`UPDATE blasts AS b SET status='running',pending=pending-1,sending=1,updated_at=?
		WHERE device_id=? AND id=? AND `+eligibleBlast+` RETURNING account`).row(tx, stamp, deviceID, id, stamp, stamp).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.blastPausePending(account) {
		return nil, nil
	}
	row, err := scanBlastRecipient(r.bind(`UPDATE blast_recipients SET status='sending',message_id=?
		WHERE blast_id=? AND row_num=(SELECT min(row_num) FROM blast_recipients WHERE blast_id=? AND status='pending')
		RETURNING `+blastRecipientColumns).row(tx, messageID, id, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &row, nil
}

// ReleaseBlastRecipient returns an unsent claim to the queue. A concurrent
// cancellation owns the row instead, and a pause must remain in force.
func (r *SQLRepository) ReleaseBlastRecipient(deviceID, id, messageID string, now time.Time, retryAfter time.Duration) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cancelled bool
	var account string
	err = r.bind(`UPDATE blasts SET sending=0,
		status=CASE WHEN status='running' AND sent+failed+unknown=0 THEN 'queued' ELSE status END,
		pending=pending+CASE WHEN status='cancelled' THEN 0 ELSE 1 END,
		cancelled=cancelled+CASE WHEN status='cancelled' THEN 1 ELSE 0 END,
		updated_at=? WHERE device_id=? AND id=? AND sending=1
		RETURNING status='cancelled',account`).row(tx, formatMessageTime(now), deviceID, id).Scan(&cancelled, &account)
	if err != nil {
		return err
	}
	status := "pending"
	if cancelled {
		status = "cancelled"
	}
	var row int
	err = r.bind(`UPDATE blast_recipients SET status=?,message_id='',resolved_jid=NULL
		WHERE blast_id=? AND status='sending' AND message_id=? RETURNING row_num`).row(tx,
		status, id, messageID).Scan(&row)
	if err != nil {
		return err
	}
	if retryAfter > 0 {
		if err := r.extendBlastCooldown(tx, account, now.Add(retryAfter)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *SQLRepository) extendBlastCooldown(tx *sql.Tx, account string, until time.Time) error {
	_, err := r.bind(`INSERT INTO blast_cooldowns(account,next_at) VALUES(?,?)
		ON CONFLICT(account) DO UPDATE SET next_at=excluded.next_at
		WHERE excluded.next_at>blast_cooldowns.next_at`).exec(tx, account, formatMessageTime(until))
	return err
}

func (r *SQLRepository) FinishBlastRecipient(deviceID, id, messageID, status, reason string, now time.Time) error {
	restricted := status == "restricted"
	if restricted {
		status = "failed"
	}
	if status != "sent" && status != "failed" && status != "unknown" {
		return errors.New("invalid blast send outcome")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := r.bind(`UPDATE blast_recipients SET status=?1,last_error=?2,sent_at=CASE WHEN ?1='sent' THEN ?3 END
		WHERE blast_id=(SELECT id FROM blasts WHERE device_id=?4 AND id=?5)
		AND status='sending' AND message_id=?6`).exec(tx, status, reason, formatMessageTime(now), deviceID, id, messageID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("blast recipient is no longer sending")
	}
	if err := r.finishBlastAttempt(tx, id, status, reason, now, restricted); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLRepository) finishBlastAttempt(tx *sql.Tx, id, status, reason string, now time.Time, restricted bool) error {
	var interval int
	var account string
	if err := r.bind("SELECT interval_seconds,account FROM blasts WHERE id=? AND sending=1").row(tx, id).Scan(&interval, &account); err != nil {
		return err
	}
	// A Blast restriction and the failed row commit together. Until then,
	// sending=1 already prevents another slot from claiming this account.
	if restricted {
		if _, err := r.bind(pauseAccountBlasts).exec(tx, reason, formatMessageTime(now), account); err != nil {
			return err
		}
	}
	// Database date functions would round fractional seconds. Store the exact
	// deadline even on the final row so subsequent blasts respect the interval.
	next := now.Add(time.Duration(interval) * time.Second)
	if err := r.extendBlastCooldown(tx, account, next); err != nil {
		return err
	}
	_, err := r.bind(`UPDATE blasts SET sending=0,
		sent=sent+CASE WHEN ?1='sent' THEN 1 ELSE 0 END,
		failed=failed+CASE WHEN ?1='failed' THEN 1 ELSE 0 END,
		unknown=unknown+CASE WHEN ?1='unknown' THEN 1 ELSE 0 END,
		status=CASE WHEN pending=0 AND status<>'cancelled' THEN 'completed' ELSE status END,
		last_error=CASE WHEN ?2<>'' AND (status<>'paused' OR last_error='') THEN ?2 ELSE last_error END,
		updated_at=?3 WHERE id=?4`).exec(tx, status, reason, formatMessageTime(now), id)
	return err
}

func (r *SQLRepository) RecoverBlasts(now time.Time) error {
	const reason = "server restarted before send outcome was recorded"
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := r.bind("DELETE FROM blast_cooldowns WHERE next_at<=?").exec(tx, formatMessageTime(now)); err != nil {
		return err
	}
	ids, err := scanSendIDs(r.bind(`UPDATE blast_recipients SET status='unknown',last_error=?
		WHERE blast_id IN (SELECT id FROM blasts WHERE sending=1) AND status='sending' RETURNING blast_id`).query(tx, reason))
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := r.finishBlastAttempt(tx, id, "unknown", reason, now, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}
