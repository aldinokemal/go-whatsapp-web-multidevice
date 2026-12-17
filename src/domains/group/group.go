package group

import (
	"mime/multipart"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"go.mau.fi/whatsmeow"
)

// NOTE: IGroupUsecase is now defined in interfaces.go with proper segregation

type JoinGroupWithLinkRequest struct {
	Link string `json:"link" form:"link"`
}

type LeaveGroupRequest struct {
	GroupID string `json:"group_id" form:"group_id"`
}

type CreateGroupRequest struct {
	Title        string   `json:"title" form:"title"`
	Participants []string `json:"participants" form:"participants"`
	// IsCommunity creates a community; WhatsApp adds its announcement group.
	IsCommunity bool `json:"is_community" form:"is_community"`
	// CommunityID creates the group inside this community.
	CommunityID string `json:"community_id" form:"community_id"`
}

type ParticipantRequest struct {
	GroupID      string                      `json:"group_id" form:"group_id"`
	Participants []string                    `json:"participants" form:"participants"`
	Action       whatsmeow.ParticipantChange `json:"action" form:"action"`
	// SendInvite messages a private invite to each participant whose privacy
	// settings refused the add.
	SendInvite    bool   `json:"send_invite" form:"send_invite"`
	InviteCaption string `json:"invite_caption" form:"invite_caption"`
}

type ParticipantStatus struct {
	Participant string                 `json:"participant"`
	Status      string                 `json:"status"`
	Message     string                 `json:"message"`
	AddRequest  *ParticipantAddRequest `json:"add_request,omitempty"`
}

// ParticipantAddRequest is the private invite WhatsApp issues when a
// participant's privacy settings refuse an add.
type ParticipantAddRequest struct {
	Code            string    `json:"code"`
	Expiration      time.Time `json:"expiration"`
	InviteSent      bool      `json:"invite_sent"`
	InviteMessageID string    `json:"invite_message_id,omitempty"`
	InviteError     string    `json:"invite_error,omitempty"`
}

type CommunityGroupRequest struct {
	CommunityID string `json:"community_id" form:"community_id"`
	GroupID     string `json:"group_id" form:"group_id"`
}

type GetCommunitySubGroupsRequest struct {
	CommunityID string `json:"community_id" query:"community_id"`
	Limit       int    `json:"limit" query:"limit"`
	Offset      int    `json:"offset" query:"offset"`
}

type CommunitySubGroup struct {
	JID               string `json:"jid"`
	Name              string `json:"name"`
	IsDefaultSubGroup bool   `json:"is_default_sub_group"`
}

type CommunitySubGroupsResponse = pagination.Page[CommunitySubGroup]

type GetGroupParticipantsRequest struct {
	GroupID string `json:"group_id" query:"group_id"`
	Limit   int    `json:"limit" query:"limit"`
	Offset  int    `json:"offset" query:"offset"`
}

type GroupParticipant struct {
	JID          string `json:"jid"`
	PhoneNumber  string `json:"phone_number"`
	LID          string `json:"lid,omitempty"`
	DisplayName  string `json:"display_name,omitempty"`
	IsAdmin      bool   `json:"is_admin"`
	IsSuperAdmin bool   `json:"is_super_admin"`
}

type GetGroupParticipantsResponse struct {
	pagination.Page[GroupParticipant]
	GroupID string `json:"group_id"`
	Name    string `json:"name"`
}

type GroupParticipantsExport struct {
	GroupID      string
	Participants []GroupParticipant
}

type GetGroupRequestParticipantsRequest struct {
	GroupID string `json:"group_id" query:"group_id"`
	Limit   int    `json:"limit" query:"limit"`
	Offset  int    `json:"offset" query:"offset"`
}

