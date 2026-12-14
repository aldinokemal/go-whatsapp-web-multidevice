package usecase

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestUploadFailureKeepsSignedURLPrivate(t *testing.T) {
	ctx := scopeContext(scopeDeviceA)
	base := NewSendService(nil)
	base.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
	cause := &url.Error{Op: "Post", URL: "https://example.invalid/media?auth=private-test-token", Err: io.ErrUnexpectedEOF}
	base.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{}, fmt.Errorf("failed to execute request: %w", cause)
	}

	t.Run("REST response and log", func(t *testing.T) {
		var body, logs bytes.Buffer
		output := logrus.StandardLogger().Out
		logrus.SetOutput(&logs)
		defer logrus.SetOutput(output)
		app := fiber.New()
		defer app.Shutdown()
		app.Use(middleware.Recovery(), func(c fiber.Ctx) error { c.SetContext(ctx); return c.Next() })
		rest.InitRestSend(app, base)
		form := multipart.NewWriter(&body)
		require.NoError(t, form.WriteField("phone", "12025550101"))
		part, err := form.CreateFormFile("file", "test.txt")
		require.NoError(t, err)
		_, err = io.WriteString(part, "fixture")
		require.NoError(t, err)
		require.NoError(t, form.Close())
		req := httptest.NewRequest(http.MethodPost, "/send/file", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		res, err := app.Test(req)
		require.NoError(t, err)
		defer res.Body.Close()
		payload, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusInternalServerError, res.StatusCode)
		require.Contains(t, string(payload), "upload")
		require.NotContains(t, string(payload), cause.URL)
		require.NotContains(t, logs.String(), "private-test-token")
	})

	t.Run("scheduled retry and last error", func(t *testing.T) {
		scheduler, repo := newScheduleTestService(t, base)
		file, cleanup, err := utils.NewMultipartFile("file", "test.txt", "text/plain", strings.NewReader("fixture"))
		require.NoError(t, err)
		t.Cleanup(cleanup)
		req := send.FileRequest{BaseRequest: send.BaseRequest{Phone: "12025550101"}, File: file}
		options := send.ScheduleOptions{ScheduledAt: scheduleTestNow.Add(time.Hour).Format(time.RFC3339), Timezone: "UTC"}
		receipt, err := scheduler.Create(ctx, "file", req.Phone, "test", options, req, file)
		require.NoError(t, err)
		err = scheduler.deliver(ctx, reclaimScheduleTestJob(t, repo, "lease"))
		require.ErrorIs(t, err, cause)
		require.NotContains(t, err.Error(), "private-test-token")
		job, err := scheduler.Get(ctx, receipt.ScheduleID)
		require.NoError(t, err)
		require.Equal(t, 1, job.Attempts)
		require.Contains(t, job.LastError, "upload")
		require.NotContains(t, job.LastError, "private-test-token")
	})
}
