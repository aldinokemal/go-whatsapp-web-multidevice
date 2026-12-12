package chatstorage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

const chatwootDeviceConfigColumns = `id, device_id, device_jid, chatwoot_url, account_id, inbox_id, api_token, enabled, created_at, updated_at, webhook_secret, sign_msg, sign_delimiter, ignore_jids`

func (r *SQLiteRepository) scanChatwootDeviceConfig(scanner interface{ Scan(...any) error }) (*domainChatStorage.ChatwootDeviceConfig, error) {
	cfg := &domainChatStorage.ChatwootDeviceConfig{}
	var ignoreJids []byte
	err := scanner.Scan(
		&cfg.ID, &cfg.DeviceID, &cfg.DeviceJID, &cfg.ChatwootURL,
		&cfg.AccountID, &cfg.InboxID, &cfg.APIToken, &cfg.Enabled,
		&cfg.CreatedAt, &cfg.UpdatedAt, &cfg.WebhookSecret,
		&cfg.SignMsg, &cfg.SignDelimiter, &ignoreJids,
	)
	if err == nil && len(ignoreJids) > 0 {
		err = json.Unmarshal(ignoreJids, &cfg.IgnoreJids)
	}
	return cfg, err
}

// SaveChatwootDeviceConfig upserts a per-device Chatwoot configuration keyed by
// device_id and populates cfg.ID. Callers are responsible for canonicalizing
// and validating cfg.ChatwootURL before saving (the unique index on
// (chatwoot_url, account_id, inbox_id) assumes a canonical URL).
func (r *SQLiteRepository) SaveChatwootDeviceConfig(cfg *domainChatStorage.ChatwootDeviceConfig) error {
	if cfg == nil || strings.TrimSpace(cfg.DeviceID) == "" {
		return fmt.Errorf("chatwoot device config requires a device id")
	}

	now := time.Now()
	if cfg.CreatedAt.IsZero() {
		cfg.CreatedAt = now
	}
	cfg.UpdatedAt = now

	var ignoreJids any // NULL without a list
	if len(cfg.IgnoreJids) > 0 {
		data, err := json.Marshal(cfg.IgnoreJids)
		if err != nil {
			return err
		}
		ignoreJids = string(data)
	}

	return r.db.QueryRow(`
		INSERT INTO chatwoot_device_configs (
			device_id, device_jid, chatwoot_url, account_id, inbox_id,
			api_token, enabled, webhook_secret, sign_msg, sign_delimiter, ignore_jids, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
			device_jid = excluded.device_jid, chatwoot_url = excluded.chatwoot_url,
			account_id = excluded.account_id, inbox_id = excluded.inbox_id,
			api_token = excluded.api_token, enabled = excluded.enabled,
			webhook_secret = excluded.webhook_secret, sign_msg = excluded.sign_msg,
			sign_delimiter = excluded.sign_delimiter, ignore_jids = excluded.ignore_jids,
			updated_at = excluded.updated_at
		RETURNING id
	`, cfg.DeviceID, cfg.DeviceJID, cfg.ChatwootURL, cfg.AccountID, cfg.InboxID,
		cfg.APIToken, cfg.Enabled, cfg.WebhookSecret, cfg.SignMsg, cfg.SignDelimiter, ignoreJids,
		cfg.CreatedAt, cfg.UpdatedAt).Scan(&cfg.ID)
}

