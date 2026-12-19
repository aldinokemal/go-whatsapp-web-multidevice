package whatsapp

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
)

// A device's own list hides a chat or sender from its inbox only.
func TestSyncPayloadToChatwootAppliesDeviceIgnoreList(t *testing.T) {
	originalClient, originalIgnore := getChatwootClientFn, config.ChatwootIgnoreJids
	t.Cleanup(func() { getChatwootClientFn, config.ChatwootIgnoreJids = originalClient, originalIgnore })
	config.ChatwootIgnoreJids = []string{"628000@s.whatsapp.net"}

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	for name, tc := range map[string]struct {
		ignore  []string
		from    string
		ignored bool
	}{
		"no device list":             {from: "628123@s.whatsapp.net"},
		"chat":                       {ignore: []string{"120@g.us"}, from: "628123@s.whatsapp.net", ignored: true},
		"sender":                     {ignore: []string{"628123@s.whatsapp.net"}, from: "628123@s.whatsapp.net", ignored: true},
		"sender LID":                 {ignore: []string{"111@lid"}, from: "628123@s.whatsapp.net", ignored: true},
		"another sender":             {ignore: []string{"628999@s.whatsapp.net"}, from: "628123@s.whatsapp.net"},
		"global entry still applies": {ignore: []string{"628999@s.whatsapp.net"}, from: "628000@s.whatsapp.net", ignored: true},
	} {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
				return &chatwoot.ResolvedConfig{ConfigID: 3, IgnoreJids: tc.ignore, Client: &chatwoot.Client{
					BaseURL: server.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: server.Client(),
				}}, nil
			}
			_ = syncPayloadToChatwoot(t.Context(), map[string]any{"payload": map[string]any{
				"id": name, "chat_id": "120@g.us", "from": tc.from, "from_lid": "111@lid", "from_name": "A", "body": "hi",
			}}, EventTypeMessage, "dev", nil)
			require.Equal(t, tc.ignored, requests.Load() == 0)
		})
	}
}
