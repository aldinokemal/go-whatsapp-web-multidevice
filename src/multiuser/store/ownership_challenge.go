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
// The success path is one atomic conditional UPDATE: it can only mark a
// challenge used when the code hash matches, the challenge is still live
// and the cap isn't already spent, so two concurrent calls for the same
// challenge cannot both win. A guess that does not match that UPDATE - a
// wrong code, most of the time - still needs to spend the attempt cap, so a
// second, narrower UPDATE (same liveness and cap guards, no code match)
// counts it; SQLite's own per-row locking serialises the two statements
// against a concurrent caller the same way it would a single one.
func (s *Store) VerifyOwnershipChallenge(ctx context.Context, challengeID, rawCode string) (string, error) {
	now := s.now()
	res, err := s.db.ExecContext(ctx,
		`UPDATE ownership_challenges SET used_at = ?, attempts = attempts + 1
		 WHERE id = ? AND code_hash = ? AND used_at IS NULL AND expires_at > ? AND attempts < ?`,
		now, challengeID, HashToken(rawCode), now, MaxOwnershipChallengeAttempts)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		var phone string
		if err := s.db.QueryRowContext(ctx,
			`SELECT phone FROM ownership_challenges WHERE id = ?`, challengeID).Scan(&phone); err != nil {
			return "", err
		}
		return phone, nil
	}
	// Wrong code (or any other disqualifier the first UPDATE already
	// checked): a wrong guess still spends the cap, so count it - but only
	// while the challenge is still live, so a cap already spent, or a
	// replay against an already-used challenge, doesn't win attempts
	// outside this challenge's own history.
	_, _ = s.db.ExecContext(ctx,
		`UPDATE ownership_challenges SET attempts = attempts + 1
		 WHERE id = ? AND used_at IS NULL AND expires_at > ? AND attempts < ?`,
		challengeID, now, MaxOwnershipChallengeAttempts)
	return "", ErrNotFound
}
