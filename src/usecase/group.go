package usecase

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
)

type serviceGroup struct {
	fetchGroupInfo    func(context.Context, *whatsmeow.Client, string) (*types.GroupInfo, error)
	fetchJoinRequests func(context.Context, *whatsmeow.Client, string) ([]types.GroupParticipantRequest, error)
	// sendMessage is the send service's stored send, used for private invites.
	sendMessage func(context.Context, *whatsmeow.Client, types.JID, *waE2E.Message, string, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error)
}

func NewGroupService(send *serviceSend) domainGroup.IGroupUsecase {
	return &serviceGroup{
		fetchGroupInfo:    fetchGroupInfo,
		fetchJoinRequests: fetchJoinRequests,
		sendMessage:       send.wrapSendMessage,
	}
}

func (service serviceGroup) JoinGroupWithLink(ctx context.Context, request domainGroup.JoinGroupWithLinkRequest) (groupID string, err error) {
	if err = validations.ValidateJoinGroupWithLink(ctx, request); err != nil {
		return groupID, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return groupID, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	jid, err := client.JoinGroupWithLink(ctx, request.Link)
	if err != nil {
		return
	}
	return jid.String(), nil
}

func (service serviceGroup) LeaveGroup(ctx context.Context, request domainGroup.LeaveGroupRequest) (err error) {
	if err = validations.ValidateLeaveGroup(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	JID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}

	return client.LeaveGroup(ctx, JID)
}

func (service serviceGroup) CreateGroup(ctx context.Context, request domainGroup.CreateGroupRequest) (groupID string, err error) {
	if err = validations.ValidateCreateGroup(ctx, request); err != nil {
		return groupID, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return groupID, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	groupConfig := whatsmeow.ReqCreateGroup{
		Name:        request.Title,
		GroupParent: types.GroupParent{IsParent: request.IsCommunity},
	}
	if request.CommunityID != "" {
		if groupConfig.LinkedParentJID, err = utils.ValidateJidWithLogin(client, request.CommunityID); err != nil {
			return
		}
	}
	if groupConfig.Participants, err = service.participantToJID(ctx, request.Participants); err != nil {
		return
	}

	groupInfo, err := client.CreateGroup(ctx, groupConfig)
	if err != nil {
		return
	}

	return groupInfo.JID.String(), nil
}

func (service serviceGroup) GetGroupInfoFromLink(ctx context.Context, request domainGroup.GetGroupInfoFromLinkRequest) (response domainGroup.GetGroupInfoFromLinkResponse, err error) {
	if err = validations.ValidateGetGroupInfoFromLink(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	groupInfo, err := client.GetGroupInfoFromLink(ctx, request.Link)
	if err != nil {
		return response, err
	}

	response = domainGroup.GetGroupInfoFromLinkResponse{
		GroupID:          groupInfo.JID.String(),
		Name:             groupInfo.Name,
		Topic:            groupInfo.Topic,
		CreatedAt:        groupInfo.GroupCreated,
		ParticipantCount: len(groupInfo.Participants),
		IsLocked:         groupInfo.IsLocked,
		IsAnnounce:       groupInfo.IsAnnounce,
		IsEphemeral:      groupInfo.IsEphemeral,
		Description:      groupInfo.Topic, // Topic serves as description
	}

	return response, nil
}

func (service serviceGroup) ManageParticipant(ctx context.Context, request domainGroup.ParticipantRequest) (result []domainGroup.ParticipantStatus, err error) {
	if err = validations.ValidateParticipant(ctx, request); err != nil {
		return result, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return result, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return result, err
	}

	participantsJID, err := service.participantToJID(ctx, request.Participants)
	if err != nil {
		return result, err
	}

	participants, err := client.UpdateGroupParticipants(ctx, groupJID, participantsJID, request.Action)
	if err != nil {
		return result, err
	}

	result = participantStatuses(participants, string(request.Action))
	if request.SendInvite {
		service.sendAddInvites(ctx, client, groupJID, participants, result, request.InviteCaption)
	}
	return result, nil
}

const defaultGroupInviteCaption = "You have been invited to join this WhatsApp group."

// sendAddInvites sends the private invite the official apps offer after an add
// is refused, using the code WhatsApp returned for that participant.
func (service serviceGroup) sendAddInvites(ctx context.Context, client *whatsmeow.Client, groupJID types.JID, participants []types.GroupParticipant, result []domainGroup.ParticipantStatus, caption string) {
	caption = cmp.Or(caption, defaultGroupInviteCaption)
	var group *types.GroupInfo
	for i, participant := range participants {
		addRequest := result[i].AddRequest
		if addRequest == nil {
			continue
		}
		if group == nil {
			var err error
			// The name and community type only label the invite; send it without them.
			if group, err = service.fetchGroupInfo(ctx, client, groupJID.String()); group == nil {
				logrus.Debugf("Sending invites for %s without the group name: %v", groupJID, err)
				group = &types.GroupInfo{}
			}
		}
		invite := &waE2E.GroupInviteMessage{
			GroupJID:         proto.String(groupJID.String()),
			InviteCode:       proto.String(addRequest.Code),
			InviteExpiration: proto.Int64(addRequest.Expiration.Unix()),
			GroupName:        proto.String(group.Name),
			Caption:          proto.String(caption),
		}
		if group.IsParent {
			invite.GroupType = waE2E.GroupInviteMessage_PARENT.Enum()
		}
		sendCtx := ctx
		if key := whatsapp.IdempotencyKeyFromContext(ctx); key != "" {
			sendCtx = whatsapp.ContextWithIdempotencyKey(ctx, inviteIdempotencyKey(key, groupJID, participant.JID))
		}
		resp, err := service.sendMessage(sendCtx, client, participant.JID, &waE2E.Message{GroupInviteMessage: invite}, caption)
		if err != nil {
			addRequest.InviteError = err.Error()
			continue
		}
		addRequest.InviteSent = true
		addRequest.InviteMessageID = resp.ID
	}
}

// inviteIdempotencyKey scopes a request key to one group and recipient: a
// retry resends no invite, and the key can still invite someone to another group.
func inviteIdempotencyKey(key string, group, recipient types.JID) string {
	return key + "\x00group-invite\x00" + group.String() + "\x00" + recipient.String()
}

func fetchGroupInfo(ctx context.Context, client *whatsmeow.Client, groupID string) (*types.GroupInfo, error) {
	jid, err := utils.ValidateJidWithLogin(client, groupID)
	if err != nil {
		return nil, err
	}
	return client.GetGroupInfo(ctx, jid)
}

func fetchJoinRequests(ctx context.Context, client *whatsmeow.Client, groupID string) ([]types.GroupParticipantRequest, error) {
	jid, err := utils.ValidateJidWithLogin(client, groupID)
	if err != nil {
		return nil, err
	}
	return client.GetGroupRequestParticipants(ctx, jid)
}

func (service serviceGroup) GetGroupParticipants(ctx context.Context, request domainGroup.GetGroupParticipantsRequest) (response domainGroup.GetGroupParticipantsResponse, err error) {
	if err = validations.ValidateGetGroupParticipants(ctx, request); err != nil {
		return response, err
	}
	if err = validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return response, err
	}
	client := whatsapp.ClientFromContext(ctx)
	group, err := service.fetchGroupInfo(ctx, client, request.GroupID)
	if err != nil {
		return response, err
	}
	participants := slices.Clone(group.Participants)
	slices.SortFunc(participants, func(a, b types.GroupParticipant) int { return cmp.Compare(a.JID.String(), b.JID.String()) })
	page := pagination.Slice(participants, request.Limit, request.Offset)
	response.GroupID = group.JID.String()
	response.Name = group.Name
	response.Pagination = page.Pagination
	response.Data = groupParticipantRowsWithNames(ctx, client, page.Data)
	return response, nil
}

func (service serviceGroup) ExportGroupParticipants(ctx context.Context, groupID string) (result domainGroup.GroupParticipantsExport, err error) {
	if err = validations.ValidateGetGroupParticipants(ctx, domainGroup.GetGroupParticipantsRequest{GroupID: groupID}); err != nil {
		return result, err
	}
	client := whatsapp.ClientFromContext(ctx)
	group, err := service.fetchGroupInfo(ctx, client, groupID)
	if err != nil {
		return result, err
	}
	return domainGroup.GroupParticipantsExport{
		GroupID:      group.JID.String(),
		Participants: groupParticipantRowsWithNames(ctx, client, group.Participants),
	}, nil
}

func groupParticipantRows(ctx context.Context, client *whatsmeow.Client, participants []types.GroupParticipant) []domainGroup.GroupParticipant {
	result := make([]domainGroup.GroupParticipant, 0, len(participants))
	for _, participant := range participants {
		result = append(result, domainGroup.GroupParticipant{
			JID:          participant.JID.String(),
			PhoneNumber:  groupParticipantPhoneUser(ctx, client, participant),
			LID:          participant.LID.String(),
			IsAdmin:      participant.IsAdmin,
			IsSuperAdmin: participant.IsSuperAdmin,
		})
	}
	return result
}

func groupParticipantRowsWithNames(ctx context.Context, client *whatsmeow.Client, participants []types.GroupParticipant) []domainGroup.GroupParticipant {
	result := groupParticipantRows(ctx, client, participants)
	userInfo := userInfoMapForJIDs(ctx, client, jidsForGetUserInfoGroup(ctx, client, participants))
	for i, participant := range participants {
		lookupJID := groupParticipantPhoneJID(ctx, client, participant)
		result[i].DisplayName = resolveParticipantDisplayName(ctx, client, participant.DisplayName, lookupJID, participant.JID, userInfo)
	}
	return result
}

func (service serviceGroup) GetGroupRequestParticipants(ctx context.Context, request domainGroup.GetGroupRequestParticipantsRequest) (result domainGroup.GroupJoinRequestsResponse, err error) {
	if err = validations.ValidateGetGroupRequestParticipants(ctx, request); err != nil {
		return result, err
	}
	if err = validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return result, err
	}
	client := whatsapp.ClientFromContext(ctx)
	requests, err := service.fetchJoinRequests(ctx, client, request.GroupID)
	if err != nil {
		return result, err
	}
	requests = slices.Clone(requests)
	slices.SortFunc(requests, func(a, b types.GroupParticipantRequest) int {
		if order := cmp.Compare(a.JID.String(), b.JID.String()); order != 0 {
			return order
		}
		return a.RequestedAt.Compare(b.RequestedAt)
	})
	page := pagination.Slice(requests, request.Limit, request.Offset)
	result.Pagination = page.Pagination
	result.Data = make([]domainGroup.GetGroupRequestParticipantsResponse, 0, len(page.Data))
	userInfo := userInfoMapForJIDs(ctx, client, jidsForGetUserInfoWireJIDs(ctx, client, page.Data))
	for _, participant := range page.Data {
		lookupJID, phoneDigits := wireParticipantLookupAndPhone(ctx, client, participant.JID)
		result.Data = append(result.Data, domainGroup.GetGroupRequestParticipantsResponse{
			JID:         participant.JID.String(),
			PhoneNumber: phoneDigits,
			DisplayName: resolveParticipantDisplayName(ctx, client, "", lookupJID, participant.JID, userInfo),
			RequestedAt: participant.RequestedAt,
		})
	}
	return result, nil
}

func (service serviceGroup) ManageGroupRequestParticipants(ctx context.Context, request domainGroup.GroupRequestParticipantsRequest) (result []domainGroup.ParticipantStatus, err error) {
	if err = validations.ValidateManageGroupRequestParticipants(ctx, request); err != nil {
		return result, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return result, pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return result, err
	}

	participantsJID, err := service.participantToJID(ctx, request.Participants)
	if err != nil {
		return result, err
	}

	participants, err := client.UpdateGroupRequestParticipants(ctx, groupJID, participantsJID, request.Action)
	if err != nil {
		return result, err
	}

	return participantStatuses(participants, string(request.Action)), nil
}

func participantStatuses(participants []types.GroupParticipant, action string) []domainGroup.ParticipantStatus {
	result := make([]domainGroup.ParticipantStatus, len(participants))
	for i, participant := range participants {
		result[i].Participant = participant.JID.String()
		if participant.Error != 0 {
			result[i].Status = "error"
			result[i].Message = fmt.Sprintf("Action %s failed (code %d)", action, participant.Error)
			if request := participant.AddRequest; request != nil && request.Code != "" && !request.Expiration.IsZero() {
				result[i].AddRequest = &domainGroup.ParticipantAddRequest{Code: request.Code, Expiration: request.Expiration}
			}
		} else {
			result[i].Status = "success"
			result[i].Message = fmt.Sprintf("Action %s success", action)
		}
	}
	return result
}

func (service serviceGroup) participantToJID(ctx context.Context, participants []string) ([]types.JID, error) {
	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return nil, pkgError.ErrWaCLI
	}

	var participantsJID []types.JID
	for _, participant := range participants {
		participantJID, err := types.ParseJID(participant + config.WhatsappTypeUser)
		if err != nil {
			return nil, pkgError.ErrUserNotRegistered
		}

		participantJID, onWhatsapp, err := utils.ResolveOnWhatsapp(ctx, client, participantJID)
		if err != nil {
			return nil, err
		}
		if !onWhatsapp {
			return nil, pkgError.ErrUserNotRegistered
		}
		// Two spellings of one number resolve to the same JID.
		if !slices.Contains(participantsJID, participantJID) {
			participantsJID = append(participantsJID, participantJID)
		}
	}
	return participantsJID, nil
}

