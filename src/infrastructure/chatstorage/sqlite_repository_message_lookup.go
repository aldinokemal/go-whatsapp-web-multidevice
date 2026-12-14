package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetMessageByIDChatAndDevice retrieves a message by its full storage identity.
// The messages table is keyed by (id, chat_jid, device_id), so callers that
// already know the chat must include it to avoid selecting a colliding ID from
// another conversation on the same device.
func (r *SQLRepository) GetMessageByIDChatAndDevice(deviceID, chatJID, id string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE id = ? AND chat_jid = ? AND device_id = ?
		LIMIT 1
	`

	message, err := r.scanMessage(r.db.QueryRow(r.bind(query), id, chatJID, deviceID))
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
func (r *SQLRepository) GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error) {
	query := `
		SELECT id, chat_jid, device_id, sender, content, timestamp, is_from_me,
			media_type, call_metadata, filename, url, direct_path, media_key, file_sha256,
			file_enc_sha256, file_length, referral_metadata, context_metadata, created_at, updated_at
		FROM messages
		WHERE chat_jid = ? AND device_id = ? AND (media_type IS NULL OR media_type != 'call')
		ORDER BY timestamp ASC, id ASC
		LIMIT 1
	`

	message, err := r.scanMessage(r.db.QueryRow(r.bind(query), chatJID, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return message, err
}

func (r *SQLRepository) GetNewestMessageAnchor(ctx context.Context, deviceID string, chatJIDs ...string) (*domainChatStorage.Message, error) {
	if deviceID == "" || len(chatJIDs) == 0 {
		return nil, fmt.Errorf("device and chat are required for message anchor lookup")
	}
	aliases, err := json.Marshal(chatJIDs)
	if err != nil {
		return nil, err
	}
	// Take one indexed candidate per spelling before comparing timestamps.
	// Sorting all messages across the aliases would scan the entire chat.
	query := `
    SELECT id, sender, is_from_me, timestamp
    FROM messages
    WHERE rowid IN (
        SELECT (SELECT rowid FROM messages
                WHERE chat_jid = alias.value AND device_id = ?
                  AND id != '' AND (media_type IS NULL OR media_type != 'call')
                ORDER BY timestamp DESC, id DESC LIMIT 1)
        FROM json_each(?) AS alias
    )
    ORDER BY timestamp DESC, id DESC, chat_jid DESC LIMIT 1`
	if r.postgres {
		query = `
			SELECT m.id, m.sender, m.is_from_me, m.timestamp
			FROM json_array_elements_text(?2::json) AS alias
			CROSS JOIN LATERAL (
				SELECT id, sender, is_from_me, timestamp, chat_jid FROM messages
				WHERE chat_jid = alias.value AND device_id = ?1
				  AND id != '' AND (media_type IS NULL OR media_type != 'call')
				ORDER BY timestamp DESC, id DESC LIMIT 1
			) AS m
			ORDER BY m.timestamp DESC, m.id DESC, m.chat_jid DESC LIMIT 1`
	}
	var m domainChatStorage.Message
	err = r.db.QueryRowContext(ctx, r.bind(query), deviceID, string(aliases)).Scan(&m.ID, &m.Sender, &m.IsFromMe, scanTime(&m.Timestamp))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}
