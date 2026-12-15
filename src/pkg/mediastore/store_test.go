package mediastore

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestPublicReadBudgetOnlyAppliesToPublicS3Lookups(t *testing.T) {
	t.Chdir(t.TempDir())
	previous, auth := Remote, config.AppStaticsRequireAuth
	t.Cleanup(func() { Remote, config.AppStaticsRequireAuth = previous, auth })
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.ServeContent(w, r, "image", time.Time{}, strings.NewReader("remote"))
	}))
	defer server.Close()
	store, err := NewS3(S3Config{
		Bucket: "test", Endpoint: server.URL, ForcePathStyle: true, AccessKeyID: "id", SecretAccessKey: "secret",
	})
	require.NoError(t, err)
	client := store.client.Options().HTTPClient.(*http.Client)
	require.Zero(t, client.Timeout, "an active download has no whole-body deadline")
	require.Positive(t, client.Transport.(*http.Transport).ResponseHeaderTimeout)
	store.publicReads = rate.NewLimiter(0, 0)
	Remote = store
	config.AppStaticsRequireAuth = false

	_, err = OpenStatic(t.Context(), "statics", "media/image")
	require.ErrorIs(t, err, ErrPublicReadLimit)
	require.Zero(t, requests.Load())
	require.NoError(t, os.MkdirAll(config.PathMedia, 0700))
	require.NoError(t, os.WriteFile(config.PathMedia+"/old", []byte("local"), 0600))
	check := func(file io.ReadCloser, err error, want string) {
		t.Helper()
		require.NoError(t, err)
		defer file.Close()
		body, err := io.ReadAll(file)
		require.NoError(t, err)
		require.Equal(t, want, string(body))
	}
	local, err := OpenStatic(t.Context(), "statics", "media/old")
	check(local, err, "local")
	inline, err := OpenMedia(t.Context(), config.PathMedia+"/image")
	check(inline, err, "remote")
	attachment, err := OpenAttachment(t.Context(), config.PathMedia+"/image")
	check(attachment, err, "remote")
	config.AppStaticsRequireAuth = true
	protected, err := OpenStatic(t.Context(), "statics", "media/image")
	check(protected, err, "remote")
	require.EqualValues(t, 3, requests.Load())
}
