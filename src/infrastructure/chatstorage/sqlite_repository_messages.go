package chatstorage

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetMessageByIDAndDevice retrieves a message by its ID scoped to a specific device,
// so a message ID belonging to another device cannot be read from device-isolated flows.
func (r *SQLRepository) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	query := "SELECT " + r.messageProjection() + ` FROM messages
		WHERE id = ? AND device_id = ?
		LIMIT 1
	`

	message, err := r.scanMessage(r.bind(query).row(r.db, id, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}

	return message, err
}

// GetMessageEdits returns the edit history for a specific message.
func (r *SQLRepository) GetMessageEdits(originalMessageID, deviceID string) ([]*domainChatStorage.MessageEdit, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device_id is required for edit history")
	}
	rows, err := r.bind(`
		SELECT original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, `+r.timeProjection("edited_at")+", "+r.timeProjection("created_at")+`
		FROM message_edits
		WHERE original_message_id = ? AND device_id = ?
		ORDER BY edited_at ASC, created_at ASC
	`).query(r.db, originalMessageID, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var edits []*domainChatStorage.MessageEdit
	for rows.Next() {
		var edit domainChatStorage.MessageEdit
		if err := rows.Scan(
			&edit.OriginalMessageID, &edit.EditEventID, &edit.ChatJID, &edit.DeviceID, &edit.Editor,
			&edit.PreviousContent, &edit.NewContent, scanTime(&edit.EditedAt), scanTime(&edit.CreatedAt),
		); err != nil {
			return nil, err
		}
		edits = append(edits, &edit)
	}
	return edits, rows.Err()
}

// Pacing already counts GOWA sends at acknowledgement. Only events and history
// imports can add outgoing rows that a reader hasn't seen.
func (r *SQLRepository) notePhoneMessage(message *domainChatStorage.Message) {
	if message.IsFromMe {
		if rev, ok := r.outgoingRevisions.Load(message.DeviceID); ok {
			rev.(*atomic.Uint64).Add(1)
		}
	}
}

// StoreMessage creates or updates a message. Empty ContextMetadata means context
// was not supplied, so partial replays preserve any stored reply relationship.
func (r *SQLRepository) StoreMessage(message *domainChatStorage.Message) error {
	err := r.upsertMessage(context.Background(), message, false)
	if err == nil {
		r.notePhoneMessage(message)
	}
	return err
}

// StoreSentMessage preserves edits that arrived before async storage.
func (r *SQLRepository) StoreSentMessage(ctx context.Context, message *domainChatStorage.Message) error {
	return r.upsertMessage(ctx, message, true)
}

const messageInsert = "INSERT INTO messages (" + messageColumns + ", created_at, updated_at) VALUES "
const messageValues = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

// A delayed acknowledgement may fill in metadata but must preserve edits.
// In PostgreSQL a conflict can wait for an edit committed after the query's
// snapshot. Read the marker on the conflicting row rather than stale history.
func (r *SQLRepository) messageUpsertSQL(rows int, preserveEdits bool) statement {
	var content sqlTemplate = "excluded.content"
	if preserveEdits {
		var edited sqlTemplate = `EXISTS (
			SELECT 1 FROM message_edits
			WHERE original_message_id = messages.id
			  AND chat_jid = messages.chat_jid
			  AND device_id = messages.device_id
		)`
		if r.postgres {
			edited = "messages.has_edits"
		}
		content = "CASE WHEN " + edited + " THEN messages.content ELSE excluded.content END"
	}
	// Check ownership atomically on redelivery. Linked devices can use
	// different sender JIDs for the same account.
	return r.bind(messageInsert + sqlTemplate(strings.Repeat(messageValues+",", rows-1)) + messageValues + `
	ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET
		sender = excluded.sender,
		content = ` + content + `,
		timestamp = excluded.timestamp, is_from_me = excluded.is_from_me,
		media_type = excluded.media_type, call_metadata = excluded.call_metadata,
		filename = excluded.filename, url = excluded.url, direct_path = excluded.direct_path,
		media_key = excluded.media_key, file_sha256 = excluded.file_sha256,
		file_enc_sha256 = excluded.file_enc_sha256, file_length = excluded.file_length,
		referral_metadata = excluded.referral_metadata,
		context_metadata = COALESCE(NULLIF(excluded.context_metadata, ''), messages.context_metadata, ''),
		updated_at = excluded.updated_at
	WHERE messages.is_from_me = excluded.is_from_me
	  AND (messages.is_from_me OR (messages.sender <> '' AND messages.sender = excluded.sender))
	`)
}

