package whatsapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
)

func TestChatwootStatusForReceipt(t *testing.T) {
	require.Equal(t, "delivered", chatwootStatusForReceipt("delivered"))
	require.Equal(t, "read", chatwootStatusForReceipt("read"))
	require.Equal(t, "read", chatwootStatusForReceipt("played"))
	require.Empty(t, chatwootStatusForReceipt("read-self"))
	require.Empty(t, chatwootStatusForReceipt("sender"))
}

func TestSyncMessageStatusToChatwoot(t *testing.T) {
	origIgnore := config.ChatwootIgnoreJids
	t.Cleanup(func() { config.ChatwootIgnoreJids = origIgnore })
	config.ChatwootIgnoreJids = nil

	type call struct {
		path, status string
	}
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPatch, r.Method)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		calls = append(calls, call{r.URL.Path, body["status"]})
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cw := &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}
	link := func(direction string) *authzLinkRepo {
		return &authzLinkRepo{link: &chatstorage.ChatwootMessageLink{
			DeviceID: "dev", WhatsAppMessageID: "m1", WhatsAppChatJID: "628123@s.whatsapp.net",
			ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: direction,
			ChatwootConfigID: 3, ChatwootAccountID: 1,
		}}
	}
	receipt := func(kind string) map[string]any {
		return map[string]any{"receipt_type": kind, "ids": []string{"m1"}, "chat_id": "628123@s.whatsapp.net"}
	}

	syncMessageStatusToChatwoot(cw, "dev", link("outgoing"), 3, receipt("delivered"))
	syncMessageStatusToChatwoot(cw, "dev", link("outgoing"), 3, receipt("read"))
	require.Equal(t, []call{
		{"/api/v1/accounts/1/conversations/9/messages/8", "delivered"},
		{"/api/v1/accounts/1/conversations/9/messages/8", "read"},
	}, calls)

	calls = nil
	syncMessageStatusToChatwoot(cw, "dev", link("incoming"), 3, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", link("outgoing"), 4, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", link("outgoing"), 3, receipt("read-self"))
	config.ChatwootIgnoreJids = []string{"628123@s.whatsapp.net"}
	syncMessageStatusToChatwoot(cw, "dev", link("outgoing"), 3, receipt("read"))
	require.Empty(t, calls, "incoming, other-config, self and excluded receipts must not change Chatwoot")
}
