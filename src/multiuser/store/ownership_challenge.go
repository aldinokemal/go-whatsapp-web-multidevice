package store

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"time"
)

// MaxOwnershipChallengeAttempts caps wrong guesses against a 6-digit code:
// 1,000,000 possibilities is not enough to leave unlimited guessing open.
const MaxOwnershipChallengeAttempts = 5

// codeBound is the number of possible 6-digit codes (0 to 999999).
var codeBound = big.NewInt(1000000)

// randomCode returns a uniformly random 6-digit code, zero-padded, using
// crypto/rand.Int rather than a modulo over rand.Intn - the latter would
// bias toward the low digits for any bound that isn't a power of two.
func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, codeBound)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// CreateOwnershipChallenge starts a number-ownership proof for phone: a
// fresh 6-digit code, good for ttl and for MaxOwnershipChallengeAttempts
// guesses. Sending the code to phone (over WhatsApp) is the caller's job;
// only the code's hash is ever stored.
func (s *Store) CreateOwnershipChallenge(ctx context.Context, phone string, ttl time.Duration) (string, string, error) {
	code, err := randomCode()
	if err != nil {
		return "", "", err
	}
	id := newID("oc_")
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO ownership_challenges (id, phone, code_hash, expires_at) VALUES (?, ?, ?, ?)`,
		id, phone, HashToken(code), s.now().Add(ttl))
	if err != nil {
		return "", "", err
	}
	return id, code, nil
}

// VerifyOwnershipChallenge checks rawCode against challengeID and, on a
// match, marks the challenge used and returns the phone it was issued for.
// Any reason this credential is no longer good - unknown id, expired,
// already used, or the attempt cap exhausted - is ErrNotFound; the caller
// cannot and must not distinguish them, the same discipline
// ConsumeLoginToken uses for every "this credential is no longer good" case.
//
// The attempt is charged FIRST, in its own atomic conditional UPDATE, before
// the code is even compared - charge-then-compare, never the reverse. A
// doc comment on an earlier version of this function claimed that comparing
// the code and charging the attempt in one UPDATE (success path), with a
// second UPDATE only charging a wrong guess, left the two statements
// "serialised as a pair" against a concurrent caller. That was wrong: SQLite
// serialises each UPDATE alone, not the sequence of two, so under concurrent
// verify calls every goroutine could read attempts < 5 before any of them
// had actually incremented it, letting a burst of guesses spend far more
// than MaxOwnershipChallengeAttempts real tries against one challenge
// (measured directly: roughly 8x the intended budget at 200 concurrent
// guesses). Charging the attempt first closes this: at most
// MaxOwnershipChallengeAttempts calls can EVER win that first UPDATE's
// `attempts < ?` guard, however many race in, because each winning UPDATE
// commits before the database lets the next one proceed on that row - so no
// matter how many guesses arrive in a burst, only the charged ones ever
// reach the second, code-comparing UPDATE.
func (s *Store) VerifyOwnershipChallenge(ctx context.Context, challengeID, rawCode string) (string, error) {
	now := s.now()
	charged, err := s.db.ExecContext(ctx,
		`UPDATE ownership_challenges SET attempts = attempts + 1
		 WHERE id = ? AND used_at IS NULL AND expires_at > ? AND attempts < ?`,
		challengeID, now, MaxOwnershipChallengeAttempts)
	if err != nil {
		return "", err
	}
	if n, _ := charged.RowsAffected(); n != 1 {
		// Unknown id, expired, already used, or the cap already spent - no
		// attempt is left to charge, so there is nothing left to compare.
		return "", ErrNotFound
	}

	// The attempt is charged whether this code turns out right or wrong -
	// that is the whole point: charging happens before the comparison can
	// possibly influence how many callers get this far. used_at IS NULL is
	// re-checked here too (another call could have won between the two
	// UPDATEs), so only one caller can ever flip it.
	matched, err := s.db.ExecContext(ctx,
		`UPDATE ownership_challenges SET used_at = ?
		 WHERE id = ? AND code_hash = ? AND used_at IS NULL`,
		now, challengeID, HashToken(rawCode))
	if err != nil {
		return "", err
	}
	if n, _ := matched.RowsAffected(); n != 1 {
		return "", ErrNotFound
	}
	var phone string
	if err := s.db.QueryRowContext(ctx,
		`SELECT phone FROM ownership_challenges WHERE id = ?`, challengeID).Scan(&phone); err != nil {
		return "", err
	}
	return phone, nil
}
