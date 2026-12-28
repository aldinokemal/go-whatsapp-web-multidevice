package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
)

// MarkDevicePurge records the verified account before its session is removed
// from the separate WhatsApp store. A stale slot must not authorize cleanup.
func (r *SQLRepository) MarkDevicePurge(ctx context.Context, id string, createdAt time.Time, account string) error {
	if id == "" || createdAt.IsZero() || strings.TrimSpace(account) == "" {
		return fmt.Errorf("device id, creation time and account are required")
	}
	const query = `UPDATE devices SET purge_account = jid
		WHERE device_id = ? AND created_at = ? AND jid = ? RETURNING device_id`
	return r.bind(query).rowContext(ctx, r.db, id, formatMessageTime(createdAt), account).Scan(&id)
}

// PurgeDeviceData removes the slot, its schedules, blasts and Chatwoot config, and
// any unshared chat partitions in a single transaction.
func (r *SQLRepository) PurgeDeviceData(deviceID string, partitions ...string) error {
	if strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("device id is required")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// SQLite serializes writers at the first delete. On PostgreSQL, block
	// registry writes, including sibling purges, until the last-slot check
	// and partition cleanup commit. Normal device reads remain available.
	if r.postgres {
		if _, err := tx.Exec("LOCK TABLE devices IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock device registry: %w", err)
		}
	}
	if err := r.deleteChatwootDeviceConfig(tx, deviceID); err != nil {
		return err
	}
	if _, err := r.bind("DELETE FROM scheduled_sends WHERE device_id = ?").exec(tx, deviceID); err != nil {
		return fmt.Errorf("delete scheduled sends: %w", err)
	}
	// PostgreSQL cascades from the parent. Some callers open SQLite
	// without foreign key enforcement, so explicitly delete children there.
	if !r.postgres {
		if _, err := tx.Exec("DELETE FROM blast_recipients WHERE blast_id IN (SELECT id FROM blasts WHERE device_id = ?)", deviceID); err != nil {
			return fmt.Errorf("delete blast recipients: %w", err)
		}
	}
	// A new job can reuse the same slot and idempotency key. Keep the exact
	// upload generation deleted by this transaction until commit succeeds.
	rows, err := r.bind("DELETE FROM blasts WHERE device_id = ? RETURNING id, asset_json").query(tx, deviceID)
	if err != nil {
		return fmt.Errorf("delete blasts: %w", err)
	}
	defer rows.Close()
	assets := make(map[string]string)
	for rows.Next() {
		var id, asset string
		if err := rows.Scan(&id, &asset); err != nil {
			return err
		}
		if asset != "" {
			assets[id] = asset
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, key := range partitions {
		// A legacy slot skipped during startup can still share the account.
		var shared bool
		if err := r.bind(`SELECT EXISTS (
			SELECT 1 FROM devices WHERE device_id <> ? AND (device_id = ? OR TRIM(jid) = ?)
		)`).row(tx, deviceID, key, key).Scan(&shared); err != nil {
			return fmt.Errorf("check shared chat partition: %w", err)
		}
		if shared {
			continue
		}
		// Cooldowns are account deadlines. Even the last slot can be re-paired
		// before expiry. RecoverBlasts prunes expired deadlines at startup.
		for _, query := range []sqlTemplate{
			"DELETE FROM send_pacing_slots WHERE account = ?",
			"DELETE FROM message_reactions WHERE device_id = ?",
			"DELETE FROM message_edits WHERE device_id = ?",
			"DELETE FROM chatwoot_message_links WHERE device_id = ?",
			"DELETE FROM chatwoot_forward_queue WHERE device_id = ?",
			"DELETE FROM poll_definitions WHERE device_id = ?",
			"DELETE FROM chat_labels WHERE device_id = ?",
			"DELETE FROM labels WHERE device_id = ?",
			"DELETE FROM messages WHERE device_id = ?",
			"DELETE FROM chats WHERE device_id = ?",
		} {
			if _, err := r.bind(query).exec(tx, key); err != nil {
				return fmt.Errorf("purge device data (%s): %w", query, err)
			}
		}
	}
	if _, err := r.bind("DELETE FROM devices WHERE device_id = ?").exec(tx, deviceID); err != nil {
		return fmt.Errorf("delete device record: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if r.removeBlastAsset != nil {
		for id, asset := range assets {
			r.removeBlastAsset(id, asset)
		}
	}
	return nil
}

func devicePairingTime(record *domainChatStorage.DeviceRecord) any {
	if record.PairedAt.IsZero() {
		return nil
	}
	return formatMessageTime(record.PairedAt)
}

// SaveDeviceRecord registers sessions discovered during startup reconciliation.
// Callbacks must use UpdateDeviceSession so they cannot recreate a purged slot.
func (r *SQLRepository) SaveDeviceRecord(record *domainChatStorage.DeviceRecord) error {
	if record == nil || strings.TrimSpace(record.DeviceID) == "" {
		return fmt.Errorf("device record with id is required")
	}

	now := time.Now()
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}
	record.UpdatedAt = now

	_, err := r.bind(`
		INSERT INTO devices (device_id, display_name, jid, ad_jid, created_at, updated_at, last_paired_jid, paired_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
			display_name = excluded.display_name, jid = excluded.jid,
			purge_account = CASE WHEN devices.jid = excluded.jid THEN devices.purge_account ELSE '' END,
			ad_jid = excluded.ad_jid, updated_at = excluded.updated_at,
			last_paired_jid = excluded.last_paired_jid, paired_at = excluded.paired_at
	`).exec(r.db, record.DeviceID, record.DisplayName, record.JID, record.ADJID, formatMessageTime(record.CreatedAt),
		formatMessageTime(record.UpdatedAt), record.LastPairedJID, devicePairingTime(record))
	return err
}

func (r *SQLRepository) UpdateDeviceSession(record *domainChatStorage.DeviceRecord) (bool, error) {
	if record == nil || record.DeviceID == "" || record.CreatedAt.IsZero() {
		return false, fmt.Errorf("device id and creation time are required")
	}
	result, err := r.bind(`UPDATE devices SET display_name=?, jid=?, ad_jid=?, updated_at=?, last_paired_jid=?, paired_at=?,
		purge_account = CASE WHEN jid = ?2 THEN purge_account ELSE '' END
		WHERE device_id=? AND created_at=?`).exec(r.db, record.DisplayName, record.JID, record.ADJID,
		formatMessageTime(time.Now()), record.LastPairedJID, devicePairingTime(record), record.DeviceID, formatMessageTime(record.CreatedAt))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// ListDeviceRecords returns all registered devices.
func (r *SQLRepository) ListDeviceRecords() ([]*domainChatStorage.DeviceRecord, error) {
	rows, err := r.bind(`
		SELECT device_id, api_key_hash IS NOT NULL, purge_account, display_name, jid, COALESCE(ad_jid, ''), last_paired_jid,
			COALESCE(paired_at, created_at), created_at, ` + r.timeProjection("updated_at") + `
		FROM devices
		ORDER BY created_at ASC, device_id
	`).query(r.db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []*domainChatStorage.DeviceRecord
	for rows.Next() {
		var rec domainChatStorage.DeviceRecord
		if err := rows.Scan(&rec.DeviceID, &rec.HasAPIKey, &rec.PurgeAccount, &rec.DisplayName, &rec.JID, &rec.ADJID, &rec.LastPairedJID,
			scanTime(&rec.PairedAt), scanTime(&rec.CreatedAt), scanTime(&rec.UpdatedAt)); err != nil {
			return nil, err
		}
		if rec.CreatedAt.IsZero() {
			return nil, fmt.Errorf("device %s has no valid creation time", rec.DeviceID)
		}
		records = append(records, &rec)
	}

	return records, rows.Err()
}

// GetDeviceRecordByJID fetches a device registration by WhatsApp JID. A full AD JID
// (number:NN@s.whatsapp.net) resolves the exact slot. A bare-number JID resolves only
// while it is unambiguous: when several slots share the number (sibling companions,
// issue #760) it returns nil so callers fall back to their global defaults instead of
// acting on an arbitrary sibling's record (e.g. webhook routing).
func (r *SQLRepository) GetDeviceRecordByJID(jid string) (*domainChatStorage.DeviceRecord, error) {
	if strings.TrimSpace(jid) == "" {
		return nil, fmt.Errorf("jid is required")
	}

	rows, err := r.bind(`
		SELECT device_id, display_name, jid, COALESCE(ad_jid, ''), last_paired_jid, COALESCE(paired_at, created_at),
			webhook_url, COALESCE(webhook_secret, ''), COALESCE(webhook_events, ''), COALESCE(webhook_insecure_skip_verify, FALSE), COALESCE(webhook_headers, ''), created_at, `+r.timeProjection("updated_at")+`
		FROM devices
		WHERE jid = ? OR ad_jid = ?
		LIMIT 2
	`).query(r.db, jid, jid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []*domainChatStorage.DeviceRecord
	for rows.Next() {
		rec := &domainChatStorage.DeviceRecord{}
		var headers string
		if err := rows.Scan(
			&rec.DeviceID,
			&rec.DisplayName,
			&rec.JID,
			&rec.ADJID,
			&rec.LastPairedJID,
			scanTime(&rec.PairedAt),
			&rec.WebhookURL,
			&rec.WebhookSecret,
			&rec.WebhookEvents,
			&rec.WebhookInsecureSkipVerify,
			&headers,
			scanTime(&rec.CreatedAt),
			scanTime(&rec.UpdatedAt),
		); err != nil {
			return nil, err
		}
		if rec.WebhookHeaders, err = decodeWebhookHeaders(headers); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	switch len(records) {
	case 0:
		return nil, nil
	case 1:
		return records[0], nil
	default:
		logrus.Warnf("[CHATSTORAGE] %s matches multiple device slots; ignoring device-specific record (use the full AD JID or device id to disambiguate)", jid)
		return nil, nil
	}
}

// CreateDeviceRecord inserts the slot before it becomes available for pairing.
// Unlike saving session metadata, creation must never overwrite an existing slot.
func (r *SQLRepository) CreateDeviceRecord(ctx context.Context, id string, createdAt time.Time, webhook *domainChatStorage.DeviceWebhookConfig, proxyURL string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("device id is required")
	}
	if webhook == nil {
		webhook = &domainChatStorage.DeviceWebhookConfig{}
	}
	headers, err := encodeWebhookHeaders(webhook.WebhookHeaders)
	if err != nil {
		return err
	}
	stamp := formatMessageTime(createdAt)
	result, err := r.bind(`
		INSERT INTO devices (device_id, display_name, jid, created_at, updated_at, proxy_url,
			webhook_url, webhook_secret, webhook_events, webhook_insecure_skip_verify, webhook_headers)
		VALUES (?, '', '', ?, ?, ?, NULLIF(?, ''), ?, ?, ?, COALESCE(?, ''))
		ON CONFLICT(device_id) DO NOTHING`).execContext(ctx, r.db,
		id, stamp, stamp, proxyURL, webhook.WebhookURL, webhook.WebhookSecret,
		webhook.WebhookEvents, webhook.WebhookInsecureSkipVerify, headers)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domainChatStorage.ErrDeviceAlreadyExists
	}
	return nil
}

func encodeWebhookHeaders(headers map[string]string) (*string, error) {
	if headers == nil {
		return nil, nil
	}
	if len(headers) == 0 {
		return new(string), nil
	}
	encoded, err := json.Marshal(headers)
	if err != nil {
		return nil, err
	}
	return new(string(encoded)), nil
}

// PatchDeviceWebhookConfig merges against the stored row atomically. Never carry
// credentials across destinations, even when two dashboards edit the same slot.
func (r *SQLRepository) PatchDeviceWebhookConfig(ctx context.Context, deviceID string, patch domainChatStorage.DeviceWebhookPatch) (*domainChatStorage.DeviceWebhookConfig, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device id is required")
	}
	headers, err := encodeWebhookHeaders(patch.WebhookHeaders)
	if err != nil {
		return nil, err
	}
	const query = `
		UPDATE devices SET
			webhook_url = NULLIF(COALESCE(?1, webhook_url), ''),
			webhook_secret = COALESCE(?2, CASE WHEN ?1 IS NULL OR ?1 = webhook_url THEN webhook_secret END, ''),
			webhook_headers = COALESCE(?3, CASE WHEN ?1 IS NULL OR ?1 = webhook_url THEN webhook_headers END, ''),
			webhook_events = COALESCE(?4, webhook_events),
			webhook_insecure_skip_verify = COALESCE(?5, webhook_insecure_skip_verify),
			updated_at = ?6
		WHERE device_id = ?7 RETURNING webhook_url, COALESCE(webhook_secret, ''), COALESCE(webhook_events, ''),
			COALESCE(webhook_insecure_skip_verify, FALSE), COALESCE(webhook_headers, '')`
	return scanWebhookConfig(r.bind(query).rowContext(ctx, r.db,
		patch.WebhookURL, patch.WebhookSecret, headers, patch.WebhookEvents, patch.WebhookInsecureSkipVerify, time.Now(), deviceID))
}

func (r *SQLRepository) GetDeviceWebhookConfig(ctx context.Context, deviceID string) (*domainChatStorage.DeviceWebhookConfig, error) {
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("device id is required")
	}
	const query = `SELECT webhook_url, COALESCE(webhook_secret, ''), COALESCE(webhook_events, ''),
			COALESCE(webhook_insecure_skip_verify, FALSE), COALESCE(webhook_headers, '')
		FROM devices WHERE device_id = ?`
	config, err := scanWebhookConfig(r.bind(query).rowContext(ctx, r.db, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return config, err
}

func scanWebhookConfig(row *sql.Row) (*domainChatStorage.DeviceWebhookConfig, error) {
	var config domainChatStorage.DeviceWebhookConfig
	var headers string
	if err := row.Scan(&config.WebhookURL, &config.WebhookSecret, &config.WebhookEvents, &config.WebhookInsecureSkipVerify, &headers); err != nil {
		return nil, err
	}
	var err error
	config.WebhookHeaders, err = decodeWebhookHeaders(headers)
	if err != nil {
		return nil, err
	}
	return &config, nil
}

// decodeWebhookHeaders reads the JSON object stored in devices.webhook_headers.
func decodeWebhookHeaders(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var headers map[string]string
	if err := json.Unmarshal([]byte(raw), &headers); err != nil {
		return nil, fmt.Errorf("decode device webhook headers: %w", err)
	}
	return headers, nil
}

// SetDeviceProxyURL stores the device's outbound proxy; empty clears it.
func (r *SQLRepository) SetDeviceProxyURL(deviceID, proxyURL string) error {
	if strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("device id is required")
	}
	result, err := r.bind(`UPDATE devices SET proxy_url = ?, updated_at = ? WHERE device_id = ?`).exec(r.db, proxyURL, time.Now(), deviceID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetDeviceProxyURL returns the device's own proxy, or "" when it has none or
// the device is not registered.
func (r *SQLRepository) GetDeviceProxyURL(deviceID string) (string, error) {
	if strings.TrimSpace(deviceID) == "" {
		return "", fmt.Errorf("device id is required")
	}
	var proxyURL string
	err := r.bind(`SELECT COALESCE(proxy_url, '') FROM devices WHERE device_id = ? LIMIT 1`).row(r.db, deviceID).Scan(&proxyURL)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return proxyURL, err
}
