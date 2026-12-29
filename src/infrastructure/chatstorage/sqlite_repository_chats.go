package chatstorage

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/lib/pq"
)

func (r *SQLRepository) StoreChat(chat *domainChatStorage.Chat) error {
	return r.StoreChatContext(context.Background(), chat)
}

// StoreChatContext keeps the chat refresh within the caller's storage deadline.
func (r *SQLRepository) StoreChatContext(ctx context.Context, chat *domainChatStorage.Chat) error {
	now := time.Now()
	chat.UpdatedAt = now

	// Protect established group subjects from stale history snapshots.
	groupID, group := strings.CutSuffix(chat.JID, "@g.us")
	meaningful := strings.TrimSpace(chat.Name) != "" && chat.Name != chat.JID &&
		chat.Name != groupID && strings.TrimPrefix(chat.Name, "Group ") != groupID

	// Async writers can finish out of order. PostgreSQL stores canonical UTC
	// text. Normalize existing driver-native SQLite values for comparison only.
	stamp := formatMessageTime(chat.LastMessageTime)
	var activity any = chat.LastMessageTime
	var stored sqlTemplate = `(
		WITH stamp(seconds, tail) AS (
			SELECT substr(chats.last_message_time, 1, 19), substr(chats.last_message_time, 20)
		), parts AS (
			SELECT seconds, tail, ltrim(tail, '.0123456789') AS zone FROM stamp
		)
		SELECT datetime(seconds || CASE WHEN zone GLOB ' [+-][0-9][0-9][0-9][0-9] *'
			THEN substr(zone, 2, 3) || ':' || substr(zone, 5, 2) ELSE zone END)
			|| substr(tail, 1, length(tail) - length(zone)) || '+00:00'
		FROM parts
	)`
	if r.postgres {
		activity = stamp
		stored = "chats.last_message_time"
	}
	// Only a known value can initialize a setting. A backfill never
	// replaces an established choice, including an explicit zero or false.
	upsertChat := `
		INSERT INTO chats (jid, device_id, name, last_message_time, ephemeral_expiration, created_at, updated_at,
			archived, timer_pending, archive_pending)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(jid, device_id) DO UPDATE SET
			name = CASE WHEN ? OR (? AND chats.name IN ('', 'Group ' || ?, chats.jid, ?)) THEN excluded.name ELSE chats.name END,
			last_message_time = CASE WHEN ` + stored + ` >= ? THEN chats.last_message_time ELSE excluded.last_message_time END,
			ephemeral_expiration = CASE WHEN excluded.timer_pending OR (? AND NOT chats.timer_pending)
				THEN chats.ephemeral_expiration ELSE excluded.ephemeral_expiration END,
			updated_at = excluded.updated_at,
			archived = CASE WHEN excluded.archive_pending OR (? AND NOT chats.archive_pending)
				THEN chats.archived ELSE excluded.archived END,
			timer_pending = chats.timer_pending AND excluded.timer_pending,
			archive_pending = chats.archive_pending AND excluded.archive_pending
	`
	return r.bind(upsertChat).execCached(ctx, r, chat.JID, chat.DeviceID, chat.Name, activity, chat.EphemeralExpiration,
		now, now, chat.Archived, chat.TimerPending, chat.ArchivePending, !group, meaningful, groupID, groupID,
		stamp, chat.Backfill, chat.Backfill)
}

// UpdateChatTimer changes both existing copies of a chat without rewriting
// message activity, archive state or names from an earlier read.
func (r *SQLRepository) UpdateChatTimer(deviceID, chatJID, alias string, seconds uint32) error {
	if deviceID == "" || chatJID == "" {
		return fmt.Errorf("device and chat are required to update the timer")
	}
	_, err := r.bind(`UPDATE chats SET ephemeral_expiration = ?, timer_pending = FALSE, updated_at = ?
		WHERE device_id = ? AND jid IN (?, ?)`).exec(r.db, seconds, time.Now(), deviceID, chatJID, cmp.Or(alias, chatJID))
	return err
}

// UpdateGroupSubject updates only the name and timestamp of an existing group row.
func (r *SQLRepository) UpdateGroupSubject(deviceID, groupJID, subject string) (bool, error) {
	return r.setGroupSubject(deviceID, groupJID, subject, false)
}

// FillGroupSubject changes only a placeholder on this device. A completed lookup
// must never undo a rename or a meaningful name already supplied by history.
func (r *SQLRepository) FillGroupSubject(deviceID, groupJID, subject string) error {
	_, err := r.setGroupSubject(deviceID, groupJID, subject, true)
	return err
}