func (service serviceGroup) SetGroupPhoto(ctx context.Context, request domainGroup.SetGroupPhotoRequest) (pictureID string, err error) {
	if err = validations.ValidateSetGroupPhoto(ctx, request); err != nil {
		return pictureID, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pictureID, pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return pictureID, err
	}

	var photoBytes []byte
	if request.Photo != nil {
		// Process the image for WhatsApp group photo requirements
		logrus.Printf("Processing group photo: %s (size: %d bytes)", request.Photo.Filename, request.Photo.Size)

		processedImageBuffer, err := utils.ProcessGroupPhoto(request.Photo)
		if err != nil {
			logrus.Printf("Failed to process group photo: %v", err)
			return pictureID, err
		}

		logrus.Printf("Successfully processed group photo: %d bytes -> %d bytes",
			request.Photo.Size, processedImageBuffer.Len())

		// Convert buffer to byte slice
		photoBytes = processedImageBuffer.Bytes()
	} else if request.PhotoURL != "" {
		imageData, _, err := utils.DownloadImageFromURL(ctx, request.PhotoURL)
		if err != nil {
			return pictureID, pkgError.InternalServerError(fmt.Sprintf("failed to download image from URL %v", err))
		}
		processedImageBuffer, err := utils.ProcessGroupPhotoReader(bytes.NewReader(imageData))
		if err != nil {
			return pictureID, err
		}
		photoBytes = processedImageBuffer.Bytes()
	}

	pictureID, err = client.SetGroupPhoto(ctx, groupJID, photoBytes)
	if err != nil {
		logrus.Printf("Failed to set group photo: %v", err)
		return pictureID, err
	}

	return pictureID, nil
}

