package rest

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

type stubCalls struct{ domainCall.ICallUsecase }

func (stubCalls) CallStatus(_ context.Context, details bool) (domainCall.CallStatus, error) {
	status := domainCall.CallStatus{CallID: "one", State: "ended"}
	if details {
		status.Details = &domainCall.CallDetails{EndReason: "server_error", EndCode: "463", Media: &domainCall.MediaStats{RelayPort: 3480, Codec: "mlow", MissingAudio: 2, DecodeError: "bad_frame-50"}}
	}
	return status, nil
}

func TestCallStatusDetailsAreOptIn(t *testing.T) {
	enabled := config.WhatsappVoIPEnabled
	t.Cleanup(func() { config.WhatsappVoIPEnabled = enabled })
	config.WhatsappVoIPEnabled = true
	app := fiber.New()
	app.Use(middleware.Recovery())
	InitRestCall(app, stubCalls{})

	const plain = `{"call_id":"one","state":"ended","received_frames":0,"audio_detected":false}`
	const details = `{"call_id":"one","state":"ended","received_frames":0,"audio_detected":false,"details":{"end_reason":"server_error","end_code":"463","media":{"relay_port":3480,"codec":"mlow","packets_sent":0,"packets_received":0,"auth_failures":0,"unknown_payloads":0,"late_audio":0,"decode_failures":0}}}`
	for query, want := range map[string]string{"": plain, "?details=false": plain, "?details=true": details} {
		resp, err := app.Test(httptest.NewRequest("GET", "/call/status"+query, nil))
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
		require.Equal(t, `{"code":"SUCCESS","message":"Voice call status","results":`+want+`}`, string(body), query)
	}
	resp, err := app.Test(httptest.NewRequest("GET", "/call/status?details=all", nil))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 400, resp.StatusCode)
}
