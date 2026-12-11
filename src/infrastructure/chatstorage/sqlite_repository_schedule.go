package chatstorage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func (r *SQLiteRepository) CreateScheduledSend(job *domainChatStorage.ScheduledSend) error {
	if job == nil || strings.TrimSpace(job.ID) == "" || strings.TrimSpace(job.DeviceID) == "" || strings.TrimSpace(job.MessageType) == "" {
		return fmt.Errorf("scheduled send requires id, device id, and message type")
	}
	now := time.Now().UTC()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	job.UpdatedAt = now
	if job.Status == "" {
		job.Status = "active"
	}
	_, err := r.db.Exec(`
		INSERT INTO scheduled_sends (
			id, device_id, message_type, payload_json, assets_json, phone, summary,
			scheduled_at, next_run_at, timezone, recurrence, weekdays_json, day_of_month,
			end_at, occurrence_limit, occurrence_count, attempts, status, lease_token,
			lease_until, last_run_at, last_message_id, last_error, created_at, updated_at,
			pending_message_id, pending_poll_secret, legacy_attempt_unknown
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, job.ID, job.DeviceID, job.MessageType, job.PayloadJSON, job.AssetsJSON, job.Phone, job.Summary,
		job.ScheduledAt, job.NextRunAt, job.Timezone, job.Recurrence, job.WeekdaysJSON, job.DayOfMonth,
		job.EndAt, job.OccurrenceLimit, job.OccurrenceCount, job.Attempts, job.Status, job.LeaseToken,
		job.LeaseUntil, job.LastRunAt, job.LastMessageID, job.LastError, job.CreatedAt, job.UpdatedAt,
		job.PendingMessageID, job.PendingPollSecret, job.LegacyAttemptUnknown)
	return err
}

// scheduledSendScope builds the shared WHERE clause so the list and the count
// can never drift out of agreement on what a page is counted against.
func scheduledSendScope(filter domainChatStorage.ScheduledSendFilter) (string, []any) {
	clause := " WHERE device_id = ?"
	args := []any{filter.DeviceID}
	if status := strings.TrimSpace(filter.Status); status != "" {
		clause += " AND status = ?"
		args = append(args, status)
	}
	if messageType := strings.TrimSpace(filter.MessageType); messageType != "" {
		clause += " AND message_type = ?"
		args = append(args, messageType)
	}
	// One box over both columns: people look for a schedule either by who it
	// goes to or by what it says.
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + search + "%"
		clause += " AND (phone LIKE ? OR summary LIKE ?)"
		args = append(args, pattern, pattern)
	}
	return clause, args
}

// A limit of zero or less returns every row; the usecase validates the API's
// page size before it gets here.
func (r *SQLiteRepository) ListScheduledSends(filter domainChatStorage.ScheduledSendFilter) ([]*domainChatStorage.ScheduledSend, error) {
	if strings.TrimSpace(filter.DeviceID) == "" {
		return nil, fmt.Errorf("device id is required")
	}
	clause, args := scheduledSendScope(filter)
	limit, offset := filter.Limit, filter.Offset
	query := `SELECT ` + scheduledSendColumns + ` FROM scheduled_sends` + clause
	// Upcoming work first by due time, then history newest first.
	query += ` ORDER BY CASE WHEN status IN ('active', 'running', 'paused') THEN 0 ELSE 1 END,
		CASE WHEN status IN ('active', 'running', 'paused') THEN next_run_at END ASC,
		updated_at DESC, id ASC`
	if limit > 0 {
		if limit > 1000 {
			limit = 1000
		}
		// SQLite rejects a bare OFFSET, so it only rides along with a LIMIT.
		query += " LIMIT ? OFFSET ?"
		if offset < 0 {
			offset = 0
		}
		args = append(args, limit, offset)
	}
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]*domainChatStorage.ScheduledSend, 0)
	for rows.Next() {
		job, err := scanScheduledSend(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, job)
	}
	return result, rows.Err()
}

func (r *SQLiteRepository) CountScheduledSends(filter domainChatStorage.ScheduledSendFilter) (int, error) {
	if strings.TrimSpace(filter.DeviceID) == "" {
		return 0, fmt.Errorf("device id is required")
	}
	clause, args := scheduledSendScope(filter)
	var total int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM scheduled_sends`+clause, args...).Scan(&total)
	return total, err
}

