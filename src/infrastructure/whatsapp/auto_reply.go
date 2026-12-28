package whatsapp

import (
	"context"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// whatsmeow unwraps EditedMessage and marks IsEdit. Legacy and decrypted
// edits carry a protocol message instead. Only new, typed DM text qualifies.
func shouldAutoReply(evt *events.Message) bool {
	if evt.Info.IsFromMe || evt.Info.IsGroup || !isPrivateChat(evt.Info.Chat) ||
		evt.Info.Chat.User == types.StatusBroadcastJID.User || !isPrivateChat(evt.Info.Sender) ||
		evt.IsEdit || evt.Info.Edit == types.EditAttributeMessageEdit {
		return false
	}
	msg := utils.UnwrapMessage(evt.Message)
	return msg.GetProtocolMessage() == nil && msg.GetSecretEncryptedMessage() == nil &&
		(msg.GetConversation() != "" || msg.GetExtendedTextMessage().GetText() != "")
}

func handleAutoReply(ctx context.Context, evt *events.Message, repo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	text := config.WhatsappAutoReplyMessage
	if text == "" || client == nil || !shouldAutoReply(evt) {
		return
	}

	recipient := evt.Info.Sender.ToNonAD()
	startMessageTask(ctx, autoReplySlots, 30*time.Second, func(ctx context.Context) {
		sendAutoReply(ctx, repo, recipient, text, func(ctx context.Context, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
			return client.SendMessage(ctx, recipient, msg, whatsmeow.SendRequestExtra{ID: SendMessageIDFromContext(ctx)})
		})
	})
}

// sendAutoReply uses the account's send allowance like any other send. A reply
// that send pacing refuses is dropped: the contact's next message asks again.
func sendAutoReply(ctx context.Context, repo domainChatStorage.IChatStorageRepository, recipient types.JID, text string, send func(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error)) {
	slot, _ := DeviceFromContext(ctx)
	device := slot.PairedSender()
	// Events share a snapshot. Each reply is a new send, never a handoff
	// from another reply that was admitted before a purge began.
	release, ok := device.beginSend(false)
	if !ok {
		return
	}
	defer release()
	ctx = ContextWithPacingID(ctx, device)
	hold, err := Pacing.Reserve(ctx, repo, device, recipient)
	if err != nil {
		log.Infof("Auto-reply skipped: %v", err)
		return
	}
	response, err := send(ctx, &waE2E.Message{Conversation: proto.String(text)})
	hold.Finish(response, err)
	if err != nil {
		log.Errorf("Failed to send auto-reply message: %v", err)
		return
	}
	if repo == nil {
		return
	}
	// An ACK can arrive at the task deadline. Keep the slot admitted through storage.
	storeCtx, cancel := context.WithTimeout(ContextWithDevice(context.WithoutCancel(ctx), device), 15*time.Second)
	defer cancel()
	if err := StoreSentMessage(storeCtx, repo, response.ID, device.JID(), recipient.String(), text, response.Timestamp, nil); err != nil {
		log.Errorf("Failed to store auto-reply message in chat storage: %v", err)
	}
}
