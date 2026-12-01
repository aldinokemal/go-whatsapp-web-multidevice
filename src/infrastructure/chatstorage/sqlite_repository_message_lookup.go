package chatstorage

import (
	"context"
	"database/sql"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetMessageByIDChatAndDevice retrieves a message by its full storage identity.
// The messages table is keyed by (id, chat_jid, device_id), so callers that
// already know the chat must include it to avoid selecting a colliding ID from
// another conversation on the same device.
func (r *SQLiteRepository) GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	return r.messageInChat(context.Background(), r.db, deviceID, chatJID, id)
}

func (r *SQLiteRepository) messageInChat(ctx context.Context, db messageQuerier, deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE id = ? AND chat_jid = ? AND device_id = ?
		LIMIT 1
	`

	message, err := r.scanMessage(db.QueryRowContext(ctx, query, id, chatJID, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return message, err
}

// GetOldestMessageByDevice returns the earliest stored message for a chat,
// scoped to the device for data isolation. Used to anchor on-demand history
// sync requests, which need the oldest known message ID/timestamp to ask the
// phone for anything older. Returns (nil, nil) when the chat has no stored
// messages yet.
//
// Locally synthesized rows (e.g. incoming calls, stored as media_type "call"
// with id "call:<callID>") are excluded: the phone only recognizes real
// WebMessageInfo IDs as history-sync anchors, so a call row would repeatedly
// produce an invalid oldest_msg_id.
func (r *SQLiteRepository) GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE chat_jid = ? AND device_id = ? AND (media_type IS NULL OR media_type != 'call')
		ORDER BY timestamp ASC, id ASC
		LIMIT 1
	`

	message, err := r.scanMessage(r.db.QueryRow(query, chatJID, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return message, err
}
