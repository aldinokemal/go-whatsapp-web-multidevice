package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestChatJIDParamDecodesPercentEncoding(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "percent-encoded group JID",
			path: "/chat/120363151317289139%40g.us/messages",
			want: "120363151317289139@g.us",
		},
		{
			name: "raw group JID",
			path: "/chat/120363151317289139@g.us/messages",
			want: "120363151317289139@g.us",
		},
		{
			name: "percent-encoded user JID",
			path: "/chat/6289685028129%40s.whatsapp.net/messages",
			want: "6289685028129@s.whatsapp.net",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			var got string
			app.Get("/chat/:chat_jid/messages", func(c fiber.Ctx) error {
				jid, err := chatJIDParam(c)
				require.NoError(t, err)
				got = jid
				return c.SendStatus(fiber.StatusOK)
			})

			resp, err := app.Test(httptest.NewRequest("GET", tt.path, nil))
			require.NoError(t, err)
			require.Equal(t, fiber.StatusOK, resp.StatusCode)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestChatJIDParamRejectsMalformedEscape(t *testing.T) {
	app := fiber.New()
	// The decode error path responds before the service is touched, so a
	// zero-value controller is enough to exercise the real handler.
	controller := &Chat{}
	app.Get("/chat/:chat_jid/messages", controller.GetChatMessages)

	req := httptest.NewRequest("GET", "/chat/placeholder/messages", nil)
	// httptest.NewRequest rejects invalid escapes up front, so smuggle the
	// malformed URI past net/url via the Opaque field.
	req.URL.Opaque = "/chat/%zz/messages"

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var envelope utils.ResponseData
	require.NoError(t, json.Unmarshal(body, &envelope), "error must be the JSON envelope, got: %s", body)
	require.Equal(t, "BAD_REQUEST", envelope.Code)
	require.Contains(t, envelope.Message, "invalid chat_jid path parameter")
}

// requestChatHistorySpy is a minimal domainChat.IChatUsecase stub that only
// records the RequestChatHistory call, for exercising the REST handler alone.
type requestChatHistorySpy struct {
	lastRequest domainChat.RequestChatHistoryRequest
	lastRead    domainChat.MarkChatAsReadRequest
	lastJID     string
	lastMute    domainChat.MuteChatRequest
	calls       int
}

func (s *requestChatHistorySpy) ListChats(context.Context, domainChat.ListChatsRequest) (domainChat.ListChatsResponse, error) {
	return domainChat.ListChatsResponse{}, nil
}

func (s *requestChatHistorySpy) GetChatMessages(context.Context, domainChat.GetChatMessagesRequest) (domainChat.GetChatMessagesResponse, error) {
	return domainChat.GetChatMessagesResponse{}, nil
}

func (s *requestChatHistorySpy) PinChat(_ context.Context, req domainChat.PinChatRequest) (domainChat.PinChatResponse, error) {
	s.lastJID = req.ChatJID
	return domainChat.PinChatResponse{}, nil
}

func (s *requestChatHistorySpy) SetDisappearingTimer(_ context.Context, req domainChat.SetDisappearingTimerRequest) (domainChat.SetDisappearingTimerResponse, error) {
	s.lastJID = req.ChatJID
	return domainChat.SetDisappearingTimerResponse{}, nil
}

func (s *requestChatHistorySpy) DeleteChat(_ context.Context, req domainChat.DeleteChatRequest) error {
	s.lastJID = req.ChatJID
	return nil
}

func (s *requestChatHistorySpy) ArchiveChat(_ context.Context, req domainChat.ArchiveChatRequest) (domainChat.ArchiveChatResponse, error) {
	s.lastJID = req.ChatJID
	return domainChat.ArchiveChatResponse{}, nil
}

func TestChatActionsUseRouteJID(t *testing.T) {
	for _, action := range []string{"pin", "archive", "disappearing", "delete"} {
		t.Run(action, func(t *testing.T) {
			app := fiber.New()
			spy := &requestChatHistorySpy{}
			InitRestChat(app, spy)
			req := httptest.NewRequest("POST", "/chat/123%40g.us/"+action, strings.NewReader(`{"chat_jid":"456@g.us"}`))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, fiber.StatusOK, resp.StatusCode)
			require.Equal(t, "123@g.us", spy.lastJID)
		})
	}
}

func (s *requestChatHistorySpy) MarkChatAsRead(_ context.Context, request domainChat.MarkChatAsReadRequest) (domainChat.MarkChatAsReadResponse, error) {
	s.calls++
	s.lastRead = request
	return domainChat.MarkChatAsReadResponse{Status: "success", ChatJID: request.ChatJID}, nil
}

func (s *requestChatHistorySpy) MuteChat(_ context.Context, request domainChat.MuteChatRequest) (domainChat.MuteChatResponse, error) {
	s.calls++
	s.lastMute = request
	return domainChat.MuteChatResponse{Status: "success", ChatJID: request.ChatJID}, nil
}

func (s *requestChatHistorySpy) RequestChatHistory(_ context.Context, request domainChat.RequestChatHistoryRequest) (domainChat.RequestChatHistoryResponse, error) {
	s.calls++
	s.lastRequest = request
	return domainChat.RequestChatHistoryResponse{Status: "requested", ChatJID: request.ChatJID}, nil
}

// TestRequestChatHistoryAllowsEmptyBody pins the fix for Fiber v3.4.0's
// Bind().Body() rejecting a bodyless request with no Content-Type: the
// optional body must not require a Content-Type to fall back to defaults.
func TestRequestChatHistoryAllowsEmptyBody(t *testing.T) {
	app := fiber.New()
	spy := &requestChatHistorySpy{}
	controller := &Chat{Service: spy}
	app.Post("/chat/:chat_jid/history", controller.RequestChatHistory)

	req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/history", nil)

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	require.Equal(t, 1, spy.calls)
	require.Equal(t, "6289685028129@s.whatsapp.net", spy.lastRequest.ChatJID)
}

