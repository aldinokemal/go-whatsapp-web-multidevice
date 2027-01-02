package mcp

import (
	"context"
	"fmt"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// toolScopes maps every tool action to the OAuth scope it needs. A tool with
// a "" key needs that scope for every call. TestEveryToolActionHasAScope keeps
// this table complete when actions are added.
var toolScopes = map[string]map[string]string{
	"whatsapp_send": {"": oauth.ScopeSend},
	"whatsapp_schedule": {
		"list": oauth.ScopeRead, "get": oauth.ScopeRead,
		"pause": oauth.ScopeManage, "resume": oauth.ScopeManage, "cancel": oauth.ScopeManage,
	},
	"whatsapp_message": {
		"download_media": oauth.ScopeRead,
		"react":          oauth.ScopeSend, "edit": oauth.ScopeSend, "poll_vote": oauth.ScopeSend,
		"mark_read": oauth.ScopeManage, "mark_played": oauth.ScopeManage,
		"star": oauth.ScopeManage, "unstar": oauth.ScopeManage, "pin": oauth.ScopeManage, "unpin": oauth.ScopeManage,
		"revoke": oauth.ScopeDelete, "delete": oauth.ScopeDelete,
	},
	"whatsapp_chat": {
		"list_chats": oauth.ScopeRead, "list_contacts": oauth.ScopeRead, "get_messages": oauth.ScopeRead,
		"archive": oauth.ScopeManage, "pin": oauth.ScopeManage, "read": oauth.ScopeManage, "mute": oauth.ScopeManage,
		"set_disappearing": oauth.ScopeManage, "request_history": oauth.ScopeManage,
		"list_labels": oauth.ScopeRead, "create_label": oauth.ScopeManage, "update_label": oauth.ScopeManage,
		"delete_label": oauth.ScopeDelete, "label_chat": oauth.ScopeManage,
		"delete": oauth.ScopeDeleteChat,
	},
	"whatsapp_group": {
		"info_from_link": oauth.ScopeRead, "info": oauth.ScopeRead, "participants": oauth.ScopeRead, "join_requests": oauth.ScopeRead,
		"create": oauth.ScopeManage, "join_with_link": oauth.ScopeManage, "add_participants": oauth.ScopeManage,
		"promote": oauth.ScopeManage, "demote": oauth.ScopeManage, "invite_link": oauth.ScopeManage,
		"set_name": oauth.ScopeManage, "set_topic": oauth.ScopeManage, "set_settings": oauth.ScopeManage,
		"set_photo": oauth.ScopeManage, "remove_photo": oauth.ScopeManage, "manage_join_requests": oauth.ScopeManage,
		"leave": oauth.ScopeDelete, "remove_participants": oauth.ScopeDelete,
	},
	"whatsapp_app": {
		"status":   oauth.ScopeRead,
		"login_qr": oauth.ScopeSession, "login_code": oauth.ScopeSession, "logout": oauth.ScopeSession, "reconnect": oauth.ScopeSession,
	},
	"whatsapp_newsletter": {
		"info": oauth.ScopeRead, "directory": oauth.ScopeRead, "messages": oauth.ScopeRead,
		"message_updates": oauth.ScopeRead, "live_updates_list": oauth.ScopeRead,
		"follow": oauth.ScopeManage, "unfollow": oauth.ScopeManage, "create": oauth.ScopeManage,
		"mute": oauth.ScopeManage, "unmute": oauth.ScopeManage,
		"live_updates_subscribe": oauth.ScopeManage, "live_updates_unsubscribe": oauth.ScopeManage,
	},
	"whatsapp_user": {
		"info": oauth.ScopeRead, "check": oauth.ScopeRead, "lid": oauth.ScopeRead, "business_profile": oauth.ScopeRead, "avatar": oauth.ScopeRead,
		"my_privacy": oauth.ScopeRead, "my_groups": oauth.ScopeRead, "my_newsletters": oauth.ScopeRead, "my_contacts_detailed": oauth.ScopeRead,
		"subscribe_presence": oauth.ScopeManage, "set_push_name": oauth.ScopeManage, "set_about": oauth.ScopeManage,
		"remove_avatar": oauth.ScopeManage, "set_privacy": oauth.ScopePrivacy,
	},
}

// requiredScope fails closed: an unmapped tool or action needs a scope no grant has.
func requiredScope(tool, action string) string {
	actions := toolScopes[tool]
	if scope, ok := actions[""]; ok {
		return scope
	}
	if scope, ok := actions[action]; ok {
		return scope
	}
	return "unmapped:" + tool + "/" + action
}

// scopeToolFilter hides tools the token cannot use for any action and marks
// the ones it can only read with as read-only.
// shortcut: a visible tool still lists every action in its schema; the
// middleware rejects the ungranted ones. Narrow the enum if clients need it.
func scopeToolFilter(ctx context.Context, tools []mcpg.Tool) []mcpg.Tool {
	grant, ok := oauth.MCPGrant(ctx)
	if !ok {
		return tools
	}
	visible := tools[:0:0]
	for _, tool := range tools {
		granted, readOnly := false, true
		for _, scope := range toolScopes[tool.Name] {
			if grant.Allows(scope) {
				granted = true
				readOnly = readOnly && scope == oauth.ScopeRead
			}
		}
		if !granted {
			continue
		}
		if readOnly {
			tool.Annotations.ReadOnlyHint = mcpg.ToBoolPtr(true)
			tool.Annotations.DestructiveHint = mcpg.ToBoolPtr(false)
		}
		visible = append(visible, tool)
	}
	return visible
}

// argumentScope is a second scope an argument needs: a private group invite
// is a message, so a manage-only token cannot send one.
func argumentScope(request mcpg.CallToolRequest) string {
	if request.Params.Name == "whatsapp_group" && request.GetString("action", "") == "add_participants" && request.GetBool("send_invite", false) {
		return oauth.ScopeSend
	}
	return ""
}

// scopeMiddleware rejects a call whose action needs a scope the token lacks.
func scopeMiddleware(next server.ToolHandlerFunc) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
		if grant, ok := oauth.MCPGrant(ctx); ok {
			action := request.GetString("action", "")
			_, keyed := deviceapi.Grant(ctx)
			extra := argumentScope(request)
			if keyed && request.Params.Name == "whatsapp_send" &&
				(request.GetString("type", "") == "forward" || request.GetString("reply_message_id", "") != "") {
				extra = oauth.ScopeRead
			}
			for _, scope := range []string{requiredScope(request.Params.Name, action), extra} {
				if scope != "" && !grant.Allows(scope) {
					if keyed {
						return mcpg.NewToolResultError(deviceapi.ErrAccessDenied.Error()), nil
					}
					return mcpg.NewToolResultError(fmt.Sprintf(
						"insufficient scope: %s %s requires %s; re-authorize this client with that permission",
						request.Params.Name, action, scope)), nil
				}
			}
		}
		return next(ctx, request)
	}
}