func (service serviceGroup) SetGroupName(ctx context.Context, request domainGroup.SetGroupNameRequest) (err error) {
	if err = validations.ValidateSetGroupName(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}

	return client.SetGroupName(ctx, groupJID, request.Name)
}

func (service serviceGroup) SetGroupLocked(ctx context.Context, request domainGroup.SetGroupLockedRequest) (err error) {
	if err = validations.ValidateSetGroupLocked(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}

	return client.SetGroupLocked(ctx, groupJID, request.Locked)
}

func (service serviceGroup) SetGroupAnnounce(ctx context.Context, request domainGroup.SetGroupAnnounceRequest) (err error) {
	if err = validations.ValidateSetGroupAnnounce(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}

	return client.SetGroupAnnounce(ctx, groupJID, request.Announce)
}

func (service serviceGroup) SetGroupMemberAddMode(ctx context.Context, request domainGroup.SetGroupMemberAddModeRequest) error {
	if err := validations.ValidateSetGroupMemberAddMode(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	jid, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}
	return client.SetGroupMemberAddMode(ctx, jid, types.GroupMemberAddMode(request.MemberAddMode))
}

func (service serviceGroup) SetGroupJoinApproval(ctx context.Context, request domainGroup.SetGroupJoinApprovalRequest) error {
	if err := validations.ValidateSetGroupJoinApproval(ctx, request); err != nil {
		return err
	}
	client := whatsapp.ClientFromContext(ctx)
	jid, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}
	return client.SetGroupJoinApprovalMode(ctx, jid, *request.JoinApproval)
}

