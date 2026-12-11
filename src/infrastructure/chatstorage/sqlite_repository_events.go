package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// ApplyMessageEdit checks the author, updates the row and appends history
// under the same write lock. A peer cannot create an unauthenticated stub.
func (r *SQLiteRepository) ApplyMessageEdit(ctx context.Context, message *domainChatStorage.Message, eventID, senderAlias string) (bool, error) {
	if message == nil || message.ID == "" || message.DeviceID == "" || message.ChatJID == "" || eventID == "" {
		return false, fmt.Errorf("edit requires message, device, chat and event IDs")
	}
	now := time.Now()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin edit transaction: %w", err)
	}
	defer tx.Rollback()

	// A delayed outgoing message must not insert between lookup and write.
	var storedSender, previousContent string
	var storedFromMe bool
	err = tx.QueryRow(`
		UPDATE messages SET updated_at = ?
		WHERE id = ? AND chat_jid = ? AND device_id = ?
		RETURNING sender, is_from_me, content
	`, now, message.ID, message.ChatJID, message.DeviceID).Scan(&storedSender, &storedFromMe, &previousContent)
	switch {
	case err == sql.ErrNoRows:
		if !message.IsFromMe {
			return false, nil
		}
		if _, err := tx.Exec(upsertMessageSQL, messageArgs(message, now, false)...); err != nil {
			return false, fmt.Errorf("failed to insert edited message %s: %w", message.ID, err)
		}
	case err != nil:
		return false, fmt.Errorf("failed to load original message %s: %w", message.ID, err)
	default:
		if !domainChatStorage.MessageAuthorMatches(storedSender, storedFromMe, message.Sender, senderAlias, message.IsFromMe) {
			return false, nil
		}
		if _, err := tx.Exec(`
			UPDATE messages SET content = ?, context_metadata = COALESCE(NULLIF(?, ''), context_metadata, '')
			WHERE id = ? AND chat_jid = ? AND device_id = ?
		`, message.Content, message.ContextMetadata, message.ID, message.ChatJID, message.DeviceID); err != nil {
			return false, fmt.Errorf("failed to update original message %s: %w", message.ID, err)
		}
	}
	edit := &domainChatStorage.MessageEdit{
		OriginalMessageID: message.ID, EditEventID: eventID, ChatJID: message.ChatJID,
		DeviceID: message.DeviceID, Editor: message.Sender, PreviousContent: previousContent,
		NewContent: message.Content, EditedAt: message.Timestamp, CreatedAt: now,
	}
	if err := r.storeMessageEditExec(tx, edit); err != nil {
		return false, fmt.Errorf("failed to store edit history for %s: %w", message.ID, err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (r *SQLiteRepository) storeMessageEditExec(execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}, edit *domainChatStorage.MessageEdit) error {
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

	_, err := execer.Exec(`
		INSERT INTO message_edits (
			original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, edited_at, created_at
		)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1
			FROM message_edits
			WHERE original_message_id = ? AND edit_event_id = ? AND device_id = ?
		)
	`, edit.OriginalMessageID, edit.EditEventID, edit.ChatJID, edit.DeviceID, edit.Editor,
		edit.PreviousContent, edit.NewContent, edit.EditedAt, edit.CreatedAt,
		edit.OriginalMessageID, edit.EditEventID, edit.DeviceID)
	return err
}

func (r *SQLiteRepository) GetReaction(ctx context.Context, target *domainChatStorage.Reaction) (*domainChatStorage.Reaction, error) {
	if target == nil {
		return nil, nil
	}
	var stored domainChatStorage.Reaction
	err := r.db.QueryRowContext(ctx, `
		SELECT message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me,
			reaction_timestamp, created_at, updated_at
		FROM message_reactions
		WHERE message_id = ? AND chat_jid = ? AND reactor_jid = ? AND device_id = ?
	`, target.MessageID, target.ChatJID, target.ReactorJID, target.DeviceID).Scan(
		&stored.MessageID, &stored.ChatJID, &stored.DeviceID, &stored.ReactorJID,
		&stored.Emoji, &stored.IsFromMe, &stored.Timestamp, &stored.CreatedAt, &stored.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &stored, nil
}
