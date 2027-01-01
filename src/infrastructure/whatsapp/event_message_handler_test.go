package whatsapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

func TestHandleMessageReactionStoresReactionAndForwardsWebhook(t *testing.T) {
	originalWebhookURLs := config.WhatsappWebhook
	originalWebhookEvents := config.WhatsappWebhookEvents
	originalAutoReply := config.WhatsappAutoReplyMessage
	originalAutoMarkRead := config.WhatsappAutoMarkRead
	originalSubmit := submitWebhookFn
	originalLog := log
	defer func() {
		config.WhatsappWebhook = originalWebhookURLs
		config.WhatsappWebhookEvents = originalWebhookEvents
		config.WhatsappAutoReplyMessage = originalAutoReply
		config.WhatsappAutoMarkRead = originalAutoMarkRead
		submitWebhookFn = originalSubmit
		log = originalLog
	}()

	log = waLog.Noop
	config.WhatsappWebhook = []string{"https://example.test/webhook"}
	config.WhatsappWebhookEvents = nil
	config.WhatsappAutoReplyMessage = ""
	config.WhatsappAutoMarkRead = false

	repo := &messageHandlerRepoSpy{IChatStorageRepository: eventTestStore(t)}
	done := make(chan map[string]any, 1)
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		done <- payload
		return nil
	}

	evt := reactionEventForTest("reaction-event-1", "msg-1", "\U0001f44d")
	handleMessage(ContextWithDevice(t.Context(), NewDeviceInstance("slot", nil, nil)), evt, repo, nil)

	if got := repo.createReactionCount(); got != 1 {
		t.Fatalf("expected reaction path to call ApplyReaction once, got %d", got)
	}
	if got := repo.createMessageCount(); got != 0 {
		t.Fatalf("expected reaction path not to call StoreMessage, got %d", got)
	}

	select {
	case payload := <-done:
		if got := payload["event"]; got != EventTypeMessageReaction {
			t.Fatalf("expected webhook event %q, got %v", EventTypeMessageReaction, got)
		}
		eventPayload, ok := payload["payload"].(map[string]any)
		if !ok {
			t.Fatalf("expected payload map, got %T", payload["payload"])
		}
		if got := eventPayload["reaction"]; got != "\U0001f44d" {
			t.Fatalf("expected reaction in webhook payload, got %v", got)
		}
		if got := eventPayload["reacted_message_id"]; got != "msg-1" {
			t.Fatalf("expected reacted message id, got %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for webhook submission")
	}
}

// Simulate a replacement committed immediately before the removal write.
type replaceBeforeRemoval struct {
	domainChatStorage.IChatStorageRepository
}

func (r replaceBeforeRemoval) RemoveReaction(ctx context.Context, removal *domainChatStorage.Reaction) (string, error) {
	replacement := *removal
	replacement.Emoji = "❤️"
	replacement.Timestamp = removal.Timestamp.Add(-time.Second)
	if err := r.StoreReaction(&replacement); err != nil {
		return "", err
	}
	return r.IChatStorageRepository.RemoveReaction(ctx, removal)
}

