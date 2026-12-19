package mcp

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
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
	assert.Equal(t, oauth.ScopeRead, requiredScope("whatsapp_user", "my_privacy"))
	assert.Equal(t, oauth.ScopeRead, requiredScope("whatsapp_user", "lid"))
	for _, action := range []string{"create", "mute", "unmute"} {
		assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_newsletter", action))
	}
	assert.Equal(t, "unmapped:whatsapp_chat/nope", requiredScope("whatsapp_chat", "nope"), "unmapped actions fail closed")
	assert.Equal(t, oauth.ScopeRead, requiredScope("whatsapp_group", "sub_groups"))
	assert.Equal(t, oauth.ScopeManage, requiredScope("whatsapp_group", "link_group"))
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
