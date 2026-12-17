package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.mau.fi/whatsmeow"
)

type GroupHandler struct {
	groupService domainGroup.IGroupUsecase
	resolver     deviceResolver
}

func InitMcpGroup(groupService domainGroup.IGroupUsecase, resolver deviceResolver) *GroupHandler {
	return &GroupHandler{groupService: groupService, resolver: resolver}
}

func (h *GroupHandler) AddGroupTools(mcpServer *server.MCPServer) {
	tool := mcpg.NewTool("whatsapp_group",
		mcpg.WithDescription("Manage WhatsApp groups: create, join_with_link, info_from_link (preview without joining), leave, info, participants (paged roster), add/remove/promote/demote participants, invite_link, set_name, set_topic, set_settings (announce, locked, member_add_mode, join_approval), set_photo (from URL), remove_photo, join_requests (paged), manage_join_requests, sub_groups (a community's groups, paged), link_group, unlink_group. create with is_community creates a community; with community_id it creates a group inside one. add_participants with send_invite privately invites people whose privacy settings refuse the add."),
		mcpg.WithTitleAnnotation("Group Management"),
		mcpg.WithReadOnlyHintAnnotation(false),
		mcpg.WithDestructiveHintAnnotation(true),
		mcpg.WithIdempotentHintAnnotation(false),
		mcpg.WithRawInputSchema(json.RawMessage(groupSchema)),
	)
	mcpServer.AddTool(tool, h.handleGroup)
}

