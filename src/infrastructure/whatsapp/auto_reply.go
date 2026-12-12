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
	sender := OwnSenderJID(client)
	startMessageTask(ctx, autoReplySlots, 30*time.Second, func(ctx context.Context) {
		response, err := client.SendMessage(ctx, recipient, &waE2E.Message{Conversation: proto.String(text)})
		if err != nil {
			log.Errorf("Failed to send auto-reply message: %v", err)
			return
		}
		if repo != nil {
			if err := StoreSentMessage(ctx, repo, response.ID, sender, recipient.String(), text, response.Timestamp, nil); err != nil {
				log.Errorf("Failed to store auto-reply message in chat storage: %v", err)
			}
		}
	})
}
