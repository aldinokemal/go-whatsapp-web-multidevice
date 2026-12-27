package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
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
	snapshot := !historyEditAt.IsZero() && eventID == message.ID
	if snapshot {
		// Snapshots reuse the original ID across revisions.
		eventID = fmt.Sprintf("history:%d", historyEditAt.UnixMilli())
	}
	var lock sqlTemplate = `UPDATE messages SET updated_at = ? WHERE id = ? AND chat_jid = ? AND device_id = ?`
	args := []any{now, message.ID, message.ChatJID, message.DeviceID}
	if snapshot || (historyEditAt.IsZero() && message.IsFromMe) {
		stub := *message
		stub.Content = ""
		lock = messageInsert + messageValues + `
			ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET updated_at = excluded.updated_at`
		args = messageArgs(&stub, now)
	}
	var storedSender, previousContent string
	var storedFromMe bool
	err = r.bind(lock+" RETURNING sender, is_from_me, content").row(tx, args...).Scan(&storedSender, &storedFromMe, &previousContent)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to load original message %s: %w", message.ID, err)
	}
	if !domainChatStorage.MessageAuthorMatches(storedSender, storedFromMe, message.Sender, senderAlias, message.IsFromMe) {
		return false, nil
	}
	editedAt := message.Timestamp
	if !historyEditAt.IsZero() {
		editedAt = historyEditAt
		var latest time.Time
		err := r.bind(`SELECT `+r.timeProjection("edited_at")+` FROM message_edits
			WHERE original_message_id = ? AND chat_jid = ? AND device_id = ?
			ORDER BY edited_at DESC LIMIT 1`).row(tx, message.ID, message.ChatJID, message.DeviceID).Scan(scanTime(&latest))
		if err != nil && err != sql.ErrNoRows {
			return false, fmt.Errorf("failed to check previous edit: %w", err)
		}
		// Live timestamps have second precision, history has milliseconds.
		if !editedAt.After(latest) || (editedAt.Unix() == latest.Unix() && previousContent == message.Content) {
			return false, nil
		}
	}
	var update sqlTemplate = `UPDATE messages SET content = ?, context_metadata = COALESCE(NULLIF(?, ''), context_metadata, '')`
	updateArgs := []any{message.Content, message.ContextMetadata}
	// A channel edit replaces the whole post, so its media replaces the stored
	// media. Other edits change only the text and keep the original media.
	if strings.HasSuffix(message.ChatJID, "@newsletter") {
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
	edit := &domainChatStorage.MessageEdit{
		OriginalMessageID: message.ID, EditEventID: eventID, ChatJID: message.ChatJID,
		DeviceID: message.DeviceID, Editor: message.Sender, PreviousContent: previousContent,
		NewContent: message.Content, EditedAt: editedAt, CreatedAt: now,
	}
	if err := r.storeMessageEditExec(tx, edit); err != nil {
		return false, fmt.Errorf("failed to store edit history for %s: %w", message.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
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
		WHERE message_id = ? AND chat_jid = ? AND reactor_jid = ? AND device_id = ?
	`).rowContext(ctx, r.db, target.MessageID, target.ChatJID, target.ReactorJID, target.DeviceID).Scan(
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
