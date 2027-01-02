package chatstorage

import (
	_ "embed"
	"fmt"
)

// PostgreSQL starts at the application schema introduced with SQLite migration
// 64. Append new PostgreSQL migrations without rewriting the initial schema.
//
//go:embed postgres_schema.sql
var postgresSchema string

func (r *SQLRepository) initializePostgres() error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Serialize first boot too, before the version table exists. Keep the
	// version marker and every schema change in the same transaction.
	if _, err = tx.Exec(`
        SELECT pg_advisory_xact_lock(hashtextextended('gowa:migrations:' || current_schema(), 0));
        CREATE TABLE IF NOT EXISTS gowa_schema (
            version INTEGER PRIMARY KEY,
            applied_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
        )`); err != nil {
		return fmt.Errorf("initialize PostgreSQL migration history: %w", err)
	}
	var version int
	if err := tx.QueryRow("SELECT COALESCE(MAX(version),0) FROM gowa_schema").Scan(&version); err != nil {
		return err
	}
	migrations := []string{postgresSchema, postgresLabelTables, chatLabelAlias, devicePairingAge, dropUnusedIndexes,
		deviceAPIKeys, devicePurgeAccount, coalescedEditTime, chatNameOnly, chatPendingSettings,
		`ALTER TABLE chatwoot_device_configs
			ADD COLUMN sign_msg BOOLEAN,
			ADD COLUMN sign_delimiter TEXT`,
		sendPacingSlots,
		rejectedReactionClocks,
	}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported GOWA PostgreSQL schema version %d", version)
	}
	for i := version; i < len(migrations); i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return fmt.Errorf("apply GOWA PostgreSQL migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec("INSERT INTO gowa_schema (version) VALUES ($1)", i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// postgresLabelTables matches SQLite migration 65.
const postgresLabelTables = `CREATE TABLE labels (
    device_id TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    color INTEGER NOT NULL,
    type TEXT NOT NULL,
    deleted BOOLEAN NOT NULL,
    action BYTEA NOT NULL,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (device_id, id)
);
CREATE TABLE chat_labels (
    device_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    label_id TEXT NOT NULL,
    labeled BOOLEAN NOT NULL,
    updated_at BIGINT NOT NULL,
    PRIMARY KEY (device_id, chat_jid, label_id)
)`
