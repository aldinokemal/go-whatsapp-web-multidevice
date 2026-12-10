package oauth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// consentTTL bounds the step between signing in and submitting the consent form.
const consentTTL = 5 * time.Minute

// consentTicket proves a sign-in for one authorization request. It replaces
// the password on the consent step and binds the step to that request.
type consentTicket struct {
	ClientID      string
	Subject       string
	RedirectURI   string
	CodeChallenge string
	Resource      string
}

func (t consentTicket) matches(req authorizationRequest) bool {
	return t.ClientID == req.ClientID && t.RedirectURI == req.RedirectURI &&
		t.CodeChallenge == req.CodeChallenge && t.Resource == req.Resource
}

func (s *store) issueConsent(ctx context.Context, ticket consentTicket, now time.Time) (string, error) {
	token, err := randomSecret("gowa_consent_", 32)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if err := cleanupExpiredTx(ctx, tx, now); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO oauth_consents (consent_hash, client_id, subject, redirect_uri, code_challenge, resource, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
		hashSecret(token), ticket.ClientID, ticket.Subject, ticket.RedirectURI,
		ticket.CodeChallenge, ticket.Resource, now.Add(consentTTL).Unix()); err != nil {
		return "", fmt.Errorf("store consent: %w", err)
	}
	return token, tx.Commit()
}

// consent reads a live ticket without using it, so an invalid form can be shown again.
func (s *store) consent(ctx context.Context, token string, now time.Time) (consentTicket, error) {
	var ticket consentTicket
	err := s.db.QueryRowContext(ctx, `
SELECT client_id, subject, redirect_uri, code_challenge, resource
FROM oauth_consents WHERE consent_hash = ? AND expires_at > ?`, hashSecret(token), now.Unix()).Scan(
		&ticket.ClientID, &ticket.Subject, &ticket.RedirectURI, &ticket.CodeChallenge, &ticket.Resource)
	if errors.Is(err, sql.ErrNoRows) {
		return consentTicket{}, ErrInvalidGrant
	}
	return ticket, err
}

// consumeConsent makes a ticket single-use; a concurrent second submit loses.
func (s *store) consumeConsent(ctx context.Context, token string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM oauth_consents WHERE consent_hash = ?`, hashSecret(token))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrInvalidGrant
	}
	return nil
}
