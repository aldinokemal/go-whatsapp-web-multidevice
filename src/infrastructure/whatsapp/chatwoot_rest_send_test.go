package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestRESTFileMirrorQueuesWhenUploadsAreBusy(t *testing.T) {
	oldDir, oldResolve := config.PathStorages, getChatwootClientFn
	t.Cleanup(func() { config.PathStorages, getChatwootClientFn = oldDir, oldResolve })
	config.PathStorages = t.TempDir()
	device := companionInstance("support", "6281777000021", 28)
	repo := &chatwootForwardQueueTestRepo{}
	device.SetChatStorage(repo)
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}
	getChatwootClientFn = func(slot string) (*chatwoot.ResolvedConfig, error) {
		require.Equal(t, device.ID(), slot)
		return route, nil
	}

	for range cap(restFileUploads) {
		restFileUploads <- struct{}{}
		t.Cleanup(func() { <-restFileUploads })
	}
	ctx := context.WithValue(ContextWithDevice(t.Context(), device), restSendMirrorKey{}, device)
	msg := &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("Receipt Copy.txt"), Mimetype: proto.String("text/plain")}}
	mirror := PrepareRESTSendMirror(ctx, types.NewJID("62822222222", types.DefaultUserServer), msg, whatsmeow.SendResponse{ID: "receipt"}, []byte("original bytes"))

	require.NotNil(t, mirror)
	require.Empty(t, repo.events)
	mirror()
	require.Len(t, repo.events, 1)
	event := repo.events[0]
	require.Equal(t, device.JID(), event.DeviceID)
	require.Equal(t, "receipt", event.WhatsAppMessageID)
	var queued struct {
		Slot        string `json:"rest_send_slot"`
		Destination string `json:"rest_send_destination"`
		Payload     struct {
			Document struct{ Path, Filename string }
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal([]byte(event.PayloadJSON), &queued))
	require.Equal(t, device.ID(), queued.Slot)
	require.Equal(t, restMirrorDestination(device.ID(), route), queued.Destination)
	require.Equal(t, "Receipt Copy.txt", queued.Payload.Document.Filename)
	content, err := os.ReadFile(queued.Payload.Document.Path)
	require.NoError(t, err)
	require.Equal(t, "original bytes", string(content))
}

func TestRESTMirrorRetryResolvesOriginalCompanion(t *testing.T) {
	oldDM, oldResolve := deviceManager, getChatwootClientFn
	t.Cleanup(func() { deviceManager, getChatwootClientFn = oldDM, oldResolve })
	deviceManager = NewDeviceManager(nil, nil, nil)
	sender := companionInstance("support", "6281777000021", 28)
	// An explicit slot named after the bare account wins ResolveDevice's
	// first lookup. Replay must still route the mirror to "support".
	sibling := companionInstance(sender.JID(), "6281777000021", 32)
	deviceManager.AddDevice(sender)
	deviceManager.AddDevice(sibling)
	lookupErr := errors.New("test inbox lookup")
	var resolvedSlot string
	getChatwootClientFn = func(slot string) (*chatwoot.ResolvedConfig, error) {
		resolvedSlot = slot
		return nil, lookupErr
	}
	err := processChatwootForwardRetryEvent(nil, &chatstorage.ChatwootForwardEvent{
		DeviceID: sender.JID(), EventName: EventTypeMessage, PayloadJSON: `{"rest_send_slot":"support","payload":{"id":"receipt"}}`,
	})
	require.ErrorIs(t, err, lookupErr)
	require.Equal(t, sender.ID(), resolvedSlot)
}