func (service serviceGroup) SetGroupTopic(ctx context.Context, request domainGroup.SetGroupTopicRequest) (err error) {
	if err = validations.ValidateSetGroupTopic(ctx, request); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return err
	}

	// SetGroupTopic with auto-generated IDs (previousID and newID will be handled automatically)
	return client.SetGroupTopic(ctx, groupJID, "", "", request.Topic)
}

// GroupInfo retrieves detailed information about a WhatsApp group
func (service serviceGroup) GroupInfo(ctx context.Context, request domainGroup.GroupInfoRequest) (response domainGroup.GroupInfoResponse, err error) {
	// Validate the incoming request
	if err = validations.ValidateGroupInfo(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}

	// Ensure we are logged in
	utils.MustLogin(client)

	// Validate and parse the provided group JID / ID
	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return response, err
	}

	// Fetch group information from WhatsApp
	groupInfo, err := client.GetGroupInfo(ctx, groupJID)
	if err != nil {
		return response, err
	}

	if groupInfo != nil {
		response = groupInfoResponse(groupInfo)
	}

	return response, nil
}

func (service serviceGroup) GetGroupInviteLink(ctx context.Context, request domainGroup.GetGroupInviteLinkRequest) (response domainGroup.GetGroupInviteLinkResponse, err error) {
	if err = validations.ValidateGetGroupInviteLink(ctx, request); err != nil {
		return response, err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return response, pkgError.ErrWaCLI
	}
	utils.MustLogin(client)

	groupJID, err := utils.ValidateJidWithLogin(client, request.GroupID)
	if err != nil {
		return response, err
	}

	inviteLink, err := client.GetGroupInviteLink(ctx, groupJID, request.Reset)
	if err != nil {
		return response, err
	}

	response = domainGroup.GetGroupInviteLinkResponse{
		InviteLink: inviteLink,
		GroupID:    request.GroupID,
	}

	return response, nil
}

