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

func (r *SQLRepository) scanChatwootDeviceConfig(scanner interface{ Scan(...any) error }) (*domainChatStorage.ChatwootDeviceConfig, error) {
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
func (r *SQLRepository) SaveChatwootDeviceConfig(cfg *domainChatStorage.ChatwootDeviceConfig) error {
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

	// A message can arrive while Chatwoot provisions the inbox. Check the
	// binding again in the write so it cannot move an already linked config.
	err := r.bind(`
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
		WHERE (chatwoot_device_configs.chatwoot_url = excluded.chatwoot_url
			AND chatwoot_device_configs.account_id = excluded.account_id
			AND chatwoot_device_configs.inbox_id = excluded.inbox_id)
			OR NOT EXISTS (
				SELECT 1 FROM chatwoot_message_links WHERE chatwoot_config_id = chatwoot_device_configs.id
			)
		RETURNING id
	`).row(r.db, cfg.DeviceID, cfg.DeviceJID, cfg.ChatwootURL, cfg.AccountID, cfg.InboxID,
		cfg.APIToken, cfg.Enabled, cfg.WebhookSecret, cfg.SignMsg, cfg.SignDelimiter, ignoreJids,
		cfg.CreatedAt, cfg.UpdatedAt).Scan(&cfg.ID)
	if err == sql.ErrNoRows {
		return domainChatStorage.ErrChatwootConfigLinked
	}
	return err
}

// UpdateChatwootDeviceConfigJID stamps the current WhatsApp JID onto the
// device's config row. No-op (false, nil) when the device has no config or the
// stored JID is already current.
func (r *SQLRepository) UpdateChatwootDeviceConfigJID(deviceID, deviceJID string) (bool, error) {
	deviceJID = strings.TrimSpace(deviceJID)
	if strings.TrimSpace(deviceID) == "" || deviceJID == "" {
		return false, nil
	}
	result, err := r.bind(`
		UPDATE chatwoot_device_configs
		SET device_jid = ?, updated_at = ?
		WHERE device_id = ? AND device_jid <> ?
	`).exec(r.db, deviceJID, time.Now(), deviceID, deviceJID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *SQLRepository) GetChatwootDeviceConfig(deviceID string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	cfg, err := r.scanChatwootDeviceConfig(r.bind("SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE device_id = ? LIMIT 1").row(r.db, deviceID))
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
// One row's device_id can collide with another's device_jid. Read up to
// two matching rows in one snapshot so both keys resolve consistently.
func (r *SQLRepository) GetChatwootDeviceConfigByIdentifier(identifier string) (*domainChatStorage.ChatwootDeviceConfig, error) {
	if strings.TrimSpace(identifier) == "" {
		return nil, nil
	}

	rows, err := r.bind("SELECT "+chatwootDeviceConfigColumns+`
		FROM chatwoot_device_configs
		WHERE device_id = ? OR (device_jid <> '' AND device_jid = ?) LIMIT 2`).query(r.db, identifier, identifier)
	if err != nil {
		return nil, err
	}
	configs, err := r.scanChatwootDeviceConfigs(rows)
	if err != nil || len(configs) == 0 {
		return nil, err
	}
	if len(configs) > 1 {
		byID, byJID := configs[0], configs[1]
		if byID.DeviceID != identifier {
			byID, byJID = byJID, byID
		}
		return nil, fmt.Errorf("chatwoot device config identifier %q is ambiguous: matches device_id of %q and device_jid of %q; rename one device", identifier, byID.DeviceID, byJID.DeviceID)
	}
	return configs[0], nil
}

// GetChatwootDeviceConfigByInbox resolves the device config bound to a Chatwoot
// (account, inbox). It returns nil when the match is ambiguous (two configs on
// different Chatwoot URLs sharing the same account+inbox) so the caller
// fails-fast instead of routing an agent reply to the wrong WhatsApp account.
func (r *SQLRepository) GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*domainChatStorage.ChatwootDeviceConfig, error) {
	rows, err := r.bind("SELECT "+chatwootDeviceConfigColumns+" FROM chatwoot_device_configs WHERE account_id = ? AND inbox_id = ? LIMIT 2").query(r.db,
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

const listChatwootConfigsSQL = "SELECT " + chatwootDeviceConfigColumns + " FROM chatwoot_device_configs ORDER BY device_id"
const countChatwootConfigsSQL = "SELECT COUNT(*) FROM chatwoot_device_configs"

func (r *SQLRepository) ListChatwootDeviceConfigs() ([]*domainChatStorage.ChatwootDeviceConfig, error) {
	rows, err := r.db.Query(listChatwootConfigsSQL)
	if err != nil {
		return nil, err
	}
	return r.scanChatwootDeviceConfigs(rows)
}

func (r *SQLRepository) ListChatwootDeviceConfigsPage(ctx context.Context, request pagination.Request) (page pagination.Page[*domainChatStorage.ChatwootDeviceConfig], err error) {
	tx, err := r.readSnapshot(ctx)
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
		limit = page.Pagination.Total
	}
	rows, err := r.bind(listChatwootConfigsSQL+" LIMIT ? OFFSET ?").queryContext(ctx, tx, limit, request.Offset)
	if err != nil {
		return page, err
	}
	page.Data, err = r.scanChatwootDeviceConfigs(rows)
	if err != nil {
		return page, err
	}
	return page, tx.Commit()
}

func (r *SQLRepository) scanChatwootDeviceConfigs(rows *sql.Rows) ([]*domainChatStorage.ChatwootDeviceConfig, error) {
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

func (r *SQLRepository) DeleteChatwootDeviceConfig(deviceID string) error {
	if strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("device id is required")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := r.deleteChatwootDeviceConfig(tx, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLRepository) deleteChatwootDeviceConfig(tx *sql.Tx, deviceID string) error {
	// Capture the exact owner generation in the delete. A concurrent rebind
	// of this alias must never cause another configuration's links to be lost.
	var id int64
	err := r.bind("DELETE FROM chatwoot_device_configs WHERE device_id = ? RETURNING id").row(tx, deviceID).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil || id == 0 {
		return err
	}
	_, err = r.bind("DELETE FROM chatwoot_message_links WHERE chatwoot_config_id = ?").exec(tx, id)
	return err
}

func (r *SQLRepository) CountChatwootDeviceConfigs() (int, error) {
	var count int
	err := r.db.QueryRow(countChatwootConfigsSQL).Scan(&count)
	return count, err
}
