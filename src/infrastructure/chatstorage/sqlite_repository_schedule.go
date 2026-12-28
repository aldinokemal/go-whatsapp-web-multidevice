package chatstorage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

const scheduledSendColumns = `id, device_id, message_type, payload_json, assets_json, phone, summary,
	scheduled_at, next_run_at, timezone, recurrence, weekdays_json, day_of_month,
	end_at, occurrence_limit, occurrence_count, attempts, status, lease_token,
	lease_until, last_run_at, last_message_id, last_error, created_at, updated_at,
	pending_message_id, pending_poll_secret, legacy_attempt_unknown`

// Cast only the projection. SQLite must still be able to seek the due-job
// index, and older purego timestamps must reach scanTime as their original text.
func (r *SQLRepository) scheduledSendProjection() sqlTemplate {
	if r.postgres {
		return scheduledSendColumns
	}
	columns := scheduledSendColumns
	for _, name := range []sqlTemplate{"scheduled_at", "next_run_at", "end_at", "lease_until", "last_run_at", "created_at", "updated_at"} {
		columns = strings.Replace(columns, string(name), string(r.timeProjection(name)), 1)
	}
	return sqlTemplate(columns)
}

// A SQLite due-time bound ending in +00:00 includes both that spelling
// and the legacy " +0000 UTC" suffix at exactly the same nanosecond.
func (r *SQLRepository) scheduleTime(t time.Time) any {
	if r.postgres {
		return t
	}
	return formatMessageTime(t)
}

func (r *SQLRepository) optionalScheduleTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return r.scheduleTime(*t)
}

