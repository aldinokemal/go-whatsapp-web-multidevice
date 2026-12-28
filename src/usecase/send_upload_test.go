package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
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
	"go.mau.fi/whatsmeow/util/cbcutil"
	"go.mau.fi/whatsmeow/util/hkdfutil"
)

// mediaServerClient is a real whatsmeow client whose media host is a local server.
func mediaServerClient(t *testing.T, handler http.HandlerFunc) *whatsmeow.Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	client := &whatsmeow.Client{}
	client.SetMediaHTTPClient(server.Client())
	// The host normally comes from WhatsApp, and whatsmeow has no setter for it.
	conn := &whatsmeow.MediaConn{
		Auth: "private-test-token", TTL: 3600, FetchedAt: time.Now(),
		Hosts: []whatsmeow.MediaConnHost{{Hostname: strings.TrimPrefix(server.URL, "https://")}},
	}
	// Use the field's actual type so Set checks it if whatsmeow changes the cache.
	cache := reflect.ValueOf(client).Elem().FieldByName("mediaConnCache")
	require.True(t, cache.CanAddr(), "missing whatsmeow media connection cache")
	reflect.NewAt(cache.Type(), cache.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(conn))
	return client
}

func stagedUploadFixture(t *testing.T, data []byte) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	require.NoError(t, root.WriteFile("source", data, 0o600))
	return root
}

func TestUploadMediaFileStreamsFromDisk(t *testing.T) {
	// Several encryption blocks, with a partial one at the end.
	original := append(bytes.Repeat([]byte("video bytes "), 10_000), '!')
	user := types.NewJID("12025550101", types.DefaultUserServer)
	channel := types.NewJID("120363000000000001", types.NewsletterServer)
	upload := func(t *testing.T, to types.JID, status int) (received []byte, resp whatsmeow.UploadResponse, err error) {
		t.Helper()
		root := stagedUploadFixture(t, original)
		bodies := make(chan []byte, 1)
		client := mediaServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read upload: %v", err)
			}
			select {
			case bodies <- body:
			default:
				t.Error("unexpected second upload")
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"url":"https://example.invalid/v","direct_path":"/v","handle":"h"}`)
		})
		resp, err = NewSendService(nil).uploadMediaFile(t.Context(), client, whatsmeow.MediaVideo, filepath.Join(root.Name(), "source"), to)
		select {
		case received = <-bodies:
		default:
			t.Fatalf("upload returned without reaching the media server: %v", err)
		}
		// Chats overwrite the staged file with ciphertext. Channels leave it as plaintext.
		staged, readErr := root.ReadFile("source")
		require.NoError(t, readErr)
		require.True(t, bytes.Equal(staged, received), "expected the upload to use the staged file in place")
		return received, resp, err
	}

	t.Run("encrypted in place for a chat", func(t *testing.T) {
		received, resp, err := upload(t, user, http.StatusOK)
		require.NoError(t, err)
		require.Equal(t, "/v", resp.DirectPath)
		require.EqualValues(t, len(original), resp.FileLength)
		plainSum, sentSum := sha256.Sum256(original), sha256.Sum256(received)
		require.Equal(t, plainSum[:], resp.FileSHA256)
		require.Equal(t, sentSum[:], resp.FileEncSHA256)
		keys := hkdfutil.SHA256(resp.MediaKey, nil, []byte(whatsmeow.MediaVideo), 112)
		// The last 10 bytes authenticate the ciphertext.
		require.Greater(t, len(received), 10)
		plain, err := cbcutil.Decrypt(keys[16:48], keys[:16], received[:len(received)-10])
		require.NoError(t, err)
		require.True(t, bytes.Equal(original, plain))
	})
	t.Run("unencrypted for a channel", func(t *testing.T) {
		received, resp, err := upload(t, channel, http.StatusOK)
		require.NoError(t, err)
		require.True(t, bytes.Equal(original, received))
		require.Equal(t, "h", resp.Handle)
	})
	for _, to := range []types.JID{user, channel} {
		t.Run("failure on "+to.Server, func(t *testing.T) {
			_, resp, err := upload(t, to, http.StatusInternalServerError)
			require.ErrorAs(t, err, new(*mediaUploadError))
			require.NotContains(t, err.Error(), "private-test-token")
			require.Empty(t, resp)
		})
	}
}

func TestUploadMediaFileStaysInStagingDirectory(t *testing.T) {
	target := stagedUploadFixture(t, []byte("leave alone"))
	path := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(filepath.Join(target.Name(), "source"), path); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	_, err := NewSendService(nil).uploadMediaFile(t.Context(), nil, whatsmeow.MediaVideo, path, types.EmptyJID)
	require.EqualError(t, err, "failed to open staged media")
	contents, err := target.ReadFile("source")
	require.NoError(t, err)
	require.Equal(t, "leave alone", string(contents))
}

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
