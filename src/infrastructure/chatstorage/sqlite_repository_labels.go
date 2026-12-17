package chatstorage

import (
	"encoding/json"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

const (
	upsertLabel sqlTemplate = `INSERT INTO labels (device_id, id, name, color, type, deleted, action) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, id) DO UPDATE SET name = excluded.name, color = excluded.color, type = excluded.type,
			deleted = excluded.deleted, action = excluded.action`
	insertChatLabel sqlTemplate = `INSERT INTO chat_labels (device_id, chat_jid, label_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`
)

func (r *SQLRepository) ReplaceLabels(deviceID string, labels []domainChatStorage.Label, chats []domainChatStorage.ChatLabel) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []sqlTemplate{"DELETE FROM chat_labels WHERE device_id = ?", "DELETE FROM labels WHERE device_id = ?"} {
		if _, err := r.bind(query).exec(tx, deviceID); err != nil {
			return err
		}
	}
	for _, label := range labels {
		if _, err := r.bind(upsertLabel).exec(tx, deviceID, label.ID, label.Name, label.Color, label.Type, label.Deleted, label.Action); err != nil {
			return err
		}
	}
	for _, chat := range chats {
		if _, err := r.bind(insertChatLabel).exec(tx, deviceID, chat.ChatJID, chat.LabelID); err != nil {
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
	if _, err := r.bind(upsertLabel).exec(tx, deviceID, label.ID, label.Name, label.Color, label.Type, label.Deleted, label.Action); err != nil {
		return err
	}
	if label.Deleted {
		if _, err := r.bind("DELETE FROM chat_labels WHERE device_id = ? AND label_id = ?").exec(tx, deviceID, label.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *SQLRepository) SetChatLabel(deviceID, chatJID, labelID string, labeled bool) error {
	query := insertChatLabel
	if !labeled {
		query = "DELETE FROM chat_labels WHERE device_id = ? AND chat_jid = ? AND label_id = ?"
	}
	_, err := r.bind(query).exec(r.db, deviceID, chatJID, labelID)
	return err
}

// ListLabels orders numeric IDs numerically.
func (r *SQLRepository) ListLabels(deviceID string) ([]domainChatStorage.Label, error) {
	rows, err := r.bind("SELECT id, name, color, type, deleted, action FROM labels WHERE device_id = ? ORDER BY length(id), id").query(r.db, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := []domainChatStorage.Label{}
	for rows.Next() {
		var label domainChatStorage.Label
		if err := rows.Scan(&label.ID, &label.Name, &label.Color, &label.Type, &label.Deleted, &label.Action); err != nil {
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
	rows, err := r.bind(`SELECT chat_jid, label_id FROM chat_labels WHERE device_id = ? AND chat_jid IN (`+
		r.jsonArrayValues()+`) ORDER BY chat_jid, length(label_id), label_id`).query(r.db, deviceID, string(jids))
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
