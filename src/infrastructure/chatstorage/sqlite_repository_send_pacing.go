package chatstorage

import (
	"context"
	"sync/atomic"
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

func (r *SQLRepository) OutgoingRevision(deviceID string) uint64 {
	rev, _ := r.outgoingRevisions.LoadOrStore(deviceID, &atomic.Uint64{})
	return rev.(*atomic.Uint64).Load()
}

func (r *SQLRepository) SentIDsSince(ctx context.Context, deviceID string, since time.Time) ([]string, error) {
	return scanSendIDs(r.bind("SELECT m.id "+r.sentSince()).queryContext(ctx, r.db, deviceID, formatMessageTime(since)))
}

func (r *SQLRepository) HasChatHistory(ctx context.Context, deviceID, chat, alias string, before time.Time) (bool, error) {
	var query sqlTemplate = `SELECT EXISTS (SELECT 1 FROM messages
		WHERE device_id = ? AND chat_jid IN (?, ?) AND (media_type IS NULL OR media_type != 'call')`
	args := []any{deviceID, chat, alias}
	if !before.IsZero() {
		query += ` AND (timestamp < ?4 OR (timestamp = ?4 AND NOT is_from_me))`
		args = append(args, formatMessageTime(before))
	}
	var found bool
	err := r.bind(query+")").rowContext(ctx, r.db, args...).Scan(&found)
	return found, err
}

// An incoming message wins a tie with a reply in the same second.
func (r *SQLRepository) ChatStartsSince(ctx context.Context, deviceID string, since time.Time) (map[string]time.Time, error) {
	rows, err := r.bind("SELECT DISTINCT m.chat_jid, "+r.timeProjection("m.timestamp")+" "+r.sentSince()+`
		AND (m.chat_jid LIKE '%@s.whatsapp.net' OR m.chat_jid LIKE '%@lid')
		AND NOT EXISTS (SELECT 1 FROM messages p
			WHERE p.chat_jid = m.chat_jid AND p.device_id = m.device_id AND p.timestamp <= m.timestamp
				AND (p.media_type IS NULL OR p.media_type != 'call')
				AND (p.timestamp < m.timestamp OR NOT p.is_from_me))`).
		queryContext(ctx, r.db, deviceID, formatMessageTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	starts := make(map[string]time.Time)
	for rows.Next() {
		var chat string
		var at time.Time
		if err := rows.Scan(&chat, scanTime(&at)); err != nil {
			return nil, err
		}
		starts[chat] = at
	}
	return starts, rows.Err()
}
