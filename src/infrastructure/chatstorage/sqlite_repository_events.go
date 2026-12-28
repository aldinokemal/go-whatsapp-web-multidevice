package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
)

// ApplyMessageEdit only lets our own live edits create a missing original.
func (r *SQLRepository) ApplyMessageEdit(ctx context.Context, message *domainChatStorage.Message, eventID, senderAlias string) (bool, error) {
	return r.applyMessageEdit(ctx, message, eventID, senderAlias, time.Time{})
}

func (r *SQLRepository) StoreHistoryEdit(ctx context.Context, edit *domainChatStorage.HistoryEdit) error {
	if edit == nil || edit.EditedAt.IsZero() {
		return fmt.Errorf("history edit requires an edit timestamp")
	}
	applied, err := r.applyMessageEdit(ctx, &edit.Message, edit.EventID, edit.SenderAlias, edit.EditedAt)
	if applied && edit.EventID == edit.ID {
		r.notePhoneMessage(&edit.Message)
	}
	return err
}

// Check the author, update the row and append history under the same write lock.
func (r *SQLRepository) applyMessageEdit(ctx context.Context, message *domainChatStorage.Message, eventID, senderAlias string, historyEditAt time.Time) (bool, error) {
	if message == nil || message.ID == "" || message.DeviceID == "" || message.ChatJID == "" || eventID == "" {
		return false, fmt.Errorf("edit requires message, device, chat and event IDs")
	}
	now := time.Now()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin edit transaction: %w", err)
	}
	defer tx.Rollback()

	// A history snapshot is the original with its final content. A separate
	// edit event cannot establish the original author's identity.
	history := !historyEditAt.IsZero()
	snapshot := history && eventID == message.ID
	newsletter := strings.HasSuffix(message.ChatJID, "@newsletter")
	editedAt := message.Timestamp
	if history {
		editedAt = historyEditAt
	}
	if snapshot || (newsletter && eventID == message.ID) {
		// Snapshots and newsletter edits reuse the original ID. The edit
		// primary key omits the chat, so include it in generated IDs.
		eventID = fmt.Sprintf("edit:%s:%d", message.ChatJID, editedAt.UnixMilli())
	}
	var lock sqlTemplate = `UPDATE messages SET updated_at = ? WHERE id = ? AND chat_jid = ? AND device_id = ?`
	args := []any{now, message.ID, message.ChatJID, message.DeviceID}
	fillMedia := snapshot && !newsletter && message.MediaType != ""
	fillContext := snapshot && message.ContextMetadata != ""
	if snapshot || (!history && message.IsFromMe) {
		stub := *message
		stub.Content = ""
		lock = messageInsert + messageValues + `
			ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET updated_at = excluded.updated_at`
		// Edits can arrive before the file or quoted parent. Fill only missing
		// fields and roll back the upsert if the author check below fails.
		if fillContext {
			lock += `, context_metadata = COALESCE(NULLIF(messages.context_metadata, ''), excluded.context_metadata)`
		}
		if fillMedia {
			lock += `,
				media_type = COALESCE(NULLIF(messages.media_type, ''), excluded.media_type),
				filename = COALESCE(NULLIF(messages.filename, ''), excluded.filename),
				url = COALESCE(NULLIF(messages.url, ''), excluded.url),
				direct_path = COALESCE(NULLIF(messages.direct_path, ''), excluded.direct_path),
				media_key = CASE WHEN length(messages.media_key) > 0 THEN messages.media_key ELSE excluded.media_key END,
				file_sha256 = CASE WHEN length(messages.file_sha256) > 0 THEN messages.file_sha256 ELSE excluded.file_sha256 END,
				file_enc_sha256 = CASE WHEN length(messages.file_enc_sha256) > 0 THEN messages.file_enc_sha256 ELSE excluded.file_enc_sha256 END,
				file_length = COALESCE(NULLIF(messages.file_length, 0), excluded.file_length)`
		}
		args = messageArgs(&stub, now)
	}
	var storedSender, previousContent string
	var storedFromMe bool
	var storedAt time.Time
	var coalescedMS sql.NullInt64
	err = r.bind(lock+" RETURNING sender, is_from_me, content, "+r.timeProjection("timestamp")+", coalesced_edit_ms").
		row(tx, args...).Scan(&storedSender, &storedFromMe, &previousContent, scanTime(&storedAt), &coalescedMS)
	if err == sql.ErrNoRows {
		logrus.Warnf("Skipping edit for message %q: original not found in chat storage", message.ID)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to load original message %s: %w", message.ID, err)
	}
	if !domainChatStorage.MessageAuthorMatches(storedSender, storedFromMe, message.Sender, senderAlias, message.IsFromMe) {
		return false, nil
	}
	edit := &domainChatStorage.MessageEdit{
		OriginalMessageID: message.ID, EditEventID: eventID, ChatJID: message.ChatJID,
		DeviceID: message.DeviceID, Editor: message.Sender, PreviousContent: previousContent,
		NewContent: message.Content, EditedAt: editedAt, CreatedAt: now,
	}
	skip, coalesce, err := r.checkMessageEdit(tx, edit, history, coalescedMS)
	if err != nil {
		return false, err
	}
	// Preserve the ordering of same-text deliveries without creating a
	// second audit record or changing the timestamp on the first one.
	if coalesce {
		if _, err := r.bind(`UPDATE messages SET coalesced_edit_ms = ? WHERE id = ? AND chat_jid = ? AND device_id = ?`).
			exec(tx, editedAt.UnixMilli(), message.ID, message.ChatJID, message.DeviceID); err != nil {
			return false, err
		}
	}
	// A self-edit may have created a stub with the edit time. The snapshot
	// still supplies its send time even when the text is stale.
	restoreTime := snapshot && message.Timestamp.Unix() > 0 && (storedAt.Unix() <= 0 || message.Timestamp.Before(storedAt))
	if restoreTime {
		if _, err := r.bind(`UPDATE messages SET timestamp = ? WHERE id = ? AND chat_jid = ? AND device_id = ?`).
			exec(tx, formatMessageTime(message.Timestamp), message.ID, message.ChatJID, message.DeviceID); err != nil {
			return false, err
		}
	}
	if skip {
		if coalesce || restoreTime || fillMedia || fillContext {
			err = tx.Commit()
			return err == nil, err
		}
		// The live event can still be the first delivery to Chatwoot.
		return !history && previousContent == message.Content, nil
	}
	var update sqlTemplate = `UPDATE messages SET content = ?, context_metadata = COALESCE(NULLIF(?, ''), context_metadata, '')`
	updateArgs := []any{message.Content, message.ContextMetadata}
	// A channel edit replaces the whole post, so its media replaces the stored
	// media. Other edits change only the text and keep the original media.
	if newsletter {
		update += ", media_type = ?, filename = ?, url = ?, direct_path = ?, media_key = ?, file_sha256 = ?, file_enc_sha256 = ?, file_length = ?"
		updateArgs = append(updateArgs, message.MediaType, message.Filename, message.URL, message.DirectPath,
			message.MediaKey, message.FileSHA256, message.FileEncSHA256, message.FileLength)
	}
	if r.postgres {
		update += ", has_edits = TRUE"
	}
	update += " WHERE id = ? AND chat_jid = ? AND device_id = ?"
	updateArgs = append(updateArgs, message.ID, message.ChatJID, message.DeviceID)
	if _, err := r.bind(update).exec(tx, updateArgs...); err != nil {
		return false, fmt.Errorf("failed to update original message %s: %w", message.ID, err)
	}
	if err := r.storeMessageEditExec(tx, edit); err != nil {
		return false, fmt.Errorf("failed to store edit history for %s: %w", message.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SQLite stores legacy offsets in different text formats. Compare instants
// after decoding the edits for this message, while its row is locked.
func (r *SQLRepository) checkMessageEdit(tx *sql.Tx, edit *domainChatStorage.MessageEdit, history bool, coalescedMS sql.NullInt64) (skip, coalesce bool, err error) {
	// An acknowledgement without a timestamp cannot be ordered against
	// history. Apply the edit and let storeMessageEditExec set its time.
	if edit.EditedAt.IsZero() {
		return false, false, nil
	}
	if coalescedMS.Valid && edit.EditedAt.UnixMilli() <= coalescedMS.Int64 {
		return true, false, nil
	}
	rows, err := r.bind(`SELECT edit_event_id, `+r.timeProjection("edited_at")+` FROM `+r.messageEditsByOriginal()+`
		WHERE original_message_id = ? AND chat_jid = ? AND device_id = ?`).query(tx, edit.OriginalMessageID, edit.ChatJID, edit.DeviceID)
	if err != nil {
		return false, false, err
	}
	defer rows.Close()
	sameText := edit.PreviousContent == edit.NewContent && !strings.HasSuffix(edit.ChatJID, "@newsletter")
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, scanTime(&at)); err != nil {
			return false, false, err
		}
		// Keep delivery order for distinct live edits tied at second precision.
		// Equal captions alone cannot identify channel media replacements.
		if id == edit.EditEventID || edit.EditedAt.Before(at) || ((history || sameText) && edit.EditedAt.Equal(at)) {
			return true, false, nil
		}
		if sameText && edit.EditedAt.Unix() == at.Unix() {
			// Continue checking for a newer revision or a repeated event ID.
			skip, coalesce = true, true
		}
	}
	return skip, coalesce, rows.Err()
}

