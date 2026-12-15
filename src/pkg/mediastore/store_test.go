package mediastore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestS3ReadIdleTimeout(t *testing.T) {
	t.Chdir(t.TempDir())
	previous := Remote
	t.Cleanup(func() { Remote = previous })
	const idle = 150 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "8")
		if strings.HasSuffix(r.URL.Path, "/error") {
			w.WriteHeader(http.StatusForbidden)
		}
		w.(http.Flusher).Flush()
		if strings.HasSuffix(r.URL.Path, "/progress") {
			for range 8 {
				time.Sleep(idle / 4)
				_, _ = io.WriteString(w, "a")
				w.(http.Flusher).Flush()
			}
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	store, err := NewS3(S3Config{
		Bucket: "test", Endpoint: server.URL, ForcePathStyle: true, AccessKeyID: "id", SecretAccessKey: "secret",
	})
	require.NoError(t, err)
	opts := store.client.Options()
	opts.HTTPClient.(*http.Client).Transport.(*s3Transport).readTimeout = idle
	opts.RetryMaxAttempts = 1 // Keep the SDK's randomized backoff out of the timing test.
	store.client = s3.New(opts)
	Remote = store
	for _, name := range []string{"stalled", "error", "progress"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			file, err := OpenStatic(ctx, "statics", "media/"+name)
			if name == "error" {
				require.Error(t, err)
				require.NoError(t, ctx.Err(), "SDK error body waited for the caller's deadline")
				return
			}
			require.NoError(t, err)
			defer file.Close()
			data, err := io.ReadAll(file)
			require.NoError(t, ctx.Err(), "stalled body waited for the caller's deadline")
			if name == "stalled" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
			} else {
				require.NoError(t, err)
				require.Equal(t, "aaaaaaaa", string(data))
			}
		})
	}
}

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
	require.Positive(t, client.Transport.(*s3Transport).ResponseHeaderTimeout)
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
