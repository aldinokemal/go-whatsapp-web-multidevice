package whatsapp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// MessageWebhookTimeout bounds payload preparation, including large downloads.
// HTTP delivery has a separate retry budget.
const MessageWebhookTimeout = 5 * time.Minute

var (
	incomingMessageTasks sync.WaitGroup
	messageWebhookSlots  = make(chan struct{}, 64)
	autoReplySlots       = make(chan struct{}, 16)
)

// Acquire before spawning so a slow receiver cannot accumulate goroutines.
// Only a full pool applies backpressure, after local storage. DisconnectAll
// waits for admitted work after removing the event handlers.
// It reports whether run was started.
func startMessageTask(ctx context.Context, slots chan struct{}, timeout time.Duration, run func(context.Context)) bool {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		log.Warnf("Message task cancelled before dispatch: %v", ctx.Err())
		return false
	}
	incomingMessageTasks.Go(func() {
		defer func() { <-slots }()
		workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		run(workCtx)
	})
	return true
}

func handleMessage(ctx context.Context, evt *events.Message, chatStorageRepo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client) {
	// The message itself follows as another event with the same ID.
	if isSenderKeyOnly(evt.Message) {
		return
	}

	// Keep message bodies, media keys and protocol secrets out of logs.
	// Escape metadata so sender-controlled fields cannot forge a second line.
	metaParts := buildMessageMetaParts(evt)
	log.Infof("Received message %s from %s (%s)",
		sanitizeLogText(evt.Info.ID),
		sanitizeLogText(evt.Info.SourceString()),
		sanitizeLogText(strings.Join(metaParts, ", ")),
	)

	// Materialize SecretEncryptedMessage{MESSAGE_EDIT} envelope (sent by recent
	// LID-migrated WhatsApp clients) into the legacy ProtocolMessage{MESSAGE_EDIT}
	// form, so chat storage, webhook, and auto-reply all use the existing
	// edit-handling paths unchanged. No-op when the envelope is absent or when
	// decryption fails.
	evt = materializeSecretEditMessage(ctx, evt, client)
	pollPayload := preparePollWebhookPayload(ctx, client, chatStorageRepo, evt)

	if isReactionMessage(evt) {
		ctx = effectiveStorageContext(ctx, chatStorageRepo)
		reaction, err := reactionFromEvent(ctx, evt)
		if err == nil && reaction != nil {
			ctx, err = storeReactionEvent(ctx, reaction, chatStorageRepo)
		}
		if err != nil {
			log.Errorf("Failed to store incoming reaction %s: %v", sanitizeLogText(evt.Info.ID), err)
		}

		handleWebhookForward(ctx, evt, client, pollPayload)
		return
	}

	if err := StoreMessageEvent(ctx, chatStorageRepo, evt); err != nil {
		// Log storage errors to avoid silent failures that could lead to data loss
		log.Errorf("Failed to store incoming message %s: %v", sanitizeLogText(evt.Info.ID), err)
	}

	// Auto-mark message as read if configured
	handleAutoMarkRead(ctx, evt, client)

	// Handle auto-reply if configured
	handleAutoReply(ctx, evt, chatStorageRepo, client)

	// Forward to webhook if configured
	handleWebhookForward(ctx, evt, client, pollPayload)
}

// isSenderKeyOnly reports an event that only hands over a group's encryption
// key. WhatsApp sends one with a member's first message in a group.
func isSenderKeyOnly(msg *waE2E.Message) bool {
	if msg.GetSenderKeyDistributionMessage() == nil && msg.GetFastRatchetKeySenderKeyDistributionMessage() == nil {
		return false
	}
	return !slices.ContainsFunc(populatedMessageFields(msg), func(field string) bool {
		return field != "senderKeyDistributionMessage" && field != "fastRatchetKeySenderKeyDistributionMessage" && field != "messageContextInfo"
	})
}

func buildMessageMetaParts(evt *events.Message) []string {
	metaParts := []string{
		fmt.Sprintf("pushname: %s", sanitizeLogText(evt.Info.PushName)),
		fmt.Sprintf("timestamp: %s", evt.Info.Timestamp),
	}
	if evt.Info.Type != "" {
		metaParts = append(metaParts, fmt.Sprintf("type: %s", evt.Info.Type))
	}
	if evt.Info.Category != "" {
		metaParts = append(metaParts, fmt.Sprintf("category: %s", evt.Info.Category))
	}
	if evt.IsViewOnce {
		metaParts = append(metaParts, "view once")
	}
	return metaParts
}