func (r *SQLRepository) storeMessageEditExec(execer sqlRunner, edit *domainChatStorage.MessageEdit) error {
	if edit == nil {
		return nil
	}
	if strings.TrimSpace(edit.OriginalMessageID) == "" || strings.TrimSpace(edit.EditEventID) == "" || strings.TrimSpace(edit.ChatJID) == "" || strings.TrimSpace(edit.DeviceID) == "" {
		return fmt.Errorf("edit history requires original_message_id, edit_event_id, chat_jid, and device_id")
	}

	now := time.Now()
	if edit.CreatedAt.IsZero() {
		edit.CreatedAt = now
	}
	if edit.EditedAt.IsZero() {
		edit.EditedAt = edit.CreatedAt
	}

	_, err := r.bind(`
		INSERT INTO message_edits (
			original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, edited_at, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(original_message_id, edit_event_id, device_id) DO NOTHING
	`).exec(execer, edit.OriginalMessageID, edit.EditEventID, edit.ChatJID, edit.DeviceID, edit.Editor,
		edit.PreviousContent, edit.NewContent, edit.EditedAt, edit.CreatedAt)
	return err
}

func (r *SQLRepository) selectReactions() sqlTemplate {
	return `SELECT message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me, ` +
		r.timeProjection("reaction_timestamp") + ", " + r.timeProjection("created_at") + ", " + r.timeProjection("updated_at") + " FROM message_reactions"
}

func (r *SQLRepository) GetReaction(ctx context.Context, target *domainChatStorage.Reaction) (*domainChatStorage.Reaction, error) {
	if target == nil {
		return nil, nil
	}
	var stored domainChatStorage.Reaction
	err := r.bind(r.selectReactions()+`
		WHERE message_id = ? AND chat_jid IN (?, ?) AND reactor_jid = ? AND device_id = ? AND emoji <> ''
	`).rowContext(ctx, r.db, target.MessageID, target.ChatJID, target.ChatAlias, target.ReactorJID, target.DeviceID).Scan(
		&stored.MessageID, &stored.ChatJID, &stored.DeviceID, &stored.ReactorJID,
		&stored.Emoji, &stored.IsFromMe, scanTime(&stored.Timestamp), scanTime(&stored.CreatedAt), scanTime(&stored.UpdatedAt),
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &stored, nil
}
