package oauth

import (
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/pgtest"
	"github.com/stretchr/testify/require"
)

func TestPostgresOAuthRestart(t *testing.T) {
	db, uri := pgtest.Open(t)
	require.NoError(t, RevokeStoredGrants(uri, nil))
	var absent bool
	require.NoError(t, db.QueryRow("SELECT to_regclass('oauth_clients') IS NULL").Scan(&absent))
	require.True(t, absent, "disabled OAuth must not initialize a new database")

	checkRestartRevokesRemovedAccountGrants(t, uri)
	require.NoError(t, RevokeStoredGrants(uri, []string{"fixture-b"}))
	var remaining int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM oauth_tokens").Scan(&remaining))
	require.Positive(t, remaining, "keep grants while the account remains active")
	require.NoError(t, RevokeStoredGrants(uri, nil))
	require.NoError(t, db.QueryRow("SELECT count(*) FROM oauth_tokens").Scan(&remaining))
	require.Zero(t, remaining, "remove all grants with an empty roster")
}

func TestPostgresOAuthConcurrentWriters(t *testing.T) {
	_, uri := pgtest.Open(t)
	ctx := t.Context()
	now := time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)
	var stores []*store
	for range 2 {
		s, err := openStore(uri)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, s.Close()) })
		s.maxClients = 1
		stores = append(stores, s)
	}

	// Separate database pools model requests handled by different processes.
	checkOneWinner := func(write func(*store, string) error, rejected error) {
		t.Helper()
		start := make(chan struct{})
		done := make(chan error, len(stores))
		for i, id := range []string{"one", "two"} {
			go func() {
				<-start
				done <- write(stores[i], id)
			}()
		}
		close(start)
		first, second := <-done, <-done
		if first != nil {
			first, second = second, first
		}
		require.NoError(t, first)
		require.ErrorIs(t, second, rejected)
	}

	checkOneWinner(func(s *store, id string) error {
		return s.registerClient(ctx, Client{ID: id, CreatedAt: now})
	}, ErrRegistrationLimit)

	var clientID string
	require.NoError(t, stores[0].db.QueryRow("SELECT client_id FROM oauth_clients").Scan(&clientID))
	ticket, err := stores[0].issueConsent(ctx, consentTicket{ClientID: clientID, Subject: "fixture"}, now)
	require.NoError(t, err)
	checkOneWinner(func(s *store, _ string) error {
		_, err := s.exchangeConsent(ctx, ticket, ScopeRead, now, codeTTL)
		return err
	}, ErrInvalidGrant)
}
