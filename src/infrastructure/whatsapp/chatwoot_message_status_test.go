package whatsapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
)

// statusTestServer is a Chatwoot stub that records each status PATCH.
func statusTestServer(t *testing.T) (*chatwoot.Client, *[]statusCall) {
	t.Helper()
	calls := &[]statusCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPatch, r.Method)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		*calls = append(*calls, statusCall{r.URL.Path, body["status"]})
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}, calls
}

type statusCall struct {
	path, status string
}

func statusesOf(calls []statusCall) []string {
	out := []string{}
	for _, c := range calls {
		out = append(out, c.status)
	}
	return out
}

// statusTestLink is outgoing message m1 linked to Chatwoot message 8 under config 3.
func statusTestLink(direction string) *chatstorage.ChatwootMessageLink {
	return &chatstorage.ChatwootMessageLink{
		DeviceID: "dev", WhatsAppMessageID: "m1", WhatsAppChatJID: "628123@s.whatsapp.net",
		ChatwootMessageID: 8, ChatwootConversationID: 9, Direction: direction,
		ChatwootConfigID: 3, ChatwootAccountID: 1,
	}
}

func statusTestReceipt(kind string) map[string]any {
	return map[string]any{"receipt_type": kind, "ids": []string{"m1"}, "chat_id": "628123@s.whatsapp.net"}
}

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

	cw, recorded := statusTestServer(t)
	link := func(direction string) *authzLinkRepo { return &authzLinkRepo{link: statusTestLink(direction)} }
	receipt := statusTestReceipt

	syncMessageStatusToChatwoot(cw, "dev", "dev", link("outgoing"), 3, receipt("delivered"))
	syncMessageStatusToChatwoot(cw, "dev", "dev", link("outgoing"), 3, receipt("read"))
	require.Equal(t, []statusCall{
		{"/api/v1/accounts/1/conversations/9/messages/8", "delivered"},
		{"/api/v1/accounts/1/conversations/9/messages/8", "read"},
	}, *recorded)

	*recorded = nil
	syncMessageStatusToChatwoot(cw, "dev", "dev", link("incoming"), 3, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", "dev", link("outgoing"), 4, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", "dev", link("outgoing"), 3, receipt("read-self"))
	config.ChatwootIgnoreJids = []string{"628123@s.whatsapp.net"}
	syncMessageStatusToChatwoot(cw, "dev", "dev", link("outgoing"), 3, receipt("read"))
	require.Empty(t, *recorded, "incoming, other-config, self and excluded receipts must not change Chatwoot")
}

// drainChatwootStatusRetries stops scheduled retries and waits for running
// ones, before a test restores the globals they read.
func drainChatwootStatusRetries() {
	cancelChatwootStatusRetries()
	incomingMessageTasks.Wait()
}

