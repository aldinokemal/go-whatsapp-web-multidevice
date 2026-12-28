package chatstorage

import (
	"context"
	"crypto/rand"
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

func (r *SQLRepository) pruneSendSlotsSQL() sqlTemplate {
	// Keep the ID while a server timestamp ahead of our clock could still
	// make the synced copy look like a new phone send.
	return `DELETE FROM send_pacing_slots WHERE finished_at <= ?
		AND NOT EXISTS (SELECT 1 FROM messages m WHERE ` + r.deviceForMessageID() + `=send_pacing_slots.account
			AND m.id=send_pacing_slots.message_id AND m.is_from_me AND m.timestamp > ?)`
}

func (r *SQLRepository) ReserveSendSlot(ctx context.Context, deviceID, messageID string, now time.Time) (string, error) {
	cutoff := now.Add(-time.Minute)
	if _, err := r.bind(r.pruneSendSlotsSQL()).
		execContext(ctx, r.db, cutoff.UnixNano(), formatMessageTime(cutoff)); err != nil {
		return "", err
	}
	id := rand.Text()
	_, err := r.bind("INSERT INTO send_pacing_slots (id, account, message_id) VALUES (?, ?, ?)").execContext(ctx, r.db, id, deviceID, messageID)
	return id, err
}

func (r *SQLRepository) FinishSendSlot(ctx context.Context, id, messageID string, at time.Time) error {
	if at.IsZero() {
		_, err := r.bind("DELETE FROM send_pacing_slots WHERE id = ?").execContext(ctx, r.db, id)
		return err
	}
	_, err := r.bind("UPDATE send_pacing_slots SET finished_at = ?, message_id = COALESCE(NULLIF(?, ''), message_id) WHERE id = ?").execContext(ctx, r.db, at.UnixNano(), messageID, id)
	return err
}

// Start the wait for uncertain sends at startup, even for idle accounts.
func (r *SQLRepository) RecoverSendSlots(ctx context.Context, now time.Time) error {
	_, err := r.bind("UPDATE send_pacing_slots SET finished_at = ? WHERE finished_at IS NULL").execContext(ctx, r.db, now.UnixNano())
	return err
}

func (r *SQLRepository) RecentSendTimes(ctx context.Context, deviceID string, now time.Time, limit int) ([]time.Time, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := r.bind(`SELECT finished_at FROM send_pacing_slots WHERE account = ? AND finished_at > ?
		ORDER BY finished_at DESC LIMIT ?`).queryContext(ctx, r.db, deviceID, now.Add(-time.Minute).UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var times []time.Time
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		times = append(times, time.Unix(0, at).UTC())
	}
	slices.Reverse(times)
	return times, rows.Err()
}

// Apply the cap in the gate after clamping server times to local receipt times.
func (r *SQLRepository) recentPhoneSendsSQL() sqlTemplate {
	return "WITH recent AS (SELECT m.id " + r.sentSince() + `
		AND NOT EXISTS (SELECT 1 FROM send_pacing_slots s WHERE s.account=m.device_id AND s.message_id=m.id)
		)
		SELECT m.id, ` + r.timeProjection("MAX(m.timestamp)") + ", " + r.timeProjection("MIN(m.created_at)") + ` FROM messages m
		WHERE ` + r.deviceForMessageID() + `=? AND m.is_from_me AND (m.media_type IS NULL OR m.media_type!='call')
		  AND m.id IN (SELECT id FROM recent UNION ` + r.jsonArrayValues() + `) GROUP BY m.id`
}

// Phone events and imports may contain a copy of an already charged dispatch.
func (r *SQLRepository) RecentPhoneSends(ctx context.Context, deviceID string, since time.Time, tracked []string) (map[string]time.Time, error) {
	// A history correction can move an edit stub outside the window. Read
	// those IDs too so callers can distinguish corrections from deletions.
	keys, err := json.Marshal(append([]string{}, tracked...))
	if err != nil {
		return nil, err
	}
	rows, err := r.bind(r.recentPhoneSendsSQL()).
		queryContext(ctx, r.db, deviceID, formatMessageTime(since), deviceID, string(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	times := make(map[string]time.Time)
	for rows.Next() {
		var id string
		var at time.Time
		var received *time.Time
		if err := rows.Scan(&id, scanTime(&at), scanTime(&received)); err != nil {
			return nil, err
		}
		// A phone send cannot be newer than the first local copy. This
		// bound survives restarts even when the phone clock runs ahead.
		if received != nil && received.Before(at) {
			at = received.UTC()
		}
		times[id] = at
	}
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