func TestHandleMessageReactionRemovalCarriesRemovedEmoji(t *testing.T) {
	originalWebhookURLs, originalWebhookEvents := config.WhatsappWebhook, config.WhatsappWebhookEvents
	originalSubmit, originalLog := submitWebhookFn, log
	defer func() {
		config.WhatsappWebhook, config.WhatsappWebhookEvents = originalWebhookURLs, originalWebhookEvents
		submitWebhookFn, log = originalSubmit, originalLog
	}()
	log = waLog.Noop
	config.WhatsappWebhook = []string{"https://example.test/webhook"}
	config.WhatsappWebhookEvents = nil
	done := make(chan map[string]any, 1)
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		done <- payload
		return nil
	}
	repo := eventTestStore(t)
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("slot", nil, nil))
	add := reactionEventForTest("add", "msg-1", "👍")
	stored, err := reactionFromEvent(ctx, add)
	require.NoError(t, err)
	require.NoError(t, repo.StoreReaction(stored))

	// A delayed removal must not claim the newer emoji was removed.
	removal := reactionEventForTest("late", "msg-1", "")
	removal.Info.Timestamp = add.Info.Timestamp.Add(-time.Second)
	handleMessage(ctx, removal, repo, nil)
	select {
	case delivered := <-done:
		payload := delivered["payload"].(map[string]any)
		require.NotContains(t, payload, "removed_reaction")
		got, err := repo.GetReaction(ctx, stored)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, "👍", got.Emoji)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for delayed removal webhook")
	}

	removal = reactionEventForTest("removal", "msg-1", "")
	removal.Info.Timestamp = add.Info.Timestamp.Add(2 * time.Second)
	handleMessage(ctx, removal, replaceBeforeRemoval{repo}, nil)
	select {
	case delivered := <-done:
		payload := delivered["payload"].(map[string]any)
		if payload["reaction"] != "" || payload["removed_reaction"] != "❤️" {
			t.Fatalf("unexpected removal payload: %+v", payload)
		}
		if got := buildReactionChatwootContent(payload, "Alice"); got != "Alice removed ❤️" {
			t.Fatalf("unexpected Chatwoot note: %q", got)
		}
		got, err := repo.GetReaction(ctx, stored)
		require.NoError(t, err)
		require.Nil(t, got)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reaction webhook")
	}
}

func TestReactionRemovalWithoutStoredEmoji(t *testing.T) {
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("slot", nil, nil))
	evt := reactionEventForTest("removal", "msg-1", "")
	reaction, err := reactionFromEvent(ctx, evt)
	require.NoError(t, err)
	ctx, err = storeReactionEvent(ctx, reaction, eventTestStore(t))
	require.NoError(t, err)
	_, payload := buildEventPayload(ctx, nil, evt)
	if _, ok := payload["removed_reaction"]; ok {
		t.Fatalf("unexpected removed reaction: %+v", payload)
	}
	if got := buildReactionChatwootContent(payload, "Alice"); got != "Alice removed a reaction" {
		t.Fatalf("unexpected Chatwoot note: %q", got)
	}
}

func TestHandleMessagePersistsPollBeforeForwardingWebhook(t *testing.T) {
	originalWebhookURLs := config.WhatsappWebhook
	originalWebhookEvents := config.WhatsappWebhookEvents
	originalSubmit := submitWebhookFn
	originalLog := log
	defer func() {
		config.WhatsappWebhook = originalWebhookURLs
		config.WhatsappWebhookEvents = originalWebhookEvents
		submitWebhookFn = originalSubmit
		log = originalLog
	}()
	log = waLog.Noop
	config.WhatsappWebhook = []string{"https://example.test/webhook"}
	config.WhatsappWebhookEvents = nil

	repo := deleteBeforePollWrite{eventTestStore(t)}
	done := make(chan map[string]any, 1)
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		done <- payload
		return nil
	}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("device-a", nil, nil))
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: types.NewJID("120363000000", types.GroupServer)},
			ID:            "POLL-HANDLER-1",
			Timestamp:     time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{
			Name: protoString("Lunch?"),
			Options: []*waE2E.PollCreationMessage_Option{
				{OptionName: protoString("Pizza")},
				{OptionName: protoString("Sushi")},
			},
		}},
	}

	handleMessage(ctx, evt, repo, nil)
	select {
	case delivered := <-done:
		payload := delivered["payload"].(map[string]any)
		poll, ok := payload["poll"].(*webhookPollPayload)
		if !ok || poll.Type != "creation" || len(poll.Options) != 2 || payload["body"] != "Poll: Lunch?" {
			t.Fatalf("unexpected webhook payload: %+v", payload)
		}
		chat := evt.Info.Chat.String()
		message, err := repo.GetMessageByIDChatAndDevice("device-a", chat, evt.Info.ID)
		require.NoError(t, err)
		require.NotNil(t, message)
		definition, err := repo.GetPollDefinition("device-a", chat, evt.Info.ID)
		require.NoError(t, err)
		require.NotNil(t, definition, "a surviving poll needs its options after a same-second deletion")
		require.Equal(t, "v3", definition.Version)
		require.Len(t, definition.Options, 2)
		require.Equal(t, "Sushi", definition.Options[1].Name)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for poll webhook")
	}
}

