package mcp

import (
	"context"
	"testing"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
)

type stubGroupService struct {
	domainGroup.IGroupUsecase
	created      *domainGroup.CreateGroupRequest
	joined       *domainGroup.JoinGroupWithLinkRequest
	left         *domainGroup.LeaveGroupRequest
	infoReq      *domainGroup.GroupInfoRequest
	partsReq     *domainGroup.GetGroupParticipantsRequest
	managed      *domainGroup.ParticipantRequest
	inviteReq    *domainGroup.GetGroupInviteLinkRequest
	namedReq     *domainGroup.SetGroupNameRequest
	topicReq     *domainGroup.SetGroupTopicRequest
	announceReq  *domainGroup.SetGroupAnnounceRequest
	lockedReq    *domainGroup.SetGroupLockedRequest
	approvalReq  *domainGroup.SetGroupJoinApprovalRequest
	addModeReq   *domainGroup.SetGroupMemberAddModeRequest
	joinReqsReq  *domainGroup.GetGroupRequestParticipantsRequest
	managedJoins *domainGroup.GroupRequestParticipantsRequest
	linkInfoReq  *domainGroup.GetGroupInfoFromLinkRequest
	photoReq     *domainGroup.SetGroupPhotoRequest
	infoResp     domainGroup.GroupInfoResponse
	partsResp    domainGroup.GetGroupParticipantsResponse
	joinReqsResp []domainGroup.GetGroupRequestParticipantsResponse
}

func (s *stubGroupService) CreateGroup(_ context.Context, r domainGroup.CreateGroupRequest) (string, error) {
	s.created = &r
	return "123@g.us", nil
}
func (s *stubGroupService) JoinGroupWithLink(_ context.Context, r domainGroup.JoinGroupWithLinkRequest) (string, error) {
	s.joined = &r
	return "123@g.us", nil
}
func (s *stubGroupService) LeaveGroup(_ context.Context, r domainGroup.LeaveGroupRequest) error {
	s.left = &r
	return nil
}
func (s *stubGroupService) GroupInfo(_ context.Context, r domainGroup.GroupInfoRequest) (domainGroup.GroupInfoResponse, error) {
	s.infoReq = &r
	return s.infoResp, nil
}
func (s *stubGroupService) GetGroupParticipants(_ context.Context, r domainGroup.GetGroupParticipantsRequest) (domainGroup.GetGroupParticipantsResponse, error) {
	s.partsReq = &r
	return s.partsResp, nil
}
func (s *stubGroupService) ManageParticipant(_ context.Context, r domainGroup.ParticipantRequest) ([]domainGroup.ParticipantStatus, error) {
	s.managed = &r
	return nil, nil
}
func (s *stubGroupService) GetGroupInviteLink(_ context.Context, r domainGroup.GetGroupInviteLinkRequest) (domainGroup.GetGroupInviteLinkResponse, error) {
	s.inviteReq = &r
	return domainGroup.GetGroupInviteLinkResponse{InviteLink: "http://x"}, nil
}
func (s *stubGroupService) SetGroupName(_ context.Context, r domainGroup.SetGroupNameRequest) error {
	s.namedReq = &r
	return nil
}
func (s *stubGroupService) SetGroupTopic(_ context.Context, r domainGroup.SetGroupTopicRequest) error {
	s.topicReq = &r
	return nil
}
func (s *stubGroupService) SetGroupAnnounce(_ context.Context, r domainGroup.SetGroupAnnounceRequest) error {
	s.announceReq = &r
	return nil
}
func (s *stubGroupService) SetGroupLocked(_ context.Context, r domainGroup.SetGroupLockedRequest) error {
	s.lockedReq = &r
	return nil
}
func (s *stubGroupService) SetGroupJoinApproval(_ context.Context, r domainGroup.SetGroupJoinApprovalRequest) error {
	s.approvalReq = &r
	return nil
}
func (s *stubGroupService) SetGroupMemberAddMode(_ context.Context, r domainGroup.SetGroupMemberAddModeRequest) error {
	s.addModeReq = &r
	return nil
}
func (s *stubGroupService) GetGroupRequestParticipants(_ context.Context, r domainGroup.GetGroupRequestParticipantsRequest) ([]domainGroup.GetGroupRequestParticipantsResponse, error) {
	s.joinReqsReq = &r
	return s.joinReqsResp, nil
}
func (s *stubGroupService) ManageGroupRequestParticipants(_ context.Context, r domainGroup.GroupRequestParticipantsRequest) ([]domainGroup.ParticipantStatus, error) {
	s.managedJoins = &r
	return nil, nil
}

