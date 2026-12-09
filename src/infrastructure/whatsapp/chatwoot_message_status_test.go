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
	ApplyPendingChatwootStatus(link, cw, 3)
	require.Equal(t, []string{"read"}, statuses)
	ApplyPendingChatwootStatus(link, cw, 3)
	require.Equal(t, []string{"read"}, statuses, "a pending status is applied only once")

	// An expired entry is dropped.
	statuses = nil
	start := time.Now()
	pendingChatwootNow = func() time.Time { return start }
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 3, receipt("delivered"))
	pendingChatwootNow = func() time.Time { return start.Add(pendingChatwootStatusTTL + time.Second) }
	ApplyPendingChatwootStatus(link, cw, 3)
	require.Empty(t, statuses)

	// The client that stores the link is the one used, and it must still match
	// the link's config.
	pendingChatwootNow = time.Now
	syncMessageStatusToChatwoot(cw, "dev", noLinkYet, 3, receipt("delivered"))
	ApplyPendingChatwootStatus(link, cw, 4)
	require.Empty(t, statuses, "a client of another config must not patch this link")
}

// raceLinkRepo reports no link on the first lookup and the link afterwards,
// as when the link is stored between the lookup and the buffer insert.
type raceLinkRepo struct {
	authzLinkRepo
	lookups int
}

func (r *raceLinkRepo) GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*chatstorage.ChatwootMessageLink, error) {
	r.lookups++
	if r.lookups == 1 {
		return nil, nil
	}
	return r.authzLinkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID)
}

func TestReceiptIsAppliedWhenLinkIsStoredDuringLookup(t *testing.T) {
	resetPendingChatwootStatuses(t)
	var statuses []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		statuses = append(statuses, body["status"])
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	cw := &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}
	link := &chatstorage.ChatwootMessageLink{
		DeviceID: "dev", WhatsAppMessageID: "m1", WhatsAppChatJID: "628123@s.whatsapp.net",
		ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: "outgoing", ChatwootConfigID: 3, ChatwootAccountID: 1,
	}
	repo := &raceLinkRepo{authzLinkRepo: authzLinkRepo{link: link}}
	syncMessageStatusToChatwoot(cw, "dev", repo, 3, map[string]any{"receipt_type": "delivered", "ids": []string{"m1"}, "chat_id": "628123@s.whatsapp.net"})
	require.Equal(t, []string{"delivered"}, statuses)
	_, pending := takePendingChatwootStatus("dev", "m1")
	require.False(t, pending, "the applied receipt must not stay buffered")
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
	rememberPendingChatwootStatus("dev", "m1", "delivered")
	config.ChatwootMessageStatus = false
	ApplyPendingChatwootStatus(&chatstorage.ChatwootMessageLink{DeviceID: "dev", WhatsAppMessageID: "m1", ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: "outgoing"}, cw, 0)
	require.False(t, hit)
}

func TestPendingChatwootStatusIsBounded(t *testing.T) {
	resetPendingChatwootStatuses(t)
	for i := range pendingChatwootStatusMax + 10 {
		rememberPendingChatwootStatus("dev", fmt.Sprintf("m%d", i), "delivered")
	}
	// A full buffer still lets an existing entry move from delivered to read.
	rememberPendingChatwootStatus("dev", "m0", "read")
	pendingChatwootStatusMu.Lock()
	require.Len(t, pendingChatwootStatuses, pendingChatwootStatusMax)
	require.Equal(t, "read", pendingChatwootStatuses[pendingChatwootStatusKey("dev", "m0")].status)
	pendingChatwootStatusMu.Unlock()
}