func TestHandleWebhookForwardSkipsBroadcastRegardlessOfChatwoot(t *testing.T) {
	originalWebhookURLs := config.WhatsappWebhook
	originalWebhookEvents := config.WhatsappWebhookEvents
	originalChatwootEnabled := config.ChatwootEnabled
	originalSubmit := submitWebhookFn
	originalLog := log
	defer func() {
		config.WhatsappWebhook = originalWebhookURLs
		config.WhatsappWebhookEvents = originalWebhookEvents
		config.ChatwootEnabled = originalChatwootEnabled
		submitWebhookFn = originalSubmit
		log = originalLog
	}()

	log = waLog.Noop
	config.WhatsappWebhook = []string{"https://example.test/webhook"}
	config.WhatsappWebhookEvents = nil

	delivered := make(chan map[string]any, 8)
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		delivered <- payload
		return nil
	}

	// Broadcast/status messages must never reach webhooks, whether Chatwoot is
	// enabled or not: the Chatwoot pipeline rejects status@broadcast anyway,
	// and plain webhook consumers must not start receiving broadcast noise
	// just because Chatwoot is turned on (regression from PR #671).
	statusChat := types.NewJID("status", types.BroadcastServer)
	for _, chatwootEnabled := range []bool{false, true} {
		config.ChatwootEnabled = chatwootEnabled
		handleWebhookForward(context.Background(), textEventForTest("broadcast-1", statusChat), nil)
	}

	// Control: a regular DM must still be forwarded, so the guard is proven
	// to filter broadcasts specifically rather than everything.
	config.ChatwootEnabled = false
	dmChat := types.NewJID("628123456789", types.DefaultUserServer)
	handleWebhookForward(context.Background(), textEventForTest("dm-1", dmChat), nil)

	select {
	case payload := <-delivered:
		eventPayload, ok := payload["payload"].(map[string]any)
		if !ok {
			t.Fatalf("expected payload map, got %T", payload["payload"])
		}
		if got := eventPayload["id"]; got != "dm-1" {
			t.Fatalf("expected control message dm-1 to be forwarded, got %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for control message webhook submission")
	}

	// Give any (buggy) broadcast forwarding goroutines time to land, then
	// assert nothing else was delivered.
	time.Sleep(200 * time.Millisecond)
	select {
	case payload := <-delivered:
		t.Fatalf("broadcast message was forwarded to webhook: %+v", payload)
	default:
	}
}

func textEventForTest(eventID string, chat types.JID) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     chat,
				Sender:   types.NewJID("628111111111", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        eventID,
			Timestamp: time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			Conversation: protoString("hello"),
		},
	}
}

type messageHandlerRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	mu                  sync.Mutex
	createMessageCalls  int
	createReactionCalls int
}

func (r *messageHandlerRepoSpy) StoreMessage(*domainChatStorage.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createMessageCalls++
	return nil
}

func (r *messageHandlerRepoSpy) ApplyReaction(*domainChatStorage.Reaction) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.createReactionCalls++
	return true, nil
}

func (r *messageHandlerRepoSpy) createMessageCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createMessageCalls
}

func (r *messageHandlerRepoSpy) createReactionCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createReactionCalls
}

func reactionEventForTest(eventID, targetID, emoji string) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("628123456789", types.DefaultUserServer),
				Sender:   types.NewJID("628111111111", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        eventID,
			Timestamp: time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ReactionMessage: &waE2E.ReactionMessage{
				Key: &waCommon.MessageKey{
					RemoteJID: protoString("628123456789@s.whatsapp.net"),
					FromMe:    protoBool(false),
					ID:        protoString(targetID),
				},
				Text: protoString(emoji),
			},
		},
	}
}

type captureLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *captureLogger) Infof(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(msg, args...))
}

func (l *captureLogger) Errorf(msg string, args ...any) { l.Infof(msg, args...) }
func (l *captureLogger) Warnf(msg string, args ...any)  { l.Infof(msg, args...) }
func (l *captureLogger) Debugf(string, ...any)          {}
func (l *captureLogger) Sub(string) waLog.Logger        { return l }

func TestHandleMessageLogDoesNotSplitOnSenderNewline(t *testing.T) {
	originalLog := log
	originalAutoReply := config.WhatsappAutoReplyMessage
	originalAutoMarkRead := config.WhatsappAutoMarkRead
	originalWebhook := append([]string(nil), config.WhatsappWebhook...)
	originalChatwoot := config.ChatwootEnabled
	t.Cleanup(func() {
		log = originalLog
		config.WhatsappAutoReplyMessage = originalAutoReply
		config.WhatsappAutoMarkRead = originalAutoMarkRead
		config.WhatsappWebhook = originalWebhook
		config.ChatwootEnabled = originalChatwoot
	})

	capture := &captureLogger{}
	log = capture
	config.WhatsappAutoReplyMessage = ""
	config.WhatsappAutoMarkRead = false
	config.WhatsappWebhook = nil
	config.ChatwootEnabled = false

	const forged = "INFO forged-entry"
	pushName := "Alice\r\n" + forged + "\x1b[31m\u0085\u009b\u2028\u2029 …"
	// A status broadcast chat returns from handleWebhookForward before it
	// spawns the forwarding goroutine, which would race with t.Cleanup.
	evt := textEventForTest("log-newline-1\nINFO forged-id", types.StatusBroadcastJID)
	evt.Info.PushName = pushName
	evt.Info.Sender = types.NewJID("62811\n999", types.DefaultUserServer)
	// The protobuf text format keeps U+2028 and U+2029 in the body unescaped.
	evt.Message.Conversation = protoString("body\u2028INFO forged-body\u2029")

	handleMessage(ContextWithDevice(t.Context(), NewDeviceInstance("slot", nil, nil)), evt, &messageHandlerRepoSpy{IChatStorageRepository: eventTestStore(t)}, nil)

	capture.mu.Lock()
	lines := append([]string(nil), capture.lines...)
	capture.mu.Unlock()

	var received []string
	for _, line := range lines {
		if strings.Contains(line, "Received message") {
			received = append(received, line)
		}
	}
	if len(received) != 1 {
		t.Fatalf("expected one received-message record, got %d: %#v", len(received), lines)
	}
	record := received[0]
	// A stdout logger writes the formatted record plus one trailing newline.
	// A CR/LF inside the sender name would show up as an extra line here.
	written := record + "\n"
	writtenLines := strings.Split(strings.TrimSuffix(written, "\n"), "\n")
	if len(writtenLines) != 1 {
		t.Fatalf("sender name forged an extra log line: %#v", writtenLines)
	}
	if strings.ContainsAny(record, "\r\n\u0085\u009b\u2028\u2029") || strings.Contains(record, "\x1b") {
		t.Fatalf("log record still contains control characters: %q", record)
	}
	if !strings.Contains(record, "Alice") || !strings.Contains(record, forged) || !strings.Contains(record, `\x1b[31m\u0085\u009b\u2028\u2029 …`) {
		t.Fatalf("sender name missing from the same log line: %q", record)
	}
	if !strings.Contains(record, `log-newline-1\nINFO forged-id`) {
		t.Fatalf("message id was not escaped onto the same line: %q", record)
	}
	if !strings.Contains(record, `62811\n999`) {
		t.Fatalf("sender jid was not escaped onto the same line: %q", record)
	}
	if strings.Contains(record, "forged-body") {
		t.Fatalf("private message body leaked into log: %q", record)
	}
	if evt.Info.PushName != pushName {
		t.Fatalf("push name was mutated: %q", evt.Info.PushName)
	}
}

