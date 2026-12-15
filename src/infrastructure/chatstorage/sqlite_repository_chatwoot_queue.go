package chatstorage

import (
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

func (r *SQLRepository) EnqueueChatwootForwardEvent(event *domainChatStorage.ChatwootForwardEvent) error {
	if event == nil || strings.TrimSpace(event.DeviceID) == "" || strings.TrimSpace(event.EventName) == "" || strings.TrimSpace(event.WhatsAppMessageID) == "" || strings.TrimSpace(event.PayloadJSON) == "" {
		return fmt.Errorf("chatwoot forward event requires device id, event name, whatsapp message id, and payload")
	}

	now := time.Now()
	if event.NextAttemptAt.IsZero() {
		event.NextAttemptAt = now
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = now
	}
	event.UpdatedAt = now

	_, err := r.bind(`
		INSERT INTO chatwoot_forward_queue (
			device_id, event_name, wa_message_id, payload_json,
			attempts, last_error, next_attempt_at, created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, event_name, wa_message_id) DO UPDATE SET
			payload_json = excluded.payload_json,
			last_error = excluded.last_error,
			next_attempt_at = excluded.next_attempt_at,
			updated_at = excluded.updated_at
	`).exec(r.db, event.DeviceID, event.EventName, event.WhatsAppMessageID, event.PayloadJSON,
		event.Attempts, event.LastError, event.NextAttemptAt, event.CreatedAt, event.UpdatedAt)
	return err
}

func (r *SQLRepository) ListDueChatwootForwardEvents(now time.Time, limit int) ([]*domainChatStorage.ChatwootForwardEvent, error) {
	if limit <= 0 {
		limit = 20
	}

	rows, err := r.bind(`
		SELECT id, device_id, event_name, wa_message_id, payload_json,
			attempts, last_error, next_attempt_at, created_at, updated_at
		FROM chatwoot_forward_queue
		WHERE next_attempt_at <= ?
		ORDER BY next_attempt_at ASC, id ASC
		LIMIT ?
	`).query(r.db, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]*domainChatStorage.ChatwootForwardEvent, 0)
	for rows.Next() {
		event := &domainChatStorage.ChatwootForwardEvent{}
		if err := rows.Scan(
			&event.ID, &event.DeviceID, &event.EventName, &event.WhatsAppMessageID,
			&event.PayloadJSON, &event.Attempts, &event.LastError, &event.NextAttemptAt,
			&event.CreatedAt, &event.UpdatedAt,
		); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (r *SQLRepository) MarkChatwootForwardEventFailed(id int64, lastError string, nextAttemptAt time.Time) error {
	if id == 0 {
		return fmt.Errorf("chatwoot forward event id is required")
	}
	_, err := r.bind(`
		UPDATE chatwoot_forward_queue
		SET attempts = attempts + 1,
			last_error = ?,
			next_attempt_at = ?,
			updated_at = ?
		WHERE id = ?
	`).exec(r.db, lastError, nextAttemptAt, time.Now(), id)
	return err
}

func (r *SQLRepository) MarkChatwootForwardEventDone(id int64) error {
	if id == 0 {
		return fmt.Errorf("chatwoot forward event id is required")
	}
	_, err := r.bind(`DELETE FROM chatwoot_forward_queue WHERE id = ?`).exec(r.db, id)
	return err
}