func messageArgs(m *domainChatStorage.Message, now time.Time) []any {
	m.CreatedAt, m.UpdatedAt = now, now
	return []any{
		m.ID, m.ChatJID, m.DeviceID, m.Sender, m.Content, formatMessageTime(m.Timestamp), m.IsFromMe,
		m.MediaType, m.CallMetadata, m.Filename, m.URL, m.DirectPath, m.MediaKey, m.FileSHA256,
		m.FileEncSHA256, m.FileLength, m.ReferralMetadata, m.ContextMetadata, now, now,
	}
}

func (r *SQLRepository) upsertMessage(ctx context.Context, message *domainChatStorage.Message, preserveEdits bool) error {
	if message.Content == "" && message.MediaType == "" {
		return nil
	}
	if message.Poll != nil {
		return r.storeMessages(ctx, []*domainChatStorage.Message{message}, preserveEdits)
	}
	_, err := r.messageUpsertSQL(1, preserveEdits).execContext(ctx, r.db, messageArgs(message, time.Now())...)
	return err
}

// UpdateMessageMedia replaces only the media location and integrity fields of
// one device's stored message. It never rewrites content or other fields, so a
// concurrent edit stored while the media was being recovered is preserved.
func (r *SQLRepository) UpdateMessageMedia(deviceID, chatJID, messageID string, media domainChatStorage.MessageMedia) error {
	if deviceID == "" || chatJID == "" || messageID == "" {
		return errors.New("device ID, chat JID and message ID are required")
	}
	result, err := r.bind(`
		UPDATE messages SET url = ?, direct_path = ?, file_sha256 = ?, file_enc_sha256 = ?, file_length = ?, updated_at = ?
		WHERE id = ? AND chat_jid = ? AND device_id = ?
	`).exec(r.db, media.URL, media.DirectPath, media.FileSHA256, media.FileEncSHA256, media.FileLength, time.Now(),
		messageID, chatJID, deviceID)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return fmt.Errorf("message %s not found in chat %s for device %s", messageID, chatJID, deviceID)
	}
	return nil
}

func (r *SQLRepository) StoreMessagesBatch(messages []*domainChatStorage.Message) error {
	err := r.storeMessages(context.Background(), messages, false)
	if err == nil {
		for _, message := range messages {
			r.notePhoneMessage(message)
		}
	}
	return err
}

// A same-second deletion cannot distinguish a pending poll from a legacy
// orphan. Commit the message and its catalogue in the same transaction.
func (r *SQLRepository) storeMessages(ctx context.Context, messages []*domainChatStorage.Message, preserveEdits bool) error {
	if len(messages) == 0 {
		return nil
	}

	if r.postgres {
		// Lock overlapping batches in the same order without mutating the input.
		messages = slices.DeleteFunc(slices.Clone(messages), func(m *domainChatStorage.Message) bool {
			return m.Content == "" && m.MediaType == ""
		})
		slices.SortStableFunc(messages, compareMessageKey)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Deletion also locks catalogues before messages. Acquire every poll
	// first, even for batches spanning multiple PostgreSQL inserts.
	now := time.Now()
	for _, m := range messages {
		if m.Poll == nil || (m.Content == "" && m.MediaType == "") {
			continue
		}
		poll := *m.Poll
		poll.CreatedAt = now
		if err := r.upsertPollDefinition(ctx, tx, &poll); err != nil {
			return err
		}
	}
	if r.postgres {
		if err := r.storePostgresMessageBatch(ctx, tx, messages, preserveEdits, now); err != nil {
			return err
		}
		return tx.Commit()
	}

	stmt, err := r.messageUpsertSQL(1, preserveEdits).prepare(ctx, tx)
	if err != nil {
		return fmt.Errorf("failed to prepare message upsert: %w", err)
	}
	defer stmt.Close()
	for _, message := range messages {
		if message.Content == "" && message.MediaType == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, messageArgs(message, now)...); err != nil {
			return fmt.Errorf("failed to store message %s: %w", message.ID, err)
		}
	}

	return tx.Commit()
}

