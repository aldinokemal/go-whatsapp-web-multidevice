package chatstorage

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// sqlExecer is the part of *sql.DB and *sql.Tx the label writes need.
type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// labelWriteTime is the time a label write is ordered by: the app state
// mutation time, or now when it has none.
func labelWriteTime(at time.Time) time.Time {
	if at.IsZero() {
		at = time.Now()
	}
	return at.UTC()
}

// storedAfter reports whether the row a query selects was written after at.
// Label writes reach storage out of order (whatsmeow dispatches the echo of
// each sent patch in its own goroutine), so a write older than the stored row
// is dropped instead of overwriting a newer one.
func storedAfter(db sqlExecer, at time.Time, query string, args ...any) (bool, error) {
	var stored time.Time
	err := db.QueryRow(query, args...).Scan(&stored)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return stored.After(at), nil
}

func validLabel(label *domainChatStorage.Label) error {
	if label == nil {
		return fmt.Errorf("label is required")
	}
	if strings.TrimSpace(label.DeviceID) == "" || strings.TrimSpace(label.ID) == "" {
		return fmt.Errorf("label requires device_id and label_id")
	}
	return nil
}

func upsertLabel(db sqlExecer, label *domainChatStorage.Label) error {
	updatedAt := labelWriteTime(label.UpdatedAt)
	_, err := db.Exec(`
		INSERT INTO labels (device_id, label_id, name, color, type, order_index, is_active, deleted, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, label_id) DO UPDATE SET
			name = excluded.name,
			color = excluded.color,
			type = excluded.type,
			order_index = excluded.order_index,
			is_active = excluded.is_active,
			deleted = excluded.deleted,
			updated_at = excluded.updated_at
	`, label.DeviceID, label.ID, label.Name, label.Color, label.Type, label.OrderIndex, label.Active, label.Deleted, updatedAt.UTC())
	return err
}

// UpsertLabel stores the current state of a label, unless the stored row is
// newer. Deleting a label also drops its chats, so an ID reused later starts
// empty.
func (r *SQLiteRepository) UpsertLabel(label *domainChatStorage.Label) error {
	if err := validLabel(label); err != nil {
		return err
	}
	row := *label
	row.UpdatedAt = labelWriteTime(label.UpdatedAt)

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()
	stale, err := storedAfter(tx, row.UpdatedAt,
		`SELECT updated_at FROM labels WHERE device_id = ? AND label_id = ?`, row.DeviceID, row.ID)
	if err != nil {
		return fmt.Errorf("failed to read label %s: %w", row.ID, err)
	}
	if stale {
		return nil
	}
	if err := upsertLabel(tx, &row); err != nil {
		return err
	}
	if row.Deleted {
		if _, err := tx.Exec(`DELETE FROM label_chats WHERE device_id = ? AND label_id = ?`, row.DeviceID, row.ID); err != nil {
			return fmt.Errorf("failed to delete chats of label %s: %w", row.ID, err)
		}
	}
	return tx.Commit()
}

func scanLabel(scanner interface{ Scan(dest ...any) error }) (*domainChatStorage.Label, error) {
	var label domainChatStorage.Label
	if err := scanner.Scan(&label.DeviceID, &label.ID, &label.Name, &label.Color, &label.Type,
		&label.OrderIndex, &label.Active, &label.Deleted, &label.UpdatedAt); err != nil {
		return nil, err
	}
	return &label, nil
}

