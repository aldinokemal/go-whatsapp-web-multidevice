package whatsapp

import (
	"context"
	"fmt"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type removedReactionCtxKey struct{}

// withRemovedReactionEmoji captures the reaction before storage marks it removed.
func withRemovedReactionEmoji(ctx context.Context, reaction *domainChatStorage.Reaction, repo domainChatStorage.IChatStorageRepository) context.Context {
	if reaction == nil || reaction.Emoji != "" {
		return ctx
	}
	stored, err := repo.GetReaction(ctx, reaction)
	if err != nil {
		log.Warnf("Failed to resolve removed reaction for %s: %v", sanitizeLogText(reaction.MessageID), err)
		return ctx
	}
	if stored == nil || stored.Emoji == "" {
		return ctx
	}
	return context.WithValue(ctx, removedReactionCtxKey{}, stored.Emoji)
}

func removedReactionEmojiFromContext(ctx context.Context) string {
	emoji, _ := ctx.Value(removedReactionCtxKey{}).(string)
	return emoji
}

func reactionFromEvent(ctx context.Context, evt *events.Message) (*domainChatStorage.Reaction, error) {
	if evt == nil || evt.Message == nil {
		return nil, nil
	}

	msg := utils.UnwrapMessage(evt.Message)
	reactionMessage := msg.GetReactionMessage()
	if reactionMessage == nil {
		return nil, nil
	}

	key := reactionMessage.GetKey()
	if key == nil || key.GetID() == "" {
		logrus.Debugf("Skipping reaction event %s - missing reacted message id", evt.Info.ID)
		return nil, nil
	}

	client := ClientFromContext(ctx)
	deviceID := StorageDeviceID(ctx, client)
	if deviceID == "" {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}

	chatJID := evt.Info.Chat
	if chatJID.IsEmpty() && key.GetRemoteJID() != "" {
		parsed, err := types.ParseJID(key.GetRemoteJID())
		if err != nil {
			return nil, fmt.Errorf("failed to parse reaction chat jid %q: %w", key.GetRemoteJID(), err)
		}
		chatJID = parsed
	}
	if chatJID.IsEmpty() {
		return nil, fmt.Errorf("reaction chat jid is required")
	}
	normalizedChatJID := NormalizeJIDFromLID(ctx, chatJID, client)

	reactorJID := evt.Info.Sender
	if reactorJID.IsEmpty() && evt.Info.IsFromMe && client != nil && client.Store != nil && client.Store.ID != nil {
		reactorJID = client.Store.ID.ToNonAD()
	}
	if reactorJID.IsEmpty() {
		return nil, fmt.Errorf("reaction sender jid is required")
	}
	normalizedReactorJID := NormalizeJIDFromLID(ctx, reactorJID, client)

	return &domainChatStorage.Reaction{
		MessageID:  key.GetID(),
		ChatJID:    normalizedChatJID.String(),
		DeviceID:   deviceID,
		ReactorJID: normalizedReactorJID.ToNonAD().String(),
		Emoji:      reactionMessage.GetText(),
		IsFromMe:   evt.Info.IsFromMe,
		Timestamp:  reactionTimestamp(reactionMessage, evt.Info.Timestamp),
	}, nil
}

func reactionTimestamp(reaction *waE2E.ReactionMessage, fallback time.Time) time.Time {
	if ms := reaction.GetSenderTimestampMS(); ms > 0 {
		return time.UnixMilli(ms)
	}
	return fallback
}
