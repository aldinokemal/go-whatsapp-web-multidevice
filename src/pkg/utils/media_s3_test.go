package utils

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestS3PublicURLKeepsFetchDeadline(t *testing.T) {
	t.Chdir(t.TempDir())
	old, auth := mediastore.Remote, config.AppStaticsRequireAuth
	t.Cleanup(func() { mediastore.Remote, config.AppStaticsRequireAuth = old, auth })
	config.AppStaticsRequireAuth = false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "8")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()
	store, err := mediastore.NewS3(mediastore.S3Config{
		Bucket: "test", Endpoint: server.URL, ForcePathStyle: true, AccessKeyID: "id", SecretAccessKey: "secret",
	})
	require.NoError(t, err)
	mediastore.Remote = store
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/statics/media/photo.jpg", nil)
	require.NoError(t, err)
	resp, err := doUntrusted(newUntrustedHTTPClient(200*time.Millisecond), req)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, req.Context().Err(), "the caller's context must remain usable")
}

func TestS3VerifiedMedia(t *testing.T) {
	t.Chdir(t.TempDir())
	old := mediastore.Remote
	t.Cleanup(func() { mediastore.Remote = old })
	data := bytes.Repeat([]byte("verified media"), 8192)
	var uploads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploads.Add(1)
		assert.Equal(t, "PUT", r.Method)
		assert.True(t, strings.HasPrefix(r.URL.Path, "/bucket/gowa/media/"))
		assert.Equal(t, "image/jpeg", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, data, body)
		if strings.Contains(r.URL.Path, "/fail/") {
			http.Error(w, "sensitive provider text", http.StatusForbidden)
		}
	}))
	defer server.Close()
	remote, err := mediastore.NewS3(mediastore.S3Config{
		Endpoint: server.URL, Bucket: "bucket", AccessKeyID: "id", SecretAccessKey: "secret", ForcePathStyle: true,
	})
	require.NoError(t, err)
	mediastore.Remote = remote
	image := &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg; name=test.jpg"), MediaKey: bytes.Repeat([]byte{1}, 32)}
	var temp string
	download := func(file *os.File) error {
		temp = file.Name()
		_, err := file.Write(data) // Leave the cursor at EOF as whatsmeow does.
		return err
	}
	stored, err := storeDownloadedMedia(t.Context(), config.PathMedia, image, download)
	require.NoError(t, err)
	require.EqualValues(t, len(data), stored.FileSize)
	require.Equal(t, filepath.Clean(os.TempDir()), filepath.Dir(temp))
	require.NoFileExists(t, temp)
	require.NoFileExists(t, stored.MediaPath)

	// An expired attachment recovered from the phone uses the byte path.
	wire := encryptTestMedia(t, data, image.MediaKey, whatsmeow.MediaImage)
	cdn := &fakeMediaDownloader{hosts: []string{"cdn.example"}, responses: map[string]func() (*http.Response, error){"cdn.example": okResponse(wire)}}
	recovered, err := downloadReuploadedMedia(t.Context(), cdn, "/reupload", image, config.PathMedia+"/123/2026-01-01")
	require.NoError(t, err)
	require.EqualValues(t, len(data), recovered.FileSize)
	require.NoFileExists(t, recovered.MediaPath)

	_, err = storeDownloadedMedia(t.Context(), config.PathMedia+"/fail", image, download)
	require.EqualError(t, err, "S3 upload failed (HTTP 403)")
	require.False(t, IsExpiredMediaError(err))
	require.NoFileExists(t, temp)
	require.NoDirExists(t, config.PathMedia)
	_, err = storeDownloadedMedia(t.Context(), config.PathMedia, image, func(f *os.File) error {
		temp = f.Name()
		return whatsmeow.ErrInvalidMediaSHA256
	})
	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaSHA256)
	require.NoFileExists(t, temp)

	for _, dir := range []string{config.PathStorages, config.PathSendItems, config.PathMedia + "-private"} {
		require.NoError(t, os.MkdirAll(dir, 0700))
		local, err := storeDownloadedMedia(t.Context(), dir, image, download)
		require.NoError(t, err)
		require.Equal(t, dir, filepath.ToSlash(filepath.Dir(local.MediaPath)))
		require.FileExists(t, local.MediaPath)
	}
	require.EqualValues(t, 3, uploads.Load())
}
