package chatstorage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow/types"
)

const lidChatIndexes = `CREATE INDEX IF NOT EXISTS idx_lid_chats ON chats(device_id, jid) WHERE jid GLOB '*@lid';
	CREATE INDEX IF NOT EXISTS idx_lid_messages ON messages(device_id, chat_jid) WHERE chat_jid GLOB '*@lid';
	CREATE INDEX IF NOT EXISTS idx_edits_chat_lookup ON message_edits(device_id, chat_jid);
	CREATE INDEX IF NOT EXISTS idx_lid_edits ON message_edits(device_id, chat_jid) WHERE chat_jid GLOB '*@lid';
	CREATE INDEX IF NOT EXISTS idx_lid_reactions ON message_reactions(device_id, chat_jid) WHERE chat_jid GLOB '*@lid';
	CREATE INDEX IF NOT EXISTS idx_lid_polls ON poll_definitions(device_id, chat_jid) WHERE chat_jid GLOB '*@lid';
	CREATE INDEX IF NOT EXISTS idx_lid_links ON chatwoot_message_links(device_id, wa_chat_jid) WHERE wa_chat_jid GLOB '*@lid'`

// Read the original SQLite text: the CGO driver silently returns a zero time
// for the legacy timezone format written by the pure-Go driver.
type lidTimestamp struct{ target *time.Time }

func (s lidTimestamp) Scan(value any) error {
	raw, ok := value.(string)
	if !ok {
		return fmt.Errorf("unexpected SQLite timestamp type %T", value)
	}
	at, err := legacyMessageTime(raw, nil)
	if err == nil {
		*s.target = at
	}
	return err
}

func (r *SQLiteRepository) ListLIDChats(ctx context.Context, deviceID, after string, limit int) ([]string, error) {
	if deviceID == "" || limit <= 0 {
		return nil, errors.New("a device ID and positive LID page size are required")
	}
	// DISTINCT in each history table lets SQLite skip duplicate index entries
	// for a chat with many messages before merging the six ordered ranges.
	rows, err := r.db.QueryContext(ctx, `
		SELECT jid FROM chats WHERE device_id=?1 AND jid>?2 AND jid GLOB '*@lid'
		UNION SELECT DISTINCT chat_jid FROM messages WHERE device_id=?1 AND chat_jid>?2 AND chat_jid GLOB '*@lid'
		UNION SELECT DISTINCT chat_jid FROM message_edits WHERE device_id=?1 AND chat_jid>?2 AND chat_jid GLOB '*@lid'
		UNION SELECT DISTINCT chat_jid FROM message_reactions WHERE device_id=?1 AND chat_jid>?2 AND chat_jid GLOB '*@lid'
		UNION SELECT DISTINCT chat_jid FROM poll_definitions WHERE device_id=?1 AND chat_jid>?2 AND chat_jid GLOB '*@lid'
		UNION SELECT DISTINCT wa_chat_jid FROM chatwoot_message_links WHERE device_id=?1 AND wa_chat_jid>?2 AND wa_chat_jid GLOB '*@lid'
		ORDER BY 1 LIMIT ?3`, deviceID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jids []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		jids = append(jids, jid)
	}
	return jids, rows.Err()
}

