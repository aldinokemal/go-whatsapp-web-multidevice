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

// For message ID lookups, keep SQLite from choosing the full account index.
// The primary key starts with the message ID.
func (r *SQLRepository) deviceForMessageID() sqlTemplate {
	if r.postgres {
		return "device_id"
	}
	return "+device_id"
}

func (r *SQLRepository) messageByIDSQL() sqlTemplate {
	return "SELECT " + r.messageProjection() + " FROM messages WHERE id = ? AND " + r.deviceForMessageID() + " = ? LIMIT 1"
}

// GetMessageByIDAndDevice retrieves a message by its ID scoped to a specific device,
// so a message ID belonging to another device cannot be read from device-isolated flows.
func (r *SQLRepository) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	message, err := r.scanMessage(r.bind(r.messageByIDSQL()).row(r.db, id, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}

	return message, err
}

// SQLite otherwise prefers the device index and scans the account's edits
// for each replayed message. Keep device-wide queries free to use that index.
func (r *SQLRepository) messageEditsByOriginal() sqlTemplate {
	if r.postgres {
		return "message_edits"
	}
	return "message_edits INDEXED BY idx_message_edits_original"
}

// GetMessageEdits returns the edit history for a specific message.
func (r *SQLRepository) GetMessageEdits(originalMessageID, deviceID string) ([]*domainChatStorage.MessageEdit, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device_id is required for edit history")
	}
	rows, err := r.bind(`
		SELECT original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, `+r.timeProjection("edited_at")+", "+r.timeProjection("created_at")+`
		FROM `+r.messageEditsByOriginal()+`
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
	err := r.upsertMessage(context.Background(), message)
	if err == nil {
		r.notePhoneMessage(message)
	}
	return err
}

// StoreSentMessage preserves edits that arrived before async storage.
func (r *SQLRepository) StoreSentMessage(ctx context.Context, message *domainChatStorage.Message) error {
	return r.upsertMessage(ctx, message)
}

const messageInsert = "INSERT INTO messages (" + messageColumns + ", created_at, updated_at) VALUES "
const messageValues = "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

// An original can arrive after its edit via live delivery, history or a send
// acknowledgement. Keep the edited content while filling missing metadata.
// On PostgreSQL check the locked row, as the edit may postdate the snapshot.
func (r *SQLRepository) messageUpsertSQL(rows int) sqlTemplate {
	var edited sqlTemplate = `EXISTS (
		SELECT 1 FROM ` + r.messageEditsByOriginal() + `
		WHERE original_message_id = messages.id
		  AND chat_jid = messages.chat_jid
		  AND device_id = messages.device_id
	)`
	if r.postgres {
		edited = "messages.has_edits"
	}

	// Channel edits can replace the entire attachment. Elsewhere a caption
	// edit can arrive without media, which the original still needs to supply.
	var media []sqlTemplate
	for _, column := range []sqlTemplate{"media_type", "filename", "url", "direct_path", "media_key", "file_sha256", "file_enc_sha256", "file_length"} {
		media = append(media, column+" = CASE WHEN messages.chat_jid LIKE '%@newsletter' AND "+edited+
			" THEN messages."+column+" ELSE excluded."+column+" END")
	}
	// Check ownership atomically on redelivery. Linked devices can use
	// different sender JIDs for the same account.
	return messageInsert + sqlTemplate(strings.Repeat(messageValues+",", rows-1)) + messageValues + `
	ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET
		sender = excluded.sender,
		content = CASE WHEN ` + edited + ` THEN messages.content ELSE excluded.content END,
		timestamp = excluded.timestamp, is_from_me = excluded.is_from_me,
		` + joinSQL(media, ", ") + `,
		call_metadata = excluded.call_metadata,
		referral_metadata = excluded.referral_metadata,
		context_metadata = CASE WHEN messages.context_metadata <> '' AND ` + edited + ` THEN messages.context_metadata
			ELSE COALESCE(NULLIF(excluded.context_metadata, ''), messages.context_metadata, '') END,
		updated_at = excluded.updated_at
	WHERE messages.is_from_me = excluded.is_from_me
	  AND (messages.is_from_me OR (messages.sender <> '' AND messages.sender = excluded.sender))
	`
}

func messageArgs(m *domainChatStorage.Message, now time.Time) []any {
	m.CreatedAt, m.UpdatedAt = now, now
	return []any{
		m.ID, m.ChatJID, m.DeviceID, m.Sender, m.Content, formatMessageTime(m.Timestamp), m.IsFromMe,
		m.MediaType, m.CallMetadata, m.Filename, m.URL, m.DirectPath, m.MediaKey, m.FileSHA256,
		m.FileEncSHA256, m.FileLength, m.ReferralMetadata, m.ContextMetadata, now, now,
	}
}

func (r *SQLRepository) upsertMessage(ctx context.Context, message *domainChatStorage.Message) error {
	if message.Content == "" && message.MediaType == "" {
		return nil
	}
	if message.Poll != nil {
		return r.storeMessages(ctx, []*domainChatStorage.Message{message})
	}
	return r.bind(r.messageUpsertSQL(1)).execCached(ctx, r, messageArgs(message, time.Now())...)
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
	// History can replay the original after a live edit.
	err := r.storeMessages(context.Background(), messages)
	if err == nil {
		for _, message := range messages {
			r.notePhoneMessage(message)
		}
	}
	return err
}

// A same-second deletion cannot distinguish a pending poll from a legacy
// orphan. Commit the message and its catalogue in the same transaction.
func (r *SQLRepository) storeMessages(ctx context.Context, messages []*domainChatStorage.Message) error {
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
		if err := r.storePostgresMessageBatch(ctx, tx, messages, now); err != nil {
			return err
		}
		return tx.Commit()
	}

	stmt, err := r.bind(r.messageUpsertSQL(1)).prepare(ctx, tx)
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
func (r *SQLRepository) storePostgresMessageBatch(ctx context.Context, tx *sql.Tx, messages []*domainChatStorage.Message, now time.Time) error {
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
		if _, err := r.bind(r.messageUpsertSQL(n)).execContext(ctx, tx, args...); err != nil {
			return fmt.Errorf("failed to store message batch: %w", err)
		}
		messages = messages[n:]
	}
	return nil
}

// StoreReaction creates, updates, or removes a message reaction.
func (r *SQLRepository) StoreReaction(reaction *domainChatStorage.Reaction) error {
	if reaction == nil || reaction.EmbeddedSenderMS <= 0 {
		_, err := r.ApplyReaction(reaction)
		return err
	}
	skewed := reaction.EmbeddedSenderMS != reaction.Timestamp.UnixMilli()
	if !r.postgres && !skewed {
		_, err := r.ApplyReaction(reaction)
		return err
	}

	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if r.postgres {
		// Wait before taking the upsert's READ COMMITTED snapshot. Waiting
		// inside ON CONFLICT would miss a concurrent import's clock marker.
		// The message ID stays stable when the reactor's LID resolves.
		key := "gowa:reaction:" + reaction.DeviceID + ":" + reaction.MessageID
		if _, err := r.bind("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))").exec(tx, key); err != nil {
			return err
		}
	}
	if _, err := r.writeReaction(tx, reaction, nil); err != nil {
		return err
	}
	if !skewed {
		return tx.Commit()
	}
	// A fallback that lost to another change must still lose on replay.
	_, err = r.bind(`INSERT INTO rejected_reaction_clocks
		(message_id, reactor_jid, device_id, sender_ms, event_id)
		SELECT message_id, reactor_jid, device_id, ?, ? FROM message_reactions
		WHERE message_id = ? AND reactor_jid = ? AND device_id = ? AND chat_jid IN (?, ?)
		ON CONFLICT DO NOTHING`).exec(tx, reaction.EmbeddedSenderMS, reaction.EmbeddedID,
		reaction.MessageID, reaction.ReactorJID, reaction.DeviceID, reaction.ChatJID, reaction.ChatAlias)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLRepository) ApplyReaction(reaction *domainChatStorage.Reaction) (bool, error) {
	return r.writeReaction(r.db, reaction, nil)
}

// RemoveReaction keeps the previous emoji on the locked row until RETURNING
// has read it. No other writer can replace it before we clear it and commit.
func (r *SQLRepository) RemoveReaction(ctx context.Context, reaction *domainChatStorage.Reaction) (string, error) {
	if reaction == nil || reaction.Emoji != "" {
		return "", fmt.Errorf("reaction removal requires an empty emoji")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var removed string
	if _, err := r.writeReaction(tx, reaction, &removed); err != nil {
		return "", err
	}
	if removed != "" {
		_, err = r.bind(`UPDATE message_reactions SET emoji = ''
			WHERE message_id = ? AND reactor_jid = ? AND device_id = ? AND chat_jid IN (?, ?)`).
			exec(tx, reaction.MessageID, reaction.ReactorJID, reaction.DeviceID, reaction.ChatJID, reaction.ChatAlias)
		if err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return removed, nil
}

func (r *SQLRepository) writeReaction(db sqlRunner, reaction *domainChatStorage.Reaction, removed *string) (bool, error) {
	if reaction == nil {
		return false, nil
	}
	if reaction.MessageID == "" || reaction.ChatJID == "" || reaction.DeviceID == "" || reaction.ReactorJID == "" {
		return false, fmt.Errorf("reaction requires message_id, chat_jid, device_id, and reactor_jid")
	}
	// Compare time first, then removal status. At equal times the last
	// emoji wins unless a removal (empty emoji) has already been recorded.
	var stored sqlTemplate = "message_reactions.reaction_timestamp"
	var stamp any = reaction.Timestamp
	if !r.postgres {
		stamp = formatMessageTime(reaction.Timestamp)
		stored = `(WITH stamp(seconds, tail) AS (
			SELECT substr(reaction_timestamp, 1, 19), substr(reaction_timestamp, 20)
		), ` + stampToUTC + `)`
	}

	now := time.Now()
	if reaction.CreatedAt.IsZero() {
		reaction.CreatedAt = now
	}
	reaction.UpdatedAt = now

	// A verified alias can change the chat key. Keep the old key only
	// when it is the sole stored copy of the parent message.
	var emoji sqlTemplate = "excluded.emoji"
	if removed != nil {
		emoji = "message_reactions.emoji"
	}
	values := sqlTemplate(" VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)")
	args := []any{reaction.MessageID, reaction.ChatJID, reaction.DeviceID, reaction.ReactorJID,
		reaction.Emoji, reaction.IsFromMe, stamp, reaction.CreatedAt, reaction.UpdatedAt}
	if reaction.EmbeddedSenderMS > 0 {
		// Check before INSERT too. Resolving a LID can create a new primary
		// key for a snapshot that was already rejected under its old key.
		values = ` SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
			WHERE NOT EXISTS (
				SELECT 1 FROM rejected_reaction_clocks c
				JOIN message_reactions m USING (message_id, reactor_jid, device_id)
				WHERE c.message_id = ?1 AND c.device_id = ?3 AND c.reactor_jid IN (?4, ?)
				  AND m.chat_jid IN (?2, ?) AND c.sender_ms = ? AND c.event_id = ?)`
		args = append(args, reaction.ReactorAlias, reaction.ChatAlias, reaction.EmbeddedSenderMS, reaction.EmbeddedID)
	}
	query := `
		INSERT INTO message_reactions (
			message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
			reaction_timestamp, created_at, updated_at
		)` + values + `
		ON CONFLICT(message_id, reactor_jid, device_id) DO UPDATE SET
			chat_jid = CASE WHEN message_reactions.chat_jid <> excluded.chat_jid
				AND EXISTS (SELECT 1 FROM messages WHERE id = excluded.message_id
					AND device_id = excluded.device_id AND chat_jid = message_reactions.chat_jid)
				AND NOT EXISTS (SELECT 1 FROM messages WHERE id = excluded.message_id
					AND device_id = excluded.device_id AND chat_jid = excluded.chat_jid)
				THEN message_reactions.chat_jid ELSE excluded.chat_jid END,
			emoji = ` + emoji + `, is_from_me = excluded.is_from_me,
			reaction_timestamp = excluded.reaction_timestamp, updated_at = excluded.updated_at
		WHERE message_reactions.chat_jid IN (excluded.chat_jid, ?)
		  AND (? OR (` + stored + `, message_reactions.emoji = '') <= (excluded.reaction_timestamp, excluded.emoji = ''))`
	args = append(args, reaction.ChatAlias, reaction.Timestamp.IsZero())
	if removed != nil {
		err := r.bind(query+" RETURNING emoji").row(db, args...).Scan(removed)
		if err != sql.ErrNoRows {
			return err == nil, err
		}
	} else {
		result, err := r.bind(query).exec(db, args...)
		if err != nil {
			return false, err
		}
		if n, err := result.RowsAffected(); err != nil || n > 0 {
			return n > 0, err
		}
	}

	// A stale reaction can still introduce a verified phone copy of the
	// parent. Move only its chat key, leaving the newer reaction untouched.
	if reaction.ChatAlias == "" || reaction.ChatAlias == reaction.ChatJID {
		return false, nil
	}
	_, err := r.bind(`UPDATE message_reactions SET chat_jid = ?1
		WHERE chat_jid = ?2 AND message_id = ?3 AND device_id = ?4 AND reactor_jid = ?5
		  AND EXISTS (SELECT 1 FROM messages WHERE chat_jid = ?1 AND id = ?3 AND device_id = ?4)`).
		exec(db, reaction.ChatJID, reaction.ChatAlias, reaction.MessageID, reaction.DeviceID, reaction.ReactorJID)
	return false, err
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

	if err := r.loadMessageReactions(filter, messages); err != nil {
		return nil, err
	}

	return messages, nil
}

func (r *SQLRepository) loadMessageReactions(filter *domainChatStorage.MessageFilter, messages []*domainChatStorage.Message) error {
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

	alias := cmp.Or(filter.ReactionChatAlias, filter.ChatJID)
	hasAlias := alias != filter.ChatJID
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
			WHERE device_id = ? AND chat_jid IN (?, ?) AND (emoji <> '' OR ?)
			  AND message_id IN (` + r.jsonArrayValues() + `)
			ORDER BY reaction_timestamp ASC, created_at ASC
		`

		rows, err := r.bind(query).query(r.db, filter.DeviceID, filter.ChatJID, alias, hasAlias, string(ids))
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
		if hasAlias {
			message.Reactions = visibleAliasReactions(message.Reactions, filter.ChatJID, alias)
		}
	}

	return nil
}

// A direct chat's peer can have one row per JID. Compare both before hiding
// removals so an older emoji cannot reappear after the peer clears it.
func visibleAliasReactions(rows []domainChatStorage.Reaction, chat, alias string) []domainChatStorage.Reaction {
	var peer *domainChatStorage.Reaction
	for i := range rows {
		r := &rows[i]
		if r.IsFromMe || (r.ReactorJID != chat && r.ReactorJID != alias) {
			continue
		}
		if peer == nil {
			peer = r
			continue
		}
		// At equal event times a removal wins, then the last update.
		if r.Timestamp.After(peer.Timestamp) || (r.Timestamp.Equal(peer.Timestamp) &&
			peer.Emoji != "" && (r.Emoji == "" || r.UpdatedAt.After(peer.UpdatedAt))) {
			peer.Emoji = ""
		} else {
			r.Emoji = ""
		}
		break
	}
	return slices.DeleteFunc(rows, func(r domainChatStorage.Reaction) bool { return r.Emoji == "" })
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