// --- Group participant display / identity (LID vs phone JIDs; whatsmeow USync keys) ---

func userInfoMapForJIDs(ctx context.Context, client *whatsmeow.Client, jids []types.JID) map[types.JID]types.UserInfo {
	if len(jids) == 0 {
		return nil
	}
	m, _ := client.GetUserInfo(ctx, jids)
	return m
}

func jidsForGetUserInfoGroup(ctx context.Context, client *whatsmeow.Client, participants []types.GroupParticipant) []types.JID {
	uniq := make(map[types.JID]struct{}, len(participants))
	for _, p := range participants {
		addJIDForUSyncQuery(uniq, groupParticipantPhoneJID(ctx, client, p), p.JID)
	}
	return mapKeysToSlice(uniq)
}

func jidsForGetUserInfoWireJIDs(ctx context.Context, client *whatsmeow.Client, participants []types.GroupParticipantRequest) []types.JID {
	uniq := make(map[types.JID]struct{}, len(participants))
	for _, p := range participants {
		addJIDForUSyncQuery(uniq, utils.ResolveLIDToPhone(ctx, p.JID, client), p.JID)
	}
	return mapKeysToSlice(uniq)
}

// addJIDForUSyncQuery registers the JID to send to GetUserInfo. Responses are usually keyed by @s.whatsapp.net;
// if lookup is still @lid, we keep the wire JID so the query can still run.
func addJIDForUSyncQuery(uniq map[types.JID]struct{}, lookup types.JID, wireJID types.JID) {
	if lookup.Server != types.HiddenUserServer {
		uniq[lookup] = struct{}{}
		return
	}
	uniq[wireJID] = struct{}{}
}

