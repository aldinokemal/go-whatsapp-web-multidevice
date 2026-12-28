package utils

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

// Serve the encrypted upload to whatsmeow without contacting a media host.
type documentTransport struct {
	wire     []byte
	requests int
}

func (d *documentTransport) RoundTrip(*http.Request) (*http.Response, error) {
	d.requests++
	return okResponse(d.wire)()
}

func TestDownloadDocumentWithImageKey(t *testing.T) {
	const image = whatsmeow.MediaImage
	const document = whatsmeow.MediaDocument
	key := bytes.Repeat([]byte{1}, 32)
	data := bytes.Repeat([]byte("a photo sent again as a document"), 2048)
	for _, tc := range []struct {
		name, mime  string
		encryptedAs whatsmeow.MediaType
		change      func(*waE2E.DocumentMessage)
		wantErr     error
	}{
		{"reused photo", "IMAGE/JPEG; name=photo.jpg", image, nil, nil},
		{"missing MIME", "", image, nil, nil},
		{"generic MIME", "application/octet-stream", image, nil, nil},
		{"fresh document", "image/jpeg", document, nil, nil},
		{"unrelated document", "application/pdf", image, nil, whatsmeow.ErrInvalidMediaHMAC},
		{"wrong label", "image/jpeg", whatsmeow.MediaVideo, nil, whatsmeow.ErrInvalidMediaHMAC},
		{"wrong key", "image/jpeg", image, func(m *waE2E.DocumentMessage) { m.MediaKey[0] ^= 1 }, whatsmeow.ErrInvalidMediaHMAC},
		{"bad ciphertext hash", "image/jpeg", image, func(m *waE2E.DocumentMessage) { m.FileEncSHA256[0] ^= 1 }, whatsmeow.ErrInvalidMediaEncSHA256},
		{"bad plaintext hash", "image/jpeg", image, func(m *waE2E.DocumentMessage) { m.FileSHA256[0] ^= 1 }, whatsmeow.ErrInvalidMediaSHA256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &documentTransport{wire: encryptTestMedia(t, data, key, tc.encryptedAs)}
			enc, plain := sha256.Sum256(transport.wire), sha256.Sum256(data)
			doc := &waE2E.DocumentMessage{
				DirectPath: proto.String("/fixture"), Mimetype: proto.String(tc.mime),
				MediaKey: bytes.Clone(key), FileEncSHA256: enc[:], FileSHA256: plain[:],
			}
			if tc.change != nil {
				tc.change(doc)
			}
			file, err := os.CreateTemp(t.TempDir(), "download")
			require.NoError(t, err)
			defer file.Close()
			client := &whatsmeow.Client{}
			client.SetMediaHTTPClient(&http.Client{Transport: transport})
			download := func(ctx context.Context, msg whatsmeow.DownloadableMessage, dest whatsmeow.File) error {
				return client.DangerousInternals().DownloadAndDecryptToFile(ctx, "https://media.example/fixture",
					msg.GetMediaKey(), whatsmeow.GetMediaType(msg), msg.GetFileEncSHA256(), msg.GetFileSHA256(), dest)
			}

			// Even at the wire limit a reused upload should need just one transfer.
			writer := downloadFile{File: file, maxWireBytes: int64(len(transport.wire))}
			err = downloadWithImageRetry(t.Context(), doc, writer, download)
			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, 1, transport.requests)
			if err == nil {
				got, err := os.ReadFile(file.Name())
				require.NoError(t, err)
				require.Equal(t, data, got)
			}
		})
	}
}

// The pinned whatsmeow removes the MAC before reporting the mismatch. Exercise
// the same fallback with the original wire bytes still present on disk.
func TestDocumentImageRetryExcludesTrailingMAC(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	data := []byte("a photo with a trailing authentication tag")
	wire := encryptTestMedia(t, data, key, whatsmeow.MediaImage)
	enc, plain := sha256.Sum256(wire), sha256.Sum256(data)
	doc := &waE2E.DocumentMessage{
		DirectPath: proto.String("/fixture"), MediaKey: key,
		FileEncSHA256: enc[:], FileSHA256: plain[:],
	}
	file, err := os.CreateTemp(t.TempDir(), "download")
	require.NoError(t, err)
	defer file.Close()
	download := func(_ context.Context, _ whatsmeow.DownloadableMessage, dst whatsmeow.File) error {
		_, err := io.Copy(dst, io.TeeReader(bytes.NewReader(wire), io.Discard))
		require.NoError(t, err)
		return whatsmeow.ErrInvalidMediaHMAC
	}
	writer := downloadFile{File: file, maxWireBytes: 1024}
	require.NoError(t, downloadWithImageRetry(t.Context(), doc, writer, download))
	got, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestDocumentImageRetryPreconditions(t *testing.T) {
	doc := &waE2E.DocumentMessage{
		DirectPath: proto.String("/fixture"), MediaKey: make([]byte, 32),
		FileEncSHA256: make([]byte, sha256.Size), FileSHA256: bytes.Repeat([]byte{1}, sha256.Size),
	}
	require.True(t, canRetryDocumentWithImageKey(doc))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	download := func(context.Context, whatsmeow.DownloadableMessage, whatsmeow.File) error {
		return whatsmeow.ErrMediaDownloadFailedWith404
	}
	err := downloadWithImageRetry(ctx, doc, downloadFile{}, download)
	require.ErrorIs(t, err, whatsmeow.ErrMediaDownloadFailedWith404)
	require.True(t, IsExpiredMediaError(err))
	err = downloadWithImageRetry(ctx, doc, downloadFile{}, func(context.Context, whatsmeow.DownloadableMessage, whatsmeow.File) error {
		cancel()
		return whatsmeow.ErrInvalidMediaHMAC
	})
	require.ErrorIs(t, err, context.Canceled)

	for _, invalidate := range []func(*waE2E.DocumentMessage){
		func(m *waE2E.DocumentMessage) { m.DirectPath = nil },
		func(m *waE2E.DocumentMessage) { m.DirectPath = proto.String("//host/fixture") },
		func(m *waE2E.DocumentMessage) { m.MediaKey = nil },
		func(m *waE2E.DocumentMessage) { m.FileEncSHA256 = nil },
		func(m *waE2E.DocumentMessage) { m.FileSHA256 = nil },
		func(m *waE2E.DocumentMessage) { m.FileSHA256 = m.FileEncSHA256 },
	} {
		bad := proto.Clone(doc).(*waE2E.DocumentMessage)
		invalidate(bad)
		require.False(t, canRetryDocumentWithImageKey(bad))
	}
}
