package chatwoot

import (
	"fmt"
	"io"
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
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Date", serverTime.UTC().Format(http.TimeFormat))
			if r.URL.Query().Get("before") == "" {
				// This message was created after the job on Chatwoot's clock.
				fmt.Fprintf(w, `{"payload":[{"id":12,"created_at":%d}]}`, serverTime.Unix())
			} else {
				fmt.Fprintf(w, `{"payload":[{"id":8,"created_at":%d}]}`, serverTime.Add(-time.Hour).Unix())
			}
		case http.MethodPost:
			io.WriteString(w, `{"id":30}`)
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
