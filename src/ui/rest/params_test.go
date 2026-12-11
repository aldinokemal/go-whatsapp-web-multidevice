package rest

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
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
	InitRestDevice(app, nil)
	InitRestNewsletter(app, nil)
	for _, tc := range []struct{ method, path, contentType, payload, message string }{
		{"POST", "/send/message", fiber.MIMEApplicationJSON, "{", "Invalid request body"},
		{"POST", "/send/message", fiber.MIMEApplicationForm, "duration=oops", "Invalid request body"},
		{"POST", "/send/message", "text/plain", "text", "Invalid request body"},
		{"POST", "/devices/test/passkey/response", fiber.MIMEApplicationJSON, "{", "Invalid WebAuthn assertion payload"},
		{"GET", "/newsletter/directory?limit=oops", "", "", "Invalid request query"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.payload))
		req.Header.Set("Content-Type", tc.contentType)
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode, tc.path)
		var body utils.ResponseData
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		resp.Body.Close()
		require.Equal(t, "INVALID_REQUEST", body.Code)
		require.Equal(t, tc.message, body.Message)
	}
}
