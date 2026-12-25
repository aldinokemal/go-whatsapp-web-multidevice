package whatsapp

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	ws "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type websocketDevices struct{}

func (websocketDevices) GetDevice(_ context.Context, id string) (*device.Device, error) {
	return &device.Device{ID: id}, nil
}

func TestWebSocketForwardingWithoutHTTPDelivery(t *testing.T) {
	// RunHub lives for the process lifetime. Other tests consume its Broadcast channel directly.
	if os.Getenv("GOWA_TEST_WS_HUB") != "1" {
		binary, err := os.Executable()
		require.NoError(t, err)
		proc, err := os.StartProcess(binary, []string{binary, "-test.run=^" + t.Name() + "$", "-test.timeout=20s"}, &os.ProcAttr{
			Env: []string{"GOWA_TEST_WS_HUB=1"}, Files: []*os.File{nil, os.Stdout, os.Stderr},
		})
		require.NoError(t, err)
		state, err := proc.Wait()
		require.NoError(t, err)
		require.True(t, state.Success(), "WebSocket forwarding test failed: %s", state)
		return
	}

	httpCalls := captureDeviceWebhooks(t)
	urls := config.WhatsappWebhook
	config.WhatsappWebhook = nil
	client := mentionClient()
	slot := NewDeviceInstance("sales", client, nil)
	ctx := ContextWithDevice(t.Context(), slot)

	app := fiber.New()
	ws.RegisterRoutes(app, websocketDevices{})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	go ws.RunHub()
	go app.Listener(ln)
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/ws?device_id=sales&events=message,device.connected,label.association,device.qr", nil)
	require.NoError(t, err)
	resp.Body.Close()
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))

	// A reply confirms the subscription is registered before the first event.
	require.NoError(t, conn.WriteJSON(ws.BroadcastMessage{Code: "FETCH_DEVICES"}))
	var ready ws.BroadcastMessage
	require.NoError(t, conn.ReadJSON(&ready))
	require.Equal(t, "LIST_DEVICES", ready.Code)

	read := func(event string) map[string]any {
		t.Helper()
		var frame ws.BroadcastMessage
		require.NoError(t, conn.ReadJSON(&frame))
		require.Equal(t, "WEBHOOK_EVENT", frame.Code)
		require.Equal(t, event, frame.Message)
		body := frame.Result.(map[string]any)
		require.Equal(t, event, body["event"])
		require.Equal(t, slot.ID(), body["device_id"])
		require.Equal(t, slot.JID(), body["device_jid"])
		require.NotEmpty(t, body["timestamp"])
		return body["payload"].(map[string]any)
	}
	send := func(id string) {
		t.Helper()
		evt := interactiveTestEvent(id, &waE2E.Message{Conversation: proto.String("hello")})
		require.NoError(t, forwardMessageToWebhook(ctx, client, evt))
		payload := read(EventTypeMessage)
		require.Equal(t, id, payload["id"])
		require.Equal(t, "hello", payload["body"])
	}
	send("no-url")
	forwardDeviceEvent(ctx, EventTypeDeviceConnected, slot, map[string]any{})
	require.Empty(t, read(EventTypeDeviceConnected))

	config.WhatsappWebhook = urls
	// An unavailable policy at dispatch only disables HTTP, even if the
	// webhook destination becomes readable again before the acknowledgement.
	oldOutgoing := config.WhatsappWebhookIncludeOutgoing
	t.Cleanup(func() { config.WhatsappWebhookIncludeOutgoing = oldOutgoing })
	config.WhatsappWebhookIncludeOutgoing = true
	repo := &deviceEventConfigRepo{}
	owner := NewDeviceInstance(slot.ID(), client, repo)
	sender := owner.PairedSender()
	outCtx := ContextWithDevice(t.Context(), sender)
	unverified := PrepareOutgoingWebhook(outCtx, sender)
	require.NotNil(t, unverified)
	repo.records = []*chatstorage.DeviceRecord{{DeviceID: slot.ID(), WebhookURL: &urls[0]}}
	poll := client.BuildPollCreation("Lunch?", []string{"Yes", "No"}, 1)
	ack := whatsmeow.SendResponse{ID: "poll", Timestamp: time.Now()}
	require.NoError(t, unverified.ForwardSentMessage(outCtx, client, mentionPhone, poll, ack))
	outgoing := read(EventTypeMessage)
	require.Equal(t, ack.ID, outgoing["id"])
	require.Equal(t, "api", outgoing["source"])
	require.Empty(t, httpCalls)

	verified := PrepareOutgoingWebhook(outCtx, sender)
	msg := &waE2E.Message{Conversation: proto.String("sent")}
	ack.ID = "text"
	require.NoError(t, verified.ForwardSentMessage(outCtx, client, mentionPhone, msg, ack))
	require.Equal(t, ack.ID, read(EventTypeMessage)["id"])
	require.Len(t, httpCalls, 1)
	require.Equal(t, urls[0], (<-httpCalls).url)

	// A replacement client must not receive delayed events from the old one.
	// Any leaked frame would arrive before the label events below.
	inCtx := ContextWithDevice(t.Context(), owner.eventDevice(client))
	owner.SetClient(mentionClient())
	for _, hook := range []*OutgoingWebhook{unverified, verified} {
		require.NoError(t, hook.ForwardSentMessage(outCtx, client, mentionPhone, msg, ack))
	}
	require.Len(t, httpCalls, 1)
	require.Equal(t, urls[0], (<-httpCalls).url)
	require.NoError(t, forwardMessageToWebhook(inCtx, client, interactiveTestEvent("delayed", msg)))
	require.Equal(t, "delayed", recvWebhook(t, httpCalls).body["payload"].(map[string]any)["id"])
	forwardDeviceEvent(inCtx, EventTypeDeviceConnected, owner, map[string]any{})
	require.Equal(t, EventTypeDeviceConnected, recvWebhook(t, httpCalls).body["event"])
	// Nor may a QR code that was still queued when the slot paired.
	ForwardLoginQR(t.Context(), slot, client, whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "late"})

	// A removal clears both aliases. The socket gets the first one, while
	// HTTP must get the phone alias even if the ignored LID arrives first.
	oldIgnore := config.WhatsappWebhookIgnoreJids
	t.Cleanup(func() { config.WhatsappWebhookIgnoreJids = oldIgnore })
	config.WhatsappWebhookIgnoreJids = []string{"@lid"}
	for i, pair := range [][2]types.JID{{mentionLID, mentionPhone}, {mentionPhone, mentionLID}} {
		for _, chat := range pair {
			mutation := appstate.BuildLabelChat(chat, "7", false).Mutations[0]
			mutation.Value.Timestamp = proto.Int64(130 + int64(i))
			evt := &events.AppState{Index: mutation.Index, SyncActionValue: mutation.Value}
			require.NoError(t, forwardLabelAppStateToWebhook(ctx, evt, slot.JID(), client))
		}
		_, fromLID := read(EventTypeLabelAssociation)["chat_lid"]
		require.Equal(t, pair[0] == mentionLID, fromLID)
		require.Len(t, httpCalls, 1)
		require.NotContains(t, (<-httpCalls).body["payload"], "chat_lid")
	}

	config.WhatsappWebhookEvents = []string{EventTypeMessageAck}
	send("filtered")
	require.Empty(t, httpCalls)
}