func (r *SQLRepository) setGroupSubject(deviceID, groupJID, subject string, onlyPlaceholder bool) (bool, error) {
	groupID, isGroup := strings.CutSuffix(groupJID, "@g.us")
	if deviceID == "" || !isGroup || groupID == "" || strings.TrimSpace(subject) == "" {
		return false, fmt.Errorf("group subject requires device id, group JID, and nonempty subject")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := r.bind(`UPDATE chats SET name = ?, updated_at = ?
		WHERE device_id = ? AND jid = ? AND (NOT ? OR name IN ('', 'Group ' || ?, jid, ?))`).execContext(ctx, r.db, subject, time.Now(), deviceID, groupJID, onlyPlaceholder, groupID, groupID)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func (r *SQLRepository) chatProjection() sqlTemplate {
	return "SELECT c.device_id, c.jid, c.name, " + r.timeProjection("c.last_message_time") +
		", c.ephemeral_expiration, " + r.timeProjection("c.created_at") + ", " + r.timeProjection("c.updated_at") +
		", c.archived, c.timer_pending FROM chats c"
}

// GetChatByDevice retrieves a chat by JID for a specific device
func (r *SQLRepository) GetChatByDevice(deviceID, jid string) (*domainChatStorage.Chat, error) {
	return r.GetChatByDeviceContext(context.Background(), deviceID, jid)
}

func (r *SQLRepository) GetChatByDeviceContext(ctx context.Context, deviceID, jid string) (*domainChatStorage.Chat, error) {
	query := r.chatProjection() + " WHERE c.jid = ? AND c.device_id = ?"

	chat, err := r.scanChat(r.bind(query).rowContext(ctx, r.db, jid, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}

	return chat, err
}

// GetPrivateChatNames returns just the labels a device's contact store can override.
func (r *SQLRepository) GetPrivateChatNames(deviceID string) (map[string]string, error) {
	var suffixes sqlTemplate = `jid GLOB '*@s.whatsapp.net' OR jid GLOB '*@lid'`
	if r.postgres {
		suffixes = `jid LIKE '%@s.whatsapp.net' OR jid LIKE '%@lid'`
	}
	rows, err := r.bind(`SELECT jid,name FROM chats WHERE device_id = ? AND (`+suffixes+`)`).query(r.db, deviceID)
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
func (r *SQLRepository) filteredChatsQuery(filter *domainChatStorage.ChatFilter, count bool) (sqlTemplate, []any) {
	var prefix, join sqlTemplate
	var conditions []sqlTemplate
	var args []any
	if filter.SearchName != "" {
		var name sqlTemplate = "c.name"
		if len(filter.ContactNames) > 0 && filter.DeviceID != "" {
			// Materialize once so SQLite can index the address book by JID for the join.
			names, _ := json.Marshal(filter.ContactNames) // map[string]string always encodes
			var entries sqlTemplate = "json_each(?)"
			if r.postgres {
				entries = "json_each_text(?::json)"
			}
			prefix = `WITH contacts(jid,name) AS MATERIALIZED (SELECT key, value FROM ` + entries + `) `
			join = " LEFT JOIN contacts ON contacts.jid = c.jid"
			name = "COALESCE(contacts.name, c.name)"
			args = append(args, string(names))
		}
		conditions = append(conditions, r.containsText(name))
		args = append(args, filter.SearchName)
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
		var group sqlTemplate = `c.jid GLOB '*@g.us'`
		if r.postgres {
			group = `c.jid LIKE '%@g.us'`
		}
		conditions = append(conditions, group+` AND c.name IN
			('', c.jid, replace(c.jid, '@g.us', ''), 'Group ' || replace(c.jid, '@g.us', ''))`)
	}

	if filter.IsArchived != nil {
		conditions = append(conditions, "c.archived = ?")
		args = append(args, *filter.IsArchived)
	}

	if filter.LabelID != "" {
		// Separate probes let SQLite use both JID indexes instead of scanning
		// all of an account's associations for each chat.
		conditions = append(conditions, `EXISTS (
            SELECT 1 FROM chat_labels l WHERE l.device_id = c.device_id AND l.chat_jid = c.jid AND l.label_id = ? AND `+activeChatLabel+`
            UNION ALL
            SELECT 1 FROM chat_labels l WHERE l.device_id = c.device_id AND l.alias_jid = c.jid AND l.label_id = ? AND `+activeChatLabel+`
        )`)
		args = append(args, filter.LabelID, filter.LabelID)
	}

	var projection sqlTemplate = "SELECT COUNT(*) FROM chats c"
	if !count {
		projection = r.chatProjection()
	}
	parts := []sqlTemplate{prefix, projection, join}
	if len(conditions) > 0 {
		parts = append(parts, " WHERE ", joinSQL(conditions, " AND "))
	}
	if !count {
		parts = append(parts, " ORDER BY c.last_message_time DESC, c.jid ASC, c.device_id ASC")
		if filter.Limit > 0 {
			filter.Limit = min(filter.Limit, 1000)
			parts = append(parts, " LIMIT ? OFFSET ?")
			args = append(args, filter.Limit, max(0, filter.Offset))
		}
	}
	return joinSQL(parts, ""), args
}

// GetChats retrieves chats with filtering.
func (r *SQLRepository) GetChats(filter *domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error) {
	query, args := r.filteredChatsQuery(filter, false)
	rows, err := r.bind(query).query(r.db, args...)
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
func (r *SQLRepository) scanChat(scanner interface{ Scan(...any) error }) (*domainChatStorage.Chat, error) {
	chat := &domainChatStorage.Chat{}
	err := scanner.Scan(
		&chat.DeviceID, &chat.JID, &chat.Name, scanTime(&chat.LastMessageTime), &chat.EphemeralExpiration,
		scanTime(&chat.CreatedAt), scanTime(&chat.UpdatedAt), &chat.Archived, &chat.TimerPending,
	)
	return chat, err
}

// GetFilteredChatCount returns the count of chats matching the given filter
func (r *SQLRepository) GetFilteredChatCount(filter *domainChatStorage.ChatFilter) (int64, error) {
	query, args := r.filteredChatsQuery(filter, true)
	return r.getCount(query, args...)
}

// DeleteChatByDevice removes only the acknowledged range. Keep call records,
// Chatwoot links and messages arriving during the WhatsApp round trip.
// WhatsApp timestamps have second precision, so also bound the local insert time.
func (r *SQLRepository) DeleteChatByDevice(deviceID string, through, storedBefore time.Time, chatJIDs ...string) error {
	if deviceID == "" || len(chatJIDs) == 0 || slices.Contains(chatJIDs, "") || through.IsZero() || storedBefore.IsZero() {
		return fmt.Errorf("device, chat and deletion timestamp are required")
	}
	aliases, err := json.Marshal(chatJIDs)
	if err != nil {
		return err
	}
	err = r.deleteChatHistory(deviceID, string(aliases), through, storedBefore)
	// PostgreSQL rolled the entire transaction back. Retry local cleanup once
	// with the original cutoffs, without issuing another WhatsApp delete.
	if pg, ok := errors.AsType[*pq.Error](err); ok && pg.Code == "40001" {
		return r.deleteChatHistory(deviceID, string(aliases), through, storedBefore)
	}
	return err
}

func (r *SQLRepository) deleteChatHistory(deviceID, aliases string, through, storedBefore time.Time) error {
	// A concurrent history commit must be visible to all cleanup statements
	// or to none of them. PostgreSQL defaults to a new snapshot per statement.
	var options sql.TxOptions
	if r.postgres {
		options.Isolation = sql.LevelRepeatableRead
	}
	tx, err := r.db.BeginTx(context.Background(), &options)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	withAliases := "WITH aliases(jid) AS (" + r.jsonArrayValues() + ") "
	const scope = "device_id = ?2 AND chat_jid IN (SELECT jid FROM aliases)"
	// Unlike messages.timestamp, SQLite insert and update times may retain a
	// local offset. Compare instants without rounding away concurrent writes.
	var cutoff any = storedBefore
	if !r.postgres {
		cutoff = formatMessageTime(storedBefore)
	}
	instant := func(column sqlTemplate) sqlTemplate {
		if r.postgres {
			return column
		}
		return "(WITH stamp(seconds, tail) AS (SELECT substr(" + column +
			", 1, 19), substr(" + column + ", 20)), " + stampToUTC + ")"
	}
	storedBy := func(column sqlTemplate) sqlTemplate {
		return "(" + column + " IS NULL OR " + instant(column) + " <= ?3)"
	}
	target := scope + " AND timestamp <= ?4 AND " + storedBy("created_at") +
		" AND (media_type IS NULL OR media_type != 'call')"
	const orphan = " NOT IN (SELECT id FROM messages WHERE " + scope + ")"

	// Linked polls follow the message range, even when options were appended
	// later. A standalone catalogue can be a newer live poll awaiting its row.
	polls := scope + " AND " + storedBy("created_at") +
		" AND (poll_message_id IN (SELECT id FROM messages WHERE " + target + ")" +
		" OR (" + instant("updated_at") + " <= ?4 AND poll_message_id" + orphan + "))"
	for _, query := range []sqlTemplate{
		"DELETE FROM poll_definitions WHERE " + polls,
		"DELETE FROM messages WHERE " + target,
	} {
		if _, err := r.bind(withAliases+query).exec(tx, aliases, deviceID, cutoff, formatMessageTime(through)); err != nil {
			return err
		}
	}
	for _, query := range []sqlTemplate{
		"DELETE FROM message_reactions WHERE " + scope + " AND " + storedBy("updated_at") + " AND message_id" + orphan,
		"DELETE FROM message_edits WHERE " + scope + " AND " + storedBy("created_at") + " AND original_message_id" + orphan,
		"DELETE FROM chats WHERE device_id = ?2 AND jid IN (SELECT jid FROM aliases) AND " + storedBy("updated_at") +
			` AND NOT EXISTS (SELECT 1 FROM messages WHERE device_id = ?2 AND chat_jid = chats.jid
				AND (media_type IS NULL OR media_type != 'call'))`,
	} {
		if _, err := r.bind(withAliases+query).exec(tx, aliases, deviceID, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}