func TestRESTMirrorStaysBoundToOriginalInbox(t *testing.T) {
	original := getChatwootClientFn
	t.Cleanup(func() { getChatwootClientFn = original })
	device := companionInstance("support", "6281777000021", 28)
	ctx := ContextWithDevice(t.Context(), device)
	route := chatwoot.ResolvedConfig{ConfigID: 7, DeviceID: device.ID(), Client: &chatwoot.Client{
		BaseURL: "https://original.invalid", APIToken: "secret", AccountID: 1, InboxID: 2,
	}}
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return &route, nil }
	payload := map[string]any{restSendSlotKey: device.ID(), restSendDestinationKey: restMirrorDestination(device.ID(), &route)}
	for _, tc := range []struct {
		name, url      string
		configID       int64
		account, inbox int
		want           bool
	}{
		{"original", "https://original.invalid", 7, 1, 2, true},
		{"other server", "https://other.invalid", 7, 1, 2, false},
		{"other account", "https://original.invalid", 7, 9, 2, false},
		{"other inbox", "https://original.invalid", 7, 1, 9, false},
		{"recreated config", "https://original.invalid", 8, 1, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			route.ConfigID, route.Client.BaseURL, route.Client.AccountID, route.Client.InboxID = tc.configID, tc.url, tc.account, tc.inbox
			_, resolved, err := resolveChatwootMessageRoute(ctx, device.JID(), payload)
			require.NoError(t, err)
			require.Equal(t, tc.want, resolved != nil)
		})
	}
	owner := device.JID()
	device.ResetClient()
	_, resolved, err := resolveChatwootMessageRoute(ctx, owner, payload)
	require.Error(t, err, "an unpaired slot should keep its pending retry")
	require.Nil(t, resolved)
	device.SetClient(companionInstance("support", "628111111111", 28).GetClient())
	_, resolved, err = resolveChatwootMessageRoute(ctx, owner, payload)
	require.NoError(t, err, "the slot now belongs to another account")
	require.Nil(t, resolved)
}

type restRetryQueueRepo struct {
	chatstorage.IChatStorageRepository
	event   *chatstorage.ChatwootForwardEvent
	doneErr error
	done    bool
}

func (r *restRetryQueueRepo) ListDueChatwootForwardEvents(time.Time, int) ([]*chatstorage.ChatwootForwardEvent, error) {
	if r.done {
		return nil, nil
	}
	return []*chatstorage.ChatwootForwardEvent{r.event}, nil
}

func (r *restRetryQueueRepo) MarkChatwootForwardEventFailed(int64, string, time.Time) error {
	return nil
}

func (r *restRetryQueueRepo) MarkChatwootForwardEventDone(int64) error {
	if r.doneErr != nil {
		return r.doneErr
	}
	r.done = true
	return nil
}

func TestRESTMirrorRetryRemovesStagedDocumentWhenDone(t *testing.T) {
	oldDM, oldResolve := deviceManager, getChatwootClientFn
	t.Cleanup(func() { deviceManager, getChatwootClientFn = oldDM, oldResolve })
	deviceManager = NewDeviceManager(nil, nil, nil)
	sender := companionInstance("support", "6281777000021", 28)
	deviceManager.AddDevice(sender)
	path := filepath.Join(t.TempDir(), "staged.txt")
	require.NoError(t, os.WriteFile(path, []byte("bytes"), 0600))
	payload, err := json.Marshal(map[string]any{
		restSendSlotKey: sender.ID(), restSendDestinationKey: "stale",
		"payload": map[string]any{"id": "receipt", "document": map[string]any{"path": path, "filename": "r.txt"}},
	})
	require.NoError(t, err)
	repo := &restRetryQueueRepo{event: &chatstorage.ChatwootForwardEvent{
		DeviceID: sender.JID(), EventName: EventTypeMessage, PayloadJSON: string(payload),
	}}
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}

	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return nil, errors.New("temporary") }
	processDueChatwootForwardRetries(repo)
	require.FileExists(t, path, "a pending retry keeps its staged copy")

	// The destination changed, so the job completes by dropping the mirror.
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return route, nil }
	repo.doneErr = errors.New("database is locked")
	processDueChatwootForwardRetries(repo)
	require.FileExists(t, path, "a job still due after a failed completion write can replay the upload")

	repo.doneErr = nil
	processDueChatwootForwardRetries(repo)
	require.NoFileExists(t, path)
}