func compareMessageKey(a, b *domainChatStorage.Message) int {
	return cmp.Or(strings.Compare(a.DeviceID, b.DeviceID), strings.Compare(a.ChatJID, b.ChatJID), strings.Compare(a.ID, b.ID))
}

// Amortize network round trips during history sync. PostgreSQL cannot update
// one conflict key twice in a single INSERT, so flush before a repeated key.
func (r *SQLRepository) storePostgresMessageBatch(ctx context.Context, tx *sql.Tx, messages []*domainChatStorage.Message, preserveEdits bool, now time.Time) error {
	const batchSize = 200
	var args []any
	for len(messages) > 0 {
		n := 1
		for n < min(batchSize, len(messages)) && compareMessageKey(messages[n-1], messages[n]) != 0 {
			n++
		}
		args = args[:0]
		for _, message := range messages[:n] {
			args = append(args, messageArgs(message, now)...)
		}
		if _, err := r.messageUpsertSQL(n, preserveEdits).execContext(ctx, tx, args...); err != nil {
			return fmt.Errorf("failed to store message batch: %w", err)
		}
		messages = messages[n:]
	}
	return nil
}

// StoreReaction creates, updates, or removes a message reaction.
// Removals (empty Emoji) retain an empty-emoji tombstone with reaction_timestamp
// so later history syncs cannot resurrect an older reaction.
func (r *SQLRepository) StoreReaction(reaction *domainChatStorage.Reaction) error {
	if reaction == nil {
		return nil
	}
	if reaction.MessageID == "" || reaction.ChatJID == "" || reaction.DeviceID == "" || reaction.ReactorJID == "" {
		return fmt.Errorf("reaction requires message_id, chat_jid, device_id, and reactor_jid")
	}

	now := time.Now()
	if reaction.CreatedAt.IsZero() {
		reaction.CreatedAt = now
	}
	reaction.UpdatedAt = now

	if reaction.Emoji == "" {
		ts := reaction.Timestamp
		if ts.IsZero() {
			ts = now
		}
		_, err := r.bind(`
			INSERT INTO message_reactions (
				message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
				reaction_timestamp, created_at, updated_at
			) VALUES (?, ?, ?, ?, '', ?, ?, ?, ?)
			ON CONFLICT(message_id, reactor_jid, device_id) DO UPDATE SET
				emoji = '',
				is_from_me = excluded.is_from_me,
				reaction_timestamp = excluded.reaction_timestamp,
				updated_at = excluded.updated_at
			WHERE message_reactions.chat_jid = excluded.chat_jid
		`).exec(r.db, reaction.MessageID, reaction.ChatJID, reaction.DeviceID, reaction.ReactorJID,
			reaction.IsFromMe, ts, reaction.CreatedAt, reaction.UpdatedAt)
		return err
	}

	_, err := r.bind(`
		INSERT INTO message_reactions (
			message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
			reaction_timestamp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_id, reactor_jid, device_id) DO UPDATE SET
			chat_jid = excluded.chat_jid, emoji = excluded.emoji, is_from_me = excluded.is_from_me,
			reaction_timestamp = excluded.reaction_timestamp, updated_at = excluded.updated_at
	`).exec(r.db, reaction.MessageID, reaction.ChatJID, reaction.DeviceID, reaction.ReactorJID,
		reaction.Emoji, reaction.IsFromMe, reaction.Timestamp, reaction.CreatedAt, reaction.UpdatedAt)
	return err
}

