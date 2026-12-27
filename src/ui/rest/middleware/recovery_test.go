package middleware

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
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