func (s *stubGroupService) GetGroupInfoFromLink(_ context.Context, r domainGroup.GetGroupInfoFromLinkRequest) (domainGroup.GetGroupInfoFromLinkResponse, error) {
	s.linkInfoReq = &r
	return domainGroup.GetGroupInfoFromLinkResponse{GroupID: "123@g.us", Name: "Preview Group"}, nil
}
func (s *stubGroupService) SetGroupPhoto(_ context.Context, r domainGroup.SetGroupPhotoRequest) (string, error) {
	s.photoReq = &r
	if r.PhotoURL == "" {
		return "remove", nil
	}
	return "pic-1", nil
}

func TestHandleGroupDispatch(t *testing.T) {
	newHandler := func() (*stubGroupService, *GroupHandler) {
		svc := &stubGroupService{}
		return svc, InitMcpGroup(svc, &stubResolver{})
	}

	t.Run("create", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "create", "title": " T ", "participants": []any{"628"},
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.created)
		assert.Equal(t, "T", svc.created.Title)
		assert.Equal(t, []string{"628"}, svc.created.Participants)
	})

	t.Run("join_with_link", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "join_with_link", "invite_link": "http://chat.whatsapp.com/x",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.joined)
	})

	t.Run("info_from_link", func(t *testing.T) {
		svc, h := newHandler()
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "info_from_link", "invite_link": " https://chat.whatsapp.com/x ",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.linkInfoReq)
		assert.Equal(t, "https://chat.whatsapp.com/x", svc.linkInfoReq.Link)
		require.False(t, res.IsError)
		text, ok := mcpg.AsTextContent(res.Content[0])
		require.True(t, ok)
		assert.Contains(t, text.Text, "Preview Group")
	})

	t.Run("set_photo passes the URL", func(t *testing.T) {
		svc, h := newHandler()
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_photo", "group_id": "123@g.us", "photo_url": " https://x/p.jpg ",
		}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		require.NotNil(t, svc.photoReq)
		assert.Equal(t, "123@g.us", svc.photoReq.GroupID)
		assert.Equal(t, "https://x/p.jpg", svc.photoReq.PhotoURL)
		assert.Nil(t, svc.photoReq.Photo)
		assert.Equal(t, domainGroup.SetGroupPhotoResponse{PictureID: "pic-1", Message: "Updated group photo"}, res.StructuredContent)
	})

	t.Run("set_photo with blank URL does not remove the photo", func(t *testing.T) {
		svc, h := newHandler()
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_photo", "group_id": "123@g.us", "photo_url": "  ",
		}))
		require.NoError(t, err)
		assert.True(t, res.IsError)
		assert.Nil(t, svc.photoReq)
	})

	t.Run("remove_photo ignores photo_url", func(t *testing.T) {
		svc, h := newHandler()
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "remove_photo", "group_id": "123@g.us", "photo_url": "https://x/p.jpg",
		}))
		require.NoError(t, err)
		require.False(t, res.IsError)
		require.NotNil(t, svc.photoReq)
		assert.Empty(t, svc.photoReq.PhotoURL)
		assert.Equal(t, domainGroup.SetGroupPhotoResponse{PictureID: "remove", Message: "Removed group photo"}, res.StructuredContent)
	})

	t.Run("leave", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{"action": "leave", "group_id": "123@g.us"}))
		require.NoError(t, err)
		require.NotNil(t, svc.left)
	})

	t.Run("info", func(t *testing.T) {
		svc, h := newHandler()
		svc.infoResp = domainGroup.GroupInfoResponse{
			Data: map[string]any{
				"Name": "Secret Group",
			},
		}
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{"action": "info", "group_id": "123@g.us"}))
		require.NoError(t, err)
		require.NotNil(t, svc.infoReq)
		require.NotNil(t, res)
		require.NotEmpty(t, res.Content)
		text, ok := mcpg.AsTextContent(res.Content[0])
		require.True(t, ok)
		assert.Contains(t, text.Text, "Secret Group")
		assert.NotNil(t, res.StructuredContent)
	})

	t.Run("participants", func(t *testing.T) {
		svc, h := newHandler()
		svc.partsResp = domainGroup.GetGroupParticipantsResponse{
			Participants: []domainGroup.GroupParticipant{
				{JID: "628111@s.whatsapp.net", PhoneNumber: "628111"},
			},
		}
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{"action": "participants", "group_id": "123@g.us"}))
		require.NoError(t, err)
		require.NotNil(t, svc.partsReq)
		require.NotNil(t, res)
		require.NotEmpty(t, res.Content)
		text, ok := mcpg.AsTextContent(res.Content[0])
		require.True(t, ok)
		assert.Contains(t, text.Text, "628111@s.whatsapp.net")
		assert.NotNil(t, res.StructuredContent)
	})

	t.Run("participant changes map to whatsmeow actions", func(t *testing.T) {
		cases := map[string]whatsmeow.ParticipantChange{
			"add_participants":    whatsmeow.ParticipantChangeAdd,
			"remove_participants": whatsmeow.ParticipantChangeRemove,
			"promote":             whatsmeow.ParticipantChangePromote,
			"demote":              whatsmeow.ParticipantChangeDemote,
		}
		for action, want := range cases {
			svc, h := newHandler()
			_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
				"action": action, "group_id": "123@g.us", "participants": []any{"628"},
			}))
			require.NoError(t, err, action)
			require.NotNil(t, svc.managed, action)
			assert.Equal(t, want, svc.managed.Action, action)
		}
	})

	t.Run("invite_link with reset", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "invite_link", "group_id": "123@g.us", "reset": true,
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.inviteReq)
		assert.True(t, svc.inviteReq.Reset)
	})

	t.Run("set_name", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_name", "group_id": "123@g.us", "name": "N",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.namedReq)
	})

	t.Run("set_topic", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_topic", "group_id": "123@g.us", "topic": "T",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.topicReq)
	})

	t.Run("set_settings applies both flags", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_settings", "group_id": "123@g.us", "announce": true, "locked": false,
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.announceReq)
		assert.True(t, svc.announceReq.Announce)
		require.NotNil(t, svc.lockedReq)
		assert.False(t, svc.lockedReq.Locked)
	})

	t.Run("set_settings announce only", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_settings", "group_id": "123@g.us", "announce": true,
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.announceReq)
		assert.Nil(t, svc.lockedReq)
	})

	t.Run("set_settings join approval and member add mode", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "set_settings", "group_id": "123@g.us", "join_approval": false, "member_add_mode": "admin_add",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.approvalReq)
		assert.False(t, svc.approvalReq.Enabled)
		require.NotNil(t, svc.addModeReq)
		assert.Equal(t, "admin_add", svc.addModeReq.Mode)
		assert.Nil(t, svc.announceReq)
		assert.Nil(t, svc.lockedReq)
	})

	t.Run("create forwards only the settings that were sent", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "create", "title": "Launch #1", "participants": []any{"628111"}, "locked": true, "join_approval": false, "member_add_mode": "admin_add",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.created)
		assert.Nil(t, svc.created.Announce)
		require.NotNil(t, svc.created.Locked)
		assert.True(t, *svc.created.Locked)
		require.NotNil(t, svc.created.JoinApproval)
		assert.False(t, *svc.created.JoinApproval)
		assert.Equal(t, "admin_add", svc.created.MemberAddMode)
	})

	t.Run("join_requests", func(t *testing.T) {
		svc, h := newHandler()
		svc.joinReqsResp = []domainGroup.GetGroupRequestParticipantsResponse{
			{JID: "628222@s.whatsapp.net"},
		}
		res, err := h.handleGroup(deviceCtx(), callReq(map[string]any{"action": "join_requests", "group_id": "123@g.us"}))
		require.NoError(t, err)
		require.NotNil(t, svc.joinReqsReq)
		require.NotNil(t, res)
		require.NotEmpty(t, res.Content)
		text, ok := mcpg.AsTextContent(res.Content[0])
		require.True(t, ok)
		assert.Contains(t, text.Text, "628222@s.whatsapp.net")
		assert.NotNil(t, res.StructuredContent)
	})

	t.Run("manage_join_requests", func(t *testing.T) {
		svc, h := newHandler()
		_, err := h.handleGroup(deviceCtx(), callReq(map[string]any{
			"action": "manage_join_requests", "group_id": "123@g.us",
			"participants": []any{"628"}, "request_action": "approve",
		}))
		require.NoError(t, err)
		require.NotNil(t, svc.managedJoins)
		assert.Equal(t, whatsmeow.ParticipantChangeApprove, svc.managedJoins.Action)
	})
}