func TestRESTMirrorRebindsAfterTransientLookupFailure(t *testing.T) {
	oldDir, oldResolve := config.PathStorages, getChatwootClientFn
	t.Cleanup(func() { config.PathStorages, getChatwootClientFn = oldDir, oldResolve })
	config.PathStorages = t.TempDir()
	device := companionInstance("support", "6281777000021", 28)
	repo := &chatwootForwardQueueTestRepo{}
	device.SetChatStorage(repo)
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}
	lookups := 0
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
		if lookups++; lookups == 1 {
			return nil, errors.New("database is locked")
		}
		return route, nil
	}
	for range cap(restFileUploads) {
		restFileUploads <- struct{}{}
		t.Cleanup(func() { <-restFileUploads })
	}
	ctx := context.WithValue(ContextWithDevice(t.Context(), device), restSendMirrorKey{}, device)
	msg := &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("r.txt"), Mimetype: proto.String("text/plain")}}
	mirror := PrepareRESTSendMirror(ctx, types.NewJID("62822222222", types.DefaultUserServer), msg, whatsmeow.SendResponse{ID: "receipt"}, []byte("bytes"))
	require.NotNil(t, mirror, "a transient lookup failure must not drop the mirror")
	mirror()
	require.Len(t, repo.events, 1)
	var queued struct {
		Destination string `json:"rest_send_destination"`
	}
	require.NoError(t, json.Unmarshal([]byte(repo.events[0].PayloadJSON), &queued))
	require.Equal(t, restMirrorDestination(device.ID(), route), queued.Destination)
}

func TestRESTMediaMirrorStagesEverySendType(t *testing.T) {
	oldDir, oldResolve := config.PathStorages, getChatwootClientFn
	t.Cleanup(func() { config.PathStorages, getChatwootClientFn = oldDir, oldResolve })
	config.PathStorages = t.TempDir()
	device := companionInstance("support", "6281777000021", 28)
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return route, nil }
	for range cap(restFileUploads) {
		restFileUploads <- struct{}{}
		t.Cleanup(func() { <-restFileUploads })
	}
	ctx := context.WithValue(ContextWithDevice(t.Context(), device), restSendMirrorKey{}, device)
	recipient := types.NewJID("62822222222", types.DefaultUserServer)

	for _, tc := range []struct {
		field, body string
		msg         *waE2E.Message
	}{
		{"image", "photo caption", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/png"), Caption: proto.String("photo caption")}}},
		{"video", "clip caption", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4"), Caption: proto.String("clip caption")}}},
		{"audio", "", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{Mimetype: proto.String("audio/ogg; codecs=opus")}}},
		{"sticker", "", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{Mimetype: proto.String("image/webp")}}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			repo := &chatwootForwardQueueTestRepo{}
			device.SetChatStorage(repo)
			mirror := PrepareRESTSendMirror(ctx, recipient, tc.msg, whatsmeow.SendResponse{ID: "sent-" + tc.field}, []byte(tc.field+" bytes"), "summary")
			require.NotNil(t, mirror)
			mirror()
			require.Len(t, repo.events, 1)
			var queued struct {
				Payload map[string]any `json:"payload"`
			}
			require.NoError(t, json.Unmarshal([]byte(repo.events[0].PayloadJSON), &queued))
			require.Equal(t, tc.body, queued.Payload["body"], "media sends keep their caption, not the summary")
			media, ok := queued.Payload[tc.field].(map[string]any)
			require.True(t, ok, "payload carries the %s attachment", tc.field)
			content, err := os.ReadFile(media["path"].(string))
			require.NoError(t, err)
			require.Equal(t, tc.field+" bytes", string(content))
		})
	}

}

func TestRESTMirrorBodyFallsBackToSendSummary(t *testing.T) {
	location := &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(4.711), DegreesLongitude: proto.Float64(-74.0721)}}
	require.Equal(t, "📍 4.711, -74.0721", restMirrorBody(location, "", "📍 4.711, -74.0721"))
	text := &waE2E.Message{Conversation: proto.String("hello")}
	require.Equal(t, "hello", restMirrorBody(text, "hello", "hello"))
	uncaptioned := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}
	require.Empty(t, restMirrorBody(uncaptioned, "", "🖼️ Image"), "media keeps an empty caption instead of the placeholder")
}

