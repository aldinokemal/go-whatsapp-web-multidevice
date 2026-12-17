package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// UpsertPollDefinition stores the ordered poll option catalogue used to map
// decrypted vote hashes back to human-readable names.
func (r *SQLRepository) UpsertPollDefinition(definition *domainChatStorage.PollDefinition) error {
	if r.postgres {
		return r.upsertPollDefinition(context.Background(), r.db, definition)
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := r.upsertPollDefinition(context.Background(), tx, definition); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLRepository) upsertPollDefinition(ctx context.Context, db sqlRunner, definition *domainChatStorage.PollDefinition) error {
	if definition == nil {
		return fmt.Errorf("poll definition is required")
	}
	if strings.TrimSpace(definition.DeviceID) == "" || strings.TrimSpace(definition.ChatJID) == "" || strings.TrimSpace(definition.PollMessageID) == "" {
		return fmt.Errorf("poll definition requires device_id, chat_jid, and poll_message_id")
	}

	optionsJSON, err := json.Marshal(definition.Options)
	if err != nil {
		return fmt.Errorf("failed to marshal poll options: %w", err)
	}
	now := time.Now()
	if definition.UpdatedAt.IsZero() {
		definition.UpdatedAt = now
	}
	if definition.CreatedAt.IsZero() {
		// A delayed poll can arrive during chat deletion with an older event time.
		definition.CreatedAt = now
	}

	const insertPoll = `
		INSERT INTO poll_definitions (
			device_id, chat_jid, poll_message_id, question, options_json,
			selectable_option_count, version, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, chat_jid, poll_message_id) `
	args := []any{definition.DeviceID, definition.ChatJID, definition.PollMessageID, definition.Question, string(optionsJSON),
		definition.SelectableOptionCount, definition.Version, definition.CreatedAt, formatMessageTime(definition.UpdatedAt)}
	if r.postgres {
		// PostgreSQL stores canonical UTC text, so compare under the row lock
		// in the upsert itself. A replay cannot undo a concurrent option append.
		_, err := r.bind(insertPoll+`DO UPDATE SET
			question = excluded.question, options_json = excluded.options_json,
			selectable_option_count = excluded.selectable_option_count,
			version = excluded.version, updated_at = excluded.updated_at
			WHERE excluded.updated_at > poll_definitions.updated_at`).execContext(ctx, db, args...)
		return err
	}

	// Take the writer lock before reading. Upgrading a stale WAL snapshot
	// after another writer commits would otherwise fail with SQLITE_BUSY_SNAPSHOT.
	res, err := r.bind(insertPoll+"DO NOTHING").execContext(ctx, db, args...)
	if err != nil {
		return err
	}
	if inserted, err := res.RowsAffected(); err != nil {
		return err
	} else if inserted > 0 {
		return nil
	}

	// Compare decoded timestamps to preserve offsets and nanoseconds from both drivers.
	var existingUpdatedAt time.Time
	err = db.QueryRowContext(ctx, `
		SELECT CAST(updated_at AS TEXT) FROM poll_definitions
		WHERE device_id = ? AND chat_jid = ? AND poll_message_id = ?
	`, definition.DeviceID, definition.ChatJID, definition.PollMessageID).Scan(scanTime(&existingUpdatedAt))
	if err != nil {
		return err
	}
	if definition.UpdatedAt.After(existingUpdatedAt) {
		_, err = db.ExecContext(ctx, `
			UPDATE poll_definitions
			SET question = ?, options_json = ?, selectable_option_count = ?, version = ?, updated_at = ?
			WHERE device_id = ? AND chat_jid = ? AND poll_message_id = ?
		`, definition.Question, string(optionsJSON), definition.SelectableOptionCount, definition.Version, definition.UpdatedAt,
			definition.DeviceID, definition.ChatJID, definition.PollMessageID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *SQLRepository) pollProjection() sqlTemplate {
	return `SELECT device_id, chat_jid, poll_message_id, question, options_json,
		selectable_option_count, version, ` + r.timeProjection("created_at") + ", " + r.timeProjection("updated_at") + " FROM poll_definitions"
}

// GetPollDefinition retrieves one poll definition using its full device/chat identity.
func (r *SQLRepository) GetPollDefinition(deviceID, chatJID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	var definition domainChatStorage.PollDefinition
	var optionsJSON string
	err := r.bind(r.pollProjection()+`
		WHERE device_id = ? AND chat_jid = ? AND poll_message_id = ?
	`).row(r.db, deviceID, chatJID, pollMessageID).Scan(
		&definition.DeviceID, &definition.ChatJID, &definition.PollMessageID, &definition.Question, &optionsJSON,
		&definition.SelectableOptionCount, &definition.Version, scanTime(&definition.CreatedAt), scanTime(&definition.UpdatedAt),
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(optionsJSON), &definition.Options); err != nil {
		return nil, fmt.Errorf("failed to decode poll options for %s: %w", pollMessageID, err)
	}
	return &definition, nil
}

// GetPollDefinitionByIDAndDevice resolves a poll when a direct chat transitions
// between PN and LID identities and no mapping is available. It refuses an
// ambiguous message ID rather than selecting a definition from the wrong chat.
func (r *SQLRepository) GetPollDefinitionByIDAndDevice(deviceID, pollMessageID string) (*domainChatStorage.PollDefinition, error) {
	rows, err := r.bind(r.pollProjection()+`
		WHERE device_id = ? AND poll_message_id = ?
		ORDER BY chat_jid
		LIMIT 2
	`).query(r.db, deviceID, pollMessageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var match *domainChatStorage.PollDefinition
	for rows.Next() {
		if match != nil {
			return nil, fmt.Errorf("poll definition %s is ambiguous for device %s", pollMessageID, deviceID)
		}
		definition := &domainChatStorage.PollDefinition{}
		var optionsJSON string
		if err := rows.Scan(
			&definition.DeviceID, &definition.ChatJID, &definition.PollMessageID, &definition.Question, &optionsJSON,
			&definition.SelectableOptionCount, &definition.Version, scanTime(&definition.CreatedAt), scanTime(&definition.UpdatedAt),
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(optionsJSON), &definition.Options); err != nil {
			return nil, fmt.Errorf("failed to decode poll options for %s: %w", pollMessageID, err)
		}
		match = definition
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return match, nil
}

// AppendPollOption atomically appends a new option while treating a repeated
// hash as an idempotent delivery of the same add-option event.
func (r *SQLRepository) AppendPollOption(deviceID, chatJID, pollMessageID string, option domainChatStorage.PollOption) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Read under the write lock so parallel appends never share a stale snapshot.
	const scope = " WHERE device_id = ? AND chat_jid = ? AND poll_message_id = ?"
	var lock sqlTemplate = "UPDATE poll_definitions SET options_json = options_json" + scope + " RETURNING options_json"
	var update sqlTemplate = "UPDATE poll_definitions SET options_json = ?, updated_at = ?" + scope
	if r.postgres {
		lock = "SELECT options_json FROM poll_definitions" + scope + " FOR UPDATE"
		// An earlier local clock must not make a replay newer than this append.
		update = "UPDATE poll_definitions SET options_json = ?, updated_at = GREATEST(updated_at, ?)" + scope
	}
	var optionsJSON string
	err = r.bind(lock).row(tx, deviceID, chatJID, pollMessageID).Scan(&optionsJSON)
	if err == sql.ErrNoRows {
		return fmt.Errorf("poll definition %s not found", pollMessageID)
	}
	if err != nil {
		return err
	}
	var options []domainChatStorage.PollOption
	if err := json.Unmarshal([]byte(optionsJSON), &options); err != nil {
		return fmt.Errorf("failed to decode poll options for %s: %w", pollMessageID, err)
	}
	for _, existing := range options {
		if existing.Hash == option.Hash {
			return tx.Commit()
		}
	}
	options = append(options, option)
	encoded, err := json.Marshal(options)
	if err != nil {
		return fmt.Errorf("failed to marshal poll options: %w", err)
	}
	if _, err := r.bind(update).exec(tx, string(encoded), formatMessageTime(time.Now()), deviceID, chatJID, pollMessageID); err != nil {
		return err
	}
	return tx.Commit()
}