func TestBroadcastImageDownloadLogsOnlyMessageID(t *testing.T) {
	originalLog, originalAutoDownload := log, config.WhatsappAutoDownloadMedia
	t.Cleanup(func() { log, config.WhatsappAutoDownloadMedia = originalLog, originalAutoDownload })
	capture := &captureLogger{}
	log, config.WhatsappAutoDownloadMedia = capture, true

	image := &waE2E.ImageMessage{Caption: protoString("family-photo")}
	event := &events.Message{
		Info:    types.MessageInfo{ID: "image-123", MessageSource: types.MessageSource{Chat: types.NewJID("123456789", types.BroadcastServer)}},
		Message: &waE2E.Message{ImageMessage: image},
	}
	extract := func(ctx context.Context, _ *whatsmeow.Client, path string, media whatsmeow.DownloadableMessage) (utils.ExtractedMedia, error) {
		if media != image || path != config.PathStorages {
			t.Error("expected the incoming broadcast image to be downloaded privately")
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) <= 30*time.Second {
			t.Error("image download needs its own bounded media deadline")
		}
		return utils.ExtractedMedia{MediaPath: "storages/image-family-photo.jpg", Caption: image.GetCaption()}, nil
	}
	downloadBroadcastImage(t.Context(), event, &whatsmeow.Client{}, extract)
	incomingMessageTasks.Wait()

	if len(capture.lines) != 1 || capture.lines[0] != "Image downloaded for message image-123" {
		t.Fatalf("unexpected download log: %q", capture.lines)
	}
}

func TestOnlyBroadcastImagesNeedASeparateDownload(t *testing.T) {
	status := types.StatusBroadcastJID
	status.Device = 1
	list := types.NewJID("123456789", types.BroadcastServer)
	dm := types.NewJID("628123456789", types.DefaultUserServer)
	if shouldDownloadBroadcastImage(false, false, list) || shouldDownloadBroadcastImage(true, true, status) ||
		shouldDownloadBroadcastImage(true, false, dm) {
		t.Fatal("unexpected disabled, ignored, or duplicate image download")
	}
	if !shouldDownloadBroadcastImage(true, false, status) || !shouldDownloadBroadcastImage(true, true, list) {
		t.Fatal("expected enabled status and broadcast downloads")
	}
}

func TestAutoMarkReadSkipsStatusBroadcasts(t *testing.T) {
	adStatus := types.StatusBroadcastJID
	adStatus.Device = 1
	list := types.NewJID("123456789", types.BroadcastServer)
	dm := types.NewJID("628123456789", types.DefaultUserServer)
	group := types.NewJID("120363000000000000", types.GroupServer)

	for _, chat := range []types.JID{types.StatusBroadcastJID, adStatus} {
		if shouldAutoMarkRead(true, textEventForTest("status-1", chat)) {
			t.Fatalf("status from %s would be marked as viewed", chat)
		}
	}
	for _, chat := range []types.JID{dm, group, list} {
		if !shouldAutoMarkRead(true, textEventForTest("msg-1", chat)) {
			t.Fatalf("expected incoming message in %s to be marked read", chat)
		}
	}
	if shouldAutoMarkRead(false, textEventForTest("msg-2", dm)) {
		t.Fatal("marked read while auto mark read is disabled")
	}
	own := textEventForTest("msg-3", dm)
	own.Info.IsFromMe = true
	if shouldAutoMarkRead(true, own) {
		t.Fatal("marked our own message as read")
	}
}

