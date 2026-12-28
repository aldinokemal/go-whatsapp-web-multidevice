package chatstorage

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// Use the timestamp index so SQLite only scans the requested time window.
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

func (r *SQLRepository) RecentSendTimes(ctx context.Context, deviceID string, since time.Time, limit int) ([]time.Time, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := r.bind("SELECT "+r.timeProjection("MAX(m.timestamp)")+" "+r.sentSince()+`
		GROUP BY m.id ORDER BY MAX(m.timestamp) DESC LIMIT ?`).
		queryContext(ctx, r.db, deviceID, formatMessageTime(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var times []time.Time
	for rows.Next() {
		var at time.Time
		if err := rows.Scan(scanTime(&at)); err != nil {
			return nil, err
		}
		times = append(times, at)
	}
	slices.Reverse(times)
	return times, rows.Err()
}

func (r *SQLRepository) HasChatHistory(ctx context.Context, deviceID, chat, alias string) (bool, error) {
	var found bool
	err := r.bind(`SELECT EXISTS (SELECT 1 FROM messages WHERE device_id = ?
		AND chat_jid IN (?, NULLIF(?, '')) AND (media_type IS NULL OR media_type != 'call'))`).
		rowContext(ctx, r.db, deviceID, chat, alias).Scan(&found)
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

// Check both chat keys in one round trip, using the chat/device/time index.
// Earlier history makes this a reply, as does an incoming message at the same time.
func (r *SQLRepository) CountChatStarts(ctx context.Context, deviceID string, candidates []domain.PacingChatStart) (int, error) {
	if len(candidates) == 0 {
		return 0, nil
	}
	rows := make([]struct{ Chat, Alias, At string }, len(candidates))
	for i, c := range candidates {
		rows[i].Chat, rows[i].Alias, rows[i].At = c.Chat, c.Alias, formatMessageTime(c.At)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}
	var entries sqlTemplate = "json_each(?)"
	if r.postgres {
		entries = "json_array_elements(?::json)"
	}
	var count int
	err = r.bind(`SELECT COUNT(*) FROM `+entries+` AS c
		WHERE NOT EXISTS (SELECT 1 FROM messages m
			WHERE m.device_id = ? AND m.chat_jid IN (c.value->>'Chat', NULLIF(c.value->>'Alias', ''))
				AND (m.media_type IS NULL OR m.media_type != 'call')
				AND m.timestamp <= c.value->>'At'
				AND (m.timestamp < c.value->>'At' OR NOT m.is_from_me))`).
		rowContext(ctx, r.db, string(data), deviceID).Scan(&count)
	return count, err
}
