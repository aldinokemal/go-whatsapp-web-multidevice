package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCreateOwnershipChallengeStoresOnlyTheHash(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)
	require.Len(t, code, 6)
	for _, r := range code {
		require.True(t, r >= '0' && r <= '9', "code must be all digits: %q", code)
	}

	var stored string
	require.NoError(t, st.db.QueryRow(`SELECT code_hash FROM ownership_challenges WHERE id = ?`, id).Scan(&stored))
	require.NotEqual(t, code, stored, "only the hash is stored")
	require.Equal(t, HashToken(code), stored)
}

func TestVerifyOwnershipChallengeSucceedsWithTheRightCode(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	phone, err := st.VerifyOwnershipChallenge(ctx, id, code)
	require.NoError(t, err)
	require.Equal(t, "+27821234567", phone)
}

func TestVerifyOwnershipChallengeRefusesAnUnknownID(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	_, err := st.VerifyOwnershipChallenge(ctx, "oc_nonsense", "123456")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestVerifyOwnershipChallengeWrongCodeIncrementsAttemptsAndRefuses(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	_, err = st.VerifyOwnershipChallenge(ctx, id, "000000")
	require.ErrorIs(t, err, ErrNotFound)

	var attempts int
	require.NoError(t, st.db.QueryRow(`SELECT attempts FROM ownership_challenges WHERE id = ?`, id).Scan(&attempts))
	require.Equal(t, 1, attempts)

	// One wrong guess alone must not invalidate the challenge: the real
	// code, tried right after, still works.
	phone, err := st.VerifyOwnershipChallenge(ctx, id, code)
	require.NoError(t, err)
	require.Equal(t, "+27821234567", phone)
}

// TestVerifyOwnershipChallengeSucceedsOnTheLastAllowedAttempt proves the
// boundary the cap guard (attempts < MaxOwnershipChallengeAttempts) must get
// right: a challenge wrongly guessed MaxOwnershipChallengeAttempts-1 times
// still has one guess left, and the correct code on that last, 5th call
// must succeed - distinct from both "one wrong guess doesn't burn the
// challenge" (above) and "the cap is already spent, even the real code
// refuses" (below).
func TestVerifyOwnershipChallengeSucceedsOnTheLastAllowedAttempt(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	for i := 0; i < MaxOwnershipChallengeAttempts-1; i++ {
		_, err := st.VerifyOwnershipChallenge(ctx, id, "000000")
		require.ErrorIs(t, err, ErrNotFound)
	}

	phone, err := st.VerifyOwnershipChallenge(ctx, id, code)
	require.NoError(t, err)
	require.Equal(t, "+27821234567", phone)
}

func TestVerifyOwnershipChallengeRefusesAfterFiveWrongAttempts(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	for i := 0; i < MaxOwnershipChallengeAttempts; i++ {
		_, err := st.VerifyOwnershipChallenge(ctx, id, "000000")
		require.ErrorIs(t, err, ErrNotFound)
	}

	// The cap is spent: even the real code, tried after, with time still
	// remaining on the TTL, must still refuse.
	_, err = st.VerifyOwnershipChallenge(ctx, id, code)
	require.ErrorIs(t, err, ErrNotFound)

	// The cap is per-challenge, not global: a fresh challenge with its own
	// code still works.
	freshID, freshCode, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)
	phone, err := st.VerifyOwnershipChallenge(ctx, freshID, freshCode)
	require.NoError(t, err)
	require.Equal(t, "+27821234567", phone)
}

func TestVerifyOwnershipChallengeRefusesWhenExpired(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return now }

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	now = now.Add(6 * time.Minute)
	_, err = st.VerifyOwnershipChallenge(ctx, id, code)
	require.ErrorIs(t, err, ErrNotFound, "expired and never guessed must still refuse")
}

func TestVerifyOwnershipChallengeRefusesReplay(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", 5*time.Minute)
	require.NoError(t, err)

	_, err = st.VerifyOwnershipChallenge(ctx, id, code)
	require.NoError(t, err)

	_, err = st.VerifyOwnershipChallenge(ctx, id, code)
	require.ErrorIs(t, err, ErrNotFound, "the same correct code must not work twice")
}

// TestVerifyOwnershipChallengeConcurrentOnlyOneSucceeds mirrors
// TestConsumeLoginTokenConcurrent: real goroutines against the real store,
// racing for the same challenge, half with the right code and half with a
// wrong one. Exactly one must win, whatever order SQLite happens to
// serialise the writes in.
func TestVerifyOwnershipChallengeConcurrentOnlyOneSucceeds(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	id, code, err := st.CreateOwnershipChallenge(ctx, "+27821234567", time.Hour)
	require.NoError(t, err)

	const n = 8
	var wg sync.WaitGroup
	var ok int32
	for i := 0; i < n; i++ {
		guess := code
		if i%2 == 1 {
			guess = "000000"
		}
		wg.Add(1)
		go func(guess string) {
			defer wg.Done()
			if _, err := st.VerifyOwnershipChallenge(ctx, id, guess); err == nil {
				atomic.AddInt32(&ok, 1)
			}
		}(guess)
	}
	wg.Wait()
	require.EqualValues(t, 1, ok)
}