func resetPendingChatwootStatuses(t *testing.T) {
	t.Helper()
	origNow, origStatus, origIgnore := pendingChatwootNow, config.ChatwootMessageStatus, config.ChatwootIgnoreJids
	pendingChatwootStatusMu.Lock()
	pendingChatwootStatuses = make(map[string]pendingChatwootStatus)
	pendingChatwootStatusMu.Unlock()
	// A test before may have run DisconnectAll, which stops retries for good.
	chatwootStatusRetryMu.Lock()
	chatwootStatusRetryStopped = false
	chatwootStatusRetryMu.Unlock()
	t.Cleanup(func() {
		drainChatwootStatusRetries()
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
	cw, recorded := statusTestServer(t)
	noLinkYet := &authzLinkRepo{}
	receipt := statusTestReceipt
	link := statusTestLink("outgoing")

	// read then a late delivered: the higher status wins and is applied once.
	syncMessageStatusToChatwoot(cw, "dev", "dev", noLinkYet, 3, receipt("read"))
	syncMessageStatusToChatwoot(cw, "dev", "dev", noLinkYet, 3, receipt("delivered"))
	require.Empty(t, *recorded, "nothing to patch before the link exists")
	ApplyPendingChatwootStatus(link, cw, 3, "dev", nil)
	require.Equal(t, []statusCall{{"/api/v1/accounts/1/conversations/9/messages/8", "read"}}, *recorded)
	ApplyPendingChatwootStatus(link, cw, 3, "dev", nil)
	require.Equal(t, []string{"read"}, statusesOf(*recorded), "a pending status is applied only once")

	// An expired entry is dropped.
	*recorded = nil
	start := time.Now()
	pendingChatwootNow = func() time.Time { return start }
	syncMessageStatusToChatwoot(cw, "dev", "dev", noLinkYet, 3, receipt("delivered"))
	pendingChatwootNow = func() time.Time { return start.Add(pendingChatwootStatusTTL + time.Second) }
	ApplyPendingChatwootStatus(link, cw, 3, "dev", nil)
	require.Empty(t, *recorded)

	// The client that stores the link is the one used, and it must still match
	// the link's config.
	pendingChatwootNow = time.Now
	syncMessageStatusToChatwoot(cw, "dev", "dev", noLinkYet, 3, receipt("delivered"))
	ApplyPendingChatwootStatus(link, cw, 4, "dev", nil)
	require.Empty(t, *recorded, "a client of another config must not patch this link")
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
	cw, recorded := statusTestServer(t)
	repo := &raceLinkRepo{authzLinkRepo: authzLinkRepo{link: statusTestLink("outgoing")}}
	syncMessageStatusToChatwoot(cw, "dev", "dev", repo, 3, statusTestReceipt("delivered"))
	require.Equal(t, []string{"delivered"}, statusesOf(*recorded))
	_, pending := takePendingChatwootStatus("dev", "m1")
	require.False(t, pending, "the applied receipt must not stay buffered")
}

func TestPendingChatwootStatusRequiresFlag(t *testing.T) {
	resetPendingChatwootStatuses(t)
	cw, recorded := statusTestServer(t)
	rememberPendingChatwootStatus("dev", "m1", "delivered")
	config.ChatwootMessageStatus = false
	ApplyPendingChatwootStatus(statusTestLink("outgoing"), cw, 3, "dev", nil)
	require.Empty(t, *recorded)
}

func TestPendingChatwootStatusIsBounded(t *testing.T) {
	resetPendingChatwootStatuses(t)
	for i := range pendingChatwootStatusMax + 10 {
		rememberPendingChatwootStatus("dev", fmt.Sprintf("m%d", i), "delivered")
	}
	// A full buffer still lets an existing entry move from delivered to read.
	rememberPendingChatwootStatus("dev", "m0", "read")
	pendingChatwootStatusMu.Lock()
	defer pendingChatwootStatusMu.Unlock()
	require.Len(t, pendingChatwootStatuses, pendingChatwootStatusMax)
	require.Equal(t, "read", pendingChatwootStatuses[pendingChatwootStatusKey("dev", "m0")].status)
}

// A config can be edited to another server or inbox and keep its ID. A
// pending status must then only be sent by a configured client that serves
// the link's inbox, never to a server that does not own the message.
func TestPendingChatwootStatusValidatesDestination(t *testing.T) {
	resetPendingChatwootStatuses(t)
	cw, recorded := statusTestServer(t)
	link := statusTestLink("outgoing")
	link.ChatwootInboxID = cw.InboxID

	otherInbox := *cw
	otherInbox.InboxID = cw.InboxID + 5
	rememberPendingChatwootStatus("dev", "m1", "read")
	ApplyPendingChatwootStatus(link, &otherInbox, 3, "dev", nil)
	require.Empty(t, *recorded, "a client of another inbox must not patch this link")

	unconfigured := *cw
	unconfigured.APIToken = ""
	rememberPendingChatwootStatus("dev", "m1", "read")
	ApplyPendingChatwootStatus(link, &unconfigured, 3, "dev", nil)
	require.Empty(t, *recorded, "an unconfigured client must not patch")

	rememberPendingChatwootStatus("dev", "m1", "read")
	ApplyPendingChatwootStatus(link, cw, 3, "dev", nil)
	require.Equal(t, []string{"read"}, statusesOf(*recorded))
}

// flakyStatusServer answers the first failures PATCHes with code, then 200.
// Retries run on timers, so the recorded calls are guarded by a mutex.
type flakyStatusServer struct {
	mu       sync.Mutex
	failures int
	code     int
	calls    []statusCall
}

func newFlakyStatusServer(t *testing.T, failures, code int) (*chatwoot.Client, *flakyStatusServer) {
	t.Helper()
	f := &flakyStatusServer{failures: failures, code: code}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, statusCall{r.URL.Path, body["status"]})
		if len(f.calls) <= f.failures {
			w.WriteHeader(f.code)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return &chatwoot.Client{BaseURL: srv.URL, APIToken: "t", AccountID: 1, InboxID: 2, HTTPClient: srv.Client()}, f
}

func (f *flakyStatusServer) statuses() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return statusesOf(f.calls)
}

func fastChatwootStatusRetries(t *testing.T) {
	t.Helper()
	orig := chatwootStatusRetryDelays
	chatwootStatusRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() {
		drainChatwootStatusRetries()
		chatwootStatusRetryDelays = orig
	})
}

