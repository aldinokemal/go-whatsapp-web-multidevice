package whatsapp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// effectiveStorageContext pins a queued write to the session that produced it,
// even if the live slot has been paired to a different account in the meantime.
func effectiveStorageContext(ctx context.Context, repo domainChatStorage.ChatEventStore) context.Context {
	if scoped, ok := repo.(*deviceChatStorage); ok {
		return scoped.storageContext(ctx)
	}
	return ctx
}

// chatNameFallback never assigns a participant's push name to a group.
func chatNameFallback(existing *domainChatStorage.Chat, jid types.JID, senderUser, pushName string) string {
	if jid == types.StatusBroadcastJID {
		return "Status"
	}
	if existing != nil && existing.Name != "" {
		if jid.Server != types.GroupServer && pushName != "" && (existing.Name == jid.User || existing.Name == senderUser) {
			return pushName
		}
		return existing.Name
	}
	switch jid.Server {
	case types.GroupServer:
		return "Group " + jid.User
	case types.NewsletterServer:
		return "Newsletter " + jid.User
	default:
		if pushName != "" && pushName != senderUser && pushName != jid.User {
			return pushName
		}
		return cmp.Or(senderUser, jid.User)
	}
}

// Store the chat once per event. An edit can create a missing chat but
// must not bump an existing chat's timestamp or change its settings.
func storeEventChat(ctx context.Context, repo domainChatStorage.ChatEventStore, chat *domainChatStorage.Chat, jid types.JID, senderUser, pushName string, edit bool) error {
	chat.ArchivePending = true
	chat.TimerPending = chat.EphemeralExpiration == 0
	existing, err := repo.GetChatByDeviceContext(ctx, chat.DeviceID, chat.JID)
	if err != nil {
		return fmt.Errorf("failed to get existing chat: %w", err)
	}
	if existing != nil {
		if edit {
			return nil
		}
		chat.Archived = existing.Archived
		chat.EphemeralExpiration = cmp.Or(chat.EphemeralExpiration, existing.EphemeralExpiration)
	}
	fallback := chatNameFallback(existing, jid, senderUser, pushName)
	chat.Name = NewChatDisplayNameResolver(ctx, ClientFromContext(ctx)).PrivateChatName(ctx, jid, pushName, fallback)
	if err := StoreChatWithGroupSubject(ctx, repo, chat); err != nil {
		return fmt.Errorf("failed to store chat: %w", err)
	}
	return nil
}

func messageMetadata(message *domainChatStorage.Message, msg *waE2E.Message) {
	message.MediaType, message.Filename, message.URL, message.DirectPath, message.MediaKey,
		message.FileSHA256, message.FileEncSHA256, message.FileLength = utils.ExtractMediaInfo(msg)
	message.ContextMetadata = utils.ExtractContextMetadata(msg)
	poll, version := utils.ExtractPollCreationMessage(msg)
	if poll == nil {
		return
	}
	if message.Content == "" {
		message.Content = "📊 " + poll.GetName()
	}
	message.Poll = pollDefinitionFromCreation(message.DeviceID, message.ChatJID, message.ID, version, poll, message.Timestamp)
}

