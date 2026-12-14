package chatstorage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// UpsertChatwootMessageLink records the stable mapping between a WhatsApp
// message and the Chatwoot row created for it.
func (r *SQLRepository) UpsertChatwootMessageLink(link *domainChatStorage.ChatwootMessageLink) error {
	if link == nil {
		return fmt.Errorf("chatwoot message link is required")
	}
	if strings.TrimSpace(link.DeviceID) == "" {
		return fmt.Errorf("device_id is required for chatwoot message link")
	}
	if strings.TrimSpace(link.WhatsAppMessageID) == "" {
		return fmt.Errorf("wa_message_id is required for chatwoot message link")
	}

	now := time.Now()
	if link.CreatedAt.IsZero() {
		link.CreatedAt = now
	}
	link.UpdatedAt = now

	_, err := r.bind(`
		INSERT INTO chatwoot_message_links (
			device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id, chatwoot_contact_inbox_source_id,
			source_id, direction, is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, wa_message_id) DO UPDATE SET
			wa_chat_jid = excluded.wa_chat_jid,
			chatwoot_message_id = excluded.chatwoot_message_id,
			chatwoot_conversation_id = excluded.chatwoot_conversation_id,
			chatwoot_inbox_id = excluded.chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id = excluded.chatwoot_contact_inbox_source_id,
			source_id = excluded.source_id, direction = excluded.direction,
			is_read = excluded.is_read, updated_at = excluded.updated_at,
			chatwoot_config_id = excluded.chatwoot_config_id,
			chatwoot_account_id = excluded.chatwoot_account_id
	`).exec(r.db, link.DeviceID, link.WhatsAppMessageID, link.WhatsAppChatJID,
		link.ChatwootMessageID, link.ChatwootConversationID, link.ChatwootInboxID,
		link.ChatwootContactInboxSourceID, link.SourceID, link.Direction,
		link.IsRead, link.CreatedAt, link.UpdatedAt, link.ChatwootConfigID, link.ChatwootAccountID)
	return err
}

