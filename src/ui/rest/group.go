package rest

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/sirupsen/logrus"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"go.mau.fi/whatsmeow"
)

type Group struct {
	Service domainGroup.IGroupUsecase
}

func InitRestGroup(app fiber.Router, service domainGroup.IGroupUsecase) Group {
	rest := Group{Service: service}
	app.Post("/group", rest.CreateGroup)
	app.Post("/group/join-with-link", rest.JoinGroupWithLink)
	app.Get("/group/info-from-link", rest.GetGroupInfoFromLink)
	app.Get("/group/info", rest.GroupInfo)
	app.Post("/group/leave", rest.LeaveGroup)
	app.Get("/group/participants", rest.ListParticipants)
	app.Get("/group/participants/export", rest.ExportParticipants)
	app.Post("/group/participants", rest.AddParticipants)
	app.Post("/group/participants/remove", rest.DeleteParticipants)
	app.Post("/group/participants/promote", rest.PromoteParticipants)
	app.Post("/group/participants/demote", rest.DemoteParticipants)
	app.Get("/group/participant-requests", rest.ListParticipantRequests)
	app.Post("/group/participant-requests/approve", rest.ApproveParticipantRequests)
	app.Post("/group/participant-requests/reject", rest.RejectParticipantRequests)
	app.Post("/group/photo", rest.SetGroupPhoto)
	app.Post("/group/name", rest.SetGroupName)
	app.Post("/group/locked", rest.SetGroupLocked)
	app.Post("/group/member-add-mode", rest.SetGroupMemberAddMode)
	app.Post("/group/join-approval", rest.SetGroupJoinApproval)
	app.Post("/group/announce", rest.SetGroupAnnounce)
	app.Post("/group/topic", rest.SetGroupTopic)
	app.Get("/group/invite-link", rest.GetGroupInviteLink)
	app.Get("/group/community/sub-groups", rest.ListCommunitySubGroups)
	app.Post("/group/community/link", rest.LinkCommunityGroup)
	app.Post("/group/community/unlink", rest.UnlinkCommunityGroup)
	return rest
}

func (controller *Group) JoinGroupWithLink(c fiber.Ctx) error {
	var request domainGroup.JoinGroupWithLinkRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.JoinGroupWithLink(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success joined group",
		Results: map[string]string{
			"group_id": response,
		},
	})
}

func (controller *Group) GetGroupInfoFromLink(c fiber.Ctx) error {
	var request domainGroup.GetGroupInfoFromLinkRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	response, err := controller.Service.GetGroupInfoFromLink(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get group info from link",
		Results: response,
	})
}

func (controller *Group) LeaveGroup(c fiber.Ctx) error {
	var request domainGroup.LeaveGroupRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	err = controller.Service.LeaveGroup(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success leave group",
	})
}

func (controller *Group) CreateGroup(c fiber.Ctx) error {
	var request domainGroup.CreateGroupRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	utils.SanitizePhone(&request.CommunityID)

	groupID, err := controller.Service.CreateGroup(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: fmt.Sprintf("Success created group with id %s", groupID),
		Results: map[string]string{
			"group_id": groupID,
		},
	})
}

func (controller *Group) ListParticipants(c fiber.Ctx) error {
	groupID := strings.TrimSpace(c.Query("group_id"))
	if groupID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "INVALID_GROUP_ID",
			Message: "Group ID cannot be empty",
		})
	}
	utils.SanitizePhone(&groupID)

	request := domainGroup.GetGroupParticipantsRequest{
		GroupID: groupID,
		Limit:   queryInt(c, "limit"),
		Offset:  queryInt(c, "offset"),
	}
	result, err := controller.Service.GetGroupParticipants(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success getting group participants",
		Results: result,
	})
}

func (controller *Group) ExportParticipants(c fiber.Ctx) error {
	groupID := strings.TrimSpace(c.Query("group_id"))
	if groupID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "INVALID_GROUP_ID",
			Message: "Group ID cannot be empty",
		})
	}
	utils.SanitizePhone(&groupID)

	result, err := controller.Service.ExportGroupParticipants(c.Context(), groupID)
	utils.PanicIfNeeded(err)

	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)

	utils.PanicIfNeeded(writer.Write([]string{"participant_jid", "phone_number", "lid", "display_name", "role"}))

	for _, participant := range result.Participants {
		role := "member"
		if participant.IsSuperAdmin {
			role = "super_admin"
		} else if participant.IsAdmin {
			role = "admin"
		}

		record := []string{
			spreadsheetSafeCell(participant.JID),
			spreadsheetSafeCell(participant.PhoneNumber),
			spreadsheetSafeCell(participant.LID),
			spreadsheetSafeCell(participant.DisplayName),
			spreadsheetSafeCell(role),
		}

		utils.PanicIfNeeded(writer.Write(record))
	}

	writer.Flush()
	utils.PanicIfNeeded(writer.Error())

	fileName := fmt.Sprintf("group-%s-participants.csv", strings.ReplaceAll(result.GroupID, "@", "_"))

	c.Type("text/csv; charset=utf-8")
	c.Attachment(fileName)

	return c.Send(buffer.Bytes())
}

