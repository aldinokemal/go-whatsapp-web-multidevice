package cmd

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/mediastore"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestMediaStorageConfig(t *testing.T) {
	oldMode, oldRemote := config.MediaStorage, mediastore.Remote
	t.Cleanup(func() { config.MediaStorage, mediastore.Remote = oldMode, oldRemote })
	viper.AutomaticEnv()
	require.Equal(t, "local", config.MediaStorage)
	t.Setenv("S3_FORCE_PATH_STYLE", "typo")
	require.NoError(t, loadMediaStorage())
	require.Nil(t, mediastore.Remote)
	config.MediaStorage = "other"
	require.ErrorContains(t, loadMediaStorage(), "MEDIA_STORAGE")
	config.MediaStorage = "S3"
	for _, pair := range [][2]string{
		{"S3_FORCE_PATH_STYLE", "typo"}, {"S3_BUCKET", "../private"}, {"S3_ACCESS_KEY_ID", " "},
		{"S3_SECRET_ACCESS_KEY", " "}, {"S3_PREFIX", "other/../private"}, {"S3_ENDPOINT", "https://user:pass@host"},
	} {
		t.Run(pair[0], func(t *testing.T) {
			t.Setenv("S3_FORCE_PATH_STYLE", "true")
			t.Setenv("S3_BUCKET", "test-bucket")
			t.Setenv("S3_ACCESS_KEY_ID", "fixture")
			t.Setenv("S3_SECRET_ACCESS_KEY", "fixture")
			t.Setenv("S3_PREFIX", "test")
			t.Setenv(pair[0], pair[1])
			err := loadMediaStorage()
			require.ErrorContains(t, err, pair[0])
			require.NotContains(t, err.Error(), "user:pass")
		})
	}
}

func TestS3MediaThroughStoredStatic(t *testing.T) {
	t.Chdir(t.TempDir())
	oldBase, oldUI, oldAuth := config.AppBasePath, config.AppUIEnabled, config.AppBasicAuthCredential
	oldRequire, oldURI, oldRemote := config.AppStaticsRequireAuth, config.McpOAuthDBURI, mediastore.Remote
	t.Cleanup(func() {
		config.AppBasePath, config.AppUIEnabled, config.AppBasicAuthCredential = oldBase, oldUI, oldAuth
		config.AppStaticsRequireAuth, config.McpOAuthDBURI, mediastore.Remote = oldRequire, oldURI, oldRemote
	})
	config.AppBasePath, config.AppUIEnabled = "/gowa", false
	config.AppBasicAuthCredential = []string{"operator:fixture"}
	config.AppStaticsRequireAuth = true
	config.McpOAuthDBURI = "file:" + filepath.Join(t.TempDir(), "oauth.db")

	const modified = "Mon, 02 Jan 2006 15:04:05 GMT"
	const prefix = "/test-bucket/deployment/media/"
	body := bytes.Repeat([]byte("<html>fixture</html>"), 1024)
	var requests atomic.Int32
	var uploaded atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Contains(t, r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=fixture/")
		assert.Contains(t, r.Header.Get("Authorization"), "/us-east-1/s3/aws4_request")
		assert.True(t, strings.HasPrefix(r.URL.Path, prefix))
		switch {
		case r.Method == http.MethodPut:
			data, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, body, data)
			assert.Equal(t, "image/png", r.Header.Get("Content-Type"))
			uploaded.Store(r.URL.Path)
		case r.URL.Path == uploaded.Load():
			w.Header().Set("Last-Modified", modified)
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body)
		case r.URL.Path == prefix+"missing":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
		case r.URL.Path == prefix+"absent":
			w.WriteHeader(http.StatusNotFound)
		default:
			http.Error(w, "provider details", http.StatusForbidden)
		}
	}))
	defer server.Close()
	remote, err := mediastore.NewS3(mediastore.S3Config{
		Endpoint: server.URL, Bucket: "test-bucket", Prefix: "/deployment/", ForcePathStyle: true,
		AccessKeyID: "fixture", SecretAccessKey: "fixture",
	})
	require.NoError(t, err)
	mediastore.Remote = remote
	app, err := buildApp(t.Context(), services{dm: whatsapp.NewDeviceManager(nil, nil, nil)})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	get := func(method, path, since string, authenticated bool, status int) (*http.Response, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, "/gowa/"+path, nil)
		if authenticated {
			req.SetBasicAuth("operator", "fixture")
		}
		if since != "" {
			req.Header.Set("If-Modified-Since", since)
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 0})
		require.NoError(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode, path)
		return resp, data
	}

	// An existing deployment's local files, QR codes and private staging
	// must never trigger an object request, even with a remote store.
	for _, dir := range []string{"statics/media", "statics/qrcode", "statics/senditems", "storages"} {
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(dir+"/old", []byte("old"), 0600))
		if dir != "storages" {
			_, data := get("GET", dir+"/old", "", true, 200)
			require.Equal(t, "old", string(data))
		}
	}
	get("GET", "statics/qrcode/unknown", "", true, 404)
	get("GET", "statics/media/%2e%2e/%2e%2e/storages/old", "", true, 400)
	get("GET", "statics/media/secret", "", false, 401)
	get("HEAD", "statics/media/secret", "", false, 401)
	require.Zero(t, requests.Load())

	doc := &waE2E.DocumentMessage{FileName: proto.String("résumé.png"), Mimetype: proto.String("image/png")}
	dir := "statics/media/123/2026-01-01"
	stored, err := utils.StoreMediaBytes(t.Context(), dir, doc, body)
	require.NoError(t, err)
	require.EqualValues(t, len(body), stored.FileSize)
	require.NoDirExists(t, dir)
	require.Equal(t, prefix+"123/2026-01-01/"+filepath.Base(stored.MediaPath), uploaded.Load())
	target := dir + "/" + url.PathEscape(filepath.Base(stored.MediaPath))
	resp, data := get("GET", target, "", true, 200)
	require.Equal(t, body, data)
	require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	require.Equal(t, "application/octet-stream", resp.Header.Get("Content-Type"))
	require.Contains(t, resp.Header.Get("Content-Disposition"), "attachment")
	require.Equal(t, "private, no-store", resp.Header.Get("Cache-Control"))
	require.Equal(t, modified, resp.Header.Get("Last-Modified"))
	head, data := get("HEAD", target, "", true, 200)
	require.Empty(t, data)
	require.EqualValues(t, len(body), head.ContentLength)
	get("GET", target, modified, true, 304)
	get("GET", "statics/media/missing", "", true, 404)
	get("GET", "statics/media/absent", "", true, 404)
	_, data = get("GET", "statics/media/denied", "", true, 502)
	require.NotContains(t, string(data), "provider details")

	// The private-host URL shortcut must respect the same authentication gate.
	link := "http://127.0.0.1/gowa/" + target
	_, _, err = utils.DownloadFileFromURL(t.Context(), link)
	require.ErrorContains(t, err, "non-public address")
	config.AppStaticsRequireAuth = false
	data, _, err = utils.DownloadFileFromURL(t.Context(), link)
	require.NoError(t, err)
	require.Equal(t, body, data)
}