func (r *SQLRepository) GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*domainChatStorage.ChatwootMessageLink, error) {
	const query = `
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE device_id = ? AND wa_message_id = ?
		LIMIT 1
	`

	link, err := r.scanChatwootMessageLink(r.bind(query).row(r.db, deviceID, waMessageID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return link, err
}

func (r *SQLRepository) ListChatwootMessageLinksByChatwootID(deviceID string, chatwootMessageID int) ([]*domainChatStorage.ChatwootMessageLink, error) {
	// Keep SQLite's insertion order on ties. PostgreSQL's physical tuple
	// addresses can change on update, so use the stable per-device key.
	var tieBreaker sqlTemplate = "rowid"
	if r.postgres {
		tieBreaker = "wa_message_id"
	}
	rows, err := r.bind(`
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE device_id = ? AND chatwoot_message_id = ?
		ORDER BY created_at, `+tieBreaker).query(r.db, deviceID, chatwootMessageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	links := []*domainChatStorage.ChatwootMessageLink{}
	for rows.Next() {
		link, err := r.scanChatwootMessageLink(rows)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

// GetChatwootMessageLinkForReply applies the whole scope before LIMIT 1, so a
// link from another config, account, inbox or conversation is never picked.
// Several links (one per attachment) resolve to the first one delivered.
func (r *SQLRepository) GetChatwootMessageLinkForReply(filter domainChatStorage.ChatwootReplyLinkFilter) (*domainChatStorage.ChatwootMessageLink, error) {
	// Account 0 marks a legacy row: it never matches as an account id.
	if filter.ChatwootAccountID <= 0 {
		return nil, nil
	}
	legacyZero := 0
	if filter.AllowLegacyAccountZero && filter.ChatwootConfigID == 0 {
		legacyZero = 1
	}
	const query = `
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE device_id = ? AND chatwoot_message_id = ? AND chatwoot_conversation_id = ?
			AND chatwoot_inbox_id = ? AND chatwoot_config_id = ?
			AND (chatwoot_account_id = ? OR (? = 1 AND chatwoot_account_id = 0))
		ORDER BY chatwoot_account_id = 0, created_at, wa_message_id
		LIMIT 1
	`

	link, err := r.scanChatwootMessageLink(r.bind(query).row(r.db,
		filter.DeviceID, filter.ChatwootMessageID, filter.ChatwootConversationID,
		filter.ChatwootInboxID, filter.ChatwootConfigID, filter.ChatwootAccountID, legacyZero))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return link, err
}

// chatwootLinkLookupBeforeSelect runs inside the conversation-link transaction
// after the configuration count and before the final select. Production leaves
// it nil. Tests use it to insert another configuration on the same connection
// so the recount below observes it.
var chatwootLinkLookupBeforeSelect func(tx *sql.Tx)

func (r *SQLRepository) GetLatestChatwootMessageLinkByConversation(conversationID, accountID int, allowLegacyZero bool, configID int64) (*domainChatStorage.ChatwootMessageLink, error) {
	// Count and select must see the same set of matching configurations.
	tx, err := r.readSnapshot(context.Background())
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return r.latestChatwootMessageLinkTx(tx, conversationID, accountID, allowLegacyZero, configID)
}

func (r *SQLRepository) latestChatwootMessageLinkTx(tx *sql.Tx, conversationID, accountID int, allowLegacyZero bool, configID int64) (*domainChatStorage.ChatwootMessageLink, error) {
	// The legacy-zero wildcard is gated on allowLegacyZero (true only in legacy
	// single-account mode). The `? = 1` guard keeps this a single query: when the
	// flag is 0 the OR branch is never satisfied and the match is exact-account.
	// A non-zero configID pins one chatwoot_device_configs row. That row is the
	// server identity (URL + account + inbox): numeric account and conversation
	// ids are reused across Chatwoot servers. configID 0 is the shared webhook,
	// which has no server of its own — it may return a row only when every
	// non-zero config id in the match set is the same one. Legacy config-id 0
	// rows do not count as a second server, and they lose to a real config.
	legacyZero := 0
	if allowLegacyZero {
		legacyZero = 1
	}
	requireConfig := false
	if configID == 0 {
		configs, err := r.countDistinctChatwootConfigs(tx, conversationID, accountID, legacyZero)
		if err != nil {
			return nil, err
		}
		// A test hook inserts on this same transaction. Recount so a second
		// configuration that is now visible suppresses the row.
		if chatwootLinkLookupBeforeSelect != nil {
			chatwootLinkLookupBeforeSelect(tx)
			configs, err = r.countDistinctChatwootConfigs(tx, conversationID, accountID, legacyZero)
			if err != nil {
				return nil, err
			}
		}
		if configs > 1 {
			return nil, nil
		}
		requireConfig = configs == 1
	}
	const query = `
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE chatwoot_conversation_id = ?1 AND (chatwoot_account_id = ?2 OR (?3 = 1 AND chatwoot_account_id = 0))
			AND (chatwoot_config_id = ?4 OR ?4 = 0)
			AND (NOT ?5 OR chatwoot_config_id != 0)
		ORDER BY updated_at DESC, created_at DESC, wa_message_id DESC, device_id
		LIMIT 1
	`
	link, err := r.scanChatwootMessageLink(r.bind(query).row(tx, conversationID, accountID, legacyZero, configID, requireConfig))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return link, err
}

func (r *SQLRepository) countDistinctChatwootConfigs(tx *sql.Tx, conversationID, accountID, legacyZero int) (int, error) {
	var configs int
	err := r.bind(`
		SELECT COUNT(DISTINCT chatwoot_config_id) FROM chatwoot_message_links
		WHERE chatwoot_conversation_id = ? AND (chatwoot_account_id = ? OR (? = 1 AND chatwoot_account_id = 0))
			AND chatwoot_config_id != 0
	`).row(tx, conversationID, accountID, legacyZero).Scan(&configs)
	return configs, err
}

// BackfillChatwootMessageLinkAccount stamps accountID onto links whose account id
// is still 0 (pre-migration legacy links), returning the number of rows updated.
// Idempotent: rows already carrying a non-zero account id are left untouched.
func (r *SQLRepository) BackfillChatwootMessageLinkAccount(accountID int) (int64, error) {
	if accountID == 0 {
		return 0, nil
	}
	res, err := r.bind(`UPDATE chatwoot_message_links SET chatwoot_account_id = ? WHERE chatwoot_account_id = 0`).exec(r.db, accountID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *SQLRepository) GetLatestUnreadChatwootMessageLinkByChat(deviceID, waChatJID string) (*domainChatStorage.ChatwootMessageLink, error) {
	const query = `
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE device_id = ? AND wa_chat_jid = ? AND direction = 'incoming' AND is_read = FALSE
		ORDER BY updated_at DESC, created_at DESC, wa_message_id DESC
		LIMIT 1
	`

	link, err := r.scanChatwootMessageLink(r.bind(query).row(r.db, deviceID, waChatJID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return link, err
}

// GetLatestOutgoingChatwootMessageLinkByChat finds a delivered Chatwoot reply.
func (r *SQLRepository) GetLatestOutgoingChatwootMessageLinkByChat(deviceID, waChatJID string, configID int64, accountID, inboxID int) (*domainChatStorage.ChatwootMessageLink, error) {
	// WAID: identifies messages mirrored or imported from WhatsApp, not
	// Chatwoot-originated sends. The outbound webhook rejects those echoes.
	const query = `
		SELECT device_id, wa_message_id, wa_chat_jid, chatwoot_message_id,
			chatwoot_conversation_id, chatwoot_inbox_id,
			chatwoot_contact_inbox_source_id, source_id, direction,
			is_read, created_at, updated_at, chatwoot_config_id, chatwoot_account_id
		FROM chatwoot_message_links
		WHERE device_id = ? AND wa_chat_jid = ? AND direction = 'outgoing'
			AND chatwoot_config_id = ? AND chatwoot_account_id = ? AND chatwoot_inbox_id = ?
			AND chatwoot_message_id > 0 AND chatwoot_conversation_id > 0
			AND substr(source_id, 1, 5) <> 'WAID:'
		ORDER BY created_at DESC, wa_message_id DESC
		LIMIT 1
	`
	link, err := r.scanChatwootMessageLink(r.bind(query).row(r.db, deviceID, waChatJID, configID, accountID, inboxID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return link, err
}

func (r *SQLRepository) scanChatwootMessageLink(scanner interface{ Scan(...any) error }) (*domainChatStorage.ChatwootMessageLink, error) {
	link := &domainChatStorage.ChatwootMessageLink{}
	err := scanner.Scan(
		&link.DeviceID, &link.WhatsAppMessageID, &link.WhatsAppChatJID,
		&link.ChatwootMessageID, &link.ChatwootConversationID, &link.ChatwootInboxID,
		&link.ChatwootContactInboxSourceID, &link.SourceID, &link.Direction,
		&link.IsRead, &link.CreatedAt, &link.UpdatedAt,
		&link.ChatwootConfigID, &link.ChatwootAccountID,
	)
	return link, err
}

// CountChatwootMessageLinksByConfig reports how many message links are bound to
// a given chatwoot_device_configs row. Used to guard against silently
// repointing historical conversations when a config's routing identity changes.
func (r *SQLRepository) CountChatwootMessageLinksByConfig(configID int64) (int, error) {
	var count int
	err := r.bind("SELECT COUNT(*) FROM chatwoot_message_links WHERE chatwoot_config_id = ?").row(r.db, configID).Scan(&count)
	return count, err
}
