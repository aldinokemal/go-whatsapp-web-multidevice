package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetMessageByIDChatAndDevice retrieves a message by its full storage identity.
// The messages table is keyed by (id, chat_jid, device_id), so callers that
// already know the chat must include it to avoid selecting a colliding ID from
// another conversation on the same device.
func (r *SQLiteRepository) GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE id = ? AND chat_jid = ? AND device_id = ?
		LIMIT 1
	`

	message, err := r.scanMessage(r.db.QueryRow(query, id, chatJID, deviceID))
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

func (r *SQLiteRepository) GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*domainChatStorage.Message, error) {
	if deviceID == "" || len(chatJIDs) == 0 {
		return nil, fmt.Errorf("device and chat are required for message anchor lookup")
	}
	args := make([]any, 0, len(chatJIDs)+1)
	for _, jid := range chatJIDs {
		args = append(args, jid)
	}
	args = append(args, deviceID)
	placeholders := strings.TrimSuffix(strings.Repeat("(?),", len(chatJIDs)), ",")
	// Take one indexed candidate per spelling before comparing timestamps.
	// Sorting all messages across the aliases would scan the entire chat.
	query := `WITH aliases(jid) AS (VALUES ` + placeholders + `)
 SELECT id, sender, is_from_me, timestamp FROM messages WHERE rowid IN (
   SELECT (SELECT rowid FROM messages WHERE chat_jid = aliases.jid AND device_id = ?
     AND id != '' AND (media_type IS NULL OR media_type != 'call')
     ORDER BY timestamp DESC, id DESC LIMIT 1) FROM aliases
 ) ORDER BY timestamp DESC, id DESC, chat_jid DESC LIMIT 1`
	var m domainChatStorage.Message
	err := r.db.QueryRowContext(ctx, query, args...).Scan(&m.ID, &m.Sender, &m.IsFromMe, &m.Timestamp)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}
