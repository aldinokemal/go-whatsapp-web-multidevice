package rest

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestRequestStringsSurviveBufferReuse(t *testing.T) {
	app := fiber.New()
	var deviceID, messageID string
	var message send.MessageRequest
	var query struct {
		Key string `query:"key"`
	}
	app.Post("/:device_id/:message_id", func(c fiber.Ctx) error {
		deviceID = pathDeviceID(c)
		messageID = messageIDParam(c)
		if err := c.Bind().Body(&message); err != nil {
			return err
		}
		if err := c.Bind().Query(&query); err != nil {
			return err
		}
		// Overwrite the same buffers Fiber recycles for the next request.
		c.Path("/other/other")
		c.Request().PostArgs().Parse("message=other&reply_message_id=other&mentions=other")
		c.Request().URI().QueryArgs().Parse("key=other")
		return c.SendStatus(fiber.StatusOK)
	})
	req := httptest.NewRequest("POST", "/first/msgid?key=first", strings.NewReader("message=first&reply_message_id=first&mentions=first"))
	req.Header.Set("Content-Type", fiber.MIMEApplicationForm)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	require.Equal(t, "first", deviceID)
	require.Equal(t, "msgid", messageID)
	require.Equal(t, "first", message.Message)
	require.Equal(t, new("first"), message.ReplyMessageID)
	require.Equal(t, []string{"first"}, message.Mentions)
	require.Equal(t, "first", query.Key)
}

func TestBindingErrorsReturnJSON(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestSend(app, nil)
	InitRestDevice(app, nil, nil)
	InitRestNewsletter(app, nil)
	InitRestChat(app, nil)
	InitRestGroup(app, nil)
	for _, tc := range []struct{ method, path, contentType, payload, message string }{
		{"POST", "/send/message", fiber.MIMEApplicationJSON, "{", "Invalid request body"},
		{"POST", "/send/message", fiber.MIMEApplicationForm, "duration=oops", "Invalid request body"},
		{"POST", "/send/message", "text/plain", "text", "Invalid request body"},
		{"POST", "/devices/test/passkey/response", fiber.MIMEApplicationJSON, "{", "Invalid WebAuthn assertion payload"},
		{"GET", "/newsletter/directory?limit=oops", "", "", "Invalid request query"},
		{"POST", "/chat/1@g.us/pin", fiber.MIMEApplicationJSON, "{", "Invalid request body"},
		{"POST", "/labels", fiber.MIMEApplicationJSON, "{", "Invalid request body"},
		{"POST", "/devices/test/proxy/check", fiber.MIMEApplicationJSON, "{", "Invalid request body"},
		{"GET", "/group/participants", "", "", "Group ID cannot be empty"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.payload))
		req.Header.Set("Content-Type", tc.contentType)
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode, tc.path)
		var body utils.ResponseData
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		resp.Body.Close()
		require.Equal(t, "VALIDATION_ERROR", body.Code)
		require.Equal(t, tc.message, body.Message)
	}
}

type actionRequests struct {
	group.IGroupUsecase
	message.IMessageUsecase
	user.IUserUsecase
	approval group.SetGroupJoinApprovalRequest
	mode     group.SetGroupMemberAddModeRequest
	about    user.ChangeAboutRequest
	vote     message.PollVoteRequest
}

func (a *actionRequests) SetGroupJoinApproval(_ context.Context, req group.SetGroupJoinApprovalRequest) error {
	a.approval = req
	return nil
}
func (a *actionRequests) SetGroupMemberAddMode(_ context.Context, req group.SetGroupMemberAddModeRequest) error {
	a.mode = req
	return nil
}
func (a *actionRequests) ChangeAbout(_ context.Context, req user.ChangeAboutRequest) error {
	a.about = req
	return nil
}
func (a *actionRequests) PollVote(_ context.Context, req message.PollVoteRequest) (message.GenericResponse, error) {
	a.vote = req
	return message.GenericResponse{MessageID: "vote-id"}, nil
}

func TestAccountGroupAndPollActions(t *testing.T) {
	app := fiber.New()
	actions := &actionRequests{}
	InitRestUser(app, actions)
	InitRestGroup(app, actions)
	InitRestMessage(app, actions, nil)
	for path, body := range map[string]string{
		"/user/about":                   `{"about":"Available"}`,
		"/group/member-add-mode":        `{"group_id":"123@g.us","member_add_mode":"admin_add"}`,
		"/group/join-approval":          `{"group_id":"123@g.us","join_approval":false}`,
		"/message/poll%2Fone/poll-vote": `{"phone":"628123","message_id":"wrong","options":[]}`,
	} {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", fiber.MIMEApplicationJSON)
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode, path)
	}
	require.Equal(t, "Available", actions.about.About)
	require.Equal(t, group.SetGroupMemberAddModeRequest{GroupID: "123@g.us", MemberAddMode: "admin_add"}, actions.mode)
	require.Equal(t, group.SetGroupJoinApprovalRequest{GroupID: "123@g.us", JoinApproval: new(false)}, actions.approval)
	require.Equal(t, message.PollVoteRequest{MessageID: "poll/one", Phone: "628123@s.whatsapp.net", Options: []string{}}, actions.vote)
}
