package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type contactLister interface {
	MyListContacts(context.Context, pagination.Request) (domainUser.MyListContactsResponse, error)
}

type ChatHandler struct {
	chatService domainChat.IChatUsecase
	userService contactLister
	resolver    deviceResolver
}

func InitMcpChat(chatService domainChat.IChatUsecase, userService contactLister, resolver deviceResolver) *ChatHandler {
	return &ChatHandler{chatService: chatService, userService: userService, resolver: resolver}
}

func (h *ChatHandler) AddChatTools(mcpServer *server.MCPServer) {
	tool := mcpg.NewTool("whatsapp_chat",
		mcpg.WithDescription("Query and manage WhatsApp chats and contacts: list_chats, list_contacts, get_messages (chat history with filters), archive/unarchive, delete (remove this account’s chat and local history), pin/unpin, read (mark the chat as read or unread, without read receipts), mute/unmute, set_disappearing (disappearing-message timer), request_history (ask the phone to sync older messages of a chat), or manage labels: list_labels, create_label, update_label, delete_label and label_chat (add or remove a label on a chat)."),
		mcpg.WithTitleAnnotation("Chat Management"),
		mcpg.WithReadOnlyHintAnnotation(false),
		mcpg.WithDestructiveHintAnnotation(true),
		mcpg.WithIdempotentHintAnnotation(false),
		mcpg.WithRawInputSchema(json.RawMessage(chatSchema)),
	)
	mcpServer.AddTool(tool, h.handleChat)
}

func (h *ChatHandler) handleChat(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
	ctx, _, err := resolveDeviceContext(ctx, request, h.resolver)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	action, err := request.RequireString("action")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}
	// Same as whatsapp_message/whatsapp_group: a bare number gets @s.whatsapp.net, a bare ID over 15 digits gets @g.us.
	chatJID := request.GetString("chat_jid", "")
	utils.SanitizePhone(&chatJID)

	switch action {
	case "list_chats":
		req := domainChat.ListChatsRequest{
			Limit:         request.GetInt("limit", 0),
			Offset:        request.GetInt("offset", 0),
			Search:        request.GetString("search", ""),
			HasMedia:      request.GetBool("has_media", false),
			LabelID:       request.GetString("label_id", ""),
			IncludeLabels: true,
		}
		if archived, ok := request.GetArguments()["archived"].(bool); ok {
			req.Archived = &archived
		}
		resp, err := h.chatService.ListChats(ctx, req)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "list_contacts":
		resp, err := h.userService.MyListContacts(ctx, pagination.Request{
			Limit:  request.GetInt("limit", 0),
			Offset: request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "get_messages":
		var startTimePtr, endTimePtr *string
		if v := strings.TrimSpace(request.GetString("start_time", "")); v != "" {
			startTimePtr = &v
		}
		if v := strings.TrimSpace(request.GetString("end_time", "")); v != "" {
			endTimePtr = &v
		}
		var isFromMePtr *bool
		if args := request.GetArguments(); args != nil {
			if _, ok := args["is_from_me"]; ok {
				v := request.GetBool("is_from_me", false)
				isFromMePtr = &v
			}
		}
		req := domainChat.GetChatMessagesRequest{
			ChatJID:       chatJID,
			Limit:         request.GetInt("limit", 0),
			Offset:        request.GetInt("offset", 0),
			StartTime:     startTimePtr,
			EndTime:       endTimePtr,
			MediaOnly:     request.GetBool("media_only", false),
			IsFromMe:      isFromMePtr,
			IncludeLabels: true,
			Search:        request.GetString("search", ""),
		}
		resp, err := h.chatService.GetChatMessages(ctx, req)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "delete":
		if err := h.chatService.DeleteChat(ctx, domainChat.DeleteChatRequest{ChatJID: chatJID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText("Chat deleted"), nil
	case "archive":
		req := domainChat.ArchiveChatRequest{
			ChatJID:  chatJID,
			Archived: request.GetBool("archived", false),
		}
		resp, err := h.chatService.ArchiveChat(ctx, req)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, resp.Message), nil
	case "pin":
		resp, err := h.chatService.PinChat(ctx, domainChat.PinChatRequest{
			ChatJID: chatJID,
			Pinned:  request.GetBool("pinned", false),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, resp.Message), nil
	case "read":
		var read *bool
		if args := request.GetArguments(); args != nil {
			if _, ok := args["read"]; ok {
				v := request.GetBool("read", false)
				read = &v
			}
		}
		resp, err := h.chatService.MarkChatAsRead(ctx, domainChat.MarkChatAsReadRequest{
			ChatJID: chatJID,
			Read:    read,
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, resp.Message), nil
	case "mute":
		// JSON binding matches keys case-insensitively, unlike the tool schema.
		for key, value := range request.GetArguments() {
			switch {
			case strings.EqualFold(key, "muted") && key != "muted",
				strings.EqualFold(key, "duration_seconds") && key != "duration_seconds":
				return mcpg.NewToolResultError("use lowercase muted and duration_seconds"), nil
			case key == "duration_seconds" && value == nil:
				return mcpg.NewToolResultError("duration_seconds cannot be null"), nil
			}
		}
		var req domainChat.MuteChatRequest
		if err := request.BindArguments(&req); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		req.ChatJID = chatJID
		resp, err := h.chatService.MuteChat(ctx, req)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, resp.Message), nil
	case "set_disappearing":
		// Check the range before converting: 4294967296 would wrap to 0 and silently disable the timer.
		timer := request.GetInt("timer_seconds", 0)
		if timer < 0 || int64(timer) > math.MaxUint32 {
			return mcpg.NewToolResultError("timer_seconds must be one of: 0 (off), 86400 (24h), 604800 (7d), 7776000 (90d)"), nil
		}
		resp, err := h.chatService.SetDisappearingTimer(ctx, domainChat.SetDisappearingTimerRequest{
			ChatJID:      chatJID,
			TimerSeconds: uint32(timer),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, resp.Message), nil
	case "request_history":
		resp, err := h.chatService.RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{
			ChatJID: chatJID,
			Count:   request.GetInt("count", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, "History sync requested successfully"), nil
	case "list_labels":
		resp, err := h.chatService.ListLabels(ctx, pagination.Request{
			Limit:  request.GetInt("limit", 0),
			Offset: request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "create_label":
		resp, err := h.chatService.CreateLabel(ctx, domainChat.CreateLabelRequest{
			Name:  request.GetString("name", ""),
			Color: request.GetInt("color", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, "Label created"), nil
	case "update_label":
		req := domainChat.UpdateLabelRequest{LabelID: request.GetString("label_id", "")}
		args := request.GetArguments()
		if _, ok := args["name"]; ok {
			name := request.GetString("name", "")
			req.Name = &name
		}
		if _, ok := args["color"]; ok {
			color := request.GetInt("color", 0)
			req.Color = &color
		}
		resp, err := h.chatService.UpdateLabel(ctx, req)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, "Label updated"), nil
	case "delete_label":
		if err := h.chatService.DeleteLabel(ctx, domainChat.DeleteLabelRequest{LabelID: request.GetString("label_id", "")}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText("Label deleted"), nil
	case "label_chat":
		var labeled *bool
		if _, ok := request.GetArguments()["labeled"]; ok {
			v := request.GetBool("labeled", false)
			labeled = &v
		}
		resp, err := h.chatService.LabelChat(ctx, domainChat.LabelChatRequest{
			ChatJID: chatJID,
			LabelID: request.GetString("label_id", ""),
			Labeled: labeled,
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	default:
		return mcpg.NewToolResultError(fmt.Sprintf("unknown chat action: %s", action)), nil
	}
}
