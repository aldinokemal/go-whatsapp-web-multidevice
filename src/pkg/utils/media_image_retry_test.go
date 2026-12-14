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

// Skip host discovery but let whatsmeow verify and decrypt both downloads.
type documentDownload struct {
	t       *testing.T
	wire    []byte
	labels  []whatsmeow.MediaType
	onRetry func(whatsmeow.File) error
}

func (d *documentDownload) RoundTrip(*http.Request) (*http.Response, error) {
	return okResponse(d.wire)()
}

func (d *documentDownload) DownloadToFile(ctx context.Context, msg whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	return d.DownloadMediaWithPathToFile(ctx, msg.GetDirectPath(), msg.GetFileEncSHA256(), msg.GetFileSHA256(),
		msg.GetMediaKey(), whatsmeow.GetMediaType(msg), "document", false, file)
}

func (d *documentDownload) DownloadMediaWithPathToFile(ctx context.Context, path string, enc, plain, key []byte,
	label whatsmeow.MediaType, kind string, allowNoHash bool, file whatsmeow.File) error {
	require.Equal(d.t, "/fixture", path)
	require.Equal(d.t, "document", kind)
	require.False(d.t, allowNoHash)
	d.labels = append(d.labels, label)
	if len(d.labels) == 2 && d.onRetry != nil {
		if err := d.onRetry(file); err != nil {
			return err
		}
	}
	client := &whatsmeow.Client{}
	client.SetMediaHTTPClient(&http.Client{Transport: d})
	return client.DangerousInternals().DownloadAndDecryptToFile(ctx, "https://media.example"+path, key, label, enc, plain, file)
}

func TestDownloadDocumentWithImageKey(t *testing.T) {
	const image = whatsmeow.MediaImage
	const document = whatsmeow.MediaDocument
	key := bytes.Repeat([]byte{1}, 32)
	data := []byte("\xff\xd8\xff\xe0 a photo sent again as a document")
	expired := func(whatsmeow.File) error { return whatsmeow.ErrMediaDownloadFailedWith404 }
	partialHost := func(file whatsmeow.File) error {
		// A failed host already consumed part of the retry's transfer limit.
		_, err := io.Copy(file, io.TeeReader(bytes.NewReader(data), io.Discard))
		return err
	}
	for _, tc := range []struct {
		name, mime  string
		encryptedAs whatsmeow.MediaType
		onRetry     func(whatsmeow.File) error
		wantErr     error
		retry       bool
	}{
		{"reused photo", "IMAGE/JPEG; name=photo.jpg", image, nil, nil, true},
		{"missing MIME", "", image, nil, nil, true},
		{"generic MIME", "application/octet-stream", image, nil, nil, true},
		{"fresh document", "image/jpeg", document, nil, nil, false},
		{"unrelated document", "application/pdf", image, nil, whatsmeow.ErrInvalidMediaHMAC, false},
		{"wrong label", "image/jpeg", whatsmeow.MediaVideo, nil, whatsmeow.ErrInvalidMediaHMAC, true},
		{"expired on retry", "image/jpeg", image, expired, whatsmeow.ErrMediaDownloadFailedWith404, true},
		{"partial retry then failover", "image/jpeg", image, partialHost, errMediaRetryLimit, true},
		{"bad ciphertext hash", "image/jpeg", image, nil, whatsmeow.ErrInvalidMediaEncSHA256, false},
		{"bad plaintext hash", "image/jpeg", image, nil, whatsmeow.ErrInvalidMediaSHA256, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &documentDownload{t: t, wire: encryptTestMedia(t, data, key, tc.encryptedAs), onRetry: tc.onRetry}
			enc, plain := sha256.Sum256(d.wire), sha256.Sum256(data)
			if tc.wantErr == whatsmeow.ErrInvalidMediaEncSHA256 {
				enc[0] ^= 1
			}
			if tc.wantErr == whatsmeow.ErrInvalidMediaSHA256 {
				plain[0] ^= 1
			}
			doc := &waE2E.DocumentMessage{
				DirectPath: proto.String("/fixture"), Mimetype: proto.String(tc.mime),
				MediaKey: key, FileEncSHA256: enc[:], FileSHA256: plain[:],
			}
			file, err := os.CreateTemp(t.TempDir(), "download")
			require.NoError(t, err)
			defer file.Close()

			writer := downloadFile{File: file, maxWireBytes: int64(len(d.wire))}
			err = downloadWithImageRetry(t.Context(), d, doc, writer)
			require.ErrorIs(t, err, tc.wantErr)
			require.NotErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.wantErr == whatsmeow.ErrMediaDownloadFailedWith404, IsExpiredMediaError(err))
			want := []whatsmeow.MediaType{document}
			if tc.retry {
				want = append(want, image)
			}
			require.Equal(t, want, d.labels)
			if err == nil {
				got, err := os.ReadFile(file.Name())
				require.NoError(t, err)
				require.Equal(t, data, got)
			}
		})
	}
}

func TestDocumentImageRetryRequiresCompleteMetadata(t *testing.T) {
	doc := &waE2E.DocumentMessage{
		DirectPath: proto.String("/fixture"), MediaKey: make([]byte, 32),
		FileEncSHA256: make([]byte, sha256.Size), FileSHA256: bytes.Repeat([]byte{1}, sha256.Size),
	}
	require.True(t, canRetryDocumentWithImageKey(doc))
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
