package rest

import (
	"net/http/httptest"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/usecase"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestListQueryRejectsMalformedPagination(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestChat(app, nil)
	InitRestCall(app, nil)
	InitRestSchedule(app, nil)
	InitRestUser(app, usecase.NewUserService(nil))
	InitRestGroup(app, nil)
	InitRestNewsletter(app, nil)

	databasePaths := []string{"/chats", "/chat/123/messages", "/call/logs", "/send/schedules"}
	// These lists return everything for limit=0, so only the database-backed ones reject it.
	wholeListPaths := []string{"/user/my/groups", "/user/my/contacts", "/user/my/contacts/detailed", "/user/my/blocklist", "/group/participants", "/group/participant-requests", "/user/my/newsletters", "/newsletter/live-updates"}
	malformed := []string{"limit=", "limit=not-an-int", "limit=1.2", "offset=", "offset=abc", "offset=99999999999999999999"}
	cases := map[string][]string{}
	for _, path := range databasePaths {
		cases[path] = append([]string{"limit=0"}, malformed...)
	}
	for _, path := range wholeListPaths {
		cases[path] = malformed
	}
	for path, queries := range cases {
		for _, query := range queries {
			t.Run(path+"?"+query, func(t *testing.T) {
				resp, err := app.Test(httptest.NewRequest("GET", path+"?group_id=123@g.us&"+query, nil))
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
			})
		}
	}
}

func TestChatListsRejectMalformedBoolean(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestChat(app, nil)
	for _, path := range []string{
		"/chats?archived=",
		"/chats?has_media=maybe",
		"/chat/123/messages?is_from_me=maybe",
		"/chat/123/messages?media_only=",
	} {
		t.Run(path, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest("GET", path, nil))
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
		})
	}
}

func TestNewsletterRoutesRejectMalformedPageParameters(t *testing.T) {
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestNewsletter(app, nil)
	for path, queries := range map[string][]string{
		"/newsletter/directory":       {"limit=0", "limit=", "limit=x", "limit=1.1"},
		"/newsletter/messages":        {"count=0", "count=", "count=x", "before=", "before=x"},
		"/newsletter/message-updates": {"count=0", "count=0.5", "after=", "after=x", "since=", "since=x", "since=9223372036854775808"},
	} {
		for _, query := range queries {
			t.Run(path+"?"+query, func(t *testing.T) {
				resp, err := app.Test(httptest.NewRequest("GET", path+"?"+query, nil))
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
			})
		}
	}
}