func (h *GroupHandler) handleGroup(ctx context.Context, request mcpg.CallToolRequest) (*mcpg.CallToolResult, error) {
	ctx, _, err := resolveDeviceContext(ctx, request, h.resolver)
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	action, err := request.RequireString("action")
	if err != nil {
		return mcpg.NewToolResultError(err.Error()), nil
	}

	groupID := strings.TrimSpace(request.GetString("group_id", ""))
	utils.SanitizePhone(&groupID)
	communityID := strings.TrimSpace(request.GetString("community_id", ""))
	utils.SanitizePhone(&communityID)
	participants := trimAll(request.GetStringSlice("participants", nil))

	switch action {
	case "create":
		title := strings.TrimSpace(request.GetString("title", ""))
		newGroupID, err := h.groupService.CreateGroup(ctx, domainGroup.CreateGroupRequest{
			Title: title, Participants: participants,
			IsCommunity: request.GetBool("is_community", false), CommunityID: communityID,
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		structured := map[string]any{"group_id": newGroupID, "title": title, "members": len(participants)}
		return mcpg.NewToolResultStructured(structured, fmt.Sprintf("Created group %s with %d members", newGroupID, len(participants))), nil
	case "join_with_link":
		link := strings.TrimSpace(request.GetString("invite_link", ""))
		joinedID, err := h.groupService.JoinGroupWithLink(ctx, domainGroup.JoinGroupWithLinkRequest{Link: link})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		structured := map[string]any{"group_id": joinedID, "invite_link": link}
		return mcpg.NewToolResultStructured(structured, fmt.Sprintf("Joined group %s", joinedID)), nil
	case "info_from_link":
		resp, err := h.groupService.GetGroupInfoFromLink(ctx, domainGroup.GetGroupInfoFromLinkRequest{
			Link: strings.TrimSpace(request.GetString("invite_link", "")),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "leave":
		if err := h.groupService.LeaveGroup(ctx, domainGroup.LeaveGroupRequest{GroupID: groupID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Left group %s", groupID)), nil
	case "info":
		resp, err := h.groupService.GroupInfo(ctx, domainGroup.GroupInfoRequest{GroupID: groupID})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "participants":
		resp, err := h.groupService.GetGroupParticipants(ctx, domainGroup.GetGroupParticipantsRequest{
			GroupID: groupID,
			Limit:   request.GetInt("limit", 0),
			Offset:  request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "add_participants", "remove_participants", "promote", "demote":
		change := map[string]whatsmeow.ParticipantChange{
			"add_participants":    whatsmeow.ParticipantChangeAdd,
			"remove_participants": whatsmeow.ParticipantChangeRemove,
			"promote":             whatsmeow.ParticipantChangePromote,
			"demote":              whatsmeow.ParticipantChangeDemote,
		}[action]
		result, err := h.groupService.ManageParticipant(ctx, domainGroup.ParticipantRequest{
			GroupID: groupID, Participants: participants, Action: change,
			SendInvite: request.GetBool("send_invite", false), InviteCaption: request.GetString("invite_caption", ""),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(result, fmt.Sprintf("Applied %s to %d participants in %s", action, len(participants), groupID)), nil
	case "invite_link":
		resp, err := h.groupService.GetGroupInviteLink(ctx, domainGroup.GetGroupInviteLinkRequest{
			GroupID: groupID, Reset: request.GetBool("reset", false),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(resp, fmt.Sprintf("Invite link for %s: %s", groupID, resp.InviteLink)), nil
	case "set_name":
		name := strings.TrimSpace(request.GetString("name", ""))
		if err := h.groupService.SetGroupName(ctx, domainGroup.SetGroupNameRequest{GroupID: groupID, Name: name}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Updated group %s name to %s", groupID, name)), nil
	case "set_topic":
		topic := strings.TrimSpace(request.GetString("topic", ""))
		if err := h.groupService.SetGroupTopic(ctx, domainGroup.SetGroupTopicRequest{GroupID: groupID, Topic: topic}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Updated group %s topic", groupID)), nil
	case "set_settings":
		args := request.GetArguments()
		var applied []string
		// Each setting is a separate WhatsApp request. Preserve the order
		// and let callers know which changes succeeded before a failure.
		for _, field := range []string{"announce", "locked", "member_add_mode", "join_approval"} {
			if _, ok := args[field]; !ok {
				continue
			}
			switch field {
			case "announce":
				err = h.groupService.SetGroupAnnounce(ctx, domainGroup.SetGroupAnnounceRequest{
					GroupID: groupID, Announce: request.GetBool(field, false),
				})
			case "locked":
				err = h.groupService.SetGroupLocked(ctx, domainGroup.SetGroupLockedRequest{
					GroupID: groupID, Locked: request.GetBool(field, false),
				})
			case "member_add_mode":
				err = h.groupService.SetGroupMemberAddMode(ctx, domainGroup.SetGroupMemberAddModeRequest{
					GroupID: groupID, MemberAddMode: request.GetString(field, ""),
				})
			case "join_approval":
				required, ok := args[field].(bool)
				if !ok {
					return mcpg.NewToolResultError("join_approval must be a boolean"), nil
				}
				err = h.groupService.SetGroupJoinApproval(ctx, domainGroup.SetGroupJoinApprovalRequest{
					GroupID: groupID, JoinApproval: &required,
				})
			}
			if err != nil {
				detail := fmt.Sprintf("Could not update %s: %v", field, err)
				if len(applied) > 0 {
					detail += ". Already updated " + strings.Join(applied, ", ")
				}
				return mcpg.NewToolResultError(detail), nil
			}
			applied = append(applied, field)
		}
		if len(applied) == 0 {
			return mcpg.NewToolResultError("set_settings requires announce, locked, member_add_mode or join_approval"), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf("Updated %s for group %s", strings.Join(applied, "+"), groupID)), nil
	case "set_photo", "remove_photo":
		photoReq := domainGroup.SetGroupPhotoRequest{GroupID: groupID}
		message := "Removed group photo"
		if action == "set_photo" {
			// An empty URL would reach the usecase as a removal.
			photoReq.PhotoURL = strings.TrimSpace(request.GetString("photo_url", ""))
			if photoReq.PhotoURL == "" {
				return mcpg.NewToolResultError("set_photo requires photo_url; use remove_photo to remove the photo"), nil
			}
			message = "Updated group photo"
		}
		pictureID, err := h.groupService.SetGroupPhoto(ctx, photoReq)
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		resp := domainGroup.SetGroupPhotoResponse{PictureID: pictureID, Message: message}
		return mcpg.NewToolResultStructured(resp, fmt.Sprintf("%s for %s", message, groupID)), nil
	case "join_requests":
		resp, err := h.groupService.GetGroupRequestParticipants(ctx, domainGroup.GetGroupRequestParticipantsRequest{
			GroupID: groupID,
			Limit:   request.GetInt("limit", 0),
			Offset:  request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "manage_join_requests":
		change, err := parseParticipantRequestChange(request.GetString("request_action", ""))
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		result, err := h.groupService.ManageGroupRequestParticipants(ctx, domainGroup.GroupRequestParticipantsRequest{
			GroupID: groupID, Participants: participants, Action: change,
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructured(result, fmt.Sprintf("Applied %s to %d pending requests for %s", request.GetString("request_action", ""), len(participants), groupID)), nil
	case "sub_groups":
		resp, err := h.groupService.GetCommunitySubGroups(ctx, domainGroup.GetCommunitySubGroupsRequest{
			CommunityID: communityID,
			Limit:       request.GetInt("limit", 0),
			Offset:      request.GetInt("offset", 0),
		})
		if err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultStructuredOnly(resp), nil
	case "link_group", "unlink_group":
		link, message := h.groupService.LinkGroup, "Linked group %s to community %s"
		if action == "unlink_group" {
			link, message = h.groupService.UnlinkGroup, "Unlinked group %s from community %s"
		}
		if err := link(ctx, domainGroup.CommunityGroupRequest{CommunityID: communityID, GroupID: groupID}); err != nil {
			return mcpg.NewToolResultError(err.Error()), nil
		}
		return mcpg.NewToolResultText(fmt.Sprintf(message, groupID, communityID)), nil
	default:
		return mcpg.NewToolResultError(fmt.Sprintf("unknown group action: %s", action)), nil
	}
}

func parseParticipantRequestChange(action string) (whatsmeow.ParticipantRequestChange, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "approve":
		return whatsmeow.ParticipantChangeApprove, nil
	case "reject":
		return whatsmeow.ParticipantChangeReject, nil
	default:
		return whatsmeow.ParticipantRequestChange(""), fmt.Errorf("invalid join request action: %s", action)
	}
}

func trimAll(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = strings.TrimSpace(item)
	}
	return out
}
