package whatsapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

func resetPendingChatwootStatuses(t *testing.T) {
	t.Helper()
	origNow, origStatus, origIgnore := pendingChatwootNow, config.ChatwootMessageStatus, config.ChatwootIgnoreJids
	pendingChatwootStatusMu.Lock()
	pendingChatwootStatuses = make(map[string]pendingChatwootStatus)
	pendingChatwootStatusMu.Unlock()
	t.Cleanup(func() {
		pendingChatwootNow, config.ChatwootMessageStatus, config.ChatwootIgnoreJids = origNow, origStatus, origIgnore
		pendingChatwootStatusMu.Lock()
		pendingChatwootStatuses = make(map[string]pendingChatwootStatus)
		pendingChatwootStatusMu.Unlock()
	})
	config.ChatwootMessageStatus = true
	config.ChatwootIgnoreJids = nil
}

func TestReceiptBeforeLinkIsAppliedWhenLinkIsStored(t *testing.T) {
	resetPendingChatwootStatuses(t)
	var statuses []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "/api/v1/accounts/1/conversations/9/messages/8", r.URL.Path)
		statuses = append(statuses, body["status"])
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cw := &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}
	noLinkYet := &authzLinkRepo{}
	receipt := func(kind string) map[string]any {
		return map[string]any{"receipt_type": kind, "ids": []string{"m1"}, "chat_id": "628123@s.whatsapp.net"}
	}
	link := &chatstorage.ChatwootMessageLink{
		DeviceID: "dev", WhatsAppMessageID: "m1", WhatsAppChatJID: "628123@s.whatsapp.net",
		ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: "outgoing", ChatwootConfigID: 3, ChatwootAccountID: 1,
	}

	// read then a late delivered: the higher status wins and is applied once.
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 3, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 3, receipt("delivered"))
	require.Empty(t, statuses, "nothing to patch before the link exists")
	ApplyPendingChatwootStatus(link)
	require.Equal(t, []string{"read"}, statuses)
	ApplyPendingChatwootStatus(link)
	require.Equal(t, []string{"read"}, statuses, "a pending status is applied only once")

	// An expired entry is dropped.
	statuses = nil
	start := time.Now()
	pendingChatwootNow = func() time.Time { return start }
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 3, receipt("delivered"))
	pendingChatwootNow = func() time.Time { return start.Add(pendingChatwootStatusTTL + time.Second) }
	ApplyPendingChatwootStatus(link)
	require.Empty(t, statuses)

	// The stored link still goes through the config check.
	pendingChatwootNow = time.Now
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 4, receipt("delivered"))
	ApplyPendingChatwootStatus(link)
	require.Empty(t, statuses, "a receipt resolved under another config must not patch this link")
}

func TestPendingChatwootStatusRequiresFlag(t *testing.T) {
	resetPendingChatwootStatuses(t)
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cw := &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}
	rememberPendingChatwootStatus("dev", "m1", "delivered", cw, 0)
	config.ChatwootMessageStatus = false
	ApplyPendingChatwootStatus(&chatstorage.ChatwootMessageLink{DeviceID: "dev", WhatsAppMessageID: "m1", ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: "outgoing"})
	require.False(t, hit)
}

func TestPendingChatwootStatusIsBounded(t *testing.T) {
	resetPendingChatwootStatuses(t)
	for i := range pendingChatwootStatusMax + 10 {
		rememberPendingChatwootStatus("dev", fmt.Sprintf("m%d", i), "delivered", nil, 0)
	}
	pendingChatwootStatusMu.Lock()
	defer pendingChatwootStatusMu.Unlock()
	require.Len(t, pendingChatwootStatuses, pendingChatwootStatusMax)
}