type GetGroupRequestParticipantsResponse struct {
	JID         string    `json:"jid"`
	PhoneNumber string    `json:"phone_number"`
	DisplayName string    `json:"display_name,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
}

type GroupJoinRequestsResponse = pagination.Page[GetGroupRequestParticipantsResponse]

type GroupRequestParticipantsRequest struct {
	GroupID      string                             `json:"group_id" form:"group_id"`
	Participants []string                           `json:"participants" form:"participants"`
	Action       whatsmeow.ParticipantRequestChange `json:"action" form:"action"`
}

type SetGroupPhotoRequest struct {
	GroupID string                `json:"group_id" form:"group_id"`
	Photo   *multipart.FileHeader `json:"photo" form:"photo"`
	// PhotoURL is set by MCP only; REST does not bind it, so a REST call with
	// no file still removes the photo.
	PhotoURL string `json:"-" form:"-"`
}

type SetGroupPhotoResponse struct {
	PictureID string `json:"picture_id"`
	Message   string `json:"message"`
}

type SetGroupNameRequest struct {
	GroupID string `json:"group_id" form:"group_id"`
	Name    string `json:"name" form:"name"`
}

type SetGroupLockedRequest struct {
	GroupID string `json:"group_id" form:"group_id"`
	Locked  bool   `json:"locked" form:"locked"`
}

type SetGroupAnnounceRequest struct {
	GroupID  string `json:"group_id" form:"group_id"`
	Announce bool   `json:"announce" form:"announce"`
}

type SetGroupTopicRequest struct {
	GroupID string `json:"group_id" form:"group_id"`
	Topic   string `json:"topic" form:"topic"`
}

type GetGroupInfoFromLinkRequest struct {
	Link string `json:"link" form:"link"`
}

type GetGroupInfoFromLinkResponse struct {
	GroupID          string    `json:"group_id"`
	Name             string    `json:"name"`
	Topic            string    `json:"topic"`
	CreatedAt        time.Time `json:"created_at"`
	ParticipantCount int       `json:"participant_count"`
	IsLocked         bool      `json:"is_locked"`
	IsAnnounce       bool      `json:"is_announce"`
	IsEphemeral      bool      `json:"is_ephemeral"`
	Description      string    `json:"description"`
}

type GroupInfoRequest struct {
	GroupID string `json:"group_id" query:"group_id"`
}

type GetGroupInviteLinkRequest struct {
	GroupID string `json:"group_id" query:"group_id"`
	Reset   bool   `json:"reset" query:"reset"`
}

type GetGroupInviteLinkResponse struct {
	InviteLink string `json:"invite_link"`
	GroupID    string `json:"group_id"`
}

// GroupInfoResponse describes one group in the same snake_case form as the
// group list and invite-link preview. Read members from /group/participants.
type GroupInfoResponse struct {
	JID                    string    `json:"jid"`
	Name                   string    `json:"name"`
	NameSetAt              time.Time `json:"name_set_at"`
	Topic                  string    `json:"topic"`
	TopicSetAt             time.Time `json:"topic_set_at"`
	TopicDeleted           bool      `json:"topic_deleted"`
	OwnerJID               string    `json:"owner_jid"`
	OwnerPN                string    `json:"owner_pn,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	CreatorCountryCode     string    `json:"creator_country_code,omitempty"`
	ParticipantCount       int       `json:"participant_count"`
	AdminCount             int       `json:"admin_count"`
	IsLocked               bool      `json:"is_locked"`
	IsAnnounce             bool      `json:"is_announce"`
	IsEphemeral            bool      `json:"is_ephemeral"`
	DisappearingTimer      uint32    `json:"disappearing_timer"`
	IsIncognito            bool      `json:"is_incognito"`
	IsJoinApprovalRequired bool      `json:"is_join_approval_required"`
	MemberAddMode          string    `json:"member_add_mode"`
	AddressingMode         string    `json:"addressing_mode"`
	IsParent               bool      `json:"is_parent"`
	LinkedParentJID        string    `json:"linked_parent_jid,omitempty"`
	IsDefaultSubGroup      bool      `json:"is_default_sub_group"`
	IsSuspended            bool      `json:"is_suspended"`
}

type SetGroupMemberAddModeRequest struct {
	GroupID       string `json:"group_id" form:"group_id"`
	MemberAddMode string `json:"member_add_mode" form:"member_add_mode"`
}

type SetGroupJoinApprovalRequest struct {
	GroupID      string `json:"group_id" form:"group_id"`
	JoinApproval *bool  `json:"join_approval" form:"join_approval"`
}