func mapKeysToSlice(uniq map[types.JID]struct{}) []types.JID {
	out := make([]types.JID, 0, len(uniq))
	for j := range uniq {
		out = append(out, j)
	}
	return out
}

// groupParticipantPhoneJID is the @s.whatsapp.net (or best-effort) JID for contact / user-info map lookups.
func groupParticipantPhoneJID(ctx context.Context, client *whatsmeow.Client, p types.GroupParticipant) types.JID {
	if !p.PhoneNumber.IsEmpty() {
		return p.PhoneNumber
	}
	return utils.ResolveLIDToPhone(ctx, p.JID, client)
}

// wireParticipantLookupAndPhone returns the JID to use for contact/user-info lookups and the phone user
// string for API output, using a single LID→PN resolution per participant.
func wireParticipantLookupAndPhone(ctx context.Context, client *whatsmeow.Client, wire types.JID) (lookupJID types.JID, phoneDigits string) {
	resolved := utils.ResolveLIDToPhone(ctx, wire, client)
	if resolved.Server != types.HiddenUserServer {
		return resolved, resolved.User
	}
	// Still a LID: its user part is not a phone number, so report no phone.
	return wire, ""
}

// groupParticipantPhoneUser is the numeric phone for API responses (digits), using PhoneNumber when LID
// resolution fails. It is empty when only the LID is known: the LID user part is not a phone number.
func groupParticipantPhoneUser(ctx context.Context, client *whatsmeow.Client, p types.GroupParticipant) string {
	resolved := utils.ResolveLIDToPhone(ctx, p.JID, client)
	if resolved.Server != types.HiddenUserServer {
		return resolved.User
	}
	if !p.PhoneNumber.IsEmpty() {
		return p.PhoneNumber.User
	}
	return ""
}

func resolveParticipantDisplayName(ctx context.Context, client *whatsmeow.Client, seed string, lookupJID types.JID, wireJID types.JID, userInfo map[types.JID]types.UserInfo) string {
	if seed != "" {
		return seed
	}
	if s := contactDisplayName(ctx, client, lookupJID); s != "" {
		return s
	}
	if s := verifiedNameFromUserInfo(userInfo[lookupJID]); s != "" {
		return s
	}
	if wireJID != lookupJID {
		if s := verifiedNameFromUserInfo(userInfo[wireJID]); s != "" {
			return s
		}
	}
	return ""
}

func contactDisplayName(ctx context.Context, client *whatsmeow.Client, jid types.JID) string {
	if jid.IsEmpty() {
		return ""
	}
	contact, err := client.Store.Contacts.GetContact(ctx, jid)
	if err != nil || !contact.Found {
		return ""
	}
	return contactInfoDisplayName(contact)
}

func contactInfoDisplayName(contact types.ContactInfo) string {
	return whatsapp.PreferredContactDisplayName(contact, "")
}

func verifiedNameFromUserInfo(info types.UserInfo) string {
	if info.VerifiedName != nil && info.VerifiedName.Details != nil {
		return info.VerifiedName.Details.GetVerifiedName()
	}
	return ""
}

