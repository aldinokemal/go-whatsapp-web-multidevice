package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// whatsapp_chat lists basic contacts. Avatar uploads and blocklist changes are REST only.
type userToolService interface {
	domainUser.IUserInfo
	domainUser.IUserPrivacy
	Avatar(context.Context, domainUser.AvatarRequest) (domainUser.AvatarResponse, error)
	ChangeAbout(context.Context, domainUser.ChangeAboutRequest) error
	RemoveAvatar(context.Context) error
	ChangePushName(context.Context, domainUser.ChangePushNameRequest) error
	MyListGroups(context.Context, domainUser.MyListGroupsRequest) (domainUser.MyListGroupsResponse, error)
	MyListNewsletter(context.Context, pagination.Request) (domainUser.MyListNewsletterResponse, error)
	MyListContactsDetailed(context.Context, pagination.Request) (domainUser.MyListContactsDetailedResponse, error)
}

type UserHandler struct {
	userService userToolService
	resolver    deviceResolver
}

func InitMcpUser(userService userToolService, resolver deviceResolver) *UserHandler {
	return &UserHandler{userService: userService, resolver: resolver}
}

func (h *UserHandler) AddUserTools(mcpServer *server.MCPServer) {
	tool := mcpg.NewTool("whatsapp_user",
		mcpg.WithDescription("Look up WhatsApp users and this account: info, check (is the number on WhatsApp), lid (a contact's LID and phone JID), business_profile, avatar, subscribe_presence, set_about (update profile About), set_push_name (change this account's display name), remove_avatar (delete this account's profile photo), my_privacy, set_privacy (change one privacy setting), my_groups (group summaries with optional participants), my_newsletters, my_contacts_detailed."),
		mcpg.WithTitleAnnotation("User and Account"),
		mcpg.WithReadOnlyHintAnnotation(false),
		mcpg.WithDestructiveHintAnnotation(true),
		mcpg.WithIdempotentHintAnnotation(true),
		mcpg.WithRawInputSchema(json.RawMessage(userSchema)),
	)
	mcpServer.AddTool(tool, h.handleUser)
}

func (h *UserHandler) handleUser(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
	ctx, _, err := resolveDeviceContext(ctx, request, h.resolver)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	action, err := request.RequireString("action")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	phone := strings.TrimSpace(request.GetString("phone", ""))
	// As in REST, pass check its original number; other actions infer a user/group suffix.
	if action != "check" {
		utils.SanitizePhone(&phone)
	}

	var resp any
	switch action {
	case "info":
		resp, err = h.userService.Info(ctx, domainUser.InfoRequest{Phone: phone})
	case "check":
		resp, err = h.userService.IsOnWhatsApp(ctx, domainUser.CheckRequest{Phone: phone})
	case "lid":
		resp, err = h.userService.LID(ctx, domainUser.LIDRequest{Phone: phone})
	case "business_profile":
		resp, err = h.userService.BusinessProfile(ctx, domainUser.BusinessProfileRequest{Phone: phone})
	case "avatar":
		resp, err = h.userService.Avatar(ctx, domainUser.AvatarRequest{
			Phone:       phone,
			IsPreview:   request.GetBool("is_preview", false),
			IsCommunity: request.GetBool("is_community", false),
		})
	case "subscribe_presence":
		resp, err = h.userService.SubscribePresence(ctx, domainUser.SubscribePresenceRequest{Phone: phone})
	case "set_about":
		if err := h.userService.ChangeAbout(ctx, domainUser.ChangeAboutRequest{About: request.GetString("about", "")}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText("Profile About updated"), nil
	case "remove_avatar":
		if err := h.userService.RemoveAvatar(ctx); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText("Profile photo removed"), nil
	case "set_push_name":
		pushName := request.GetString("push_name", "")
		if err := h.userService.ChangePushName(ctx, domainUser.ChangePushNameRequest{PushName: pushName}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Push name changed to %q", pushName)), nil
	case "my_privacy":
		resp, err = h.userService.MyPrivacySetting(ctx)
	case "set_privacy":
		resp, err = h.userService.ChangePrivacySetting(ctx, domainUser.ChangePrivacySettingRequest{
			Setting: request.GetString("setting", ""),
			Value:   request.GetString("value", ""),
		})
	case "my_groups":
		resp, err = h.userService.MyListGroups(ctx, domainUser.MyListGroupsRequest{
			Search:       request.GetString("search", ""),
			Participants: request.GetBool("participants", false),
			Limit:        request.GetInt("limit", 0),
			Offset:       request.GetInt("offset", 0),
		})
	case "my_newsletters":
		resp, err = h.userService.MyListNewsletter(ctx, pagination.Request{
			Limit:  request.GetInt("limit", 0),
			Offset: request.GetInt("offset", 0),
		})
	case "my_contacts_detailed":
		resp, err = h.userService.MyListContactsDetailed(ctx, pagination.Request{
			Limit:  request.GetInt("limit", 0),
			Offset: request.GetInt("offset", 0),
		})
	default:
		return mcpg.NewToolResultError(fmt.Sprintf("unknown user action: %s", action)), nil
	}
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	return mcpg.NewToolResultStructuredOnly(resp), nil
}
