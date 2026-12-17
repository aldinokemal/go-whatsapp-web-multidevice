package rest

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
)

type communityRequests struct {
	group.IGroupUsecase
	created   group.CreateGroupRequest
	linked    group.CommunityGroupRequest
	unlinked  group.CommunityGroupRequest
	subGroups group.GetCommunitySubGroupsRequest
	added     group.ParticipantRequest
}

func (c *communityRequests) CreateGroup(_ context.Context, req group.CreateGroupRequest) (string, error) {
	c.created = req
	return "1@g.us", nil
}
func (c *communityRequests) LinkGroup(_ context.Context, req group.CommunityGroupRequest) error {
	c.linked = req
	return nil
}
func (c *communityRequests) UnlinkGroup(_ context.Context, req group.CommunityGroupRequest) error {
	c.unlinked = req
	return nil
}
func (c *communityRequests) GetCommunitySubGroups(_ context.Context, req group.GetCommunitySubGroupsRequest) (group.CommunitySubGroupsResponse, error) {
	c.subGroups = req
	return group.CommunitySubGroupsResponse{}, nil
}
func (c *communityRequests) ManageParticipant(_ context.Context, req group.ParticipantRequest) ([]group.ParticipantStatus, error) {
	c.added = req
	return nil, nil
}

// Numeric community and group IDs gain the @g.us suffix like other group routes.
func TestCommunityRoutesBindRequests(t *testing.T) {
	app := fiber.New()
	svc := &communityRequests{}
	InitRestGroup(app, svc)
	const community, child = "120363025246125486", "120363025246125487"
	for path, body := range map[string]string{
		"/group":                  `{"title":"G","participants":["628"],"community_id":"` + community + `"}`,
		"/group/community/link":   `{"community_id":"` + community + `","group_id":"` + child + `"}`,
		"/group/community/unlink": `{"community_id":"` + community + `","group_id":"` + child + `"}`,
		"/group/participants":     `{"group_id":"` + child + `","participants":["628"],"send_invite":true,"invite_caption":"Join us"}`,
	} {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", fiber.MIMEApplicationJSON)
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode, path)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/group/community/sub-groups?community_id="+community+"&limit=5", nil))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode)

	want := group.CommunityGroupRequest{CommunityID: community + "@g.us", GroupID: child + "@g.us"}
	require.Equal(t, community+"@g.us", svc.created.CommunityID)
	require.Equal(t, want, svc.linked)
	require.Equal(t, want, svc.unlinked)
	require.Equal(t, group.GetCommunitySubGroupsRequest{CommunityID: community + "@g.us", Limit: 5}, svc.subGroups)
	require.Equal(t, group.ParticipantRequest{GroupID: child + "@g.us", Participants: []string{"628"}, Action: whatsmeow.ParticipantChangeAdd, SendInvite: true, InviteCaption: "Join us"}, svc.added)
}
