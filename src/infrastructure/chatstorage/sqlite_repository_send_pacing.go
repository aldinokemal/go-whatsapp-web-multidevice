package chatstorage

import (
	"context"
	"encoding/json"
	"time"
)

// sentSince selects an account's own messages of a day. Both counts read the
// day through the timestamp index. Left to itself SQLite takes the device
// index and walks the account's whole history on every send.
func (r *SQLRepository) sentSince() sqlTemplate {
	var from sqlTemplate = "FROM messages m"
	if !r.postgres {
		from += " INDEXED BY idx_messages_timestamp"
	}
	return from + ` WHERE m.device_id = ? AND m.is_from_me AND m.timestamp >= ?
		AND (m.media_type IS NULL OR m.media_type != 'call')`
}

func (r *SQLRepository) CountSentSince(ctx context.Context, deviceID string, since time.Time) (int, error) {
	var count int
	err := r.bind("SELECT COUNT(*) "+r.sentSince()).rowContext(ctx, r.db, deviceID, formatMessageTime(since)).Scan(&count)
	return count, err
}

func (r *SQLRepository) HasChatHistory(ctx context.Context, deviceID string, chatJIDs ...string) (bool, error) {
	keys, err := json.Marshal(chatJIDs)
	if err != nil {
		return false, err
	}
	var found bool
	err = r.bind(`SELECT EXISTS (SELECT 1 FROM messages WHERE device_id = ? AND chat_jid IN (`+r.jsonArrayValues()+`))`).
		rowContext(ctx, r.db, deviceID, string(keys)).Scan(&found)
	return found, err
}

// A chat counts once even when several of its messages share the first second,
// and not at all when a received message shares it: the contact wrote first.
// A phone and a LID key of one contact are separate chats here, which can only
// overcount.
func (r *SQLRepository) CountChatsStartedSince(ctx context.Context, deviceID string, since time.Time) (int, error) {
	var count int
	err := r.bind("SELECT COUNT(DISTINCT m.chat_jid) "+r.sentSince()+`
		AND (m.chat_jid LIKE '%@s.whatsapp.net' OR m.chat_jid LIKE '%@lid')
		AND NOT EXISTS (SELECT 1 FROM messages p
			WHERE p.chat_jid = m.chat_jid AND p.device_id = m.device_id AND p.timestamp <= m.timestamp
				AND (p.timestamp < m.timestamp OR NOT p.is_from_me))`).
		rowContext(ctx, r.db, deviceID, formatMessageTime(since)).Scan(&count)
	return count, err
}