func TestMessageTaskBoundsAndDrainsWork(t *testing.T) {
	original := log
	log = waLog.Noop
	t.Cleanup(func() { log = original })

	slots := make(chan struct{}, 1)
	release := make(chan struct{})
	startMessageTask(t.Context(), slots, time.Second, func(ctx context.Context) {
		select {
		case <-release:
		case <-ctx.Done():
			t.Error("worker blocked the event handler")
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	startMessageTask(ctx, slots, time.Second, func(context.Context) {
		t.Error("cancelled task ran despite a full pool")
	})
	close(release)
	incomingMessageTasks.Wait()
	if len(slots) != 0 {
		t.Fatal("worker did not release its slot")
	}
}

func TestAutoReplyOnlyForNewPrivateText(t *testing.T) {
	dm := types.NewJID("628123456789", types.DefaultUserServer)
	evt := textEventForTest("new", dm)
	if !shouldAutoReply(evt) {
		t.Fatal("new direct message should trigger auto-reply")
	}
	evt.IsEdit = true
	if shouldAutoReply(evt) {
		t.Fatal("unwrapped edit should not trigger auto-reply")
	}
	evt.IsEdit = false
	evt.Info.Edit = types.EditAttributeMessageEdit
	if shouldAutoReply(evt) {
		t.Fatal("edit attribute should suppress auto-reply")
	}
	evt.Info.Edit = types.EditAttributeEmpty
	evt.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: evt.Message,
	}}
	if shouldAutoReply(evt) {
		t.Fatal("protocol edit should not trigger auto-reply")
	}
	evt.Message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: protoString("caption")}}
	if shouldAutoReply(evt) {
		t.Fatal("caption should not trigger auto-reply")
	}
	evt.Message = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: protoString("text")}}
	evt.Info.Chat = types.NewJID("123", types.HiddenUserServer)
	if !shouldAutoReply(evt) {
		t.Fatal("extended text in a LID DM should trigger auto-reply")
	}
	evt.Info.IsFromMe = true
	if shouldAutoReply(evt) {
		t.Fatal("own message should not trigger auto-reply")
	}
	evt.Info.IsFromMe = false
	for _, chat := range []types.JID{types.StatusBroadcastJID, types.NewJID("123", types.BroadcastServer), types.NewJID("123", types.GroupServer)} {
		evt.Info.Chat = chat
		if shouldAutoReply(evt) {
			t.Fatalf("unexpected auto-reply to %s", chat)
		}
	}
}

// WhatsApp hands over a group's encryption key with a member's first message.
// whatsmeow reports the key and the message as two events with the same ID.
func TestHandleMessageSkipsSenderKeyOnlyEvents(t *testing.T) {
	urls, webhookEvents, submit, originalLog := config.WhatsappWebhook, config.WhatsappWebhookEvents, submitWebhookFn, log
	t.Cleanup(func() {
		config.WhatsappWebhook, config.WhatsappWebhookEvents, submitWebhookFn, log = urls, webhookEvents, submit, originalLog
	})
	log = waLog.Noop
	config.WhatsappWebhook, config.WhatsappWebhookEvents = []string{"https://example.test/webhook"}, nil
	done := make(chan map[string]any, 4)
	submitWebhookFn = func(_ context.Context, payload map[string]any, _ string, _ *domainChatStorage.DeviceWebhookConfig) error {
		done <- payload
		return nil
	}
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("slot", nil, nil))
	repo := eventTestStore(t)
	key := &waE2E.SenderKeyDistributionMessage{GroupID: protoString(statusGroup.String()), AxolotlSenderKeyDistributionMessage: []byte("key")}
	secret := &waE2E.MessageContextInfo{MessageSecret: []byte("secret")}
	deliver := func(msg *waE2E.Message) {
		evt := textEventForTest("first", statusGroup)
		evt.Message = msg
		handleMessage(ctx, evt, repo, nil)
	}

	deliver(&waE2E.Message{SenderKeyDistributionMessage: key, MessageContextInfo: secret})
	deliver(&waE2E.Message{FastRatchetKeySenderKeyDistributionMessage: key})
	// A single-part message carries the key next to its content.
	deliver(&waE2E.Message{SenderKeyDistributionMessage: key, Conversation: protoString("hello")})

	incomingMessageTasks.Wait()
	require.Len(t, done, 1)
	require.Equal(t, "hello", (<-done)["payload"].(map[string]any)["body"])
}
