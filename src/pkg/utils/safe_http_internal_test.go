package utils

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDownloadMediaBoundsReservationForTruncatedBody(t *testing.T) {
	t.Cleanup(AllowUntrustedLoopbackForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "50000000")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	var buf bytes.Buffer
	_, err := downloadMedia(t.Context(), server.URL, "file", &buf)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.LessOrEqual(t, buf.Cap(), 256<<10)
}

func TestRejectBlockedConnectChecksEachDialedAddress(t *testing.T) {
	for _, address := range []string{"10.0.0.8:80", "169.254.169.254:80", "[::1]:443", "[::ffff:127.0.0.1]:80"} {
		require.ErrorIs(t, rejectBlockedConnect("tcp", address, nil), errNonPublicAddress, address)
	}
	for _, address := range []string{"1.1.1.1:443", "[2606:4700:4700::1111]:443"} {
		require.NoError(t, rejectBlockedConnect("tcp", address, nil), address)
	}
}
