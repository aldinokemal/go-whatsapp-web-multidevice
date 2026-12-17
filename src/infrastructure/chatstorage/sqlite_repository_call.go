package chatstorage

import (
	"context"
	"encoding/json"
	"fmt"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// GetCallRecords retrieves stored call records (synthetic messages with
// media_type "call") newest first, together with the unpaginated total.
func (r *SQLRepository) GetCallRecords(filter *domainChatStorage.CallRecordFilter) ([]*domainChatStorage.Message, int64, error) {
	if filter == nil || filter.DeviceID == "" {
		return nil, 0, fmt.Errorf("device_id is required for call record queries (data isolation)")
	}

	const callScope = " AND media_type = 'call'"
	const countDeviceCalls = "SELECT COUNT(*) FROM messages WHERE device_id = ?" + callScope
	selectDeviceCalls := "SELECT " + r.messageProjection() + " FROM messages WHERE device_id = ?" + callScope
	var countQuery sqlTemplate = countDeviceCalls
	query := selectDeviceCalls
	args := []any{filter.DeviceID}
	if len(filter.ChatJIDs) > 0 {
		// Bind the alias list as one parameter, keeping the indexed chat_jid predicate.
		jids, err := json.Marshal(filter.ChatJIDs)
		if err != nil {
			return nil, 0, err
		}
		chatFilter := " AND chat_jid IN (" + r.jsonArrayValues() + ")"
		countQuery += chatFilter
		query += chatFilter
		args = append(args, string(jids))
	}

	// A call may arrive while counting. Return a page from the same snapshot.
	tx, err := r.readSnapshot(context.Background())
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var total int64
	if err := r.bind(countQuery).row(tx, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query += " ORDER BY timestamp DESC, id DESC, chat_jid ASC"
	if filter.Limit > 0 {
		filter.Limit = min(filter.Limit, 1000)
		query += " LIMIT ? OFFSET ?"
		args = append(args, filter.Limit, max(filter.Offset, 0))
	}

	rows, err := r.bind(query).query(tx, args...)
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
