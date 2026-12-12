package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// StoreChat creates or updates a chat
func (r *SQLiteRepository) StoreChat(chat *domainChatStorage.Chat) error {
	now := time.Now()
	chat.UpdatedAt = now

	// Protect established group subjects from stale history snapshots.
	groupID, group := strings.CutSuffix(chat.JID, "@g.us")
	meaningful := strings.TrimSpace(chat.Name) != "" && chat.Name != chat.JID &&
		chat.Name != groupID && strings.TrimPrefix(chat.Name, "Group ") != groupID

	// Async writers can finish out of order. Compare activity atomically in
	// UTC but keep the winning driver-native value for chat-list ordering.
	// Convert the offset separately so SQLite never rounds fractional seconds.
	const upsertChat = `
		INSERT INTO chats (jid, device_id, name, last_message_time, ephemeral_expiration, created_at, updated_at, archived)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid, device_id) DO UPDATE SET
			name = CASE WHEN ? OR (? AND chats.name IN ('', 'Group ' || ?, chats.jid, ?)) THEN excluded.name ELSE chats.name END,
			last_message_time = CASE WHEN (
				WITH stamp(seconds, tail) AS (
					SELECT substr(chats.last_message_time, 1, 19), substr(chats.last_message_time, 20)
				), parts AS (
					SELECT seconds, tail, ltrim(tail, '.0123456789') AS zone FROM stamp
				)
				SELECT datetime(seconds || CASE WHEN zone GLOB ' [+-][0-9][0-9][0-9][0-9] *'
					THEN substr(zone, 2, 3) || ':' || substr(zone, 5, 2) ELSE zone END)
					|| substr(tail, 1, length(tail) - length(zone)) || '+00:00'
				FROM parts
			) >= ? THEN chats.last_message_time ELSE excluded.last_message_time END,
			ephemeral_expiration = excluded.ephemeral_expiration,
			updated_at = excluded.updated_at,
			archived = excluded.archived
	`
	_, err := r.db.Exec(upsertChat, chat.JID, chat.DeviceID, chat.Name, chat.LastMessageTime, chat.EphemeralExpiration,
		now, now, chat.Archived, !group, meaningful, groupID, groupID, formatMessageTime(chat.LastMessageTime))
	return err
}

// UpdateGroupSubject updates only the name and timestamp of an existing group row.
func (r *SQLiteRepository) UpdateGroupSubject(deviceID, groupJID, subject string) (bool, error) {
	return r.setGroupSubject(deviceID, groupJID, subject, false)
}

// FillGroupSubject changes only a placeholder on this device. A completed lookup
// must never undo a rename or a meaningful name already supplied by history.
func (r *SQLiteRepository) FillGroupSubject(deviceID, groupJID, subject string) error {
	_, err := r.setGroupSubject(deviceID, groupJID, subject, true)
	return err
}

