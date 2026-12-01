package chatwoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRESTMirrorRetryCreatesMessageWhenSourceIDIsAbsent(t *testing.T) {
	queued := time.Now().Add(-time.Minute)
	serverTime := queued.Add(-6 * time.Hour)
	var attempts []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts = append(attempts, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var reply any
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Date", serverTime.UTC().Format(http.TimeFormat))
			id, created := int64(12), serverTime
			if r.URL.Query().Get("before") != "" {
				id, created = 8, serverTime.Add(-time.Hour)
			}
			reply = map[string]any{"payload": []map[string]int64{{"id": id, "created_at": created.Unix()}}}
		case http.MethodPost:
			reply = map[string]int{"id": 30}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()
	cw := newTestClient(t, server.URL)
	id, err := cw.CreateMessage(42, "example", "outgoing", nil, MessageOptions{SourceID: "WAID:example", ReconcileSince: queued})
	require.NoError(t, err)
	require.Equal(t, 30, id)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"GET", "GET", "POST"}, attempts)
}