// spreadsheetSafeCell prefixes cells that spreadsheet applications would
// treat as formulas, including the full-width ＝ ＋ － ＠ that some locales
// accept. Leading ASCII space, tab, CR, and LF are skipped when deciding, and
// the original cell is prefixed so the apostrophe is the first character a
// spreadsheet sees. A spreadsheet that splits on ';' or tabs, or a parser
// that ignores CSV quoting, starts another cell after a separator or line
// break, so a formula prefix there gets an apostrophe after the separator.
func spreadsheetSafeCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	safe := formulaAfterSeparator.ReplaceAllString(value, "${1}'${2}${3}")
	first, _ := utf8.DecodeRuneInString(trimmed)
	switch first {
	case '=', '+', '-', '@', '\uFF1D', '\uFF0B', '\uFF0D', '\uFF20':
		return "'" + safe
	default:
		return safe
	}
}

// formulaAfterSeparator matches a separator or line break, optional spaces,
// and a formula prefix that would start the next cell.
var formulaAfterSeparator = regexp.MustCompile(`([;,\t\r\n])( *)([=+\-@\x{FF1D}\x{FF0B}\x{FF0D}\x{FF20}])`)

func (controller *Group) AddParticipants(c fiber.Ctx) error {
	return controller.manageParticipants(c, whatsmeow.ParticipantChangeAdd, "Success add participants")
}

func (controller *Group) DeleteParticipants(c fiber.Ctx) error {
	return controller.manageParticipants(c, whatsmeow.ParticipantChangeRemove, "Success delete participants")
}

func (controller *Group) PromoteParticipants(c fiber.Ctx) error {
	return controller.manageParticipants(c, whatsmeow.ParticipantChangePromote, "Success promote participants")
}

func (controller *Group) DemoteParticipants(c fiber.Ctx) error {
	return controller.manageParticipants(c, whatsmeow.ParticipantChangeDemote, "Success demote participants")
}

func (controller *Group) ListParticipantRequests(c fiber.Ctx) error {
	groupID := strings.TrimSpace(c.Query("group_id"))
	if groupID == "" {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  400,
			Code:    "INVALID_GROUP_ID",
			Message: "Group ID cannot be empty",
		})
	}
	utils.SanitizePhone(&groupID)

	request := domainGroup.GetGroupRequestParticipantsRequest{
		GroupID: groupID,
		Limit:   queryInt(c, "limit"),
		Offset:  queryInt(c, "offset"),
	}
	result, err := controller.Service.GetGroupRequestParticipants(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success getting list requested participants",
		Results: result,
	})
}

func (controller *Group) ApproveParticipantRequests(c fiber.Ctx) error {
	return controller.handleRequestedParticipants(c, whatsmeow.ParticipantChangeApprove, "Success approve requested participants")
}

func (controller *Group) RejectParticipantRequests(c fiber.Ctx) error {
	return controller.handleRequestedParticipants(c, whatsmeow.ParticipantChangeReject, "Success reject requested participants")
}

// Generalized participant management handler
func (controller *Group) manageParticipants(c fiber.Ctx, action whatsmeow.ParticipantChange, successMsg string) error {
	var request domainGroup.ParticipantRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	utils.SanitizePhone(&request.GroupID)
	request.Action = action
	result, err := controller.Service.ManageParticipant(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: successMsg,
		Results: result,
	})
}

// Generalized requested participants handler
func (controller *Group) handleRequestedParticipants(c fiber.Ctx, action whatsmeow.ParticipantRequestChange, successMsg string) error {
	var request domainGroup.GroupRequestParticipantsRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)
	utils.SanitizePhone(&request.GroupID)
	request.Action = action
	result, err := controller.Service.ManageGroupRequestParticipants(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: successMsg,
		Results: result,
	})
}

