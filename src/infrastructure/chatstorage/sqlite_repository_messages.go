package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetMessageByIDAndDevice retrieves a message by its ID scoped to a specific device,
// so a message ID belonging to another device cannot be read from device-isolated flows.
func (r *SQLiteRepository) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE id = ? AND device_id = ?
		LIMIT 1
	`

	message, err := r.scanMessage(r.db.QueryRow(query, id, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}

	return message, err
}

// GetMessageEdits returns the edit history for a specific message.
func (r *SQLiteRepository) GetMessageEdits(originalMessageID, deviceID string) ([]*domainChatStorage.MessageEdit, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device_id is required for edit history")
	}
	rows, err := r.db.Query(`
		SELECT original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, edited_at, created_at
		FROM message_edits
		WHERE original_message_id = ? AND device_id = ?
		ORDER BY edited_at ASC, created_at ASC
	`, originalMessageID, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var edits []*domainChatStorage.MessageEdit
	for rows.Next() {
		var edit domainChatStorage.MessageEdit
		if err := rows.Scan(
			&edit.OriginalMessageID, &edit.EditEventID, &edit.ChatJID, &edit.DeviceID, &edit.Editor,
			&edit.PreviousContent, &edit.NewContent, &edit.EditedAt, &edit.CreatedAt,
		); err != nil {
			return nil, err
		}
		edits = append(edits, &edit)
	}
	return edits, rows.Err()
}

// StoreMessage creates or updates a message. Empty ContextMetadata means context
// was not supplied, so partial replays preserve any stored reply relationship.
func (r *SQLiteRepository) StoreMessage(message *domainChatStorage.Message) error {
	return r.upsertMessage(context.Background(), message, false)
}

// StoreSentMessage preserves edits that arrived before async storage.
func (r *SQLiteRepository) StoreSentMessage(ctx context.Context, message *domainChatStorage.Message) error {
	return r.upsertMessage(ctx, message, true)
}

// An edit can arrive before the async sent-message write. Check for edits
// inside the upsert so a delayed send can fill in metadata without reverting it.
const upsertMessageSQL = `
	INSERT INTO messages (id, chat_jid, device_id, sender, content, timestamp, is_from_me,
	media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
	file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET
		sender = excluded.sender,
		content = CASE WHEN ? AND EXISTS (
			SELECT 1 FROM message_edits
			WHERE original_message_id = messages.id
			  AND chat_jid = messages.chat_jid
			  AND device_id = messages.device_id
		) THEN messages.content ELSE excluded.content END,
		timestamp = excluded.timestamp, is_from_me = excluded.is_from_me,
		media_type = excluded.media_type, call_metadata = excluded.call_metadata,
		filename = excluded.filename, url = excluded.url, direct_path = excluded.direct_path,
		media_key = excluded.media_key, file_sha256 = excluded.file_sha256,
		file_enc_sha256 = excluded.file_enc_sha256, file_length = excluded.file_length,
		referral_metadata = excluded.referral_metadata,
		context_metadata = COALESCE(NULLIF(excluded.context_metadata, ''), messages.context_metadata, ''),
		updated_at = excluded.updated_at
`

func messageArgs(m *domainChatStorage.Message, now time.Time, preserveEdits bool) []any {
	m.CreatedAt, m.UpdatedAt = now, now
	return []any{
		m.ID, m.ChatJID, m.DeviceID, m.Sender, m.Content, formatMessageTime(m.Timestamp), m.IsFromMe,
		m.MediaType, m.CallMetadata, m.Filename, m.URL, m.DirectPath, m.MediaKey, m.FileSHA256,
		m.FileEncSHA256, m.FileLength, m.ReferralMetadata, m.ContextMetadata, now, now, preserveEdits,
	}
}

func (r *SQLiteRepository) upsertMessage(ctx context.Context, message *domainChatStorage.Message, preserveEdits bool) error {
	if message.Content == "" && message.MediaType == "" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, upsertMessageSQL, messageArgs(message, time.Now(), preserveEdits)...)
	return err
}

// UpdateMessageMedia replaces only the media location and integrity fields of
// one device's stored message. It never rewrites content or other fields, so a
// concurrent edit stored while the media was being recovered is preserved.
func (r *SQLiteRepository) UpdateMessageMedia(deviceID, chatJID, messageID string, media domainChatStorage.MessageMedia) error {
	if deviceID == "" || chatJID == "" || messageID == "" {
		return errors.New("device ID, chat JID and message ID are required")
	}
	result, err := r.db.Exec(`
		UPDATE messages SET url = ?, direct_path = ?, file_sha256 = ?, file_enc_sha256 = ?, file_length = ?, updated_at = ?
		WHERE id = ? AND chat_jid = ? AND device_id = ?
	`, media.URL, media.DirectPath, media.FileSHA256, media.FileEncSHA256, media.FileLength, time.Now(),
		messageID, chatJID, deviceID)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("message %s not found in chat %s for device %s", messageID, chatJID, deviceID)
	}
	return nil
}

func (r *SQLiteRepository) StoreMessagesBatch(messages []*domainChatStorage.Message) error {
	if len(messages) == 0 {
		return nil
	}

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(upsertMessageSQL)
	if err != nil {
		return fmt.Errorf("failed to prepare message upsert: %w", err)
	}
	defer stmt.Close()

	now := time.Now()
	for _, message := range messages {
		if message.Content == "" && message.MediaType == "" {
			continue
		}
		if _, err := stmt.Exec(messageArgs(message, now, false)...); err != nil {
			return fmt.Errorf("failed to store message %s: %w", message.ID, err)
		}
	}

	return tx.Commit()
}

// StoreReaction creates, updates, or removes a message reaction.
func (r *SQLiteRepository) StoreReaction(reaction *domainChatStorage.Reaction) error {
	if reaction == nil {
		return nil
	}
	if reaction.MessageID == "" || reaction.ChatJID == "" || reaction.DeviceID == "" || reaction.ReactorJID == "" {
		return fmt.Errorf("reaction requires message_id, chat_jid, device_id, and reactor_jid")
	}
	if reaction.Emoji == "" {
		_, err := r.db.Exec(`
			DELETE FROM message_reactions
			WHERE message_id = ? AND chat_jid = ? AND reactor_jid = ? AND device_id = ?
		`, reaction.MessageID, reaction.ChatJID, reaction.ReactorJID, reaction.DeviceID)
		return err
	}

	now := time.Now()
	if reaction.CreatedAt.IsZero() {
		reaction.CreatedAt = now
	}
	reaction.UpdatedAt = now

	_, err := r.db.Exec(`
		INSERT INTO message_reactions (
			message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
			reaction_timestamp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_id, reactor_jid, device_id) DO UPDATE SET
			chat_jid = excluded.chat_jid, emoji = excluded.emoji, is_from_me = excluded.is_from_me,
			reaction_timestamp = excluded.reaction_timestamp, updated_at = excluded.updated_at
	`, reaction.MessageID, reaction.ChatJID, reaction.DeviceID, reaction.ReactorJID,
		reaction.Emoji, reaction.IsFromMe, reaction.Timestamp, reaction.CreatedAt, reaction.UpdatedAt)
	return err
}

func filteredMessagesQuery(filter *domainChatStorage.MessageFilter, count bool) (string, []any, error) {
	if filter == nil || filter.DeviceID == "" {
		return "", nil, fmt.Errorf("device_id is required for message queries (data isolation)")
	}
	projection := messageListColumns
	if count {
		projection = "COUNT(*)"
	}
	parts := []string{"SELECT ", projection, " FROM messages WHERE device_id = ? AND chat_jid = ?"}
	args := []any{filter.DeviceID, filter.ChatJID}
	if filter.Search != "" {
		if strings.TrimSpace(filter.Search) == "" {
			parts = append(parts, " AND 0")
			return strings.Join(parts, ""), args, nil
		}
		parts = append(parts, " AND LOWER(content) LIKE '%' || ? || '%'")
		args = append(args, strings.ToLower(filter.Search))
	}

	// Timestamps are stored as UTC text and compared as strings, so bounds must be UTC too.
	if filter.StartTime != nil {
		parts = append(parts, " AND timestamp >= ?")
		args = append(args, formatMessageTime(*filter.StartTime))
	}

	if filter.EndTime != nil {
		parts = append(parts, " AND timestamp <= ?")
		args = append(args, formatMessageTime(*filter.EndTime))
	}

	if filter.MediaOnly {
		parts = append(parts, " AND media_type NOT IN ('', 'call')")
	}

	if filter.IsFromMe != nil {
		parts = append(parts, " AND is_from_me = ?")
		args = append(args, *filter.IsFromMe)
	}

	if len(filter.IgnoreSenders) > 0 {
		// One bound value for the whole list: SQLite limits the depth of an
		// expression, and a list can name hundreds of contacts.
		ignored, err := json.Marshal(filter.IgnoreSenders)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, ` AND sender NOT IN (SELECT value FROM json_each(?))
			AND NOT EXISTS (SELECT 1 FROM json_each(?) AS ignored
				WHERE ignored.value LIKE '@%' AND substr(sender, -length(ignored.value)) = ignored.value)`)
		args = append(args, string(ignored), string(ignored))
	}

	if !count {
		parts = append(parts, " ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?")
		limit, offset := -1, 0
		if filter.Limit > 0 {
			filter.Limit = min(filter.Limit, 1000)
			limit, offset = filter.Limit, max(0, filter.Offset)
		}
		args = append(args, limit, offset)
	}
	return strings.Join(parts, ""), args, nil
}

func (r *SQLiteRepository) GetFilteredMessageCount(filter *domainChatStorage.MessageFilter) (int64, error) {
	query, args, err := filteredMessagesQuery(filter, true)
	if err != nil {
		return 0, err
	}
	return r.getCount(query, args...)
}

// GetMessages retrieves messages with filtering.
func (r *SQLiteRepository) GetMessages(filter *domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error) {
	query, args, err := filteredMessagesQuery(filter, false)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*domainChatStorage.Message
	for rows.Next() {
		message, err := r.scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := r.loadMessageReactions(filter.DeviceID, filter.ChatJID, messages); err != nil {
		return nil, err
	}

	return messages, nil
}

func (r *SQLiteRepository) loadMessageReactions(deviceID, chatJID string, messages []*domainChatStorage.Message) error {
	if len(messages) == 0 {
		return nil
	}

	messageIDs := make([]string, 0, len(messages))
	for _, message := range messages {
		if message != nil && message.ID != "" {
			messageIDs = append(messageIDs, message.ID)
		}
	}
	if len(messageIDs) == 0 {
		return nil
	}

	reactionsByMessageID := make(map[string][]domainChatStorage.Reaction)
	for start := 0; start < len(messageIDs); start += 500 {
		end := start + 500
		if end > len(messageIDs) {
			end = len(messageIDs)
		}

		ids, err := json.Marshal(messageIDs[start:end])
		if err != nil {
			return err
		}
		const query = `
			SELECT message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
				reaction_timestamp, created_at, updated_at
			FROM message_reactions
			WHERE device_id = ? AND chat_jid = ? AND message_id IN (SELECT value FROM json_each(?))
			ORDER BY reaction_timestamp ASC, created_at ASC
		`

		rows, err := r.db.Query(query, deviceID, chatJID, string(ids))
		if err != nil {
			return err
		}

		for rows.Next() {
			var reaction domainChatStorage.Reaction
			if err := rows.Scan(
				&reaction.MessageID, &reaction.ChatJID, &reaction.DeviceID, &reaction.ReactorJID,
				&reaction.Emoji, &reaction.IsFromMe, &reaction.Timestamp, &reaction.CreatedAt, &reaction.UpdatedAt,
			); err != nil {
				rows.Close()
				return err
			}
			reactionsByMessageID[reaction.MessageID] = append(reactionsByMessageID[reaction.MessageID], reaction)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	for _, message := range messages {
		if message == nil {
			continue
		}
		message.Reactions = reactionsByMessageID[message.ID]
	}

	return nil
}

// DeleteMessageByDevice deletes a specific message for a specific device.
// Chatwoot links are intentionally preserved for asynchronous delete sync.
func (r *SQLiteRepository) DeleteMessageByDevice(deviceID, id, chatJID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec("DELETE FROM message_reactions WHERE message_id = ? AND chat_jid = ? AND device_id = ?", id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM message_edits WHERE original_message_id = ? AND chat_jid = ? AND device_id = ?", id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM poll_definitions WHERE poll_message_id = ? AND chat_jid = ? AND device_id = ?", id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM messages WHERE id = ? AND chat_jid = ? AND device_id = ?", id, chatJID, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// Device-scoped list queries share scanMessage's column order.
const messageListColumns = `id, chat_jid, device_id, sender, content, timestamp, is_from_me,
	media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
	file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at`

const selectDeviceMessages = "SELECT " + messageListColumns + " FROM messages WHERE device_id = ?"

// scanMessage is a private helper for scanning message rows
func (r *SQLiteRepository) scanMessage(scanner interface{ Scan(...any) error }) (*domainChatStorage.Message, error) {
	message := &domainChatStorage.Message{}
	var contextMetadata sql.NullString
	err := scanner.Scan(
		&message.ID, &message.ChatJID, &message.DeviceID, &message.Sender, &message.Content,
		&message.Timestamp, &message.IsFromMe, &message.MediaType, &message.CallMetadata, &message.Filename,
		&message.URL, &message.DirectPath, &message.MediaKey, &message.FileSHA256, &message.FileEncSHA256,
		&message.FileLength, &message.ReferralMetadata, &contextMetadata, &message.CreatedAt, &message.UpdatedAt,
	)
	message.ContextMetadata = contextMetadata.String
	return message, err
}
