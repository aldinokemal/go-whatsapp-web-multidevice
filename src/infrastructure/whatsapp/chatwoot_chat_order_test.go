package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
)

func useChatwootTurnsForTest(t *testing.T, maxWaiting int, timeout time.Duration) *chatwootTurns {
	t.Helper()
	original := chatwootChatTurns
	chatwootChatTurns = newChatwootTurns(maxWaiting, timeout)
	t.Cleanup(func() {
		incomingMessageTasks.Wait()
		chatwootChatTurns = original
	})
	return chatwootChatTurns
}

func requireForwarded(t *testing.T, forwarded <-chan string, want string) {
	t.Helper()
	select {
	case got := <-forwarded:
		require.Equal(t, want, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("%q was not forwarded", want)
	}
}

func unexpectedMiss(t *testing.T) func() {
	return func() { t.Error("the forward got no slot") }
}

// The turn is reserved by the event handler: a text stays behind the message
// before it while that one is still being prepared, and only in its own chat.
func TestHandleWebhookForwardKeepsChatOrderInChatwoot(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 10, time.Minute)
	forwarded := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var response any
		switch {
		case strings.HasSuffix(r.URL.Path, "/contacts/search"):
			response = map[string]any{"payload": []map[string]any{{"id": 7, "name": "Alice", "phone_number": r.URL.Query().Get("q")}}}
		case strings.HasSuffix(r.URL.Path, "/conversations"):
			response = map[string]any{"payload": []map[string]any{{"id": 42, "inbox_id": 1, "status": "open"}}}
		case strings.HasSuffix(r.URL.Path, "/messages") && r.Method == http.MethodPost:
			var body struct {
				SourceID string `json:"source_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			forwarded <- strings.TrimPrefix(body.SourceID, "WAID:")
			response = map[string]any{"id": 999}
		default:
			response = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)

	client := &chatwoot.Client{BaseURL: server.URL, APIToken: "t", AccountID: 1, InboxID: 1, HTTPClient: server.Client()}
	originalClient, originalEnabled, originalHooks := getChatwootClientFn, config.ChatwootEnabled, config.WhatsappWebhook
	getChatwootClientFn = func(string) (*chatwoot.ResolvedConfig, error) {
		return &chatwoot.ResolvedConfig{Client: client}, nil
	}
	config.ChatwootEnabled, config.WhatsappWebhook = true, nil
	t.Cleanup(func() {
		incomingMessageTasks.Wait()
		getChatwootClientFn, config.ChatwootEnabled, config.WhatsappWebhook = originalClient, originalEnabled, originalHooks
	})

	busy, other := types.NewJID("628111", types.DefaultUserServer), types.NewJID("628222", types.DefaultUserServer)
	photo := turns.reserve("", busy.String())
	handleWebhookForward(t.Context(), textEventForTest("BUSY-1", busy), nil)
	handleWebhookForward(t.Context(), textEventForTest("BUSY-2", busy), nil)
	handleWebhookForward(t.Context(), textEventForTest("OTHER", other), nil)

	requireForwarded(t, forwarded, "OTHER")
	select {
	case id := <-forwarded:
		t.Fatalf("%s overtook the message before it", id)
	case <-time.After(100 * time.Millisecond):
	}
	photo.finish()
	requireForwarded(t, forwarded, "BUSY-1")
	requireForwarded(t, forwarded, "BUSY-2")

	incomingMessageTasks.Wait()
	require.Empty(t, turns.last)
	require.Empty(t, turns.waiting)
}

// A message that never reaches Chatwoot neither holds up its chat nor lets the
// next message overtake the ones before it.
func TestHandleWebhookForwardPassesOnUnusedChatwootTurn(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 10, time.Minute)
	originalEnabled, originalEvents, originalHooks := config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = originalEnabled, originalEvents, originalHooks
	})
	config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = true, []string{"call.offer"}, nil

	chat := types.NewJID("628111", types.DefaultUserServer)
	photo := turns.reserve("", chat.String())
	handleWebhookForward(t.Context(), textEventForTest("SKIPPED", chat), nil)
	incomingMessageTasks.Wait()
	forwarded := make(chan string, 1)
	startChatwootForward(contextWithChatwootTurn(t.Context(), turns.reserve("", chat.String())), func(context.Context) { forwarded <- "text" }, unexpectedMiss(t))
	select {
	case <-forwarded:
		t.Fatal("the text overtook the photo two messages before it")
	case <-time.After(50 * time.Millisecond):
	}
	photo.finish()
	requireForwarded(t, forwarded, "text")
	incomingMessageTasks.Wait()
	require.Empty(t, turns.last)
}

func TestChatwootTurnsOfAContactShareTheirPhoneJID(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 10, time.Minute)
	originalEnabled, originalEvents, originalHooks := config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = originalEnabled, originalEvents, originalHooks
	})
	config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = true, []string{"call.offer"}, nil

	phone, lid := types.NewJID("628111", types.DefaultUserServer), types.NewJID("998877", types.HiddenUserServer)
	client := &whatsmeow.Client{Store: &store.Device{LIDs: &chatDisplayNameLIDStore{lid: lid, pn: phone}}}
	earlier := turns.reserve("", phone.String())
	handleWebhookForward(t.Context(), textEventForTest("UNDER-LID", lid), client)
	require.Len(t, turns.last, 1)
	require.NotNil(t, earlier.next, "the message under the LID must follow the one under the phone JID")
	earlier.finish()
	incomingMessageTasks.Wait()
	require.Empty(t, turns.last)
}

// A message that stopped waiting still goes before the ones after it.
func TestChatwootTurnStartedEarlyKeepsLaterMessagesBehind(t *testing.T) {
	turns := newChatwootTurns(1, time.Minute)
	stuck, early, later := turns.reserve("dev", "chat"), turns.reserve("dev", "chat"), turns.reserve("dev", "chat")
	started := func(turn *chatwootTurn) bool {
		select {
		case <-turn.ready:
			return true
		default:
			return false
		}
	}
	early.start()
	require.True(t, started(early))
	require.False(t, started(later))
	early.finish()
	require.True(t, started(later))
	later.finish()
	require.Empty(t, turns.last)

	newest := turns.reserve("dev", "chat")
	stuck.finish()
	require.Equal(t, newest, turns.last[newest.key], "a late turn must not drop a newer one")
	require.False(t, started(turns.reserve("dev", "chat")))
}

// Forwards that wait for a slot after their turn count as waiting.
func TestChatwootForwardsWaitingForASlotStayBounded(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 1, time.Minute)
	originalSlots := chatwootForwardSlots
	chatwootForwardSlots = make(chan struct{}, 1)
	chatwootForwardSlots <- struct{}{}
	release := sync.OnceFunc(func() { <-chatwootForwardSlots })
	t.Cleanup(func() {
		release()
		incomingMessageTasks.Wait()
		chatwootForwardSlots = originalSlots
	})

	first := turns.reserve("dev", "chat")
	forwarded := make(chan string, 1)
	startChatwootForward(contextWithChatwootTurn(t.Context(), turns.reserve("dev", "chat")), func(context.Context) { forwarded <- "second" }, unexpectedMiss(t))
	first.finish()
	require.Never(t, func() bool { return len(turns.waiting) == 0 }, 50*time.Millisecond, 5*time.Millisecond)
	release()
	requireForwarded(t, forwarded, "second")
	incomingMessageTasks.Wait()
	require.Empty(t, turns.waiting)
}

func TestStartChatwootForwardDoesNotWaitForever(t *testing.T) {
	for name, tc := range map[string]struct {
		maxWaiting int
		timeout    time.Duration
	}{
		"earlier message takes too long": {1, 10 * time.Millisecond},
		"too many messages waiting":      {0, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			turns := useChatwootTurnsForTest(t, tc.maxWaiting, tc.timeout)
			stuck := turns.reserve("dev", "chat")
			forwarded := make(chan string, 1)
			// The forward outlives the webhook delivery that started it.
			ctx, cancel := context.WithCancel(contextWithChatwootTurn(t.Context(), turns.reserve("dev", "chat")))
			startChatwootForward(ctx, func(ctx context.Context) {
				require.NoError(t, ctx.Err())
				forwarded <- "next"
			}, unexpectedMiss(t))
			cancel()
			requireForwarded(t, forwarded, "next")

			incomingMessageTasks.Wait()
			stuck.finish()
			stuck.finish()
			require.Empty(t, turns.last)
			require.Empty(t, turns.waiting)
		})
	}
}

type lateForwardRepo struct{ chatwootForwardQueueTestRepo }

func (*lateForwardRepo) GetDeviceWebhookConfig(context.Context, string) (*domainChatStorage.DeviceWebhookConfig, error) {
	return nil, nil
}

// A message that gets no forward slot in time is kept for the retry worker.
func TestChatwootForwardWithoutASlotIsQueuedForRetry(t *testing.T) {
	originalLog, originalSlots, originalEnabled, originalHooks := log, chatwootForwardSlots, config.ChatwootEnabled, config.WhatsappWebhook
	log = waLog.Noop
	t.Cleanup(func() {
		log, chatwootForwardSlots, config.ChatwootEnabled, config.WhatsappWebhook = originalLog, originalSlots, originalEnabled, originalHooks
	})
	config.ChatwootEnabled, config.WhatsappWebhook = true, nil

	for _, tc := range []struct {
		name            string
		inTurn, waiting bool
	}{{"no turn", false, false}, {"its turn", true, false}, {"waited for its turn", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				turns := newChatwootTurns(10, time.Minute)
				chatwootForwardSlots = make(chan struct{}) // never free
				repo := &lateForwardRepo{}
				device := &DeviceInstance{id: "slot", jid: "628999@s.whatsapp.net", chatStorageRepo: repo}
				ctx, cancel := context.WithTimeout(ContextWithDevice(t.Context(), device), time.Second)
				defer cancel()

				var earlier *chatwootTurn
				if tc.waiting {
					earlier = turns.reserve("slot", "chat")
				}
				if tc.inTurn {
					ctx = contextWithChatwootTurn(ctx, turns.reserve("slot", "chat"))
				}
				payload := map[string]any{"device_id": "slot", "payload": map[string]any{"id": "LATE", "body": "hello"}}
				require.NoError(t, forwardPayloadToConfiguredWebhooks(ctx, payload, EventTypeMessage))
				if tc.waiting {
					earlier.finish()
					time.Sleep(MessageWebhookTimeout + time.Second)
				}
				synctest.Wait()

				require.Len(t, repo.events, 1)
				require.Equal(t, "LATE", repo.events[0].WhatsAppMessageID)
				require.Equal(t, "628999@s.whatsapp.net", repo.events[0].DeviceID)
				require.JSONEq(t, `{"device_id":"slot","payload":{"id":"LATE","body":"hello"}}`, repo.events[0].PayloadJSON)
				require.Empty(t, turns.last, "the next message of the chat may go")
				require.Empty(t, turns.waiting)
			})
		})
	}
}

func TestSkippedChatwootEditReleasesTurnBeforeWebhookDelivery(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 1, time.Minute)
	enabled, edits := config.ChatwootEnabled, config.ChatwootForwardEdits
	hooks, submit := config.WhatsappWebhook, submitWebhookFn
	defer func() {
		config.ChatwootEnabled, config.ChatwootForwardEdits = enabled, edits
		config.WhatsappWebhook, submitWebhookFn = hooks, submit
	}()
	config.ChatwootEnabled, config.ChatwootForwardEdits = true, false
	config.WhatsappWebhook = []string{"https://example.invalid"}

	chat := types.NewJID("628111", types.DefaultUserServer)
	var readyDuringDelivery bool
	submitWebhookFn = func(context.Context, map[string]any, string, *domainChatStorage.DeviceWebhookConfig) error {
		// The next message must be free to start while the edit webhook is still running.
		next := turns.reserve("", chat.String())
		defer next.finish()
		select {
		case <-next.ready:
			readyDuringDelivery = true
		default:
		}
		return nil
	}
	edit := textEventForTest("EDIT", chat)
	edit.Message = &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), EditedMessage: edit.Message,
	}}
	handleWebhookForward(t.Context(), edit, nil)
	incomingMessageTasks.Wait()
	require.True(t, readyDuringDelivery)
	require.Empty(t, turns.last)
}
