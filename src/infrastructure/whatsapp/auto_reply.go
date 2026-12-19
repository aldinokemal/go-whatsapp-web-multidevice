package whatsapp

import (
	"context"
	"errors"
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
	sender := OwnSenderJID(client)
	startMessageTask(ctx, autoReplySlots, 30*time.Second, func(ctx context.Context) {
		sendAutoReply(ctx, repo, client, sender, recipient, text, func(ctx context.Context, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
			return client.SendMessage(ctx, recipient, msg)
		})
	})
}

// sendAutoReply uses the account's send allowance like any other send. A reply
// that send pacing refuses is dropped: the contact's next message asks again.
func sendAutoReply(ctx context.Context, repo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client, sender string, recipient types.JID, text string, send func(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error)) {
	var hold *PacingHold
	if repo != nil {
		device, _ := DeviceFromContext(ctx)
		if device == nil {
			device = NewDeviceInstance("", client, nil)
		}
		var err error
		if hold, err = Pacing.Reserve(ctx, repo, client, device, recipient); err != nil {
			log.Infof("Auto-reply skipped: %v", err)
			return
		}
	}
	response, err := send(ctx, &waE2E.Message{Conversation: proto.String(text)})
	if err != nil {
		// whatsmeow checks its login before it prepares or writes a frame.
		hold.Failed(err, errors.Is(err, whatsmeow.ErrNotLoggedIn))
		log.Errorf("Failed to send auto-reply message: %v", err)
		return
	}
	hold.Sent()
	if repo == nil {
		return
	}
	// WhatsApp may answer close to the task's deadline. The row still has to
	// be written, or the reply would stop counting toward the allowance.
	storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err = hold.Store(func() error {
		return StoreSentMessage(storeCtx, repo, response.ID, sender, recipient.String(), text, response.Timestamp, nil)
	})
	if err != nil {
		log.Errorf("Failed to store auto-reply message in chat storage: %v", err)
	}
}