func (r *SQLiteRepository) setGroupSubject(deviceID, groupJID, subject string, onlyPlaceholder bool) (bool, error) {
	groupID, isGroup := strings.CutSuffix(groupJID, "@g.us")
	if deviceID == "" || !isGroup || groupID == "" || strings.TrimSpace(subject) == "" {
		return false, fmt.Errorf("group subject requires device id, group JID, and nonempty subject")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := r.db.ExecContext(ctx, `UPDATE chats SET name = ?, updated_at = ?
		WHERE device_id = ? AND jid = ? AND (NOT ? OR name IN ('', 'Group ' || ?, jid, ?))`, subject, time.Now(), deviceID, groupJID, onlyPlaceholder, groupID, groupID)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// GetChatByDevice retrieves a chat by JID for a specific device
func (r *SQLiteRepository) GetChatByDevice(deviceID, jid string) (*domainChatStorage.Chat, error) {
	query := `
		SELECT device_id, jid, name, last_message_time, ephemeral_expiration, created_at, updated_at, archived
		FROM chats
		WHERE jid = ? AND device_id = ?
	`

	chat, err := r.scanChat(r.db.QueryRow(query, jid, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}

	return chat, err
}

// GetPrivateChatNames returns just the labels a device's contact store can override.
func (r *SQLiteRepository) GetPrivateChatNames(deviceID string) (map[string]string, error) {
	rows, err := r.db.Query(`SELECT jid,name FROM chats WHERE device_id = ? AND (jid GLOB '*@s.whatsapp.net' OR jid GLOB '*@lid')`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var jid, name string
		if err := rows.Scan(&jid, &name); err != nil {
			return nil, err
		}
		names[jid] = name
	}
	return names, rows.Err()
}

// filteredChatsQuery keeps the page and its total on the same name and device filters.
func filteredChatsQuery(filter *domainChatStorage.ChatFilter, count bool) (string, []any) {
	var prefix, join string
	var conditions []string
	var args []any
	if filter.SearchName != "" {
		name := "c.name"
		if len(filter.ContactNames) > 0 && filter.DeviceID != "" {
			// Materialize once so SQLite can index the address book by JID for the join.
			names, _ := json.Marshal(filter.ContactNames) // map[string]string always encodes
			prefix = `WITH contacts(jid,name) AS MATERIALIZED (SELECT key, value FROM json_each(?)) `
			join = " LEFT JOIN contacts ON contacts.jid = c.jid"
			name = "COALESCE(contacts.name, c.name)"
			args = append(args, string(names))
		}
		conditions = append(conditions, name+" LIKE ?")
		args = append(args, "%"+filter.SearchName+"%")
	}

	if filter.HasMedia {
		// EXISTS avoids duplicating chats when a conversation has multiple media messages (JOIN would).
		conditions = append(conditions, `EXISTS (SELECT 1 FROM messages m WHERE m.chat_jid = c.jid AND m.device_id = c.device_id AND m.media_type NOT IN ('', 'call'))`)
	}

	if filter.DeviceID != "" {
		conditions = append(conditions, "c.device_id = ?")
		args = append(args, filter.DeviceID)
	}

	if filter.UnnamedGroups {
		conditions = append(conditions, `c.jid GLOB '*@g.us' AND c.name IN
			('', c.jid, replace(c.jid, '@g.us', ''), 'Group ' || replace(c.jid, '@g.us', ''))`)
	}

	if filter.IsArchived != nil {
		conditions = append(conditions, "c.archived = ?")
		if *filter.IsArchived {
			args = append(args, 1)
		} else {
			args = append(args, 0)
		}
	}

	var query strings.Builder
	query.WriteString(prefix)
	if count {
		query.WriteString("SELECT COUNT(*) FROM chats c")
	} else {
		query.WriteString("SELECT c.device_id, c.jid, c.name, c.last_message_time, c.ephemeral_expiration, c.created_at, c.updated_at, c.archived FROM chats c")
	}
	query.WriteString(join)
	if len(conditions) > 0 {
		query.WriteString(" WHERE ")
		query.WriteString(strings.Join(conditions, " AND "))
	}
	if !count {
		query.WriteString(" ORDER BY c.last_message_time DESC, c.jid ASC, c.device_id ASC LIMIT ? OFFSET ?")
		limit, offset := -1, 0
		if filter.Limit > 0 {
			filter.Limit = min(filter.Limit, 1000)
			limit, offset = filter.Limit, max(0, filter.Offset)
		}
		args = append(args, limit, offset)
	}
	return query.String(), args
}

// GetChats retrieves chats with filtering.
func (r *SQLiteRepository) GetChats(filter *domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error) {
	query, args := filteredChatsQuery(filter, false)
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chats []*domainChatStorage.Chat
	for rows.Next() {
		chat, err := r.scanChat(rows)
		if err != nil {
			return nil, err
		}
		chats = append(chats, chat)
	}

	return chats, rows.Err()
}

// scanChat is a private helper for scanning chat rows
func (r *SQLiteRepository) scanChat(scanner interface{ Scan(...any) error }) (*domainChatStorage.Chat, error) {
	chat := &domainChatStorage.Chat{}
	err := scanner.Scan(
		&chat.DeviceID, &chat.JID, &chat.Name, &chat.LastMessageTime, &chat.EphemeralExpiration,
		&chat.CreatedAt, &chat.UpdatedAt, &chat.Archived,
	)
	return chat, err
}

// GetFilteredChatCount returns the count of chats matching the given filter
func (r *SQLiteRepository) GetFilteredChatCount(filter *domainChatStorage.ChatFilter) (int64, error) {
	query, args := filteredChatsQuery(filter, true)
	return r.getCount(query, args...)
}