// StoreMessageEvent maps a live event, including edit and revoke permissions,
// before handing database rows to the repository.
func StoreMessageEvent(ctx context.Context, repo domainChatStorage.MessageEventStore, evt *events.Message) error {
	if evt == nil || evt.Message == nil {
		return nil
	}
	ctx = effectiveStorageContext(ctx, repo)
	client := ClientFromContext(ctx)
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" {
		return domainChatStorage.ErrMissingDeviceContext
	}
	chat := NormalizeJIDFromLID(ctx, evt.Info.Chat, client)
	sender := NormalizeJIDFromLID(ctx, evt.Info.Sender, client).ToNonAD()
	protocol := utils.UnwrapMessage(evt.Message).GetProtocolMessage()
	if protocol != nil && protocol.GetType() == waE2E.ProtocolMessage_REVOKE && protocol.GetKey().GetID() != "" {
		return revokeMessageByAuthor(ctx, repo, deviceID, chat.String(), sender.String(), evt, protocol.GetKey().GetID())
	}
	// A local account's push name must never be used for its peer.
	senderUser, pushName := sender.User, evt.Info.PushName
	if evt.Info.IsFromMe {
		senderUser, pushName = chat.User, ""
	}
	edited := protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT && protocol.GetEditedMessage() != nil
	// A plaintext channel edit is a full snapshot under the original post ID.
	channelEdit := chat.Server == types.NewsletterServer && evt.NewsletterMeta != nil && !evt.NewsletterMeta.EditTS.IsZero()
	row := &domainChatStorage.Chat{DeviceID: deviceID, JID: chat.String(), LastMessageTime: evt.Info.Timestamp}
	if channelEdit && !evt.NewsletterMeta.OriginalTS.IsZero() {
		row.LastMessageTime = evt.NewsletterMeta.OriginalTS
	}
	if !edited && !channelEdit {
		row.EphemeralExpiration = utils.ExtractEphemeralExpiration(evt.Message)
	}
	if err := storeEventChat(ctx, repo, row, chat, senderUser, pushName, edited || channelEdit); err != nil {
		return err
	}
	message := &domainChatStorage.Message{
		ID: evt.Info.ID, ChatJID: row.JID, DeviceID: deviceID, Sender: sender.String(),
		Timestamp: row.LastMessageTime, IsFromMe: evt.Info.IsFromMe,
	}
	if edited {
		return storeEditedMessage(ctx, repo, message, protocol, evt.Info.Sender.ToNonAD().String())
	}
	message.Content = utils.ExtractMessageTextFromProto(evt.Message)
	messageMetadata(message, evt.Message)
	if message.Content == "" && message.MediaType == "" {
		return nil
	}
	if channelEdit {
		return repo.StoreHistoryEdit(ctx, &domainChatStorage.HistoryEdit{
			Message: *message, EventID: message.ID, EditedAt: evt.NewsletterMeta.EditTS,
		})
	}
	if referral := utils.ExtractExternalAdReply(evt.Message); referral != nil {
		if data, err := json.Marshal(referral); err == nil {
			message.ReferralMetadata = string(data)
		}
	}
	return repo.StoreMessage(message)
}

// ErrStoreSentMessage means the message row was not written: its transaction
// failed or never started. A later failure to refresh chat activity is
// returned without it.
var ErrStoreSentMessage = errors.New("failed to store message")