func TestFailedChatwootStatusUpdateIsRetried(t *testing.T) {
	resetPendingChatwootStatuses(t)
	fastChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 2, http.StatusServiceUnavailable)
	statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	syncMessageStatusToChatwoot(cw, "dev", "dev", repo, 3, statusTestReceipt("read"))
	require.Eventually(t, func() bool { return len(srv.statuses()) == 3 }, time.Second, time.Millisecond)
	require.Equal(t, []string{"read", "read", "read"}, srv.statuses())
	time.Sleep(20 * time.Millisecond)
	require.Len(t, srv.statuses(), 3, "a status is not sent again once it succeeds")
	_, pending := takePendingChatwootStatus("dev", "m1")
	require.False(t, pending)
}

func TestRejectedChatwootStatusUpdateIsNotRetried(t *testing.T) {
	resetPendingChatwootStatuses(t)
	fastChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 100, http.StatusNotFound)
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	syncMessageStatusToChatwoot(cw, "dev", "dev", repo, 3, statusTestReceipt("read"))
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, []string{"read"}, srv.statuses(), "a deleted message or invalid conversation is final")
	_, pending := takePendingChatwootStatus("dev", "m1")
	require.False(t, pending)
}

func TestExhaustedChatwootStatusIsAppliedOnNextReceipt(t *testing.T) {
	resetPendingChatwootStatuses(t)
	fastChatwootStatusRetries(t)
	// The first PATCH and its three retries fail with a rate limit.
	cw, srv := newFlakyStatusServer(t, 4, http.StatusTooManyRequests)
	statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	syncMessageStatusToChatwoot(cw, "dev", "dev", repo, 3, statusTestReceipt("read"))
	require.Eventually(t, func() bool { return len(srv.statuses()) == 4 }, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	require.Len(t, srv.statuses(), 4, "retries stop after the backoff schedule")

	// A later, lower receipt for the same link applies the buffered read.
	syncMessageStatusToChatwoot(cw, "dev", "dev", repo, 3, statusTestReceipt("delivered"))
	require.Equal(t, []string{"read", "read", "read", "read", "read"}, srv.statuses())
	_, pending := takePendingChatwootStatus("dev", "m1")
	require.False(t, pending)
}

// statusRetryRoute makes retries resolve route until the returned setter
// changes it, as when a device's Chatwoot config is disabled or deleted.
func statusRetryRoute(t *testing.T, route *chatwoot.ResolvedConfig) func(*chatwoot.ResolvedConfig) {
	t.Helper()
	var mu sync.Mutex
	orig := getChatwootClientFn
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
		mu.Lock()
		defer mu.Unlock()
		return route, nil
	}
	t.Cleanup(func() {
		drainChatwootStatusRetries()
		getChatwootClientFn = orig
	})
	return func(next *chatwoot.ResolvedConfig) {
		mu.Lock()
		defer mu.Unlock()
		route = next
	}
}

func slowChatwootStatusRetries(t *testing.T) {
	t.Helper()
	orig := chatwootStatusRetryDelays
	chatwootStatusRetryDelays = []time.Duration{30 * time.Millisecond, 30 * time.Millisecond, 30 * time.Millisecond}
	t.Cleanup(func() {
		drainChatwootStatusRetries()
		chatwootStatusRetryDelays = orig
	})
}

func TestStatusRetryStopsWhenConfigIsDisabled(t *testing.T) {
	resetPendingChatwootStatuses(t)
	slowChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 1, http.StatusServiceUnavailable)
	setRoute := statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	syncMessageStatusToChatwoot(cw, "dev", "slot-1", repo, 3, statusTestReceipt("read"))
	setRoute(nil) // the config is disabled during the backoff
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, []string{"read"}, srv.statuses(), "a disabled config must not receive the retry")
}

