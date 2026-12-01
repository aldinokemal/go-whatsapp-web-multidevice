package whatsapp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestChatwootRESTSendRoutesCompanionsToTheirOwnInbox(t *testing.T) {
	enabled, events := config.ChatwootEnabled, config.ChatwootEvents
	resolver, manager := getChatwootClientFn, deviceManager
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootEvents = enabled, events
		getChatwootClientFn, deviceManager = resolver, manager
	})
	config.ChatwootEnabled, config.ChatwootEvents = true, []string{"message"}
	deviceManager = NewDeviceManager(nil, nil, nil)
	const phone = "441111111111"
	to := types.NewJID("442222222222", types.DefaultUserServer)
	routes := make(map[string]*chatwoot.ResolvedConfig)
	getChatwootClientFn = func(id string) (*chatwoot.ResolvedConfig, error) { return routes[id], nil }
	repo := &restSendRetryRepo{queued: make(chan *domainChatStorage.ChatwootForwardEvent, 1)}

	for i, slot := range []string{"sales", "support"} {
		inbox := i + 1
		client := companionInstance(slot, phone, uint8(inbox)).GetClient()
		device := NewDeviceInstance(slot, client, repo)
		deviceManager.AddDevice(device)
		posts := 0
		transport := chatwootRoutingTestTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v1/accounts/1/contacts/search":
				io.WriteString(w, `{"payload":[{"id":7,"phone_number":"+442222222222","name":"442222222222"}]}`)
			case "GET /api/v1/accounts/1/contacts/7/conversations":
				io.WriteString(w, `{"payload":[{"id":11,"inbox_id":1,"status":"open"},{"id":12,"inbox_id":2,"status":"open"}]}`)
			case fmt.Sprintf("POST /api/v1/accounts/1/conversations/%d/messages", 10+inbox):
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				require.Equal(t, "outgoing", body["message_type"])
				require.Equal(t, "WAID:"+slot, body["source_id"])
				posts++
				fmt.Fprintf(w, `{"id":%d}`, 7000+inbox)
			default:
				t.Fatalf("unexpected Chatwoot request %s %s for slot %s", r.Method, r.URL.Path, slot)
			}
			return w.Result(), nil
		})
		routes[slot] = &chatwoot.ResolvedConfig{ConfigID: int64(inbox), DeviceID: slot, Client: &chatwoot.Client{
			BaseURL: "https://chatwoot.example", APIToken: "test", AccountID: 1, InboxID: inbox,
			HTTPClient: &http.Client{Transport: transport},
		}}
		// Only one per-device config can claim a given bare JID in storage.
		if i == 0 {
			routes[device.JID()] = routes[slot]
		}
		ctx := WithChatwootRESTSend(ContextWithDevice(t.Context(), device))
		acknowledgeTestRESTSend(t, ctx, client, to, &waE2E.Message{Conversation: proto.String(slot)}, whatsmeow.SendResponse{ID: slot})
		event := repo.nextEvent(t)
		require.Equal(t, device.JID(), event.DeviceID)
		require.NoError(t, processChatwootForwardRetryEvent(repo, event))
		require.Equal(t, 1, posts)
		require.Equal(t, inbox, repo.storedLink.ChatwootInboxID)
		require.Equal(t, device.JID(), repo.storedLink.DeviceID)

		// A later replay for an already linked send must not post again.
		repo.quotedLink = repo.storedLink
		require.NoError(t, processChatwootForwardRetryEvent(repo, event))
		require.Equal(t, 1, posts)
	}
}
