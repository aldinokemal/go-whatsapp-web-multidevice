package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/types"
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

// A message that never reaches Chatwoot must not hold up the chat.
func TestHandleWebhookForwardEndsUnusedChatwootTurn(t *testing.T) {
	turns := useChatwootTurnsForTest(t, 10, time.Minute)
	originalEnabled, originalEvents, originalHooks := config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook
	t.Cleanup(func() {
		config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = originalEnabled, originalEvents, originalHooks
	})
	config.ChatwootEnabled, config.ChatwootEvents, config.WhatsappWebhook = true, []string{"call.offer"}, nil

	handleWebhookForward(t.Context(), textEventForTest("SKIPPED", types.NewJID("628111", types.DefaultUserServer)), nil)
	incomingMessageTasks.Wait()
	require.Empty(t, turns.last)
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
			})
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