// sanitizeLogText escapes control characters (C0, DEL, C1) and the Unicode
// line and paragraph separators so one log record stays one line.
func sanitizeLogText(s string) string {
	if !strings.ContainsFunc(s, isLogControl) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else if isLogControl(r) {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func isLogControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}

// Only broadcasts bypass webhook media extraction. Keep their images in the
// private storage directory and honor status opt-out even for AD JIDs.
func shouldDownloadBroadcastImage(autoDownloadMedia, ignoreStatusMedia bool, chatJID types.JID) bool {
	return autoDownloadMedia && chatJID.Server == types.BroadcastServer &&
		(!ignoreStatusMedia || chatJID.IsBroadcastList())
}

type imageMediaExtractor func(context.Context, *whatsmeow.Client, string, whatsmeow.DownloadableMessage) (utils.ExtractedMedia, error)

func downloadBroadcastImage(ctx context.Context, evt *events.Message, client *whatsmeow.Client, extract imageMediaExtractor) {
	img := evt.Message.GetImageMessage()
	if img == nil || client == nil || !shouldDownloadBroadcastImage(config.WhatsappAutoDownloadMedia, config.WhatsappIgnoreStatusMedia, evt.Info.Chat) {
		return
	}
	startMessageTask(ctx, messageWebhookSlots, MessageWebhookTimeout, func(ctx context.Context) {
		if _, err := extract(ctx, client, config.PathStorages, img); err != nil {
			log.Errorf("Failed to download image for message %s: %v", sanitizeLogText(evt.Info.ID), utils.MediaErrorForLog(err))
		} else {
			log.Infof("Image downloaded for message %s", sanitizeLogText(evt.Info.ID))
		}
	})
}

// A read receipt on a status tells the poster that this account viewed it, so
// auto mark read leaves statuses unread, including those posted to a group.
// Compare the user and server so AD JIDs are skipped too.
func shouldAutoMarkRead(enabled bool, evt *events.Message) bool {
	chat := evt.Info.Chat
	isStatus := chat.Server == types.BroadcastServer && chat.User == types.StatusBroadcastJID.User || utils.IsGroupStatus(evt.Message)
	return enabled && !evt.Info.IsFromMe && !isStatus
}

func handleAutoMarkRead(ctx context.Context, evt *events.Message, client *whatsmeow.Client) {
	if client == nil || !shouldAutoMarkRead(config.WhatsappAutoMarkRead, evt) {
		return
	}

	// Mark the message as read
	messageIDs := []types.MessageID{evt.Info.ID}
	timestamp := time.Now()
	chat := evt.Info.Chat
	sender := evt.Info.Sender

	if err := client.MarkRead(ctx, messageIDs, timestamp, chat, sender); err != nil {
		log.Warnf("Failed to mark message %s as read: %v", sanitizeLogText(evt.Info.ID), err)
	} else {
		log.Debugf("Marked message %s as read", sanitizeLogText(evt.Info.ID))
	}
}

// materializeSecretEditMessage decrypts a SecretEncryptedMessage{MESSAGE_EDIT}
// envelope into its inner ProtocolMessage{MESSAGE_EDIT} form so downstream
// consumers (chat storage, webhook payload builder, auto-reply) can rely on
// the legacy edit-handling code paths unchanged. Returns the original event
// when no envelope is present, when the client is nil, or when decryption
// fails — preserving existing behavior in every other case.
func materializeSecretEditMessage(ctx context.Context, evt *events.Message, client *whatsmeow.Client) *events.Message {
	if evt == nil || evt.Message == nil || client == nil {
		return evt
	}
	msg := utils.UnwrapMessage(evt.Message)
	sem := msg.GetSecretEncryptedMessage()
	if sem == nil || sem.GetSecretEncType() != waE2E.SecretEncryptedMessage_MESSAGE_EDIT {
		return evt
	}
	cloned := *evt
	cloned.Message = msg
	decrypted, err := client.DecryptSecretEncryptedMessage(ctx, &cloned)
	if err != nil {
		targetID := ""
		if k := sem.GetTargetMessageKey(); k != nil {
			targetID = k.GetID()
		}
		log.Warnf("Failed to decrypt SecretEncryptedMessage(MESSAGE_EDIT) for %s (target=%s): %v", sanitizeLogText(evt.Info.ID), sanitizeLogText(targetID), err)
		return evt
	}
	if decrypted == nil {
		return evt
	}
	cloned.IsEdit = true
	cloned.Message = decrypted
	return &cloned
}

func handleWebhookForward(ctx context.Context, evt *events.Message, client *whatsmeow.Client, preparedPoll ...*webhookPollPayload) {
	// Skip webhook for protocol messages that are internal sync messages
	if protocolMessage := evt.Message.GetProtocolMessage(); protocolMessage != nil {
		protocolType := protocolMessage.GetType().String()
		// Only allow REVOKE and MESSAGE_EDIT through - skip all other protocol messages
		// (HISTORY_SYNC_NOTIFICATION, APP_STATE_SYNC_KEY_SHARE, EPHEMERAL_SYNC_RESPONSE, etc.)
		switch protocolType {
		case "REVOKE", "MESSAGE_EDIT":
			// These are meaningful user actions, allow webhook
		default:
			log.Debugf("Skipping webhook for protocol message type: %s", protocolType)
			return
		}
	}

	// Broadcast/status messages are never forwarded, regardless of Chatwoot:
	// the Chatwoot pipeline rejects status@broadcast (a relayed status post
	// would only spawn a noise "Status" contact), and plain webhook consumers
	// must not receive broadcast noise just because Chatwoot is enabled.
	if evt.Info.Chat.Server == types.BroadcastServer || evt.Info.Sender.Server == types.BroadcastServer {
		downloadBroadcastImage(ctx, evt, client, utils.ExtractMedia)
		return
	}

	// Reserved here, where a device's messages still arrive one by one.
	var turn *chatwootTurn
	if config.ChatwootEnabled {
		deviceID := ""
		if instance, ok := DeviceFromContext(ctx); ok && instance != nil {
			deviceID = instance.ID()
		}
		// The chat Chatwoot knows: WhatsApp can deliver one contact's messages
		// under both its LID and its phone JID.
		chat := NormalizeJIDFromLID(ctx, evt.Info.Chat, client).ToNonAD()
		turn = chatwootChatTurns.reserve(deviceID, chat.String())
		ctx = contextWithChatwootTurn(ctx, turn)
	}
	started := startMessageTask(ctx, messageWebhookSlots, MessageWebhookTimeout, func(ctx context.Context) {
		defer func() {
			if turn != nil && !turn.handedOver {
				turn.finish()
			}
		}()
		if err := forwardMessageToWebhook(ctx, client, evt, preparedPoll...); err != nil {
			logrus.Error("Failed to forward message to webhook: ", err)
		}
	})
	if turn != nil && !started {
		turn.finish()
	}
}
