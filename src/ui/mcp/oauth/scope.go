package oauth

import (
	"context"
	"net/url"
	"slices"
	"strings"
)

// Permission scopes granted to MCP OAuth tokens. The legacy all-access "mcp"
// scope is no longer issued; grants still carrying it are revoked on startup.
const (
	ScopeRead    = "whatsapp:read"
	ScopeSend    = "whatsapp:send"
	ScopeManage  = "whatsapp:manage"
	ScopeDelete  = "whatsapp:delete"
	ScopeSession = "whatsapp:session"

	legacyScope       = "mcp"
	deviceScopePrefix = "device:"
)

// SupportedScopes lists the permission scopes in display order.
var SupportedScopes = []string{ScopeRead, ScopeSend, ScopeManage, ScopeDelete, ScopeSession}

var scopeLabels = map[string]string{
	ScopeRead:    "Read chats, messages, contacts, groups, and channels",
	ScopeSend:    "Send, react to, and edit messages",
	ScopeManage:  "Manage chats, groups, channels, profile, and schedules",
	ScopeDelete:  "Revoke or delete messages, leave groups, remove members",
	ScopeSession: "Log in, log out, and reconnect devices",
}

// Grant is what an OAuth access token allows. Devices is nil when every
// device is allowed.
type Grant struct {
	Scopes  []string
	Devices []string
}

func (g Grant) Allows(scope string) bool { return slices.Contains(g.Scopes, scope) }

func (g Grant) AllowsDevice(id string) bool {
	return g.Devices == nil || slices.Contains(g.Devices, id)
}

// ParseScope reads a stored scope string. Unknown tokens are ignored.
func ParseScope(raw string) Grant {
	var g Grant
	for token := range strings.FieldsSeq(raw) {
		if slices.Contains(SupportedScopes, token) {
			if !g.Allows(token) {
				g.Scopes = append(g.Scopes, token)
			}
			continue
		}
		if escaped, ok := strings.CutPrefix(token, deviceScopePrefix); ok {
			if id, err := url.PathUnescape(escaped); err == nil && id != "" && !slices.Contains(g.Devices, id) {
				g.Devices = append(g.Devices, id)
			}
		}
	}
	return g
}

// String encodes the grant as an OAuth scope string. Device IDs are
// path-escaped so a device ID never splits into several scope tokens.
func (g Grant) String() string {
	tokens := make([]string, 0, len(g.Scopes)+len(g.Devices))
	for _, scope := range SupportedScopes {
		if g.Allows(scope) {
			tokens = append(tokens, scope)
		}
	}
	for _, id := range g.Devices {
		tokens = append(tokens, deviceScopePrefix+url.PathEscape(id))
	}
	return strings.Join(tokens, " ")
}

type mcpGrantKey struct{}

// MCPGrant returns the grant of the OAuth token that authenticated this MCP
// request. ok is false for Basic Auth or when OAuth is disabled: those callers
// have full access.
func MCPGrant(ctx context.Context) (Grant, bool) {
	grant, ok := ctx.Value(mcpGrantKey{}).(Grant)
	return grant, ok
}