func TestRESTPollMirrorCarriesOptions(t *testing.T) {
	recipient := types.NewJID("62822222222", types.DefaultUserServer)
	msg := &waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{
		Name:    proto.String("Lunch?"),
		Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Pizza")}, {OptionName: proto.String("Sushi")}},
	}}
	poll := restMirrorPoll(msg, recipient, "poll-1")
	require.NotNil(t, poll)

	// Same shapes the forwarder sees: live, and after the retry queue's JSON round trip.
	raw, err := json.Marshal(map[string]any{"body": "📊 Lunch?", "poll": poll})
	require.NoError(t, err)
	var queued map[string]any
	require.NoError(t, json.Unmarshal(raw, &queued))
	for _, data := range []map[string]any{{"body": "📊 Lunch?", "poll": poll}, queued} {
		content, _ := buildChatwootMessageContent(data, false, "")
		require.Equal(t, "📊 Poll: Lunch?\n• Pizza\n• Sushi", content)
	}
	require.Nil(t, restMirrorPoll(&waE2E.Message{Conversation: proto.String("hi")}, recipient, "text-1"))
}

func TestRESTInteractiveMirrorStagesCardImages(t *testing.T) {
	oldDir, oldResolve := config.PathStorages, getChatwootClientFn
	t.Cleanup(func() { config.PathStorages, getChatwootClientFn = oldDir, oldResolve })
	config.PathStorages = t.TempDir()
	device := companionInstance("support", "6281777000021", 28)
	repo := &chatwootForwardQueueTestRepo{}
	device.SetChatStorage(repo)
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return route, nil }
	for range cap(restFileUploads) {
		restFileUploads <- struct{}{}
		t.Cleanup(func() { <-restFileUploads })
	}
	ctx := context.WithValue(ContextWithDevice(t.Context(), device), restSendMirrorKey{}, device)
	ctx = ContextWithRESTMirrorCardImages(ctx, [][]byte{[]byte("card one"), []byte("card two")})
	msg := &waE2E.Message{Conversation: proto.String("Pick a plan")}

	mirror := PrepareRESTSendMirror(ctx, types.NewJID("62822222222", types.DefaultUserServer), msg, whatsmeow.SendResponse{ID: "carousel"}, nil, "Pick a plan")
	require.NotNil(t, mirror)
	mirror()
	require.Len(t, repo.events, 1)
	var queued struct {
		Payload struct {
			Body             string   `json:"body"`
			InteractiveMedia []string `json:"interactive_media"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal([]byte(repo.events[0].PayloadJSON), &queued))
	require.Equal(t, "Pick a plan", queued.Payload.Body)
	require.Len(t, queued.Payload.InteractiveMedia, 2)
	for i, want := range []string{"card one", "card two"} {
		content, err := os.ReadFile(queued.Payload.InteractiveMedia[i])
		require.NoError(t, err)
		require.Equal(t, want, string(content))
	}
}

func TestRESTMirrorRetryRemovesEveryStagedMediaWhenDone(t *testing.T) {
	oldDM, oldResolve := deviceManager, getChatwootClientFn
	t.Cleanup(func() { deviceManager, getChatwootClientFn = oldDM, oldResolve })
	deviceManager = NewDeviceManager(nil, nil, nil)
	sender := companionInstance("support", "6281777000021", 28)
	deviceManager.AddDevice(sender)
	dir := t.TempDir()
	image, card1, card2 := filepath.Join(dir, "image.jpg"), filepath.Join(dir, "card1.jpg"), filepath.Join(dir, "card2.jpg")
	for _, path := range []string{image, card1, card2} {
		require.NoError(t, os.WriteFile(path, []byte("bytes"), 0600))
	}
	payload, err := json.Marshal(map[string]any{
		restSendSlotKey: sender.ID(), restSendDestinationKey: "stale",
		"payload": map[string]any{"id": "receipt", "image": map[string]any{"path": image}, "interactive_media": []string{card1, card2}},
	})
	require.NoError(t, err)
	repo := &restRetryQueueRepo{event: &chatstorage.ChatwootForwardEvent{
		DeviceID: sender.JID(), EventName: EventTypeMessage, PayloadJSON: string(payload),
	}}
	route := &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) { return route, nil }

	// The destination changed, so the job completes by dropping the mirror.
	processDueChatwootForwardRetries(repo)
	for _, path := range []string{image, card1, card2} {
		require.NoFileExists(t, path)
	}
}
