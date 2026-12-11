package chatstorage

import (
	"encoding/json"
	"fmt"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetCallRecords retrieves stored call records (synthetic messages with
// media_type "call") newest first, together with the unpaginated total.
func (r *SQLiteRepository) GetCallRecords(filter *domainChatStorage.CallRecordFilter) ([]*domainChatStorage.Message, int64, error) {
	if filter == nil || filter.DeviceID == "" {
		return nil, 0, fmt.Errorf("device_id is required for call record queries (data isolation)")
	}

	const callScope = " AND media_type = 'call'"
	const chatFilter = " AND chat_jid IN (SELECT value FROM json_each(?))"
	const countDeviceCalls = "SELECT COUNT(*) FROM messages WHERE device_id = ?" + callScope
	const selectDeviceCalls = selectDeviceMessages + callScope
	countQuery, query := countDeviceCalls, selectDeviceCalls
	args := []any{filter.DeviceID}
	if len(filter.ChatJIDs) > 0 {
		// Bind the alias list as one parameter, keeping the indexed chat_jid predicate.
		jids, err := json.Marshal(filter.ChatJIDs)
		if err != nil {
			return nil, 0, err
		}
		countQuery += chatFilter
		query += chatFilter
		args = append(args, string(jids))
	}

	total, err := r.getCount(countQuery, args...)
	if err != nil {
		return nil, 0, err
	}

	query += " ORDER BY timestamp DESC, id DESC, chat_jid ASC"
	if filter.Limit > 0 {
		filter.Limit = min(filter.Limit, 1000)
		query += " LIMIT ? OFFSET ?"
		args = append(args, filter.Limit, max(filter.Offset, 0))
	}

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var messages []*domainChatStorage.Message
	for rows.Next() {
		message, err := r.scanMessage(rows)
		if err != nil {
			return nil, 0, err
		}
		messages = append(messages, message)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	return messages, total, nil
}