// GetLabel returns one label of a device, or nil when it is unknown.
func (r *SQLiteRepository) GetLabel(deviceID, labelID string) (*domainChatStorage.Label, error) {
	label, err := scanLabel(r.db.QueryRow(`
		SELECT device_id, label_id, name, color, type, order_index, is_active, deleted, updated_at
		FROM labels WHERE device_id = ? AND label_id = ?
	`, deviceID, labelID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return label, err
}

// GetLabels returns every label of a device, deleted ones included.
func (r *SQLiteRepository) GetLabels(deviceID string) ([]*domainChatStorage.Label, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device_id is required for label queries")
	}
	rows, err := r.db.Query(`
		SELECT device_id, label_id, name, color, type, order_index, is_active, deleted, updated_at
		FROM labels WHERE device_id = ? ORDER BY order_index, label_id
	`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var labels []*domainChatStorage.Label
	for rows.Next() {
		label, err := scanLabel(rows)
		if err != nil {
			return nil, err
		}
		labels = append(labels, label)
	}
	return labels, rows.Err()
}

// setLabelChat stores a chat added to or removed from a label. A removal is
// kept as a row with labeled = false, so an older add that arrives later can
// be told apart from a new one and dropped. An add older than the deletion of
// its label is dropped as well.
func setLabelChat(db sqlExecer, deviceID, labelID, chatJID string, labeled bool, at time.Time) error {
	at = labelWriteTime(at)
	stale, err := storedAfter(db, at,
		`SELECT updated_at FROM label_chats WHERE device_id = ? AND label_id = ? AND chat_jid = ?`, deviceID, labelID, chatJID)
	if err != nil {
		return err
	}
	if !stale && labeled {
		stale, err = storedAfter(db, at.Add(-time.Nanosecond),
			`SELECT updated_at FROM labels WHERE device_id = ? AND label_id = ? AND deleted`, deviceID, labelID)
		if err != nil {
			return err
		}
	}
	if stale {
		return nil
	}
	_, err = db.Exec(`
		INSERT INTO label_chats (device_id, label_id, chat_jid, labeled, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(device_id, label_id, chat_jid) DO UPDATE SET
			labeled = excluded.labeled,
			updated_at = excluded.updated_at
	`, deviceID, labelID, chatJID, labeled, at)
	return err
}

// SetLabelChat adds a chat to a label, or removes it when labeled is false,
// unless the stored link or the label's deletion is newer.
func (r *SQLiteRepository) SetLabelChat(deviceID, labelID, chatJID string, labeled bool, at time.Time) error {
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(labelID) == "" || strings.TrimSpace(chatJID) == "" {
		return fmt.Errorf("label chat requires device_id, label_id, and chat_jid")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()
	if err := setLabelChat(tx, deviceID, labelID, chatJID, labeled, at); err != nil {
		return err
	}
	return tx.Commit()
}

// GetLabelChats returns every chat linked to a label of a device.
func (r *SQLiteRepository) GetLabelChats(deviceID string) ([]*domainChatStorage.LabelChat, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device_id is required for label queries")
	}
	rows, err := r.db.Query(`
		SELECT device_id, label_id, chat_jid, updated_at FROM label_chats
		WHERE device_id = ? AND labeled ORDER BY label_id, chat_jid
	`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var chats []*domainChatStorage.LabelChat
	for rows.Next() {
		var chat domainChatStorage.LabelChat
		if err := rows.Scan(&chat.DeviceID, &chat.LabelID, &chat.ChatJID, &chat.UpdatedAt); err != nil {
			return nil, err
		}
		chats = append(chats, &chat)
	}
	return chats, rows.Err()
}

// ReplaceLabels swaps every label and label link of a device in one
// transaction. Removed links, the snapshot's and those already stored, are
// kept as removals, so a delayed older add stays out after a resync. Rows of
// other devices are not touched.
func (r *SQLiteRepository) ReplaceLabels(deviceID string, labels []*domainChatStorage.Label, chats []*domainChatStorage.LabelChat) error {
	if strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("device id is required")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	// Stored removals are kept: a snapshot need not carry every removal, and
	// they still order a delayed older add after the replacement.
	if _, err := tx.Exec(`DELETE FROM label_chats WHERE device_id = ? AND labeled`, deviceID); err != nil {
		return fmt.Errorf("failed to clear label chats: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM labels WHERE device_id = ?`, deviceID); err != nil {
		return fmt.Errorf("failed to clear labels: %w", err)
	}
	// A deleted label keeps no chats, as in UpsertLabel.
	deleted := map[string]bool{}
	for _, label := range labels {
		if label == nil {
			continue
		}
		row := *label
		row.DeviceID = deviceID
		if err := validLabel(&row); err != nil {
			return err
		}
		if err := upsertLabel(tx, &row); err != nil {
			return fmt.Errorf("failed to store label %s: %w", row.ID, err)
		}
		deleted[row.ID] = row.Deleted
	}
	for _, chat := range chats {
		if chat == nil || chat.LabelID == "" || chat.ChatJID == "" || deleted[chat.LabelID] {
			continue
		}
		if err := setLabelChat(tx, deviceID, chat.LabelID, chat.ChatJID, !chat.Removed, chat.UpdatedAt); err != nil {
			return fmt.Errorf("failed to store label chat %s/%s: %w", chat.LabelID, chat.ChatJID, err)
		}
	}
	return tx.Commit()
}
