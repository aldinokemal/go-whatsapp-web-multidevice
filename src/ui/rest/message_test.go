package rest

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type playedMessageServiceStub struct {
	domainMessage.IMessageUsecase
	request *domainMessage.MarkAsPlayedRequest
}

func (stub *playedMessageServiceStub) MarkAsPlayed(_ context.Context, request domainMessage.MarkAsPlayedRequest) (domainMessage.GenericResponse, error) {
	stub.request = &request
	return domainMessage.GenericResponse{MessageID: request.MessageID, Status: "played"}, nil
}

func TestMarkAsPlayedRouteDelegatesToMessageService(t *testing.T) {
	app := fiber.New()
	service := &playedMessageServiceStub{}
	InitRestMessage(app, service, nil)

	request := httptest.NewRequest(
		"POST",
		"/message/voice-message-1/played",
		strings.NewReader(`{"phone":"628123456789"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	response, err := app.Test(request)

	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, response.StatusCode)
	require.NotNil(t, service.request)
	require.Equal(t, "voice-message-1", service.request.MessageID)
	require.Equal(t, "628123456789@s.whatsapp.net", service.request.Phone)
}

func TestPublicStaticPath(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		want     string
	}{
		{
			name:     "media file under statics",
			filePath: "statics/media/628123/2026-06-09/audio file.ogg",
			want:     "/statics/media/628123/2026-06-09/audio%20file.ogg",
		},
		{
			name:     "windows separators",
			filePath: "statics\\media\\628123\\2026-06-09\\voice.ogg",
			want:     "/statics/media/628123/2026-06-09/voice.ogg",
		},
		{
			name:     "outside statics",
			filePath: "storages/audio.ogg",
			want:     "",
		},
		{
			name:     "path traversal",
			filePath: "../../etc/passwd",
			want:     "",
		},
		{
			name:     "empty path",
			filePath: "",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deviceapi.StoredFilePath(t.Context(), tt.filePath); got != tt.want {
				t.Fatalf("StoredFilePath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPublicStaticFileURLUsesRequestScheme(t *testing.T) {
	oldBasePath := config.AppBasePath
	config.AppBasePath = "/api"
	defer func() {
		config.AppBasePath = oldBasePath
	}()

	app := fiber.New()
	app.Get("/url", func(c fiber.Ctx) error {
		return c.SendString(publicStaticFileURL(c, "statics/media/photo.jpg"))
	})

	resp, err := app.Test(httptest.NewRequest("GET", "http://example.com/url", nil))
	require.NoError(t, err)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "http://example.com/api/statics/media/photo.jpg", string(body))
}

// TestPublicStaticFileURLKeepsRequestPort guards against dropping the port the
// client actually connected to, which makes the returned URL unreachable when
// the app is served on a non-default port.
func TestPublicStaticFileURLKeepsRequestPort(t *testing.T) {
	app := fiber.New()
	app.Get("/url", func(c fiber.Ctx) error {
		return c.SendString(publicStaticFileURL(c, "statics/media/photo.jpg"))
	})

	resp, err := app.Test(httptest.NewRequest("GET", "http://172.168.0.101:3000/url", nil))
	require.NoError(t, err)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "http://172.168.0.101:3000/statics/media/photo.jpg", string(body))
}

type pinRouteStub struct {
	domainMessage.IMessageUsecase
	request domainMessage.PinRequest
	device  *whatsapp.DeviceInstance
}

func (s *pinRouteStub) PinMessage(ctx context.Context, req domainMessage.PinRequest) (domainMessage.GenericResponse, error) {
	s.request = req
	s.device, _ = whatsapp.DeviceFromContext(ctx)
	return domainMessage.GenericResponse{MessageID: req.MessageID, Status: "request sent"}, nil
}

func TestPinMessageRoutes(t *testing.T) {
	device := whatsapp.NewDeviceInstance("pin-device", nil, nil)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.SetContext(whatsapp.ContextWithDevice(c.Context(), device))
		return c.Next()
	})
	svc := &pinRouteStub{}
	InitRestMessage(app, svc, nil)
	for _, tc := range []struct {
		action   string
		body     string
		duration *uint32
	}{
		{"pin", `{"phone":"6281234","duration":86400,"is_pinned":false,"message_id":"other"}`, new(domainMessage.PinDuration24Hours)},
		{"unpin", `{"phone":"6281234","is_pinned":true}`, nil},
	} {
		t.Run(tc.action, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/message/original/"+tc.action, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, fiber.StatusOK, resp.StatusCode)
			require.Same(t, device, svc.device)
			require.Equal(t, domainMessage.PinRequest{MessageID: "original", Phone: "6281234@s.whatsapp.net", IsPinned: tc.action == "pin", Duration: tc.duration}, svc.request)
			var envelope struct {
				Code    string
				Message string
				Results domainMessage.GenericResponse
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
			require.Equal(t, "SUCCESS", envelope.Code)
			require.Equal(t, "request sent", envelope.Message)
			require.Equal(t, domainMessage.GenericResponse{MessageID: "original", Status: "request sent"}, envelope.Results)
		})
	}
	for _, action := range []string{"pin", "unpin"} {
		req := httptest.NewRequest("POST", "/message/original/"+action, nil)
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	}
}