// StoreSentMessage writes the outgoing message before updating chat activity.
// If the operation expires between the two, the next chat write repairs the timestamp.
func StoreSentMessage(ctx context.Context, repo domainChatStorage.SentMessageStore, messageID, senderJID, recipientJID, content string, timestamp time.Time, msg *waE2E.Message) error {
	ctx = effectiveStorageContext(ctx, repo)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrStoreSentMessage, err)
	}
	jid, err := types.ParseJID(recipientJID)
	if err != nil {
		return fmt.Errorf("%w: invalid JID format: %w", ErrStoreSentMessage, err)
	}
	client := ClientFromContext(ctx)
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" {
		return fmt.Errorf("%w: %w", ErrStoreSentMessage, domainChatStorage.ErrMissingDeviceContext)
	}
	jid = NormalizeJIDFromLID(ctx, jid, client)
	message := &domainChatStorage.Message{
		ID: messageID, ChatJID: jid.String(), DeviceID: deviceID, Sender: senderJID,
		Content: content, Timestamp: timestamp, IsFromMe: true,
	}
	messageMetadata(message, msg)
	if err := repo.StoreSentMessage(ctx, message); err != nil {
		return fmt.Errorf("%w: %w", ErrStoreSentMessage, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	row := &domainChatStorage.Chat{DeviceID: deviceID, JID: message.ChatJID, LastMessageTime: timestamp}
	return storeEventChat(ctx, repo, row, jid, jid.User, "", false)
}

// revokeMessageByAuthor deletes a stored message only when the revoke event
// was sent by its author, by a group admin, or by this account. A peer who
// names another message id must not remove that row. The decision is recorded
// for Chatwoot forwarding, which runs after the row is gone and would otherwise
// be unable to tell the two apart.
func revokeMessageByAuthor(ctx context.Context, r domainChatStorage.MessageEventStore, deviceID, chatJID, sender string, evt *events.Message, revokedMessageID string) error {
	existing, err := r.GetMessageByIDChatAndDevice(deviceID, chatJID, revokedMessageID)
	if err != nil {
		return fmt.Errorf("failed to load message %s for revoke: %w", revokedMessageID, err)
	}
	eventID := evt.Info.ID
	rawSender := evt.Info.Sender.ToNonAD().String()
	fromMe := evt.Info.IsFromMe
	// This account may revoke anything it sends, including a message it never
	// stored or an admin delete made from the phone. A peer needs the
	// stored row to establish authorship or the admin delete of that author.
	authorized := fromMe
	if !authorized && existing != nil {
		authorized = domainChatStorage.MessageAuthorMatches(existing.Sender, existing.IsFromMe, sender, rawSender, fromMe) ||
			groupAdminRevoke(ctx, evt, existing.Sender)
	}
	if existing == nil && !authorized {
		// The row may already have been deleted by an authorized revoke whose
		// Chatwoot forward has not run. Do not replace that decision with false.
		NoteMessageRevokeAuthorization(deviceID, chatJID, revokedMessageID, false)
		NoteMessageEventAuthorization(deviceID, eventID, false)
		return nil
	}
	NoteMessageRevokeAuthorization(deviceID, chatJID, revokedMessageID, authorized)
	NoteMessageEventAuthorization(deviceID, eventID, authorized)
	if !authorized {
		logrus.Warnf("Ignoring revoke of message %s by %s: sender is not the author", revokedMessageID, sender)
		return nil
	}
	return r.DeleteMessageByDevice(deviceID, revokedMessageID, chatJID)
}

// groupAdminRevoke reports a group admin deleting another member's message.
// WhatsApp marks it edit="8" and names the author as the key participant. The
// sender sets both, so the revoker's admin role is checked with WhatsApp.
func groupAdminRevoke(ctx context.Context, evt *events.Message, storedSender string) bool {
	if evt == nil || evt.Info.Chat.Server != types.GroupServer || evt.Info.Edit != types.EditAttributeAdminRevoke {
		return false
	}
	author, err := types.ParseJID(utils.UnwrapMessage(evt.Message).GetProtocolMessage().GetKey().GetParticipant())
	if err != nil {
		return false
	}
	client := ClientFromContext(ctx)
	normalizedAuthor := NormalizeJIDFromLID(ctx, author, client).ToNonAD().String()
	return domainChatStorage.MessageAuthorMatches(storedSender, false, normalizedAuthor, author.ToNonAD().String(), false) &&
		IsGroupAdmin(ctx, client, evt.Info.Chat, evt.Info.Sender, evt.Info.SenderAlt)
}

// Only our own edits may create a stub when async storage of the original
// message is still pending. A peer must prove authorship against a stored row.
func storeEditedMessage(ctx context.Context, repo domainChatStorage.MessageEventStore, message *domainChatStorage.Message, protocol *waE2E.ProtocolMessage, rawSender string) error {
	eventID := message.ID
	message.ID = protocol.GetKey().GetID()
	if message.ID == "" {
		return nil
	}
	edited := protocol.GetEditedMessage()
	message.Timestamp = senderTimestamp(protocol.GetTimestampMS(), message.Timestamp, senderClockSkew)
	message.Content = utils.ExtractMessageTextFromProto(edited)
	messageMetadata(message, edited)
	applied, err := repo.ApplyMessageEdit(ctx, message, eventID, rawSender)
	if err != nil {
		return err
	}
	NoteMessageEventAuthorization(message.DeviceID, eventID, applied)
	return nil
}

const senderClockSkew = 5 * time.Second

// Sender clocks can drift across linked devices. Keep millisecond precision
// only when the sender's time is plausible relative to the envelope.
func senderTimestamp(ms int64, envelope time.Time, maxAhead time.Duration) time.Time {
	at := time.UnixMilli(ms)
	if delta := at.Sub(envelope); ms <= 0 || delta < -senderClockSkew || delta > maxAhead {
		return envelope
	}
	return at
}