// TestRequestChatHistoryIgnoresConflictingBodyChatJID pins the fix that the
// route chat_jid is authoritative: a body chat_jid must never override the
// storage lookup / history request target.
func TestRequestChatHistoryIgnoresConflictingBodyChatJID(t *testing.T) {
	app := fiber.New()
	spy := &requestChatHistorySpy{}
	controller := &Chat{Service: spy}
	app.Post("/chat/:chat_jid/history", controller.RequestChatHistory)

	body := `{"chat_jid":"other@s.whatsapp.net","count":50}`
	req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/history", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	require.Equal(t, 1, spy.calls)
	require.Equal(t, "6289685028129@s.whatsapp.net", spy.lastRequest.ChatJID)
	require.Equal(t, 50, spy.lastRequest.Count)
}

func TestMarkChatAsReadUsesRouteJIDAndBody(t *testing.T) {
	app := fiber.New()
	spy := &requestChatHistorySpy{}
	controller := &Chat{Service: spy}
	app.Post("/chat/:chat_jid/read", controller.MarkChatAsRead)

	for _, read := range []bool{true, false} {
		body := fmt.Sprintf(`{"chat_jid":"other@s.whatsapp.net","read":%t}`, read)
		req := httptest.NewRequest("POST", "/chat/120363025982934543%40g.us/read", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Equal(t, "120363025982934543@g.us", spy.lastRead.ChatJID)
		require.NotNil(t, spy.lastRead.Read)
		require.Equal(t, read, *spy.lastRead.Read)
	}
	require.Equal(t, 2, spy.calls)
}

func TestMarkChatAsReadKeepsMissingFlagNil(t *testing.T) {
	for _, body := range []string{`{}`, `{"read":null}`} {
		app := fiber.New()
		spy := &requestChatHistorySpy{}
		controller := &Chat{Service: spy}
		app.Post("/chat/:chat_jid/read", controller.MarkChatAsRead)

		req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/read", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Nil(t, spy.lastRead.Read, "body %s must not turn into mark as unread", body)
	}
}

func TestMuteChatUsesRouteJIDAndBody(t *testing.T) {
	app := fiber.New()
	spy := &requestChatHistorySpy{}
	controller := &Chat{Service: spy}
	app.Post("/chat/:chat_jid/mute", controller.MuteChat)

	body := `{"chat_jid":"other@s.whatsapp.net","muted":true,"duration_seconds":28800}`
	req := httptest.NewRequest("POST", "/chat/120363025982934543%40g.us/mute", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusOK, resp.StatusCode)
	require.Equal(t, 1, spy.calls)
	require.Equal(t, "120363025982934543@g.us", spy.lastMute.ChatJID)
	require.NotNil(t, spy.lastMute.Muted)
	require.True(t, *spy.lastMute.Muted)
	require.Equal(t, int64(28800), spy.lastMute.DurationSeconds)
}

func TestMuteChatKeepsMissingFlagNil(t *testing.T) {
	for _, body := range []string{`{"duration_seconds":28800}`, `{"muted":null}`} {
		app := fiber.New()
		spy := &requestChatHistorySpy{}
		controller := &Chat{Service: spy}
		app.Post("/chat/:chat_jid/mute", controller.MuteChat)

		req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/mute", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Nil(t, spy.lastMute.Muted, "body %s must not turn into an unmute", body)
	}
}

func TestMuteChatDurationNullOmittedAndZero(t *testing.T) {
	send := func(body string) (*requestChatHistorySpy, int, string) {
		app := fiber.New()
		spy := &requestChatHistorySpy{}
		controller := &Chat{Service: spy}
		app.Post("/chat/:chat_jid/mute", controller.MuteChat)

		req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/mute", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return spy, resp.StatusCode, string(raw)
	}

	t.Run("explicit null is rejected before the usecase", func(t *testing.T) {
		for _, request := range []string{
			`{"muted":true,"duration_seconds":null}`,
			`{"muted":true,"DURATION_SECONDS":null}`, // binding matches keys without regard to case
		} {
			spy, status, body := send(request)
			require.Equal(t, fiber.StatusBadRequest, status, request)
			require.Contains(t, body, "duration_seconds cannot be null")
			require.Equal(t, 0, spy.calls, "no mute patch may be sent for %s", request)
		}
	})

	t.Run("omitted duration keeps the always default", func(t *testing.T) {
		spy, status, _ := send(`{"muted":true}`)
		require.Equal(t, fiber.StatusOK, status)
		require.Equal(t, 1, spy.calls)
		require.Equal(t, int64(0), spy.lastMute.DurationSeconds)
	})

	t.Run("explicit zero still means always", func(t *testing.T) {
		spy, status, _ := send(`{"muted":true,"duration_seconds":0}`)
		require.Equal(t, fiber.StatusOK, status)
		require.Equal(t, 1, spy.calls)
		require.Equal(t, int64(0), spy.lastMute.DurationSeconds)
	})
}

func TestMuteChatRejectsNonJSONBody(t *testing.T) {
	for _, contentType := range []string{"application/x-www-form-urlencoded", "text/plain", ""} {
		app := fiber.New()
		spy := &requestChatHistorySpy{}
		controller := &Chat{Service: spy}
		app.Post("/chat/:chat_jid/mute", controller.MuteChat)

		req := httptest.NewRequest("POST", "/chat/6289685028129%40s.whatsapp.net/mute", strings.NewReader("muted=true&duration_seconds=28800"))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "content type %q", contentType)
		require.Equal(t, 0, spy.calls, "no mute patch may be sent for content type %q", contentType)
	}
}