func groupInfoResponse(info *types.GroupInfo) domainGroup.GroupInfoResponse {
	admins := 0
	for _, participant := range info.Participants {
		if participant.IsAdmin || participant.IsSuperAdmin {
			admins++
		}
	}
	count := info.ParticipantCount
	if count <= 0 {
		count = len(info.Participants)
	}
	jidString := func(jid types.JID) string {
		if jid.IsEmpty() {
			return ""
		}
		return jid.ToNonAD().String()
	}
	return domainGroup.GroupInfoResponse{
		JID:                    jidString(info.JID),
		Name:                   info.Name,
		NameSetAt:              info.NameSetAt,
		Topic:                  info.Topic,
		TopicSetAt:             info.TopicSetAt,
		TopicDeleted:           info.TopicDeleted,
		OwnerJID:               jidString(info.OwnerJID),
		OwnerPN:                jidString(info.OwnerPN),
		CreatedAt:              info.GroupCreated,
		CreatorCountryCode:     info.CreatorCountryCode,
		ParticipantCount:       count,
		AdminCount:             admins,
		IsLocked:               info.IsLocked,
		IsAnnounce:             info.IsAnnounce,
		IsEphemeral:            info.IsEphemeral,
		DisappearingTimer:      info.DisappearingTimer,
		IsIncognito:            info.IsIncognito,
		IsJoinApprovalRequired: info.IsJoinApprovalRequired,
		MemberAddMode:          string(info.MemberAddMode),
		AddressingMode:         string(info.AddressingMode),
		IsParent:               info.IsParent,
		LinkedParentJID:        jidString(info.LinkedParentJID),
		IsDefaultSubGroup:      info.IsDefaultSubGroup,
		IsSuspended:            info.Suspended,
	}
}

func (service serviceGroup) LinkGroup(ctx context.Context, request domainGroup.CommunityGroupRequest) error {
	community, group, err := communityGroupJIDs(ctx, request)
	if err != nil {
		return err
	}
	return whatsapp.ClientFromContext(ctx).LinkGroup(ctx, community, group)
}

func (service serviceGroup) UnlinkGroup(ctx context.Context, request domainGroup.CommunityGroupRequest) error {
	community, group, err := communityGroupJIDs(ctx, request)
	if err != nil {
		return err
	}
	return whatsapp.ClientFromContext(ctx).UnlinkGroup(ctx, community, group)
}

func communityGroupJIDs(ctx context.Context, request domainGroup.CommunityGroupRequest) (community, group types.JID, err error) {
	if err = validations.ValidateCommunityGroup(ctx, request); err != nil {
		return
	}
	client := whatsapp.ClientFromContext(ctx)
	if community, err = utils.ValidateJidWithLogin(client, request.CommunityID); err != nil {
		return
	}
	group, err = utils.ValidateJidWithLogin(client, request.GroupID)
	return
}

func (service serviceGroup) GetCommunitySubGroups(ctx context.Context, request domainGroup.GetCommunitySubGroupsRequest) (result domainGroup.CommunitySubGroupsResponse, err error) {
	if err = validations.ValidateGetCommunitySubGroups(ctx, request); err != nil {
		return result, err
	}
	client := whatsapp.ClientFromContext(ctx)
	community, err := utils.ValidateJidWithLogin(client, request.CommunityID)
	if err != nil {
		return result, err
	}
	groups, err := client.GetSubGroups(ctx, community)
	if err != nil {
		return result, err
	}
	rows := make([]domainGroup.CommunitySubGroup, 0, len(groups))
	for _, group := range groups {
		rows = append(rows, domainGroup.CommunitySubGroup{JID: group.JID.String(), Name: group.Name, IsDefaultSubGroup: group.IsDefaultSubGroup})
	}
	slices.SortFunc(rows, func(a, b domainGroup.CommunitySubGroup) int { return cmp.Compare(a.JID, b.JID) })
	return pagination.Slice(rows, request.Limit, request.Offset), nil
}
