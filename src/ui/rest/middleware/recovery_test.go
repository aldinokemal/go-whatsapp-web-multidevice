package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/types"
)

func TestDeviceStateFailuresDoNotChallengeCredentials(t *testing.T) {
	for _, failure := range []error{pkgError.ErrNotConnected, pkgError.ErrNotLoggedIn, pkgError.ErrWaCLI, pkgError.ErrReconnect} {
		app := fiber.New()
		app.Use(Recovery())
		app.Get("/device", func(fiber.Ctx) error { panic(failure) })
		resp, err := app.Test(httptest.NewRequest("GET", "/device", nil))
		require.NoError(t, err)
		require.Equal(t, fiber.StatusConflict, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Contains(t, string(body), "DEVICE_NOT_READY")
	}
}

func TestRecoveryMapsWrappedDeadlineToGatewayTimeout(t *testing.T) {
	app := fiber.New()
	app.Use(Recovery())
	app.Get("/slow", func(c fiber.Ctx) error {
		panic(fmt.Errorf("failed to check 628123 on WhatsApp: %w", context.DeadlineExceeded))
	})

	resp, err := app.Test(httptest.NewRequest("GET", "/slow", nil))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, fiber.StatusGatewayTimeout, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"code":"GATEWAY_TIMEOUT","message":"Request timed out waiting for WhatsApp server response"}`, string(body))
}

// failedRecipientLookup fails both lookup steps, or only the second one.
type failedRecipientLookup struct {
	err        error
	secondStep bool
}

func (l failedRecipientLookup) IsOnWhatsApp(context.Context, []string) ([]types.IsOnWhatsAppResponse, error) {
	if l.secondStep {
		return nil, nil
	}
	return nil, l.err
}

func (l failedRecipientLookup) GetUserInfo(context.Context, []types.JID) (map[types.JID]types.UserInfo, error) {
	return nil, l.err
}

func streamError(code, conflict string) error {
	node := &waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": code}}
	if conflict != "" {
		node.Content = []waBinary.Node{{Tag: "conflict", Attrs: waBinary.Attrs{"type": conflict}}}
	}
	return &whatsmeow.DisconnectedError{Action: "info query", Node: node}
}

func TestRecipientLookupFailureResponses(t *testing.T) {
	const retryable, permanent = "RECIPIENT_LOOKUP_FAILED", "INTERNAL_SERVER_ERROR"
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"lookup deadline", context.DeadlineExceeded, 503, retryable},
		{"info query timeout", whatsmeow.ErrIQTimedOut, 503, retryable},
		{"not connected", whatsmeow.ErrNotConnected, 503, retryable},
		{"disconnected", &whatsmeow.DisconnectedError{Action: "info query"}, 503, retryable},
		{"server restart", streamError("503", ""), 503, retryable},
		{"session rejected", streamError("401", ""), 500, permanent},
		{"device removed", streamError("401", "device_removed"), 500, permanent},
		{"session replaced", streamError("", "replaced"), 500, permanent},
		{"socket closed", socket.ErrSocketClosed, 503, retryable},
		{"closed websocket write", fmt.Errorf("write: %w", net.ErrClosed), 503, retryable},
		{"reset during write", &net.OpError{Op: "write", Net: "tcp", Err: syscall.ECONNRESET}, 503, retryable},
		{"broken pipe", &net.OpError{Op: "write", Net: "tcp", Err: syscall.EPIPE}, 503, retryable},
		{"rate limit", whatsmeow.ErrIQRateOverLimit, 503, retryable},
		{"WhatsApp unavailable", whatsmeow.ErrIQServiceUnavailable, 503, retryable},
		{"bad request", whatsmeow.ErrIQBadRequest, 500, permanent},
		{"forbidden", whatsmeow.ErrIQForbidden, 500, permanent},
		{"canceled", context.Canceled, 500, permanent},
		{"unknown", errors.New("unknown"), 500, permanent},
	} {
		for _, secondStep := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/second step %t", tc.name, secondStep), func(t *testing.T) {
				app := fiber.New()
				app.Use(Recovery())
				app.Get("/", func(c fiber.Ctx) error {
					_, _, err := utils.ResolveOnWhatsapp(c.Context(), failedRecipientLookup{tc.err, secondStep}, types.NewJID("628123", types.DefaultUserServer))
					require.ErrorIs(t, err, tc.err)
					panic(err)
				})
				resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
				require.NoError(t, err)
				defer resp.Body.Close()
				var body utils.ResponseData
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
				require.Equal(t, tc.status, resp.StatusCode)
				require.Equal(t, tc.code, body.Code)
			})
		}
	}
}

func TestRecoveryMapsUnregisteredRecipientToInvalidJID(t *testing.T) {
	app := fiber.New()
	app.Use(Recovery())
	app.Post("/send/message", func(fiber.Ctx) error {
		panic(fmt.Errorf("%w: no LID found for 628123@s.whatsapp.net from server", whatsmeow.ErrRecipientNotOnWhatsApp))
	})

	resp, err := app.Test(httptest.NewRequest("POST", "/send/message", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Contains(t, string(body), "INVALID_JID")
}

func TestRecoveryTellsWhenAPacedSendCanBeRetried(t *testing.T) {
	app := fiber.New()
	app.Use(Recovery())
	app.Post("/send/message", func(fiber.Ctx) error {
		panic(pkgError.SendPacingError{Reason: "the daily allowance of 20 sends is used up", RetryAfter: 90*time.Second + time.Millisecond})
	})

	resp, err := app.Test(httptest.NewRequest("POST", "/send/message", nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusTooManyRequests, resp.StatusCode)
	require.Equal(t, "91", resp.Header.Get(fiber.HeaderRetryAfter))
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.JSONEq(t, `{"code":"SEND_PACING_LIMITED","message":"Send pacing: the daily allowance of 20 sends is used up. Retry in 91 seconds.","results":{"retry_after":91}}`, string(body))
}