// UpdateChatwootDeviceConfigJID stamps the current WhatsApp JID onto the
// device's config row. No-op (false, nil) when the device has no config or the
// stored JID is already current.
func (r *SQLiteRepository) UpdateChatwootDeviceConfigJID(deviceID, deviceJID string) (bool, error) {
	deviceID = strings.TrimSpace(deviceID)
	deviceJID = strings.TrimSpace(deviceJID)
	if deviceID == "" || deviceJID == "" {
		return false, nil
	}
	result, err := r.db.Exec(`
		UPDATE chatwoot_device_configs
		SET device_jid = ?, updated_at = ?
		WHERE device_id = ? AND device_jid <> ?
	`, deviceJID, time.Now(), deviceID, deviceJID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *SQLiteRepository) GetChatwootDeviceConfig(deviceID string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	cfg, err := r.scanChatwootDeviceConfig(r.db.QueryRow(
		"SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE device_id = ? LIMIT 1", deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return cfg, err
}

// GetChatwootDeviceConfigByIdentifier resolves a config from either the
// user-facing device id or the WhatsApp storage JID, so the forward/link paths
// (which key on JID) and the REST/reverse paths (which key on device id) both
// resolve the same client.
//
// The two keys are resolved separately: device ids are arbitrary user-supplied
// strings, so one row's device_id can collide with another row's device_jid
// (each column is only unique on its own). A single OR query with LIMIT 1
// would then pick a query-plan-dependent winner and misroute — instead the
// collision is surfaced as an explicit error so the operator renames the
// device rather than silently sending through the wrong Chatwoot account.
func (r *SQLiteRepository) GetChatwootDeviceConfigByIdentifier(identifier string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, nil
	}

	byID, err := r.scanChatwootDeviceConfig(r.db.QueryRow(
		"SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE device_id = ? LIMIT 1", identifier))
	if err == sql.ErrNoRows {
		byID = nil
	} else if err != nil {
		return nil, err
	}

	byJID, err := r.scanChatwootDeviceConfig(r.db.QueryRow(
		"SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE device_jid <> '' AND device_jid = ? LIMIT 1", identifier))
	if err == sql.ErrNoRows {
		byJID = nil
	} else if err != nil {
		return nil, err
	}

	if byID != nil && byJID != nil && byID.ID != byJID.ID {
		return nil, fmt.Errorf("chatwoot device config identifier %q is ambiguous: matches device_id of %q and device_jid of %q; rename one device", identifier, byID.DeviceID, byJID.DeviceID)
	}
	if byID != nil {
		return byID, nil
	}
	return byJID, nil
}

// GetChatwootDeviceConfigByInbox resolves the device config bound to a Chatwoot
// (account, inbox). It returns nil when the match is ambiguous (two configs on
// different Chatwoot URLs sharing the same account+inbox) so the caller
// fails-fast instead of routing an agent reply to the wrong WhatsApp account.
func (r *SQLiteRepository) GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*domainChatStorage.ChatwootDeviceConfig, error) {
	rows, err := r.db.Query(
		"SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE account_id = ? AND inbox_id = ? LIMIT 2",
		accountID, inboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var match *domainChatStorage.ChatwootDeviceConfig
	for rows.Next() {
		cfg, err := r.scanChatwootDeviceConfig(rows)
		if err != nil {
			return nil, err
		}
		// A disabled sibling on another server can still send a webhook.
		if !cfg.Enabled || match != nil {
			return nil, nil
		}
		match = cfg
	}
	return match, rows.Err()
}

const listChatwootConfigsSQL = `SELECT ` + chatwootDeviceConfigColumns + `
 FROM chatwoot_device_configs ORDER BY device_id LIMIT ? OFFSET ?`
const countChatwootConfigsSQL = "SELECT COUNT(*) FROM chatwoot_device_configs"

func (r *SQLiteRepository) ListChatwootDeviceConfigs() ([]*domainChatStorage.ChatwootDeviceConfig, error) {
	rows, err := r.db.Query(listChatwootConfigsSQL, -1, 0)
	if err != nil {
		return nil, err
	}
	return r.scanChatwootDeviceConfigs(rows)
}

func (r *SQLiteRepository) ListChatwootDeviceConfigsPage(ctx context.Context, request pagination.Request) (page pagination.Page[*domainChatStorage.ChatwootDeviceConfig], err error) {
	// Read the total and the rows from the same SQLite snapshot.
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()

	page.Pagination = pagination.Metadata{Limit: request.Limit, Offset: request.Offset}
	if err = tx.QueryRowContext(ctx, countChatwootConfigsSQL).Scan(&page.Pagination.Total); err != nil {
		return page, err
	}
	limit := request.Limit
	if limit == 0 {
		limit = -1 // SQLite: no row limit
	}
	rows, err := tx.QueryContext(ctx, listChatwootConfigsSQL, limit, request.Offset)
	if err != nil {
		return page, err
	}
	page.Data, err = r.scanChatwootDeviceConfigs(rows)
	if err != nil {
		return page, err
	}
	return page, tx.Commit()
}

func (r *SQLiteRepository) scanChatwootDeviceConfigs(rows *sql.Rows) ([]*domainChatStorage.ChatwootDeviceConfig, error) {
	defer rows.Close()
	configs := []*domainChatStorage.ChatwootDeviceConfig{}
	for rows.Next() {
		cfg, err := r.scanChatwootDeviceConfig(rows)
		if err != nil {
			return nil, err
		}
		configs = append(configs, cfg)
	}
	return configs, rows.Err()
}

func (r *SQLiteRepository) DeleteChatwootDeviceConfig(deviceID string) error {
	if strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("device id is required")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteChatwootDeviceConfig(tx, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteChatwootDeviceConfig(tx *sql.Tx, deviceID string) error {
	if _, err := tx.Exec(`DELETE FROM chatwoot_message_links
		WHERE chatwoot_config_id = (SELECT id FROM chatwoot_device_configs WHERE device_id = ? AND id <> 0)`, deviceID); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM chatwoot_device_configs WHERE device_id = ?", deviceID)
	return err
}

func (r *SQLiteRepository) CountChatwootDeviceConfigs() (int, error) {
	var count int
	err := r.db.QueryRow(countChatwootConfigsSQL).Scan(&count)
	return count, err
}
