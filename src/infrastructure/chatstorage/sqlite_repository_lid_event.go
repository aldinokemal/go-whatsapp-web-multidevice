package chatstorage

import (
	"context"
	"database/sql"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Merging may place a history message under the live event's key just before
// it is stored. A conflicting author or attachment must not replace that row.
const updateCompatibleLiveMessage = updateMessagePreservingEdits + `
	AND is_from_me = ?4 AND (sender = '' OR ?1 = '' OR sender = ?1)
	AND (COALESCE(media_type, '') = '' OR ?5 = '' OR media_type = ?5)
	AND (COALESCE(length(media_key), 0) = 0 OR COALESCE(length(?10), 0) = 0 OR media_key = ?10)
	AND (COALESCE(length(file_sha256), 0) = 0 OR COALESCE(length(?11), 0) = 0 OR file_sha256 = ?11)
	AND (COALESCE(length(file_enc_sha256), 0) = 0 OR COALESCE(length(?12), 0) = 0 OR file_enc_sha256 = ?12)
	AND (COALESCE(file_length, 0) = 0 OR ?13 = 0 OR file_length = ?13)`

// Look for stored work before opening a write transaction on the live path.
func (r *SQLiteRepository) reconcileEventLID(ctx context.Context, client *whatsmeow.Client, deviceID string, phone, lid types.JID, targetID string) error {
	phone, lid, err := storedChatAddresses(ctx, client, deviceID, phone, lid)
	if err != nil || lid.IsEmpty() || phone.Server != types.DefaultUserServer {
		return err
	}
	found, err := hasLIDEventData(ctx, r.db, deviceID, lid.String(), phone.String(), targetID)
	if err != nil || !found {
		return err
	}
	return r.ReconcileLIDChat(ctx, deviceID, lid.String(), phone.String())
}

// Return the caller's original chat when there is no mapping. A store error
// is different: callers must not acknowledge a targeted mutation as a no-op.
func storedChatAddresses(ctx context.Context, client *whatsmeow.Client, deviceID string, chat, lid types.JID) (types.JID, types.JID, error) {
	if chat.User == "" || (chat.Server != types.DefaultUserServer && chat.Server != types.HiddenUserServer) ||
		client == nil || client.Store == nil || client.Store.LIDs == nil || client.Store.GetJID().ToNonAD().String() != deviceID {
		return chat, types.EmptyJID, nil
	}
	if chat.Server == types.DefaultUserServer && lid.Server == types.HiddenUserServer && lid.User != "" {
		return chat, lid, nil
	}
	alt, err := client.Store.GetAltJID(ctx, chat)
	if err != nil {
		return chat, types.EmptyJID, err
	}
	if alt.User != "" {
		switch {
		case chat.Server == types.HiddenUserServer && alt.Server == types.DefaultUserServer:
			return alt.ToNonAD(), chat, nil
		case chat.Server == types.DefaultUserServer && alt.Server == types.HiddenUserServer:
			return chat, alt.ToNonAD(), nil
		}
	}
	return chat, types.EmptyJID, nil
}

type messageQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func hasLIDEventData(ctx context.Context, db messageQuerier, deviceID, lid, phone, targetID string) (bool, error) {
	query := `SELECT 1 FROM chats WHERE device_id=?1 AND jid=?2
		UNION ALL SELECT 1 FROM messages WHERE device_id=?1 AND chat_jid=?2`
	args := []any{deviceID, lid}
	if targetID != "" {
		// Polls, reactions and Chatwoot links can exist without a message.
		// A row filed under the phone can also still identify the peer by LID.
		query = `SELECT 1 FROM messages WHERE device_id=?1 AND id=?4
				AND (chat_jid=?2 OR (chat_jid=?3 AND sender=?2))
			UNION ALL SELECT 1 FROM message_edits WHERE device_id=?1 AND original_message_id=?4
				AND (chat_jid=?2 OR (chat_jid=?3 AND editor=?2))
			UNION ALL SELECT 1 FROM message_reactions WHERE device_id=?1 AND message_id=?4
				AND (chat_jid=?2 OR (chat_jid=?3 AND reactor_jid=?2))
			UNION ALL SELECT 1 FROM poll_definitions WHERE device_id=?1 AND chat_jid=?2 AND poll_message_id=?4
			UNION ALL SELECT 1 FROM chatwoot_message_links WHERE device_id=?1 AND wa_chat_jid=?2 AND wa_message_id=?4`
		args = append(args, phone, targetID)
	}
	var found bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS("+query+")", args...).Scan(&found)
	return found, err
}

// Serialize the target lookup, including a newly learned mapping, with the
// worker's rekey. Rechecking the address outside this transaction can lose a delete.
func (r *SQLiteRepository) beginMessageChange(ctx context.Context, deviceID, chatJID, targetID string, knownLID types.JID) (*sql.Tx, string, error) {
	chat, _ := types.ParseJID(chatJID)
	client := whatsapp.ClientFromContext(ctx)
	for attempt := 0; ; attempt++ {
		// The WhatsApp store can be a separate database. Read it before taking
		// the chat storage lock, including on a retry after a concurrent move.
		phone, lid, err := storedChatAddresses(ctx, client, deviceID, chat, knownLID)
		if err != nil {
			return nil, "", err
		}
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, "", err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM messages WHERE 0"); err == nil {
			switch {
			case !lid.IsEmpty():
				var found bool
				found, err = hasLIDEventData(ctx, tx, deviceID, lid.String(), phone.String(), targetID)
				if err == nil && found {
					err = reconcileLIDChatTx(ctx, tx, deviceID, lid.String(), phone.String())
				}
				chatJID = phone.String()
			case attempt == 0 && chat.Server == types.HiddenUserServer && client != nil:
				var exists bool
				err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE device_id=? AND chat_jid=? AND id=?)`,
					deviceID, chatJID, targetID).Scan(&exists)
				if err == nil && !exists {
					// A one-way rekey may have committed between the map lookup
					// and the lock. Its mapping is now visible on the second read.
					tx.Rollback()
					continue
				}
			}
		}
		if err != nil {
			tx.Rollback()
			return nil, "", err
		}
		return tx, chatJID, nil
	}
}