func TestStatusRetryStopsWhenMessageStatusIsTurnedOff(t *testing.T) {
	resetPendingChatwootStatuses(t)
	slowChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 1, http.StatusServiceUnavailable)
	statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	// The flag is fixed for a running process; turning it off before the
	// first attempt keeps the test free of a concurrent write. The live sync
	// does not read it, its caller does, so the first PATCH still runs.
	config.ChatwootMessageStatus = false
	syncMessageStatusToChatwoot(cw, "dev", "slot-1", repo, 3, statusTestReceipt("read"))
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, []string{"read"}, srv.statuses())
}

func TestDisconnectAllCancelsStatusRetries(t *testing.T) {
	resetPendingChatwootStatuses(t)
	slowChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 100, http.StatusServiceUnavailable)
	statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	syncMessageStatusToChatwoot(cw, "dev", "slot-1", repo, 3, statusTestReceipt("read"))
	NewDeviceManager(nil, nil, nil).DisconnectAll()
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, []string{"read"}, srv.statuses(), "shutdown cancels the pending retries")
}

// mutableLinkRepo lets a test re-route or delete the link during the backoff.
type mutableLinkRepo struct {
	authzLinkRepo
	mu sync.Mutex
}

func (r *mutableLinkRepo) GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID string) (*chatstorage.ChatwootMessageLink, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authzLinkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID)
}

func (r *mutableLinkRepo) setLink(link *chatstorage.ChatwootMessageLink) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.link = link
}

func TestStatusRetryRereadsTheLink(t *testing.T) {
	for name, change := range map[string]func(*chatstorage.ChatwootMessageLink) *chatstorage.ChatwootMessageLink{
		"deleted": func(*chatstorage.ChatwootMessageLink) *chatstorage.ChatwootMessageLink { return nil },
		"other config": func(l *chatstorage.ChatwootMessageLink) *chatstorage.ChatwootMessageLink {
			l.ChatwootConfigID = 9
			return l
		},
		"other inbox": func(l *chatstorage.ChatwootMessageLink) *chatstorage.ChatwootMessageLink {
			l.ChatwootInboxID = 77
			return l
		},
	} {
		t.Run(name, func(t *testing.T) {
			resetPendingChatwootStatuses(t)
			slowChatwootStatusRetries(t)
			cw, srv := newFlakyStatusServer(t, 1, http.StatusServiceUnavailable)
			statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
			repo := &mutableLinkRepo{authzLinkRepo: authzLinkRepo{link: statusTestLink("outgoing")}}

			syncMessageStatusToChatwoot(cw, "dev", "slot-1", repo, 3, statusTestReceipt("read"))
			repo.setLink(change(statusTestLink("outgoing")))
			time.Sleep(150 * time.Millisecond)
			require.Equal(t, []string{"read"}, srv.statuses())
		})
	}
}

// sharedJIDConfigRepo mimics the SQL config lookup: an identifier matching
// more than one config (two companion slots on one account) is ambiguous.
type sharedJIDConfigRepo struct {
	configs []*chatstorage.ChatwootDeviceConfig
}

func (r *sharedJIDConfigRepo) GetChatwootDeviceConfigByIdentifier(identifier string) (*chatstorage.ChatwootDeviceConfig, error) {
	var matches []*chatstorage.ChatwootDeviceConfig
	for _, cfg := range r.configs {
		if identifier == cfg.DeviceID || (cfg.DeviceJID != "" && identifier == cfg.DeviceJID) {
			matches = append(matches, cfg)
		}
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("chatwoot device config identifier %q is ambiguous", identifier)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}

func (r *sharedJIDConfigRepo) GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*chatstorage.ChatwootDeviceConfig, error) {
	return nil, nil
}

func (r *sharedJIDConfigRepo) CountChatwootDeviceConfigs() (int, error) {
	return len(r.configs), nil
}

