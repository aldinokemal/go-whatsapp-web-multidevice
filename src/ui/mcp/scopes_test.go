package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every registered tool action must map to a real scope, and the table must
// not keep actions the schemas no longer offer.
func TestEveryToolActionHasAScope(t *testing.T) {
	tools := NewServer(Deps{}, nil).ListTools()
	require.Len(t, toolScopes, len(tools))
	for name, tool := range tools {
		mapped, ok := toolScopes[name]
		require.True(t, ok, "tool %s has no scope entry", name)
		for _, scope := range mapped {
			assert.Contains(t, oauth.SupportedScopes, scope, "tool %s", name)
		}
		if _, whole := mapped[""]; whole {
			continue
		}
		var schema struct {
			Properties struct {
				Action struct {
					Enum []string `json:"enum"`
				} `json:"action"`
			} `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(tool.Tool.RawInputSchema, &schema), name)
		actions := schema.Properties.Action.Enum
		require.NotEmpty(t, actions, "tool %s has no action enum; map it with a \"\" key", name)
		for _, action := range actions {
			assert.Contains(t, mapped, action, "tool %s action %s has no scope", name, action)
		}
		for action := range mapped {
			assert.True(t, slices.Contains(actions, action), "tool %s maps stale action %s", name, action)
		}
	}
	assert.Equal(t, oauth.ScopeDeleteChat, requiredScope("whatsapp_chat", "delete"))
	assert.Equal(t, oauth.ScopeDelete, requiredScope("whatsapp_chat", "delete_label"), "deleting labels stays opt-in")
	assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_chat", "create_label"))
	assert.Equal(t, oauth.ScopeSend, requiredScope("whatsapp_message", "poll_vote"))
	assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_user", "set_about"))
	assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_user", "remove_avatar"))
	assert.Equal(t, oauth.ScopePrivacy, requiredScope("whatsapp_user", "set_privacy"), "older manage grants must not gain privacy changes")
	for _, action := range []string{"create", "mute", "unmute"} {
		assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_newsletter", action))
	}
	assert.Equal(t, "unmapped:whatsapp_chat/nope", requiredScope("whatsapp_chat", "nope"), "unmapped actions fail closed")
}

// Clients ask before calling tools that may change something, so a tool the
// token can only read with says so.
func TestToolAnnotationsFollowTheGrant(t *testing.T) {
	srv := NewServer(Deps{}, nil)
	readOnly := func(ctx context.Context) (names []string) {
		response, ok := srv.HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)).(mcpg.JSONRPCResponse)
		require.True(t, ok)
		for _, tool := range response.Result.(mcpg.ListToolsResult).Tools {
			if *tool.Annotations.ReadOnlyHint {
				assert.False(t, *tool.Annotations.DestructiveHint, tool.Name)
				names = append(names, tool.Name)
			}
		}
		return names
	}
	granted := func(scopes ...string) context.Context {
		return oauth.WithMCPGrant(t.Context(), oauth.Grant{Scopes: scopes})
	}
	assert.ElementsMatch(t, []string{"whatsapp_app", "whatsapp_chat", "whatsapp_group", "whatsapp_message",
		"whatsapp_newsletter", "whatsapp_schedule", "whatsapp_user"}, readOnly(granted(oauth.ScopeRead)))
	assert.ElementsMatch(t, []string{"whatsapp_app", "whatsapp_chat", "whatsapp_group",
		"whatsapp_newsletter", "whatsapp_schedule", "whatsapp_user"}, readOnly(granted(oauth.ScopeRead, oauth.ScopeSend)))
	assert.Empty(t, readOnly(granted(oauth.SupportedScopes...)))
	assert.Empty(t, readOnly(t.Context()), "a grant must not change the shared tools")
}

// A private invite is a message: it needs the send scope on top of manage.
func TestSendInviteNeedsSendScope(t *testing.T) {
	invite := callReq(map[string]any{"action": "add_participants", "send_invite": true})
	invite.Params.Name = "whatsapp_group"
	assert.Equal(t, oauth.ScopeSend, argumentScope(invite))
	plain := callReq(map[string]any{"action": "add_participants"})
	plain.Params.Name = "whatsapp_group"
	assert.Empty(t, argumentScope(plain))
	other := callReq(map[string]any{"action": "remove_participants", "send_invite": true})
	other.Params.Name = "whatsapp_group"
	assert.Empty(t, argumentScope(other), "only an add sends invites")
}