func (r *SQLiteRepository) ReconcileLIDChat(ctx context.Context, deviceID, lid, phone string) error {
	source, srcErr := types.ParseJID(lid)
	dest, dstErr := types.ParseJID(phone)
	if deviceID == "" || srcErr != nil || source.User == "" || source.Server != types.HiddenUserServer || source.String() != lid ||
		dstErr != nil || dest.User == "" || dest.Server != types.DefaultUserServer || dest.ToNonAD().String() != phone {
		return errors.New("chat reconciliation requires a device ID, a LID and a phone JID")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := reconcileLIDChatTx(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	return tx.Commit()
}

func reconcileLIDChatTx(ctx context.Context, tx *sql.Tx, deviceID, lid, phone string) error {
	// Take the SQLite write lock before reading either chat. A deferred
	// transaction cannot upgrade a stale WAL snapshot after a concurrent write.
	if _, err := tx.ExecContext(ctx, `UPDATE chatwoot_message_links SET
		chatwoot_contact_inbox_source_id=COALESCE(NULLIF(chatwoot_contact_inbox_source_id,''),wa_chat_jid),
		wa_chat_jid=? WHERE device_id=? AND wa_chat_jid=?`, phone, deviceID, lid); err != nil {
		return err
	}
	if err := mergeChatMetadata(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	if err := moveLIDMessages(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	if err := moveLIDReactions(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	if err := moveLIDPolls(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chats WHERE device_id=? AND jid=?`, deviceID, lid); err != nil {
		return err
	}
	return nil
}

func mergeChatMetadata(ctx context.Context, tx *sql.Tx, deviceID, lid, phone string) error {
	get := func(jid string) (*domain.Chat, error) {
		var chat domain.Chat
		err := tx.QueryRowContext(ctx, `SELECT name, CAST(last_message_time AS TEXT), ephemeral_expiration,
			CAST(created_at AS TEXT), CAST(updated_at AS TEXT), archived FROM chats WHERE device_id=? AND jid=?`,
			deviceID, jid).Scan(&chat.Name, lidTimestamp{&chat.LastMessageTime}, &chat.EphemeralExpiration,
			lidTimestamp{&chat.CreatedAt}, lidTimestamp{&chat.UpdatedAt}, &chat.Archived)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return &chat, err
	}
	source, err := get(lid)
	if err != nil {
		return err
	}
	// History writes the chat and its message batch separately. A late batch
	// still belongs to this chat even if a previous pass already moved its row.
	lastMessage := func(jid string) (time.Time, error) {
		var last time.Time
		err := tx.QueryRowContext(ctx, `SELECT timestamp FROM messages WHERE device_id=? AND chat_jid=?
			ORDER BY timestamp DESC LIMIT 1`, deviceID, jid).Scan(&last)
		return last, err
	}
	lidActivity, err := lastMessage(lid)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if source == nil {
		if err == sql.ErrNoRows {
			return nil
		}
		source = &domain.Chat{CreatedAt: lidActivity, LastMessageTime: lidActivity}
	}
	phoneActivity, err := lastMessage(phone)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	dest, err := get(phone)
	if err != nil {
		return err
	}
	if dest == nil {
		dest = source
	}
	newer, older := dest, source
	// Imports stamp updated_at when received. Only prefer LID settings when
	// the source conversation itself is newer than the canonical state.
	if source.UpdatedAt.After(dest.UpdatedAt) && source.LastMessageTime.After(dest.UpdatedAt) &&
		source.LastMessageTime.After(dest.LastMessageTime) && source.LastMessageTime.After(phoneActivity) {
		newer, older = source, dest
	}
	merged := *newer
	if older.CreatedAt.Before(merged.CreatedAt) {
		merged.CreatedAt = older.CreatedAt
	}
	for _, at := range []time.Time{older.LastMessageTime, lidActivity, phoneActivity} {
		if at.After(merged.LastMessageTime) {
			merged.LastMessageTime = at
		}
	}
	if merged.UpdatedAt.IsZero() {
		merged.UpdatedAt = merged.CreatedAt
	}
	// A push-name-only row carries no conversation settings.
	if newer.LastMessageTime.IsZero() && !older.LastMessageTime.IsZero() && !newer.Archived && newer.EphemeralExpiration == 0 {
		merged.Archived, merged.EphemeralExpiration = older.Archived, older.EphemeralExpiration
	}
	phoneUser, _, _ := strings.Cut(phone, "@")
	lidUser, _, _ := strings.Cut(lid, "@")
	merged.Name = phoneUser
	for _, name := range []string{newer.Name, older.Name} {
		n := strings.TrimSpace(name)
		if n != "" && n != lid && n != phone && n != lidUser && n != phoneUser {
			merged.Name = name
			break
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO chats (device_id,jid,name,last_message_time,ephemeral_expiration,created_at,updated_at,archived)
		VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(jid,device_id) DO UPDATE SET name=excluded.name,
		last_message_time=excluded.last_message_time, ephemeral_expiration=excluded.ephemeral_expiration,
		created_at=excluded.created_at, updated_at=excluded.updated_at, archived=excluded.archived`,
		deviceID, phone, merged.Name, formatMessageTime(merged.LastMessageTime), merged.EphemeralExpiration,
		formatMessageTime(merged.CreatedAt), formatMessageTime(merged.UpdatedAt), merged.Archived)
	return err
}

// Move unique messages intact, including columns introduced by newer clients.
// For duplicate IDs keep the live copy and fill fields absent from a partial
// replay. Move edit history before deleting either parent (ON DELETE CASCADE).
func moveLIDMessages(ctx context.Context, tx *sql.Tx, deviceID, lid, phone string) error {
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages AS src SET chat_jid=?3
		WHERE src.device_id=?1 AND src.chat_jid=?2 AND NOT EXISTS (
			SELECT 1 FROM messages dst WHERE dst.device_id=?1 AND dst.chat_jid=?3 AND dst.id=src.id
		)`, deviceID, lid, phone); err != nil {
		return err
	}
	// All remaining LID messages now have a matching canonical row.
	// A reused ID with a different author or attachment cannot represent both
	// messages under one key. Preserve both originals for manual resolution.
	var conflict string
	err := tx.QueryRowContext(ctx, `SELECT src.id FROM messages src CROSS JOIN messages dst
		WHERE src.device_id=?1 AND src.chat_jid=?2 AND dst.device_id=?1 AND dst.chat_jid=?3 AND dst.id=src.id
		AND (COALESCE(src.is_from_me,0) <> COALESCE(dst.is_from_me,0)
			OR (NOT COALESCE(src.is_from_me,0)
			    AND CASE WHEN src.sender=?2 THEN ?3 ELSE NULLIF(src.sender,'') END
			     <> CASE WHEN dst.sender=?2 THEN ?3 ELSE NULLIF(dst.sender,'') END)
			OR NULLIF(src.media_type,'') <> NULLIF(dst.media_type,'')
			OR NULLIF(src.file_sha256,X'') <> NULLIF(dst.file_sha256,X'')
			OR NULLIF(src.file_enc_sha256,X'') <> NULLIF(dst.file_enc_sha256,X'')
			OR NULLIF(src.media_key,X'') <> NULLIF(dst.media_key,X'')
			OR NULLIF(src.file_length,0) <> NULLIF(dst.file_length,0))
		LIMIT 1`, deviceID, lid, phone).Scan(&conflict)
	if err == nil {
		return fmt.Errorf("duplicate message %q has conflicting authors or attachments", conflict)
	}
	if err != sql.ErrNoRows {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages AS dst SET
		sender=COALESCE(NULLIF(dst.sender,''),src.sender),
		content=COALESCE(NULLIF(dst.content,''),src.content,dst.content),
		timestamp=MIN(dst.timestamp,src.timestamp),
		media_type=COALESCE(NULLIF(dst.media_type,''),src.media_type,dst.media_type),
		filename=COALESCE(NULLIF(dst.filename,''),src.filename,dst.filename),
		url=COALESCE(NULLIF(dst.url,''),src.url,dst.url),
		direct_path=COALESCE(NULLIF(dst.direct_path,''),src.direct_path,dst.direct_path),
		media_key=CASE WHEN length(dst.media_key)>0 THEN dst.media_key ELSE src.media_key END,
		file_sha256=CASE WHEN length(dst.file_sha256)>0 THEN dst.file_sha256 ELSE src.file_sha256 END,
		file_enc_sha256=CASE WHEN length(dst.file_enc_sha256)>0 THEN dst.file_enc_sha256 ELSE src.file_enc_sha256 END,
		file_length=COALESCE(NULLIF(dst.file_length,0),src.file_length,dst.file_length),
		call_metadata=COALESCE(NULLIF(dst.call_metadata,''),src.call_metadata,dst.call_metadata),
		referral_metadata=COALESCE(NULLIF(dst.referral_metadata,''),src.referral_metadata,dst.referral_metadata),
		context_metadata=COALESCE(NULLIF(dst.context_metadata,''),src.context_metadata,dst.context_metadata)
		FROM messages AS src WHERE src.device_id=?1 AND src.chat_jid=?2
		AND dst.device_id=?1 AND dst.chat_jid=?3 AND dst.id=src.id`, deviceID, lid, phone); err != nil {
		return err
	}
	if err := restoreDuplicateEdits(ctx, tx, deviceID, lid, phone); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE message_edits SET chat_jid=?3,
		editor=CASE WHEN editor=?2 THEN ?3 ELSE editor END
		WHERE device_id=?1 AND chat_jid IN (?2,?3) AND (chat_jid=?2 OR editor=?2)`, deviceID, lid, phone); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET sender=?3
		WHERE device_id=?1 AND chat_jid=?3 AND sender=?2`, deviceID, lid, phone); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE device_id=? AND chat_jid=?`, deviceID, lid)
	return err
}

func restoreDuplicateEdits(ctx context.Context, tx *sql.Tx, deviceID, lid, phone string) error {
	// An edit may have arrived under either address. Compare instants in Go:
	// retained edit timestamps can have different offsets and sub-second precision.
	rows, err := tx.QueryContext(ctx, `SELECT e.original_message_id, e.new_content, CAST(e.edited_at AS TEXT) FROM message_edits e
		JOIN messages src ON src.device_id=e.device_id AND src.id=e.original_message_id AND src.chat_jid=?2
		WHERE e.device_id=?1 AND e.chat_jid IN (?2,?3) ORDER BY e.edit_event_id`, deviceID, lid, phone)
	if err != nil {
		return err
	}
	defer rows.Close()
	type edit struct {
		content string
		at      time.Time
	}
	latest := make(map[string]edit)
	for rows.Next() {
		var id string
		var e edit
		if err := rows.Scan(&id, &e.content, lidTimestamp{&e.at}); err != nil {
			return err
		}
		if previous, ok := latest[id]; !ok || !e.at.Before(previous.at) {
			latest[id] = e
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, e := range latest {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET content=? WHERE device_id=? AND chat_jid=? AND id=?`,
			e.content, deviceID, phone, id); err != nil {
			return err
		}
	}
	return nil
}