func (r *SQLRepository) CreateScheduledSend(job *domainChatStorage.ScheduledSend) error {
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
	const query = `INSERT INTO scheduled_sends (` + scheduledSendColumns + `)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := r.bind(query).exec(r.db, job.ID, job.DeviceID, job.MessageType, job.PayloadJSON, job.AssetsJSON, job.Phone, job.Summary,
		r.scheduleTime(job.ScheduledAt), r.scheduleTime(job.NextRunAt), job.Timezone, job.Recurrence, job.WeekdaysJSON, job.DayOfMonth,
		r.optionalScheduleTime(job.EndAt), job.OccurrenceLimit, job.OccurrenceCount, job.Attempts, job.Status, job.LeaseToken,
		r.optionalScheduleTime(job.LeaseUntil), r.optionalScheduleTime(job.LastRunAt), job.LastMessageID, job.LastError,
		r.scheduleTime(job.CreatedAt), r.scheduleTime(job.UpdatedAt),
		job.PendingMessageID, job.PendingPollSecret, job.LegacyAttemptUnknown)
	return err
}

// Keep the count and page predicates identical.
func (r *SQLRepository) scheduledSendFilter(filter domainChatStorage.ScheduledSendFilter) (sqlTemplate, []any) {
	var from sqlTemplate = " FROM scheduled_sends WHERE device_id = ?"
	args := []any{filter.DeviceID}
	if status := strings.TrimSpace(filter.Status); status != "" {
		from += " AND status = ?"
		args = append(args, status)
	}
	if kind := strings.TrimSpace(filter.MessageType); kind != "" {
		from += " AND message_type = ?"
		args = append(args, kind)
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		from += " AND (" + r.containsText("phone") + " OR " + r.containsText("summary") + ")"
		args = append(args, search, search)
	}
	return from, args
}

// A limit of zero or less returns every row; the usecase validates the API's
// page size before it gets here.
func (r *SQLRepository) ListScheduledSends(filter domainChatStorage.ScheduledSendFilter) ([]*domainChatStorage.ScheduledSend, error) {
	if strings.TrimSpace(filter.DeviceID) == "" {
		return nil, fmt.Errorf("device id is required")
	}
	// Upcoming work first by due time, then history newest first.
	from, args := r.scheduledSendFilter(filter)
	query := "SELECT " + r.scheduledSendProjection() + from + `
		ORDER BY CASE WHEN status IN ('active', 'running', 'paused') THEN 0 ELSE 1 END,
		CASE WHEN status IN ('active', 'running', 'paused') THEN next_run_at END ASC,
		updated_at DESC, id ASC`
	if filter.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, min(filter.Limit, 1000), max(filter.Offset, 0))
	}
	rows, err := r.bind(query).query(r.db, args...)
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

func (r *SQLRepository) CountScheduledSends(filter domainChatStorage.ScheduledSendFilter) (int, error) {
	if strings.TrimSpace(filter.DeviceID) == "" {
		return 0, fmt.Errorf("device id is required")
	}
	from, args := r.scheduledSendFilter(filter)
	var total int
	err := r.bind("SELECT COUNT(*)"+from).row(r.db, args...).Scan(&total)
	return total, err
}

func (r *SQLRepository) GetScheduledSend(deviceID, id string) (*domainChatStorage.ScheduledSend, error) {
	query := "SELECT " + r.scheduledSendProjection() + " FROM scheduled_sends WHERE device_id = ? AND id = ?"
	return scheduledSendOrNil(r.bind(query).row(r.db, deviceID, id))
}

// ClaimNextScheduledSend picks and leases one due job in a single statement, so
// there is no read-then-write window and a crash strands at most that job.
func (r *SQLRepository) ClaimNextScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	return r.claimScheduledSend(now, leaseUntil, leaseToken, "status = 'active' AND next_run_at <= ? ORDER BY next_run_at, created_at, id")
}

// ClaimExpiredScheduledSend fences the previous worker before exposing recovery state.
func (r *SQLRepository) ClaimExpiredScheduledSend(now, leaseUntil time.Time, leaseToken string) (*domainChatStorage.ScheduledSend, error) {
	return r.claimScheduledSend(now, leaseUntil, leaseToken, "status = 'running' AND lease_until <= ? ORDER BY lease_until, id")
}

func (r *SQLRepository) claimScheduledSend(now, leaseUntil time.Time, leaseToken string, due sqlTemplate) (*domainChatStorage.ScheduledSend, error) {
	// PostgreSQL can have concurrent writers. Lock the candidate in the
	// subquery so another worker cannot select it and overwrite our lease.
	var lock sqlTemplate
	if r.postgres {
		lock = " FOR UPDATE SKIP LOCKED"
	}
	query := `UPDATE scheduled_sends SET status = 'running', lease_token = ?, lease_until = ?, updated_at = ?
		WHERE id = (SELECT id FROM scheduled_sends WHERE ` + due + " LIMIT 1" + lock + ") RETURNING " + r.scheduledSendProjection()
	stamp := r.scheduleTime(now)
	return scheduledSendOrNil(r.bind(query).row(r.db, leaseToken, r.scheduleTime(leaseUntil), stamp, stamp))
}

func scheduledSendOrNil(row *sql.Row) (*domainChatStorage.ScheduledSend, error) {
	job, err := scanScheduledSend(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

func (r *SQLRepository) ListScheduledSendIDs() ([]string, error) {
	return scanSendIDs(r.db.Query(`SELECT id FROM scheduled_sends WHERE status IN ('active', 'running', 'paused')`))
}

func scanSendIDs(rows *sql.Rows, err error) ([]string, error) {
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

func (r *SQLRepository) SetScheduledSendPendingAttempt(id, leaseToken, messageID string, pollSecret []byte, now time.Time) (bool, error) {
	const query = `UPDATE scheduled_sends SET pending_message_id = ?1, pending_poll_secret = ?2, updated_at = ?3
		WHERE id = ?4 AND status = 'running' AND lease_token = ?5 AND lease_until > ?3
		AND (pending_message_id = '' OR (pending_message_id = ?1 AND
			(pending_poll_secret = ?2 OR (pending_poll_secret IS NULL AND ?2 IS NULL))))`
	result, err := r.bind(query).exec(r.db, messageID, pollSecret, r.scheduleTime(now), id, leaseToken)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func (r *SQLRepository) ClearScheduledSendPendingMessageID(deviceID, id string) error {
	const query = `UPDATE scheduled_sends SET pending_message_id = '', pending_poll_secret = NULL,
		legacy_attempt_unknown = FALSE, updated_at = ? WHERE device_id = ? AND id = ? AND status = 'paused'`
	_, err := r.bind(query).exec(r.db, r.scheduleTime(time.Now().UTC()), deviceID, id)
	return err
}

func (r *SQLRepository) DeferScheduledSend(id, leaseToken, lastError string, nextRunAt time.Time) error {
	const query = `UPDATE scheduled_sends SET status = 'active', last_error = ?, next_run_at = ?,
		lease_token = '', lease_until = NULL, updated_at = ?
		WHERE id = ? AND status = 'running' AND lease_token = ?`
	_, err := r.bind(query).exec(r.db, lastError, r.scheduleTime(nextRunAt), r.scheduleTime(time.Now().UTC()), id, leaseToken)
	return err
}

func (r *SQLRepository) RetryScheduledSend(id, leaseToken, lastError string, attempts int, nextRunAt time.Time) error {
	// A skipped occurrence must not pass its identity to the next slot.
	const query = `UPDATE scheduled_sends SET status = 'active', attempts = ?1, last_error = ?2, next_run_at = ?3,
		lease_token = '', lease_until = NULL, updated_at = ?4,
		pending_message_id = CASE WHEN ?1 > 0 THEN pending_message_id ELSE '' END,
		pending_poll_secret = CASE WHEN ?1 > 0 THEN pending_poll_secret ELSE NULL END,
		legacy_attempt_unknown = CASE WHEN ?1 > 0 THEN legacy_attempt_unknown ELSE FALSE END
		WHERE id = ?5 AND status = 'running' AND lease_token = ?6`
	_, err := r.bind(query).exec(r.db, attempts, lastError, r.scheduleTime(nextRunAt), r.scheduleTime(time.Now().UTC()), id, leaseToken)
	return err
}

func (r *SQLRepository) CompleteScheduledSend(id, leaseToken, status, lastMessageID string, occurrenceCount int, nextRunAt *time.Time) error {
	const query = `UPDATE scheduled_sends SET status = ?1, occurrence_count = ?2, attempts = 0, last_message_id = ?3,
		pending_message_id = '', pending_poll_secret = NULL, legacy_attempt_unknown = FALSE, last_run_at = ?4,
		next_run_at = COALESCE(?5, next_run_at), last_error = '', lease_token = '', lease_until = NULL, updated_at = ?4
		WHERE id = ?6 AND status = 'running' AND lease_token = ?7`
	_, err := r.bind(query).exec(r.db, status, occurrenceCount, lastMessageID, r.scheduleTime(time.Now().UTC()), r.optionalScheduleTime(nextRunAt), id, leaseToken)
	return err
}

func (r *SQLRepository) FailScheduledSend(id, leaseToken, lastError string) error {
	const query = `UPDATE scheduled_sends SET status = 'failed', pending_message_id = '', pending_poll_secret = NULL,
		legacy_attempt_unknown = FALSE, last_error = ?, lease_token = '', lease_until = NULL, updated_at = ?
		WHERE id = ? AND status = 'running' AND lease_token = ?`
	_, err := r.bind(query).exec(r.db, lastError, r.scheduleTime(time.Now().UTC()), id, leaseToken)
	return err
}

func (r *SQLRepository) SetScheduledSendStatus(deviceID, id string, from []string, status string, nextRunAt *time.Time) (bool, error) {
	if len(from) == 0 {
		return false, nil
	}
	sources, err := json.Marshal(from)
	if err != nil {
		return false, err
	}
	query := `UPDATE scheduled_sends SET status = ?, next_run_at = COALESCE(?, next_run_at), lease_token = '',
		lease_until = NULL, updated_at = ? WHERE device_id = ? AND id = ? AND status IN (` + r.jsonArrayValues() + ")"
	result, err := r.bind(query).exec(r.db, status, r.optionalScheduleTime(nextRunAt), r.scheduleTime(time.Now().UTC()), deviceID, id, string(sources))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func scanScheduledSend(scanner interface{ Scan(...any) error }) (*domainChatStorage.ScheduledSend, error) {
	job := &domainChatStorage.ScheduledSend{}
	if err := scanner.Scan(
		&job.ID, &job.DeviceID, &job.MessageType, &job.PayloadJSON, &job.AssetsJSON, &job.Phone, &job.Summary,
		scanTime(&job.ScheduledAt), scanTime(&job.NextRunAt), &job.Timezone, &job.Recurrence, &job.WeekdaysJSON, &job.DayOfMonth,
		scanTime(&job.EndAt), &job.OccurrenceLimit, &job.OccurrenceCount, &job.Attempts, &job.Status, &job.LeaseToken,
		scanTime(&job.LeaseUntil), scanTime(&job.LastRunAt), &job.LastMessageID, &job.LastError,
		scanTime(&job.CreatedAt), scanTime(&job.UpdatedAt),
		&job.PendingMessageID, &job.PendingPollSecret, &job.LegacyAttemptUnknown,
	); err != nil {
		return nil, err
	}
	return job, nil
}