// StoreHistoryReaction atomically persists a historical reaction (or removal
// tombstone) only when no strictly newer reaction or removal exists for the
// same (message_id, reactor_jid, device_id) key.
func (r *SQLRepository) StoreHistoryReaction(ctx context.Context, reaction *domainChatStorage.Reaction) error {
	if reaction == nil {
		return nil
	}
	if reaction.MessageID == "" || reaction.ChatJID == "" || reaction.DeviceID == "" || reaction.ReactorJID == "" {
		return fmt.Errorf("reaction requires message_id, chat_jid, device_id, and reactor_jid")
	}

	now := time.Now()
	if reaction.CreatedAt.IsZero() {
		reaction.CreatedAt = now
	}
	reaction.UpdatedAt = now

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin history reaction transaction: %w", err)
	}
	defer tx.Rollback()

	// Start with a write so SQLite acquires its write lock immediately and
	// avoids read-to-write upgrade SQLITE_BUSY errors.
	res, err := r.bind(`
		INSERT INTO message_reactions (
			message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
			reaction_timestamp, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_id, reactor_jid, device_id) DO NOTHING
	`).exec(tx, reaction.MessageID, reaction.ChatJID, reaction.DeviceID, reaction.ReactorJID,
		reaction.Emoji, reaction.IsFromMe, reaction.Timestamp, reaction.CreatedAt, reaction.UpdatedAt)
	if err != nil {
		return err
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if inserted > 0 {
		return tx.Commit()
	}

	// Conflicting row exists; lock and read its chat and timestamp atomically.
	var storedChat string
	var storedTS time.Time
	err = r.bind(`
		UPDATE message_reactions
		SET updated_at = ?
		WHERE message_id = ? AND reactor_jid = ? AND device_id = ?
		RETURNING chat_jid, ` + r.timeProjection("reaction_timestamp") + `
	`).row(tx, reaction.UpdatedAt, reaction.MessageID, reaction.ReactorJID, reaction.DeviceID).Scan(&storedChat, scanTime(&storedTS))
	if err == sql.ErrNoRows {
		// Row was deleted concurrently (e.g. message/device deletion); do not recreate it.
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to check existing reaction: %w", err)
	}

	if reaction.Emoji == "" && storedChat != reaction.ChatJID {
		return nil
	}
	if storedTS.After(reaction.Timestamp) {
		return nil
	}

	if _, err := r.bind(`
		UPDATE message_reactions
		SET chat_jid = ?, emoji = ?, is_from_me = ?, reaction_timestamp = ?, updated_at = ?
		WHERE message_id = ? AND reactor_jid = ? AND device_id = ?
	`).exec(tx, reaction.ChatJID, reaction.Emoji, reaction.IsFromMe, reaction.Timestamp, reaction.UpdatedAt,
		reaction.MessageID, reaction.ReactorJID, reaction.DeviceID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLRepository) filteredMessagesQuery(filter *domainChatStorage.MessageFilter, count bool) (sqlTemplate, []any, error) {
	if filter == nil || filter.DeviceID == "" {
		return "", nil, fmt.Errorf("device_id is required for message queries (data isolation)")
	}
	var projection sqlTemplate = "COUNT(*)"
	if !count {
		projection = r.messageProjection()
	}
	parts := []sqlTemplate{"SELECT ", projection, " FROM messages WHERE device_id = ? AND chat_jid = ?"}
	args := []any{filter.DeviceID, filter.ChatJID}
	if filter.Search != "" {
		if strings.TrimSpace(filter.Search) == "" {
			parts = append(parts, " AND FALSE")
			return joinSQL(parts, ""), args, nil
		}
		parts = append(parts, " AND ", r.containsText("content"))
		args = append(args, filter.Search)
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

	if !count {
		parts = append(parts, " ORDER BY timestamp DESC, id DESC")
		if filter.Limit > 0 {
			filter.Limit = min(filter.Limit, 1000)
			parts = append(parts, " LIMIT ? OFFSET ?")
			args = append(args, filter.Limit, max(0, filter.Offset))
		}
	}
	return joinSQL(parts, ""), args, nil
}

func (r *SQLRepository) GetFilteredMessageCount(filter *domainChatStorage.MessageFilter) (int64, error) {
	query, args, err := r.filteredMessagesQuery(filter, true)
	if err != nil {
		return 0, err
	}
	return r.getCount(query, args...)
}

// GetMessages retrieves messages with filtering.
func (r *SQLRepository) GetMessages(filter *domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error) {
	query, args, err := r.filteredMessagesQuery(filter, false)
	if err != nil {
		return nil, err
	}
	rows, err := r.bind(query).query(r.db, args...)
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

func (r *SQLRepository) loadMessageReactions(deviceID, chatJID string, messages []*domainChatStorage.Message) error {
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
		query := r.selectReactions() + `
			WHERE device_id = ? AND chat_jid = ? AND emoji != '' AND message_id IN (` + r.jsonArrayValues() + `)
			ORDER BY reaction_timestamp ASC, created_at ASC
		`

		rows, err := r.bind(query).query(r.db, deviceID, chatJID, string(ids))
		if err != nil {
			return err
		}

		for rows.Next() {
			var reaction domainChatStorage.Reaction
			if err := rows.Scan(
				&reaction.MessageID, &reaction.ChatJID, &reaction.DeviceID, &reaction.ReactorJID,
				&reaction.Emoji, &reaction.IsFromMe, scanTime(&reaction.Timestamp), scanTime(&reaction.CreatedAt), scanTime(&reaction.UpdatedAt),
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
func (r *SQLRepository) DeleteMessageByDevice(deviceID, id, chatJID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := r.bind("DELETE FROM message_reactions WHERE message_id = ? AND chat_jid = ? AND device_id = ?").exec(tx, id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := r.bind("DELETE FROM message_edits WHERE original_message_id = ? AND chat_jid = ? AND device_id = ?").exec(tx, id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := r.bind("DELETE FROM poll_definitions WHERE poll_message_id = ? AND chat_jid = ? AND device_id = ?").exec(tx, id, chatJID, deviceID); err != nil {
		return err
	}
	if _, err := r.bind("DELETE FROM messages WHERE id = ? AND chat_jid = ? AND device_id = ?").exec(tx, id, chatJID, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// Device-scoped list queries share scanMessage's column order.
const messageColumns = `id, chat_jid, device_id, sender, content, timestamp, is_from_me,
	media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
	file_enc_sha256, file_length, referral_metadata, context_metadata`

func (r *SQLRepository) messageProjection() sqlTemplate {
	return messageColumns + ", " + r.timeProjection("created_at") + ", " + r.timeProjection("updated_at")
}

// scanMessage is a private helper for scanning message rows
func (r *SQLRepository) scanMessage(scanner interface{ Scan(...any) error }) (*domainChatStorage.Message, error) {
	message := &domainChatStorage.Message{}
	var contextMetadata sql.NullString
	err := scanner.Scan(
		&message.ID, &message.ChatJID, &message.DeviceID, &message.Sender, &message.Content,
		scanTime(&message.Timestamp), &message.IsFromMe, &message.MediaType, &message.CallMetadata, &message.Filename,
		&message.URL, &message.DirectPath, &message.MediaKey, &message.FileSHA256, &message.FileEncSHA256,
		&message.FileLength, &message.ReferralMetadata, &contextMetadata, scanTime(&message.CreatedAt), scanTime(&message.UpdatedAt),
	)
	message.ContextMetadata = contextMetadata.String
	return message, err
}
