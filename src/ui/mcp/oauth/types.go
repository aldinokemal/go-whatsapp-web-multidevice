package oauth

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalidGrant      = errors.New("invalid grant")
	ErrInvalidTarget     = errors.New("invalid target")
	ErrInvalidToken      = errors.New("invalid token")
	ErrRefreshReuse      = errors.New("refresh token reuse detected")
	ErrRegistrationLimit = errors.New("dynamic client registration limit reached")
)

type CredentialValidator func(username, password string) bool

type Config struct {
	IssuerURL   string
	ResourceURL string
	StorageURI  string
	// Usernames enables startup reconciliation and bounds which subjects may use grants.
	// Leave nil for a custom credential validator that does not expose an account roster.
	Usernames []string
	// DeviceIDs lists the devices offered after sign-in on the consent step.
	// Nil offers none, so a grant can only allow every device.
	DeviceIDs func() []string
	// DeviceProtected excludes slots that require a Device API key from Basic Auth consent.
	DeviceProtected func(context.Context, string) (bool, error)
}

type Client struct {
	ID                      string
	Name                    string
	RedirectURIs            []string
	ApplicationType         string
	TokenEndpointAuthMethod string
	CreatedAt               time.Time
}

type AuthorizationGrant struct {
	ClientID      string
	Subject       string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Scope         string
}

type CodeExchange struct {
	ClientID     string
	Code         string
	RedirectURI  string
	CodeVerifier string
	Resource     string
}

type RefreshExchange struct {
	ClientID     string
	RefreshToken string
	Resource     string
}

type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
	Scope        string
}

type Principal struct {
	Subject  string
	ClientID string
	Scope    string
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}