func (controller *Group) SetGroupPhoto(c fiber.Ctx) error {
	var request domainGroup.SetGroupPhotoRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	file, err := c.FormFile("photo")
	if err == nil {
		logrus.Printf("INFO: Received group photo - Filename: %s, Size: %d bytes, ContentType: %s",
			file.Filename, file.Size, file.Header.Get("Content-Type"))

		// Basic validation only - processing will be done in usecase
		if err := utils.ValidateGroupPhotoFormat(file); err != nil {
			logrus.Printf("ERROR: Group photo validation failed - %v", err)
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
				Status:  400,
				Code:    "INVALID_IMAGE_FORMAT",
				Message: fmt.Sprintf("Image validation failed: %v", err),
			})
		}

		request.Photo = file
	} else {
		logrus.Printf("DEBUG: No photo file provided - Error: %v", err)
	}

	pictureID, err := controller.Service.SetGroupPhoto(c.Context(), request)
	if err != nil {
		logrus.Printf("ERROR: WhatsApp service failed to set group photo - %v", err)
	}
	utils.PanicIfNeeded(err)

	message := "Success update group photo"
	if request.Photo == nil {
		message = "Success remove group photo"
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: message,
		Results: domainGroup.SetGroupPhotoResponse{
			PictureID: pictureID,
			Message:   message,
		},
	})
}

func (controller *Group) SetGroupName(c fiber.Ctx) error {
	var request domainGroup.SetGroupNameRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	err = controller.Service.SetGroupName(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: fmt.Sprintf("Success update group name to '%s'", request.Name),
	})
}

func (controller *Group) SetGroupLocked(c fiber.Ctx) error {
	var request domainGroup.SetGroupLockedRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	err = controller.Service.SetGroupLocked(c.Context(), request)
	utils.PanicIfNeeded(err)

	message := "Success set group as unlocked"
	if request.Locked {
		message = "Success set group as locked"
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: message,
	})
}

func (controller *Group) SetGroupAnnounce(c fiber.Ctx) error {
	var request domainGroup.SetGroupAnnounceRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	err = controller.Service.SetGroupAnnounce(c.Context(), request)
	utils.PanicIfNeeded(err)

	message := "Success disable announce mode"
	if request.Announce {
		message = "Success enable announce mode"
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: message,
	})
}

func (controller *Group) SetGroupTopic(c fiber.Ctx) error {
	var request domainGroup.SetGroupTopicRequest
	err := c.Bind().Body(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	err = controller.Service.SetGroupTopic(c.Context(), request)
	utils.PanicIfNeeded(err)

	message := "Success update group topic"
	if request.Topic == "" {
		message = "Success remove group topic"
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: message,
	})
}

// GroupInfo handles the /group/info endpoint to fetch group information
func (controller *Group) GroupInfo(c fiber.Ctx) error {
	var request domainGroup.GroupInfoRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	response, err := controller.Service.GroupInfo(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get group info",
		Results: response,
	})
}

func (controller *Group) GetGroupInviteLink(c fiber.Ctx) error {
	var request domainGroup.GetGroupInviteLinkRequest
	err := c.Bind().Query(&request)
	utils.PanicIfNeeded(err)

	utils.SanitizePhone(&request.GroupID)

	response, err := controller.Service.GetGroupInviteLink(c.Context(), request)
	utils.PanicIfNeeded(err)

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Success get group invite link",
		Results: response,
	})
}

func (controller *Group) SetGroupMemberAddMode(c fiber.Ctx) error {
	var request domainGroup.SetGroupMemberAddModeRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.SanitizePhone(&request.GroupID)
	utils.PanicIfNeeded(controller.Service.SetGroupMemberAddMode(c.Context(), request))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Group member add mode updated"})
}

func (controller *Group) SetGroupJoinApproval(c fiber.Ctx) error {
	var request domainGroup.SetGroupJoinApprovalRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.SanitizePhone(&request.GroupID)
	utils.PanicIfNeeded(controller.Service.SetGroupJoinApproval(c.Context(), request))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Group join approval updated"})
}

func (controller *Group) ListCommunitySubGroups(c fiber.Ctx) error {
	var request domainGroup.GetCommunitySubGroupsRequest
	utils.PanicIfNeeded(c.Bind().Query(&request))
	utils.SanitizePhone(&request.CommunityID)
	result, err := controller.Service.GetCommunitySubGroups(c.Context(), request)
	utils.PanicIfNeeded(err)
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Success getting community groups", Results: result})
}

func (controller *Group) LinkCommunityGroup(c fiber.Ctx) error {
	request := controller.communityGroupRequest(c)
	utils.PanicIfNeeded(controller.Service.LinkGroup(c.Context(), request))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Group linked to community"})
}

func (controller *Group) UnlinkCommunityGroup(c fiber.Ctx) error {
	request := controller.communityGroupRequest(c)
	utils.PanicIfNeeded(controller.Service.UnlinkGroup(c.Context(), request))
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Group unlinked from community"})
}

func (controller *Group) communityGroupRequest(c fiber.Ctx) domainGroup.CommunityGroupRequest {
	var request domainGroup.CommunityGroupRequest
	utils.PanicIfNeeded(c.Bind().Body(&request))
	utils.SanitizePhone(&request.CommunityID)
	utils.SanitizePhone(&request.GroupID)
	return request
}
