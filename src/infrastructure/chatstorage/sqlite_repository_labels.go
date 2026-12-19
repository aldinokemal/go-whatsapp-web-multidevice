package chatstorage

import (
	"encoding/json"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// activeChatLabel matches a chat_labels row l that is set and whose label is
// not deleted: a delayed event can still add an association to a deleted label.
const activeChatLabel = "l.labeled AND NOT EXISTS (SELECT 1 FROM labels d WHERE d.device_id = l.device_id AND d.id = l.label_id AND d.deleted)"

// The upserts skip a write older than the stored row: whatsmeow dispatches
// app state events asynchronously, so an earlier change can arrive last. An
// empty alias keeps the stored one: a failed lookup must not unlink it.
const (
	upsertLabel sqlTemplate = `INSERT INTO labels (device_id, id, name, color, type, deleted, action, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, id) DO UPDATE SET name = excluded.name, color = excluded.color, type = excluded.type,
			deleted = excluded.deleted, action = excluded.action, updated_at = excluded.updated_at
		WHERE excluded.updated_at >= labels.updated_at`
	upsertChatLabel sqlTemplate = `INSERT INTO chat_labels (device_id, chat_jid, alias_jid, label_id, labeled, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, chat_jid, label_id) DO UPDATE SET alias_jid = COALESCE(NULLIF(excluded.alias_jid, ''), chat_labels.alias_jid),
			labeled = excluded.labeled, updated_at = excluded.updated_at
		WHERE excluded.updated_at >= chat_labels.updated_at`
)

func (r *SQLRepository) ReplaceLabels(deviceID string, labels []domainChatStorage.Label, chats []domainChatStorage.ChatLabel) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Treat a timestamp-less REMOVE as absent so the timestamp guard cannot
	// keep it active. The upsert below still reserves previously unseen IDs.
	// Associations are replaced: one stored chat can merge a phone and a LID
	// association, so only the read knows whether either is still set.
	ids := make([]string, 0, len(labels))
	for _, label := range labels {
		if !label.Deleted || label.UpdatedAt != 0 {
			ids = append(ids, label.ID)
		}
	}
	idList, _ := json.Marshal(ids) // []string always encodes
	if _, err := r.bind("UPDATE labels SET deleted = ? WHERE device_id = ? AND id NOT IN ("+r.jsonArrayValues()+")").exec(tx, true, deviceID, string(idList)); err != nil {
		return err
	}
	if _, err := r.bind("DELETE FROM chat_labels WHERE device_id = ?").exec(tx, deviceID); err != nil {
		return err
	}
	for _, label := range labels {
		if _, err := r.bind(upsertLabel).exec(tx, deviceID, label.ID, label.Name, label.Color, label.Type, label.Deleted, label.Action, label.UpdatedAt); err != nil {
			return err
		}
	}
	for _, chat := range chats {
		if _, err := r.bind(upsertChatLabel).exec(tx, deviceID, chat.ChatJID, chat.AliasJID, chat.LabelID, true, chat.UpdatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *SQLRepository) UpsertLabel(deviceID string, label domainChatStorage.Label) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := r.bind(upsertLabel).exec(tx, deviceID, label.ID, label.Name, label.Color, label.Type, label.Deleted, label.Action, label.UpdatedAt)
	if err != nil {
		return err
	}
	if applied, err := result.RowsAffected(); err != nil {
		return err
	} else if label.Deleted && applied > 0 {
		if _, err := r.bind("DELETE FROM chat_labels WHERE device_id = ? AND label_id = ?").exec(tx, deviceID, label.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *SQLRepository) SetChatLabel(deviceID string, chat domainChatStorage.ChatLabel, labeled bool) error {
	_, err := r.bind(upsertChatLabel).exec(r.db, deviceID, chat.ChatJID, chat.AliasJID, chat.LabelID, labeled, chat.UpdatedAt)
	return err
}

// ListLabels orders numeric IDs numerically.
func (r *SQLRepository) ListLabels(deviceID string) ([]domainChatStorage.Label, error) {
	rows, err := r.bind("SELECT id, name, color, type, deleted, action, updated_at FROM labels WHERE device_id = ? ORDER BY length(id), id").query(r.db, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := []domainChatStorage.Label{}
	for rows.Next() {
		var label domainChatStorage.Label
		if err := rows.Scan(&label.ID, &label.Name, &label.Color, &label.Type, &label.Deleted, &label.Action, &label.UpdatedAt); err != nil {
			return nil, err
		}
		labels = append(labels, label)
	}
	return labels, rows.Err()
}

func (r *SQLRepository) ListChatLabels(deviceID string, chatJIDs []string) (map[string][]string, error) {
	labels := make(map[string][]string)
	if len(chatJIDs) == 0 {
		return labels, nil
	}
	jids, _ := json.Marshal(chatJIDs) // []string always encodes
	// Both the PN and the LID may be labeled. Return each label just once.
	rows, err := r.bind(`WITH wanted AS (`+r.jsonArrayValues()+`), matches AS (
        SELECT chat_jid, label_id FROM chat_labels l
        WHERE device_id = ? AND chat_jid IN (SELECT value FROM wanted) AND `+activeChatLabel+`
        UNION
        SELECT alias_jid, label_id FROM chat_labels l
        WHERE device_id = ? AND alias_jid <> '' AND alias_jid IN (SELECT value FROM wanted) AND `+activeChatLabel+`
    ) SELECT chat_jid, label_id FROM matches ORDER BY chat_jid, length(label_id), label_id`).query(r.db, string(jids), deviceID, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var chat, label string
		if err := rows.Scan(&chat, &label); err != nil {
			return nil, err
		}
		labels[chat] = append(labels[chat], label)
	}
	return labels, rows.Err()
}
