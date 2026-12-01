package chatstorage

import (
	"context"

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
	if phone.Server != types.DefaultUserServer || phone.User == "" ||
		client == nil || client.Store == nil || client.Store.LIDs == nil || client.Store.ID == nil ||
		client.Store.ID.ToNonAD().String() != deviceID {
		return nil
	}
	if lid.IsEmpty() {
		mapped, err := client.Store.LIDs.GetLIDForPN(ctx, phone)
		if err != nil || mapped.Server != types.HiddenUserServer || mapped.User == "" {
			return nil
		}
		lid = mapped.ToNonAD()
	}

	query := `SELECT 1 FROM chats WHERE device_id=?1 AND jid=?2
		UNION ALL SELECT 1 FROM messages WHERE device_id=?1 AND chat_jid=?2`
	args := []any{deviceID, lid.String()}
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
		args = append(args, phone.String(), targetID)
	}
	var found bool
	if err := r.db.QueryRowContext(ctx, "SELECT EXISTS("+query+")", args...).Scan(&found); err != nil || !found {
		return err
	}
	return r.ReconcileLIDChat(ctx, deviceID, lid.String(), phone.String())
}
