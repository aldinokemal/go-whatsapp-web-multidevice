package whatsapp

import (
	"context"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// NormalizeJIDFromLID converts @lid JIDs to their corresponding @s.whatsapp.net JIDs
// Returns the original JID if it's not an @lid or if LID lookup fails
func NormalizeJIDFromLID(ctx context.Context, jid types.JID, client *whatsmeow.Client) types.JID {
	return utils.ResolveLIDToPhone(ctx, jid, client)
}

// EventAddresses resolves the peer of a direct chat from its WhatsApp message
// source. Incoming DMs carry the sender alternate, outgoing DMs the recipient
// alternate. A group participant or a quoted key cannot identify the chat.
func EventAddresses(ctx context.Context, client *whatsmeow.Client, source types.MessageSource, chat, sender types.JID) (canonicalChat, canonicalSender, lid types.JID) {
	canonicalChat = chat
	if chat.User != "" && (chat.Server == types.HiddenUserServer || chat.Server == types.DefaultUserServer) {
		peer := chat.ToNonAD()
		var alt types.JID
		if !source.IsGroup && source.Chat.ToNonAD() == peer {
			if source.IsFromMe {
				alt = source.RecipientAlt.ToNonAD()
			} else if source.Sender.ToNonAD() == peer {
				alt = source.SenderAlt.ToNonAD()
			}
		}
		canonicalChat = peer
		if peer.Server == types.HiddenUserServer {
			lid = peer
			if alt.Server == types.DefaultUserServer && alt.User != "" {
				canonicalChat = alt
			} else {
				canonicalChat = NormalizeJIDFromLID(ctx, peer, client)
			}
		} else if alt.Server == types.HiddenUserServer && alt.User != "" {
			lid = alt
		}
	}
	if sender.ToNonAD() == chat.ToNonAD() {
		canonicalSender = canonicalChat
	} else {
		canonicalSender = NormalizeJIDFromLID(ctx, sender, client).ToNonAD()
	}
	return
}

type chatwootQuoteChatKey struct{}

// WithChatwootQuote restricts agent replies to the delivered chat. Numeric
// Chatwoot quotes must also match the chat recorded on their message link.
func WithChatwootQuote(ctx context.Context, linkChat string) context.Context {
	return context.WithValue(ctx, chatwootQuoteChatKey{}, linkChat)
}

// ReplyChatAllowed checks the actual quoted row after recipient validation.
func ReplyChatAllowed(ctx context.Context, recipient, storedChat string) bool {
	linkChat, restricted := ctx.Value(chatwootQuoteChatKey{}).(string)
	if !restricted {
		return true
	}
	return chatwootSameChat(ctx, recipient, storedChat) && (linkChat == "" || chatwootSameChat(ctx, recipient, linkChat))
}

// chatwootSameChat reports whether two JIDs name the same chat. An @lid side
// is mapped to its phone JID by the sending device, as the send path does.
func chatwootSameChat(ctx context.Context, a, b string) bool {
	jidA, errA := utils.ParseJID(a)
	jidB, errB := utils.ParseJID(b)
	if errA != nil || errB != nil {
		return false
	}
	client := ClientFromContext(ctx)
	return utils.ResolveLIDToPhone(ctx, jidA, client).ToNonAD() == utils.ResolveLIDToPhone(ctx, jidB, client).ToNonAD()
}
