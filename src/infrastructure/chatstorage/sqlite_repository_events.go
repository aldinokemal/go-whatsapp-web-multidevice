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
func (r *SQLRepository) ApplyMessageEdit(ctx context.Context, message *domainChatStorage.Message, eventID, senderAlias string) (bool, error) {
	if message == nil || message.ID == "" || message.DeviceID == "" || message.ChatJID == "" || eventID == "" {
		return false, fmt.Errorf("edit requires message, device, chat and event IDs")
	}
	now := time.Now()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin edit transaction: %w", err)
	}
	defer tx.Rollback()

	// Only our own edits may create a stub. Upsert it and lock the winning
	// row in one statement so a concurrent sent write cannot race the lookup.
	lock := `UPDATE messages SET updated_at = ? WHERE id = ? AND chat_jid = ? AND device_id = ?`
	args := []any{now, message.ID, message.ChatJID, message.DeviceID}
	if message.IsFromMe {
		stub := *message
		stub.Content = ""
		lock = messageInsert + messageValues + `
			ON CONFLICT(id, chat_jid, device_id) DO UPDATE SET updated_at = excluded.updated_at`
		args = messageArgs(&stub, now)
	}
	var storedSender, previousContent string
	var storedFromMe bool
	err = tx.QueryRow(r.bind(lock+" RETURNING sender, is_from_me, content"), args...).Scan(&storedSender, &storedFromMe, &previousContent)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to load original message %s: %w", message.ID, err)
	}
	if !domainChatStorage.MessageAuthorMatches(storedSender, storedFromMe, message.Sender, senderAlias, message.IsFromMe) {
		return false, nil
	}
	update := `UPDATE messages SET content = ?, context_metadata = COALESCE(NULLIF(?, ''), context_metadata, '')`
	if r.postgres {
		update += ", has_edits = TRUE"
	}
	update += " WHERE id = ? AND chat_jid = ? AND device_id = ?"
	if _, err := tx.Exec(r.bind(update), message.Content, message.ContextMetadata, message.ID, message.ChatJID, message.DeviceID); err != nil {
		return false, fmt.Errorf("failed to update original message %s: %w", message.ID, err)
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

func (r *SQLRepository) storeMessageEditExec(execer interface {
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

	_, err := execer.Exec(r.bind(`
		INSERT INTO message_edits (
			original_message_id, edit_event_id, chat_jid, device_id, editor,
			previous_content, new_content, edited_at, created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(original_message_id, edit_event_id, device_id) DO NOTHING
	`), edit.OriginalMessageID, edit.EditEventID, edit.ChatJID, edit.DeviceID, edit.Editor,
		edit.PreviousContent, edit.NewContent, edit.EditedAt, edit.CreatedAt)
	return err
}

func (r *SQLRepository) selectReactions() string {
	return `SELECT message_id, chat_jid, device_id, reactor_jid, emoji, is_from_me, ` +
		r.timeProjection("reaction_timestamp") + ", " + r.timeProjection("created_at") + ", " + r.timeProjection("updated_at") + " FROM message_reactions"
}

func (r *SQLRepository) GetReaction(ctx context.Context, target *domainChatStorage.Reaction) (*domainChatStorage.Reaction, error) {
	if target == nil {
		return nil, nil
	}
	var stored domainChatStorage.Reaction
	err := r.db.QueryRowContext(ctx, r.bind(r.selectReactions()+`
		WHERE message_id = ? AND chat_jid = ? AND reactor_jid = ? AND device_id = ?
	`), target.MessageID, target.ChatJID, target.ReactorJID, target.DeviceID).Scan(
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