// Two companion slots share one WhatsApp account and each has its own
// Chatwoot config. A retry must resolve the slot that owns the link's config:
// the shared JID is ambiguous and only identifies the link.
func TestStatusRetryUsesTheSlotThatOwnsTheConfig(t *testing.T) {
	resetPendingChatwootStatuses(t)
	fastChatwootStatusRetries(t)
	origHosts := config.ChatwootAllowedHosts
	config.ChatwootAllowedHosts = []string{"127.0.0.1"}
	cwA, srvA := newFlakyStatusServer(t, 0, http.StatusOK)
	cwB, srvB := newFlakyStatusServer(t, 1, http.StatusServiceUnavailable)
	const jid = "628111000111@s.whatsapp.net"
	chatwoot.InitClientRegistry(&sharedJIDConfigRepo{configs: []*chatstorage.ChatwootDeviceConfig{
		{ID: 11, DeviceID: "slot-a", DeviceJID: jid, ChatwootURL: cwA.BaseURL, APIToken: "a", AccountID: 1, InboxID: 5, Enabled: true},
		{ID: 12, DeviceID: "slot-b", DeviceJID: jid, ChatwootURL: cwB.BaseURL, APIToken: "b", AccountID: 1, InboxID: 6, Enabled: true},
	}})
	t.Cleanup(func() {
		drainChatwootStatusRetries()
		chatwoot.InitClientRegistry(nil)
		config.ChatwootAllowedHosts = origHosts
	})

	_, err := chatwoot.GetClientRegistry().Resolve(jid)
	require.Error(t, err, "the shared JID cannot pick a config")
	routeB, err := chatwoot.GetClientRegistry().Resolve("slot-b")
	require.NoError(t, err)
	link := statusTestLink("outgoing")
	link.DeviceID, link.ChatwootConfigID, link.ChatwootInboxID = jid, 12, 6

	rememberPendingChatwootStatus(jid, "m1", "read")
	ApplyPendingChatwootStatus(link, routeB.Client, routeB.ConfigID, ChatwootStatusRouteKey(routeB, jid), &authzLinkRepo{link: link})
	require.Eventually(t, func() bool { return len(srvB.statuses()) == 2 }, time.Second, time.Millisecond,
		"the retry reaches slot-b's Chatwoot")
	require.Equal(t, []string{"read", "read"}, srvB.statuses())
	require.Empty(t, srvA.statuses(), "slot-a's Chatwoot never receives slot-b's status")
}

func TestChatwootStatusRouteKey(t *testing.T) {
	require.Equal(t, "slot-b", ChatwootStatusRouteKey(&chatwoot.ResolvedConfig{ConfigID: 12, DeviceID: "slot-b"}, "628@s.whatsapp.net"))
	require.Equal(t, "628@s.whatsapp.net", ChatwootStatusRouteKey(&chatwoot.ResolvedConfig{ConfigID: 0, DeviceID: "628@s.whatsapp.net"}, "628@s.whatsapp.net"),
		"the env route has no config row; it keeps the caller's identifier")
	require.Equal(t, "628@s.whatsapp.net", ChatwootStatusRouteKey(nil, "628@s.whatsapp.net"))
}

// A status PATCH still in flight when DisconnectAll runs must not schedule a
// new retry that would start after shutdown.
func TestNoStatusRetryIsScheduledAfterDisconnectAll(t *testing.T) {
	resetPendingChatwootStatuses(t)
	fastChatwootStatusRetries(t)
	cw, srv := newFlakyStatusServer(t, 100, http.StatusServiceUnavailable)
	statusRetryRoute(t, &chatwoot.ResolvedConfig{ConfigID: 3, Client: cw})
	repo := &authzLinkRepo{link: statusTestLink("outgoing")}

	NewDeviceManager(nil, nil, nil).DisconnectAll()
	// The PATCH that was in flight fails after shutdown started.
	syncMessageStatusToChatwoot(cw, "dev", "slot-1", repo, 3, statusTestReceipt("read"))
	time.Sleep(30 * time.Millisecond)
	require.Equal(t, []string{"read"}, srv.statuses(), "no retry runs after DisconnectAll")
	chatwootStatusRetryMu.Lock()
	scheduled := len(chatwootStatusRetryTimers)
	chatwootStatusRetryMu.Unlock()
	require.Zero(t, scheduled)
}

func TestDiscardedPendingStatusIsNotApplied(t *testing.T) {
	resetPendingChatwootStatuses(t)
	cw, recorded := statusTestServer(t)
	rememberPendingChatwootStatus("dev", "m1", "read")
	DiscardPendingChatwootStatus("dev", "m1")
	ApplyPendingChatwootStatus(statusTestLink("outgoing"), cw, 3, "dev", nil)
	require.Empty(t, *recorded)
}
