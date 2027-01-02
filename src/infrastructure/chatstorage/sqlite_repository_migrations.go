package chatstorage

import (
	"fmt"

	"github.com/sirupsen/logrus"
)

// _____________________________________________________________________________________________________________________

// initializeSchema creates or migrates the database schema
func (r *SQLRepository) InitializeSchema() error {
	if r.postgres {
		return r.initializePostgres()
	}

	// Get current schema version
	version, err := r.getSchemaVersion()
	if err != nil {
		return err
	}

	migrations := r.getMigrations()
	for i := version; i < len(migrations); i++ {
		if version > 0 {
			logrus.Infof("[CHATSTORAGE] Upgrading schema to version %d of %d", i+1, len(migrations))
		}
		if err := r.runMigration(migrations[i], i+1); err != nil {
			return fmt.Errorf("failed to run migration %d: %w", i+1, err)
		}
	}

	// A rollback to a pre-Blast binary can add slots using driver-native
	// timestamps without changing schema_info. Repair only those rows before
	// loading the registry so UpdateDeviceSession can match the exact generation.
	if version >= 64 {
		var legacy bool
		if err := r.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM devices
			WHERE created_at NOT GLOB '????-??-?? ??:??:??*+00:00')`).Scan(&legacy); err != nil || !legacy {
			return err
		}
		tx, err := r.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		// Reserve the SQLite writer without changing rows. Concurrent initializers
		// must not both read a legacy value and try to upgrade stale WAL snapshots.
		if _, err := tx.Exec("UPDATE devices SET created_at = created_at WHERE 0"); err != nil {
			return err
		}
		if err := normalizeTimestamps(tx, updateDeviceCreationTime); err != nil {
			return fmt.Errorf("normalize device creation times: %w", err)
		}
		return tx.Commit()
	}
	return nil
}

// getSchemaVersion returns the current schema version
func (r *SQLRepository) getSchemaVersion() (int, error) {
	// Create schema_info table if it doesn't exist
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_info (
			version INTEGER PRIMARY KEY,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return 0, err
	}

	// Get current version
	var version int
	err = r.db.QueryRow("SELECT COALESCE(MAX(version), 0) FROM schema_info").Scan(&version)
	if err != nil {
		return 0, err
	}

	return version, nil
}

// runMigration executes a migration
func (r *SQLRepository) runMigration(migration string, version int) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Claim the version before reading any rows or schema. SQLite obtains the
	// write lock here; concurrent upgraders then skip already committed work.
	// A failed migration rolls back its marker along with its changes.
	result, err := tx.Exec(`INSERT INTO schema_info (version)
		SELECT ? WHERE NOT EXISTS (SELECT 1 FROM schema_info WHERE version = ?)`, version, version)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 0 {
		return err
	}

	if migration == updateMessageTimestamp || migration == updateDeviceCreationTime {
		err = normalizeTimestamps(tx, migration)
	} else {
		_, err = tx.Exec(migration)
	}
	if err != nil {
		return err
	}

	return tx.Commit()
}

// getMigrations returns the append-only SQLite migration history.
func (r *SQLRepository) getMigrations() []string {
	return []string{
		// Migration 1: Create chats table
		`CREATE TABLE IF NOT EXISTS chats (
			jid VARCHAR(255) NOT NULL,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			name VARCHAR(255) NOT NULL,
			last_message_time TIMESTAMP NOT NULL,
			ephemeral_expiration INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (jid, device_id)
		)`,

		// Migration 2: Create messages table
		`CREATE TABLE IF NOT EXISTS messages (
			id VARCHAR(255) NOT NULL,
			chat_jid VARCHAR(255) NOT NULL,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			sender VARCHAR(255) NOT NULL,
			content TEXT,
			timestamp TIMESTAMP NOT NULL,
			is_from_me BOOLEAN DEFAULT FALSE,
			media_type VARCHAR(50),
			filename VARCHAR(255),
			url TEXT,
			media_key BLOB,
			file_sha256 BLOB,
			file_enc_sha256 BLOB,
			file_length INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (id, chat_jid, device_id)
		)`,

		// Migration 3: Create devices table
		`CREATE TABLE IF NOT EXISTS devices (
			device_id VARCHAR(255) PRIMARY KEY,
			display_name VARCHAR(255) DEFAULT '',
			jid VARCHAR(255) DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,

		// Migration 4: Create indexes for messages
		`CREATE INDEX IF NOT EXISTS idx_messages_chat_jid ON messages(chat_jid)`,

		// Migration 5
		`CREATE INDEX IF NOT EXISTS idx_messages_device ON messages(device_id)`,

		// Migration 6
		`CREATE INDEX IF NOT EXISTS idx_messages_timestamp ON messages(timestamp)`,

		// Migration 7
		`CREATE INDEX IF NOT EXISTS idx_messages_media_type ON messages(media_type)`,

		// Migration 8
		`CREATE INDEX IF NOT EXISTS idx_messages_sender ON messages(sender)`,

		// Migration 9: Create indexes for chats
		`CREATE INDEX IF NOT EXISTS idx_chats_last_message ON chats(last_message_time)`,

		// Migration 10
		`CREATE INDEX IF NOT EXISTS idx_chats_name ON chats(name)`,

		// Migration 11
		`CREATE INDEX IF NOT EXISTS idx_chats_device ON chats(device_id)`,

		// Migration 12: Create index for devices
		`CREATE INDEX IF NOT EXISTS idx_devices_created_at ON devices(created_at)`,

		// Migration 13: Add archived column to chats
		`ALTER TABLE chats ADD COLUMN archived BOOLEAN DEFAULT FALSE;`,

		// Migration 14: Add index for archived column
		`CREATE INDEX IF NOT EXISTS idx_chats_archived ON chats(archived)`,

		// Migration 15: JSON metadata for synthetic call rows (media_type = call)
		`ALTER TABLE messages ADD COLUMN call_metadata TEXT DEFAULT ''`,

		// Migration 16: JSON metadata for Meta Ads referral/attribution (CTWA)
		`ALTER TABLE messages ADD COLUMN referral_metadata TEXT DEFAULT ''`,

		// Migration 17: Store emoji reactions per message
		`CREATE TABLE IF NOT EXISTS message_reactions (
			message_id VARCHAR(255) NOT NULL,
			chat_jid VARCHAR(255) NOT NULL,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			reactor_jid VARCHAR(255) NOT NULL,
			emoji TEXT NOT NULL DEFAULT '',
			is_from_me BOOLEAN DEFAULT FALSE,
			reaction_timestamp TIMESTAMP NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (message_id, reactor_jid, device_id)
		)`,

		// Migration 18: Index reactions by message and chat for history hydration
		`CREATE INDEX IF NOT EXISTS idx_message_reactions_lookup ON message_reactions(device_id, chat_jid, message_id)`,

		// Migration 19: Append-only message edit history
		`CREATE TABLE IF NOT EXISTS message_edits (
			original_message_id VARCHAR(255) NOT NULL,
			edit_event_id VARCHAR(255) NOT NULL,
			chat_jid VARCHAR(255) NOT NULL,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			editor VARCHAR(255) DEFAULT '',
			previous_content TEXT DEFAULT '',
			new_content TEXT DEFAULT '',
			edited_at TIMESTAMP NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (original_message_id, edit_event_id, device_id),
			FOREIGN KEY (original_message_id, chat_jid, device_id) REFERENCES messages(id, chat_jid, device_id) ON DELETE CASCADE
		)`,

		// Migration 20: Index edit history by original message
		`CREATE INDEX IF NOT EXISTS idx_message_edits_original ON message_edits(original_message_id)`,

		// Migration 21: Index edit history by device
		`CREATE INDEX IF NOT EXISTS idx_message_edits_device ON message_edits(device_id)`,

		// Migration 22: Index edit history by edit time
		`CREATE INDEX IF NOT EXISTS idx_message_edits_edited_at ON message_edits(edited_at)`,

		// Migration 23: Map WhatsApp messages to Chatwoot messages for idempotency and status sync
		`CREATE TABLE IF NOT EXISTS chatwoot_message_links (
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			wa_message_id VARCHAR(255) NOT NULL,
			wa_chat_jid VARCHAR(255) NOT NULL DEFAULT '',
			chatwoot_message_id INTEGER NOT NULL DEFAULT 0,
			chatwoot_conversation_id INTEGER NOT NULL DEFAULT 0,
			chatwoot_inbox_id INTEGER NOT NULL DEFAULT 0,
			chatwoot_contact_inbox_source_id VARCHAR(255) NOT NULL DEFAULT '',
			source_id VARCHAR(255) NOT NULL DEFAULT '',
			direction VARCHAR(20) NOT NULL DEFAULT '',
			is_read BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (device_id, wa_message_id)
		)`,

		// Migration 24: Lookup Chatwoot webhooks by device and Chatwoot message id
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_chatwoot_id ON chatwoot_message_links(device_id, chatwoot_message_id)`,

		// Migration 25: Lookup Chatwoot links by source id for replay/idempotency diagnostics
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_source_id ON chatwoot_message_links(device_id, source_id)`,

		// Migration 26: Resolve Chatwoot webhook replies by conversation before falling back to contact attributes
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_conversation ON chatwoot_message_links(chatwoot_conversation_id, updated_at)`,

		// Migration 27: Serve GetLatestUnreadChatwootMessageLinkByChat (mark-as-read
		// hot path) from an index. Covers the WHERE equality columns plus the
		// ORDER BY (updated_at, created_at) so SQLite resolves LIMIT 1 without a scan/sort.
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_unread ON chatwoot_message_links(device_id, wa_chat_jid, direction, is_read, updated_at, created_at)`,

		// Migration 28: Persist live Chatwoot forward retries across restarts
		`CREATE TABLE IF NOT EXISTS chatwoot_forward_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			event_name VARCHAR(80) NOT NULL DEFAULT '',
			wa_message_id VARCHAR(255) NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			next_attempt_at TIMESTAMP NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(device_id, event_name, wa_message_id)
		)`,

		// Migration 29: Fetch due Chatwoot retry jobs in stable order
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_forward_queue_due ON chatwoot_forward_queue(next_attempt_at, id)`,

		// Migration 30: Store WhatsApp media direct paths for downloads
		`ALTER TABLE messages ADD COLUMN direct_path TEXT DEFAULT ''`,

		// Migration 31: Store per-device webhook URL overrides
		`ALTER TABLE devices ADD COLUMN webhook_url TEXT DEFAULT NULL`,

		// Migration 32: Store per-device webhook signature secret
		`ALTER TABLE devices ADD COLUMN webhook_secret TEXT DEFAULT ''`,

		// Migration 33: Store per-device webhook event allow-list
		`ALTER TABLE devices ADD COLUMN webhook_events TEXT DEFAULT ''`,

		// Migration 34: Store per-device webhook TLS verification override
		`ALTER TABLE devices ADD COLUMN webhook_insecure_skip_verify BOOLEAN DEFAULT FALSE`,

		// Migration 35: Store the full AD JID (number:NN@s.whatsapp.net) per slot so the
		// slot<->companion mapping is precise when several slots share one number (issue #760)
		`ALTER TABLE devices ADD COLUMN ad_jid VARCHAR(255) DEFAULT ''`,

		// Migration 36: Per-device Chatwoot configuration (multi-device / multi-inbox routing)
		`CREATE TABLE IF NOT EXISTS chatwoot_device_configs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			device_jid VARCHAR(255) NOT NULL DEFAULT '',
			chatwoot_url VARCHAR(512) NOT NULL DEFAULT '',
			account_id INTEGER NOT NULL DEFAULT 0,
			inbox_id INTEGER NOT NULL DEFAULT 0,
			api_token TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT 1,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		// Migration 37: One config per user-facing device id
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_chatwoot_device_configs_device ON chatwoot_device_configs(device_id)`,
		// Migration 38: Keep device_jid lookups unambiguous (partial: ignore empty JIDs)
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_chatwoot_device_configs_jid ON chatwoot_device_configs(device_jid) WHERE device_jid <> ''`,
		// Migration 39: One device per Chatwoot inbox; supports reverse inbox->device lookup
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_chatwoot_device_configs_inbox ON chatwoot_device_configs(chatwoot_url, account_id, inbox_id)`,
		// Migration 40: Scope a message link to the config that produced it (0 = legacy/env)
		`ALTER TABLE chatwoot_message_links ADD COLUMN chatwoot_config_id INTEGER NOT NULL DEFAULT 0`,
		// Migration 41: Denormalized Chatwoot account id for account-scoped reverse lookup (0 = legacy)
		`ALTER TABLE chatwoot_message_links ADD COLUMN chatwoot_account_id INTEGER NOT NULL DEFAULT 0`,
		// Migration 42: Resolve Chatwoot replies by conversation scoped to the account (no cross-account collision)
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_conversation_account ON chatwoot_message_links(chatwoot_conversation_id, chatwoot_account_id, updated_at)`,
		// Migration 43: Count/delete message links by owning config without a full-table scan
		`CREATE INDEX IF NOT EXISTS idx_chatwoot_links_config ON chatwoot_message_links(chatwoot_config_id)`,
		// Migration 44: Persist poll option catalogues for encrypted vote resolution
		`CREATE TABLE IF NOT EXISTS poll_definitions (
			device_id VARCHAR(255) NOT NULL DEFAULT '',
			chat_jid VARCHAR(255) NOT NULL,
			poll_message_id VARCHAR(255) NOT NULL,
			question TEXT NOT NULL DEFAULT '',
			options_json TEXT NOT NULL DEFAULT '[]',
			selectable_option_count INTEGER NOT NULL DEFAULT 0,
			version VARCHAR(16) NOT NULL DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (device_id, chat_jid, poll_message_id)
		)`,
		// Migration 45: Anchor on-demand history sync without sorting the whole chat
		`CREATE INDEX IF NOT EXISTS idx_messages_chat_device_timestamp ON messages(chat_jid, device_id, timestamp)`,

		// Migration 46: Durable delayed and recurring message sends
		`CREATE TABLE IF NOT EXISTS scheduled_sends (
			id VARCHAR(64) PRIMARY KEY,
			device_id VARCHAR(255) NOT NULL,
			message_type VARCHAR(32) NOT NULL,
			payload_json TEXT NOT NULL,
			assets_json TEXT NOT NULL DEFAULT '{}',
			phone VARCHAR(255) NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			scheduled_at TIMESTAMP NOT NULL,
			next_run_at TIMESTAMP NOT NULL,
			timezone VARCHAR(128) NOT NULL,
			recurrence VARCHAR(16) NOT NULL DEFAULT 'once',
			weekdays_json TEXT NOT NULL DEFAULT '[]',
			day_of_month INTEGER NOT NULL DEFAULT 0,
			end_at TIMESTAMP NULL,
			occurrence_limit INTEGER NOT NULL DEFAULT 0,
			occurrence_count INTEGER NOT NULL DEFAULT 0,
			attempts INTEGER NOT NULL DEFAULT 0,
			status VARCHAR(16) NOT NULL DEFAULT 'active',
			lease_token VARCHAR(64) NOT NULL DEFAULT '',
			lease_until TIMESTAMP NULL,
			last_run_at TIMESTAMP NULL,
			last_message_id VARCHAR(255) NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,

		// Migration 47: Fetch due schedules without scanning the full queue
		`CREATE INDEX IF NOT EXISTS idx_scheduled_sends_due ON scheduled_sends(status, next_run_at)`,

		// Migration 48: Device-scoped schedule listing and cleanup
		`CREATE INDEX IF NOT EXISTS idx_scheduled_sends_device ON scheduled_sends(device_id, status, next_run_at)`,

		// Migration 49: Persist reply context for live, sent, and history messages.
		`ALTER TABLE messages ADD COLUMN context_metadata TEXT DEFAULT ''`,

		// Migration 50: Per-device secret for Chatwoot's signed webhooks (each API channel has its own)
		`ALTER TABLE chatwoot_device_configs ADD COLUMN webhook_secret TEXT NOT NULL DEFAULT ''`,

		// Migration 51: Reuse the identity of a scheduled occurrence on retries.
		`ALTER TABLE scheduled_sends ADD COLUMN pending_message_id VARCHAR(255) NOT NULL DEFAULT ''`,

		// Migration 52: Track attempts made before occurrence IDs were persisted.
		`ALTER TABLE scheduled_sends ADD COLUMN legacy_attempt_unknown BOOLEAN NOT NULL DEFAULT FALSE`,

		// Migration 53: An old running or retried occurrence may already have
		// reached WhatsApp under an unknown ID. It must be skipped, not replayed.
		`UPDATE scheduled_sends SET legacy_attempt_unknown = TRUE WHERE status = 'running' OR attempts > 0`,

		// Migration 54: Poll retries must reuse the secret as well as the ID.
		`ALTER TABLE scheduled_sends ADD COLUMN pending_poll_secret BLOB`,

		// Migration 55: Normalize legacy message timestamps for indexed ordering and filters.
		updateMessageTimestamp,

		// Migration 56: Normalize writes from older instances sharing this database.
		legacyMessageTimestampTriggers,

		// Migration 57: Per-device custom webhook headers (JSON object)
		`ALTER TABLE devices ADD COLUMN webhook_headers TEXT DEFAULT ''`,

		// Migration 58: Per-device outbound proxy for the WhatsApp connection
		`ALTER TABLE devices ADD COLUMN proxy_url TEXT DEFAULT ''`,

		// Migration 59: Seek by device and read chats in pagination order.
		`CREATE INDEX IF NOT EXISTS idx_chats_device_activity
			ON chats(device_id, last_message_time DESC, jid, archived)`,

		// Migration 60: The new index covers device lookups and avoids scanning other devices by archive state.
		`DROP INDEX IF EXISTS idx_chats_archived; DROP INDEX IF EXISTS idx_chats_device`,

		// Migration 61: Keep the call list ordered without indexing every ordinary message.
		`CREATE INDEX IF NOT EXISTS idx_messages_device_calls
			ON messages(device_id, timestamp DESC, id DESC, chat_jid) WHERE media_type = 'call'`,

		// Migration 62: Keep blast summaries and per-row send outcomes together.
		`CREATE TABLE blasts (
			id TEXT PRIMARY KEY NOT NULL,
			device_id TEXT NOT NULL,
			account TEXT NOT NULL,
			name TEXT NOT NULL,
			message_type TEXT NOT NULL,
			asset_json TEXT NOT NULL,
			request_hash TEXT NOT NULL,
			interval_seconds INTEGER NOT NULL CHECK(interval_seconds BETWEEN 2 AND 60),
			scheduled_at TIMESTAMP NOT NULL,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL,
			status TEXT NOT NULL DEFAULT 'queued',
			last_error TEXT NOT NULL DEFAULT '',
			pending INTEGER NOT NULL,
			sending INTEGER NOT NULL DEFAULT 0,
			sent INTEGER NOT NULL DEFAULT 0,
			failed INTEGER NOT NULL DEFAULT 0,
			unknown INTEGER NOT NULL DEFAULT 0,
			cancelled INTEGER NOT NULL DEFAULT 0
		);
		CREATE INDEX idx_blasts_device ON blasts(device_id, created_at DESC, id);
		CREATE INDEX idx_blasts_queue ON blasts(device_id, (sending+sent+failed+unknown>0) DESC, scheduled_at, created_at, id)
			WHERE status IN ('queued','running','paused');
		CREATE INDEX idx_blasts_due ON blasts(scheduled_at, created_at, id)
			WHERE status IN ('queued','running');
		CREATE UNIQUE INDEX idx_blasts_sending ON blasts(account) WHERE sending = 1;
		CREATE TABLE blast_cooldowns (account TEXT PRIMARY KEY NOT NULL, next_at TIMESTAMP NOT NULL);
		CREATE TABLE blast_recipients (
			blast_id TEXT NOT NULL REFERENCES blasts(id) ON DELETE CASCADE,
			row_num INTEGER NOT NULL,
			phone TEXT NOT NULL,
			message TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			message_id TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			sent_at TIMESTAMP,
			PRIMARY KEY (blast_id, row_num)
		);
		CREATE INDEX idx_blast_recipients_status ON blast_recipients(blast_id, status, row_num);
		CREATE UNIQUE INDEX idx_blast_recipients_message ON blast_recipients(blast_id, message_id)
			WHERE message_id <> ''`,

		// Migration 63: Distinct CSV numbers can resolve to the same recipient.
		// Recover prior destinations from outgoing history when available. If
		// aliases already exist, only one reservation per destination is needed.
		// Prefer the message ID index over scanning a whole account per row.
		`ALTER TABLE blast_recipients ADD COLUMN resolved_jid TEXT;
		CREATE UNIQUE INDEX idx_blast_recipients_resolved ON blast_recipients(blast_id, resolved_jid)
			WHERE resolved_jid IS NOT NULL;
		UPDATE OR IGNORE blast_recipients AS r SET resolved_jid = COALESCE((
			SELECT m.chat_jid FROM messages m JOIN blasts b ON likely(b.account=m.device_id)
			WHERE b.id=r.blast_id AND m.id=r.message_id AND m.is_from_me=1 LIMIT 1
		), phone || '@s.whatsapp.net')
		WHERE status IN ('sent','sending','unknown') AND blast_id IN (SELECT id FROM blasts WHERE pending>0)`,

		// Migration 64: A slot's creation time is part of its Blast retry identity.
		// Keep its exact instant even when the server switches SQLite drivers.
		updateDeviceCreationTime,

		// Migration 65: WhatsApp labels and the chats under them, per account.
		labelTables,

		// Migration 66: keep the original WhatsApp key for each association.
		chatLabelAlias,

		// Migration 67: keep pairing age separate from the slot generation.
		devicePairingAge,

		// Migration 68: stop maintaining indexes that no query needs.
		dropUnusedIndexes,

		// Migration 69: purging the slot also removes its API key.
		deviceAPIKeys,

		// Migration 70: retain confirmed ownership across an interrupted purge.
		devicePurgeAccount,

		// Migration 71: keep the latest time for coalesced edits without rewriting history.
		coalescedEditTime,

		// Migration 72: distinguish push-name placeholders from configured chats.
		chatNameOnly,

		// Migration 73: archive and timer settings can arrive independently.
		chatPendingSettings,

		// Migration 74: Per-device agent signature (NULL inherits CHATWOOT_SIGN_MSG)
		`ALTER TABLE chatwoot_device_configs ADD COLUMN sign_msg BOOLEAN DEFAULT NULL`,

		// Migration 75: Per-device signature delimiter (NULL inherits CHATWOOT_SIGN_DELIMITER)
		`ALTER TABLE chatwoot_device_configs ADD COLUMN sign_delimiter TEXT DEFAULT NULL`,

		// Migration 76: a rolling minute counts dispatches independently of message history.
		sendPacingSlots,

		// Migration 77: remember embedded reaction clocks rejected on import.
		// SQLite connections can run without foreign-key enforcement.
		rejectedReactionClocks + `;
		CREATE TRIGGER delete_reaction_clocks AFTER DELETE ON message_reactions
		BEGIN
			DELETE FROM rejected_reaction_clocks
			WHERE message_id = OLD.message_id AND reactor_jid = OLD.reactor_jid AND device_id = OLD.device_id;
		END`,
	}
}

// A history snapshot can be replayed after a fast sender clock catches up.
// Remember only those outliers. The reaction owns them across chat aliases.
const rejectedReactionClocks = `CREATE TABLE rejected_reaction_clocks (
	message_id TEXT NOT NULL,
	reactor_jid TEXT NOT NULL,
	device_id TEXT NOT NULL,
	sender_ms BIGINT NOT NULL,
	event_id TEXT NOT NULL,
	PRIMARY KEY (message_id, reactor_jid, device_id, sender_ms, event_id),
	FOREIGN KEY (message_id, reactor_jid, device_id)
		REFERENCES message_reactions(message_id, reactor_jid, device_id) ON DELETE CASCADE
)`

// labelTables keys labels by account. postgresLabelTables must match it.
const labelTables = `CREATE TABLE labels (
	device_id TEXT NOT NULL,
	id TEXT NOT NULL,
	name TEXT NOT NULL,
	color INTEGER NOT NULL,
	type TEXT NOT NULL,
	deleted BOOLEAN NOT NULL,
	action BLOB NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (device_id, id)
);
CREATE TABLE chat_labels (
	device_id TEXT NOT NULL,
	chat_jid TEXT NOT NULL,
	label_id TEXT NOT NULL,
	labeled BOOLEAN NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (device_id, chat_jid, label_id)
)`

// Shared with PostgreSQL. The next full label read replaces pre-upgrade rows.
const chatLabelAlias = `ALTER TABLE chat_labels ADD COLUMN alias_jid TEXT NOT NULL DEFAULT '';
CREATE INDEX chat_labels_alias ON chat_labels (device_id, alias_jid, label_id)`

// Shared with PostgreSQL. Keep idx_messages_device so purging one account
// doesn't scan every account's messages while holding the SQLite writer lock.
const dropUnusedIndexes = `DROP INDEX IF EXISTS idx_messages_chat_jid;
DROP INDEX IF EXISTS idx_messages_media_type;
DROP INDEX IF EXISTS idx_messages_sender;
DROP INDEX IF EXISTS idx_chats_last_message;
DROP INDEX IF EXISTS idx_chats_name`

// Shared with PostgreSQL. Existing paired slots keep their original age.
const devicePairingAge = `ALTER TABLE devices ADD COLUMN last_paired_jid TEXT NOT NULL DEFAULT '';
ALTER TABLE devices ADD COLUMN paired_at TEXT;
UPDATE devices SET last_paired_jid = jid, paired_at = created_at WHERE jid <> ''`

// Shared with PostgreSQL. A slot either has both fields or neither.
const deviceAPIKeys = `ALTER TABLE devices ADD COLUMN api_key_hash TEXT;
ALTER TABLE devices ADD COLUMN api_key_scopes TEXT CHECK (
	(api_key_hash IS NULL AND api_key_scopes IS NULL) OR
	(COALESCE(api_key_hash, '') <> '' AND COALESCE(api_key_scopes, '') <> '')
);
CREATE UNIQUE INDEX devices_api_key_hash ON devices(api_key_hash) WHERE api_key_hash IS NOT NULL`

const devicePurgeAccount = `ALTER TABLE devices ADD COLUMN purge_account TEXT NOT NULL DEFAULT ''`

const coalescedEditTime = `ALTER TABLE messages ADD COLUMN coalesced_edit_ms BIGINT`

// Only untouched legacy placeholders are unambiguous. Preserve explicit
// settings on any existing chat that may have been edited locally.
const chatNameOnly = `ALTER TABLE chats ADD COLUMN name_only BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE chats SET name_only = TRUE WHERE substr(last_message_time, 1, 10) = '0001-01-01'
	AND ephemeral_expiration = 0 AND NOT archived AND created_at = updated_at`

const chatPendingSettings = `ALTER TABLE chats RENAME COLUMN name_only TO timer_pending;
ALTER TABLE chats ADD COLUMN archive_pending BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE chats SET archive_pending = TRUE WHERE timer_pending`

const sendPacingSlots = `CREATE TABLE send_pacing_slots (
	id TEXT PRIMARY KEY NOT NULL,
	account TEXT NOT NULL,
	message_id TEXT,
	finished_at BIGINT
);
CREATE INDEX send_pacing_account ON send_pacing_slots (account, message_id);
CREATE INDEX send_pacing_expiry ON send_pacing_slots (finished_at)`