func (r *SQLiteRepository) GetScheduledSend(deviceID, id string) (*domainChatStorage.ScheduledSend, error) {
	row := r.db.QueryRow(`SELECT `+scheduledSendColumns+` FROM scheduled_sends WHERE device_id = ? AND id = ?`, deviceID, id)
	job, err := scanScheduledSend(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

// ClaimNextScheduledSend picks and leases one due job in a single statement, so
// there is no read-then-write window and a crash strands at most that job.
func (r *SQLiteRepository) ClaimNextScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	row := r.db.QueryRow(`UPDATE scheduled_sends SET status = 'running', lease_token = ?, lease_until = ?, updated_at = ?
		WHERE id = (SELECT id FROM scheduled_sends WHERE status = 'active' AND next_run_at <= ? ORDER BY next_run_at ASC, created_at ASC LIMIT 1)
		RETURNING `+scheduledSendColumns, leaseToken, leaseUntil, now, now)
	job, err := scanScheduledSend(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

// ClaimExpiredScheduledSend fences the previous worker before exposing recovery state.
func (r *SQLiteRepository) ClaimExpiredScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	row := r.db.QueryRow(`UPDATE scheduled_sends SET lease_token = ?, lease_until = ?, updated_at = ?
		WHERE id = (SELECT id FROM scheduled_sends WHERE status = 'running' AND lease_until <= ? ORDER BY lease_until, id LIMIT 1)
		RETURNING `+scheduledSendColumns, leaseToken, leaseUntil, now, now)
	job, err := scanScheduledSend(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

func (r *SQLiteRepository) ListScheduledSendIDs() ([]string, error) {
	rows, err := r.db.Query(`SELECT id FROM scheduled_sends WHERE status IN ('active', 'running', 'paused')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *SQLiteRepository) SetScheduledSendPendingAttempt(id, leaseToken, messageID string, pollSecret []byte, now time.Time) (bool, error) {
	result, err := r.db.Exec(`UPDATE scheduled_sends SET pending_message_id = ?, pending_poll_secret = ?, updated_at = ? WHERE id = ? AND status = 'running' AND lease_token = ? AND lease_until > ? AND (pending_message_id = '' OR (pending_message_id = ? AND pending_poll_secret IS ?))`, messageID, pollSecret, now, id, leaseToken, now, messageID, pollSecret)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func (r *SQLiteRepository) ClearScheduledSendPendingMessageID(deviceID, id string) error {
	_, err := r.db.Exec(`UPDATE scheduled_sends SET pending_message_id = '', pending_poll_secret = NULL, legacy_attempt_unknown = FALSE, updated_at = ? WHERE device_id = ? AND id = ? AND status = 'paused'`, time.Now().UTC(), deviceID, id)
	return err
}

func (r *SQLiteRepository) RetryScheduledSend(id, leaseToken, lastError string, attempts int, nextRunAt time.Time) error {
	// With no attempt on record, what runs next has not been sent under any
	// id yet (a new occurrence after a skipped one, or one that only waited
	// for its device): it must not inherit the id of an earlier occurrence.
	_, err := r.db.Exec(`UPDATE scheduled_sends SET status = 'active', attempts = ?, last_error = ?, next_run_at = ?, lease_token = '', lease_until = NULL, updated_at = ?,
		pending_message_id = CASE WHEN ? > 0 THEN pending_message_id ELSE '' END,
		pending_poll_secret = CASE WHEN ? > 0 THEN pending_poll_secret ELSE NULL END,
		legacy_attempt_unknown = CASE WHEN ? > 0 THEN legacy_attempt_unknown ELSE FALSE END
		WHERE id = ? AND status = 'running' AND lease_token = ?`, attempts, lastError, nextRunAt, time.Now().UTC(), attempts, attempts, attempts, id, leaseToken)
	return err
}

func (r *SQLiteRepository) CompleteScheduledSend(id, leaseToken, status, lastMessageID string, occurrenceCount int, nextRunAt *time.Time) error {
	_, err := r.db.Exec(`UPDATE scheduled_sends SET status = ?, occurrence_count = ?, attempts = 0, last_message_id = ?, pending_message_id = '', pending_poll_secret = NULL, legacy_attempt_unknown = FALSE, last_run_at = ?, next_run_at = COALESCE(?, next_run_at), last_error = '', lease_token = '', lease_until = NULL, updated_at = ? WHERE id = ? AND status = 'running' AND lease_token = ?`, status, occurrenceCount, lastMessageID, time.Now().UTC(), nextRunAt, time.Now().UTC(), id, leaseToken)
	return err
}

func (r *SQLiteRepository) FailScheduledSend(id, leaseToken, lastError string) error {
	_, err := r.db.Exec(`UPDATE scheduled_sends SET status = 'failed', pending_message_id = '', pending_poll_secret = NULL, legacy_attempt_unknown = FALSE, last_error = ?, lease_token = '', lease_until = NULL, updated_at = ? WHERE id = ? AND status = 'running' AND lease_token = ?`, lastError, time.Now().UTC(), id, leaseToken)
	return err
}

func (r *SQLiteRepository) SetScheduledSendStatus(deviceID, id string, from []string, status string, nextRunAt *time.Time) (bool, error) {
	args := []any{status, nextRunAt, time.Now().UTC(), deviceID, id}
	for _, source := range from {
		args = append(args, source)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(from)), ", ")
	result, err := r.db.Exec(`UPDATE scheduled_sends SET status = ?, next_run_at = COALESCE(?, next_run_at), lease_token = '', lease_until = NULL, updated_at = ? WHERE device_id = ? AND id = ? AND status IN (`+placeholders+`)`, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

const scheduledSendColumns = `id, device_id, message_type, payload_json, assets_json, phone, summary,
	scheduled_at, next_run_at, timezone, recurrence, weekdays_json, day_of_month,
	end_at, occurrence_limit, occurrence_count, attempts, status, lease_token,
	lease_until, last_run_at, last_message_id, last_error, created_at, updated_at,
	pending_message_id, pending_poll_secret, legacy_attempt_unknown`

func scanScheduledSend(scanner interface{ Scan(...any) error }) (*domainChatStorage.ScheduledSend, error) {
	job := &domainChatStorage.ScheduledSend{}
	var endAt, leaseUntil, lastRunAt sql.NullTime
	if err := scanner.Scan(
		&job.ID, &job.DeviceID, &job.MessageType, &job.PayloadJSON, &job.AssetsJSON, &job.Phone, &job.Summary,
		&job.ScheduledAt, &job.NextRunAt, &job.Timezone, &job.Recurrence, &job.WeekdaysJSON, &job.DayOfMonth,
		&endAt, &job.OccurrenceLimit, &job.OccurrenceCount, &job.Attempts, &job.Status, &job.LeaseToken,
		&leaseUntil, &lastRunAt, &job.LastMessageID, &job.LastError, &job.CreatedAt, &job.UpdatedAt,
		&job.PendingMessageID, &job.PendingPollSecret, &job.LegacyAttemptUnknown,
	); err != nil {
		return nil, err
	}
	if endAt.Valid {
		job.EndAt = &endAt.Time
	}
	if leaseUntil.Valid {
		job.LeaseUntil = &leaseUntil.Time
	}
	if lastRunAt.Valid {
		job.LastRunAt = &lastRunAt.Time
	}
	return job, nil
}
