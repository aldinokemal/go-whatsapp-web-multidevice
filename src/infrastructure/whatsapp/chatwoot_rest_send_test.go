package whatsapp

import (
	"context"
	"encoding/json"
	"os"
	"testing"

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
	getChatwootClientFn = func(slot string) (*chatwoot.ResolvedConfig, error) {
		require.Equal(t, device.ID(), slot)
		return &chatwoot.ResolvedConfig{Client: &chatwoot.Client{BaseURL: "https://example.invalid", APIToken: "test", AccountID: 1, InboxID: 2}}, nil
	}

	for range cap(restFileUploads) {
		restFileUploads <- struct{}{}
		t.Cleanup(func() { <-restFileUploads })
	}
	ctx := context.WithValue(ContextWithDevice(t.Context(), device), restSendMirrorKey{}, device)
	msg := &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("Receipt Copy.txt"), Mimetype: proto.String("text/plain")}}
	MirrorRESTSendToChatwoot(ctx, types.NewJID("62822222222", types.DefaultUserServer), msg, whatsmeow.SendResponse{ID: "receipt"}, []byte("original bytes"))

	require.Len(t, repo.events, 1)
	event := repo.events[0]
	require.Equal(t, device.JID(), event.DeviceID)
	require.Equal(t, "receipt", event.WhatsAppMessageID)
	var queued struct {
		Slot    string `json:"rest_send_slot"`
		Payload struct {
			Document struct{ Path, Filename string }
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal([]byte(event.PayloadJSON), &queued))
	require.Equal(t, device.ID(), queued.Slot)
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
	var resolvedSlot string
	getChatwootClientFn = func(slot string) (*chatwoot.ResolvedConfig, error) {
		resolvedSlot = slot
		return nil, nil
	}
	err := processChatwootForwardRetryEvent(nil, &chatstorage.ChatwootForwardEvent{
		DeviceID: sender.JID(), EventName: EventTypeMessage, PayloadJSON: `{"rest_send_slot":"support","payload":{"id":"receipt"}}`,
	})
	require.NoError(t, err)
	require.Equal(t, sender.ID(), resolvedSlot)
}
