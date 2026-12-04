package utils

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestDocumentKeyTypesHonorKnownMIMEFamily(t *testing.T) {
	for kind, want := range map[string]whatsmeow.MediaType{
		"image/jpeg": whatsmeow.MediaImage,
		"VIDEO/MP4":  whatsmeow.MediaVideo,
		"audio/ogg":  whatsmeow.MediaAudio,
	} {
		require.Equal(t, []whatsmeow.MediaType{want}, documentKeyTypes(&waE2E.DocumentMessage{Mimetype: proto.String(kind)}))
	}
}

type alternateMediaRequest struct {
	path                    string
	encHash, plainHash, key []byte
	keyType                 whatsmeow.MediaType
	mmsType                 string
	allowNoHash             bool
}

// Serve fixture bytes without host discovery or sockets. whatsmeow itself
// checks the wire hash, HMAC and plaintext hash, and decrypts the file.
type fixtureTransport struct{ *bytes.Reader }

func (b fixtureTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(b.Reader)}, nil
}

type fakeKeyedDownloader struct {
	encrypted           []byte
	failWith            map[whatsmeow.MediaType]error
	beforeRetry         func()
	primaryHostFailures int
	tried               []whatsmeow.MediaType
	requests            []alternateMediaRequest
	wireBytes           int64
	retryErr            error
}

func (f *fakeKeyedDownloader) DownloadToFile(ctx context.Context, msg whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	keyType := whatsmeow.GetMediaType(msg)
	for range f.primaryHostFailures {
		// Simulate a transport failure after the body was read, before any
		// cryptographic checks. The next host reuses the same destination.
		f.tried = append(f.tried, keyType)
		if _, err := f.copyWire(file); err != nil {
			return err
		}
	}
	return f.serve(ctx, msg.GetDirectPath(), msg.GetFileEncSHA256(), msg.GetFileSHA256(), msg.GetMediaKey(), keyType, file, f.primaryHostFailures == 0)
}

func (f *fakeKeyedDownloader) DownloadMediaWithPathToFile(ctx context.Context, path string, encHash, plainHash, key []byte, keyType whatsmeow.MediaType, mmsType string, allowNoHash bool, file whatsmeow.File) error {
	f.requests = append(f.requests, alternateMediaRequest{path, bytes.Clone(encHash), bytes.Clone(plainHash), bytes.Clone(key), keyType, mmsType, allowNoHash})
	if f.beforeRetry != nil {
		f.beforeRetry()
	}
	f.retryErr = f.serve(ctx, path, encHash, plainHash, key, keyType, file, true)
	return f.retryErr
}

func (f *fakeKeyedDownloader) copyWire(file whatsmeow.File) (int64, error) {
	n, err := io.Copy(file, io.LimitReader(bytes.NewReader(f.encrypted), int64(len(f.encrypted))))
	f.wireBytes += n
	return n, err
}

func (f *fakeKeyedDownloader) serve(ctx context.Context, path string, encHash, plainHash, key []byte, keyType whatsmeow.MediaType, file whatsmeow.File, expectEmpty bool) error {
	f.tried = append(f.tried, keyType)
	if expectEmpty {
		offset, err := file.Seek(0, io.SeekCurrent)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil {
			return err
		}
		// Check before ReadFrom resets the file; otherwise missing resets in
		// the fallback loop would be hidden by the writer's host-retry behavior.
		if offset != 0 || info.Size() != 0 {
			return fmt.Errorf("download did not start with an empty file: offset %d, size %d", offset, info.Size())
		}
	}
	if failure := f.failWith[keyType]; failure != nil {
		return failure
	}
	body := bytes.NewReader(f.encrypted)
	client := &whatsmeow.Client{}
	client.SetMediaHTTPClient(&http.Client{Transport: fixtureTransport{body}})
	err := client.DangerousInternals().DownloadAndDecryptToFile(ctx, "https://mmg.example"+path, key, keyType, encHash, plainHash, file)
	f.wireBytes += body.Size() - int64(body.Len())
	return err
}

func keyedDocument(t *testing.T, plaintext []byte, keyType whatsmeow.MediaType) (*waE2E.DocumentMessage, *fakeKeyedDownloader) {
	t.Helper()
	key := []byte("0123456789abcdef0123456789abcdef")
	encrypted := encryptTestMedia(t, plaintext, key, keyType)
	encHash, plainHash := sha256.Sum256(encrypted), sha256.Sum256(plaintext)
	msg := &waE2E.DocumentMessage{
		Mimetype:      proto.String("image/jpeg"),
		FileName:      proto.String("photo.jpg"),
		DirectPath:    proto.String("/v/t62.7119-24/x?oh=1"),
		MediaKey:      key,
		FileEncSHA256: encHash[:],
		FileSHA256:    plainHash[:],
		FileLength:    proto.Uint64(uint64(len(plaintext))),
	}
	return msg, &fakeKeyedDownloader{encrypted: encrypted}
}

func mediaDirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestDownloadWithMediaKeyTypeRejectsIncompleteMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*waE2E.DocumentMessage)
	}{
		{"URL only", func(msg *waE2E.DocumentMessage) {
			msg.DirectPath = nil
			msg.URL = proto.String("https://cdn.example/media")
		}},
		{"authority path", func(msg *waE2E.DocumentMessage) { msg.DirectPath = proto.String("//cdn.example/media") }},
		{"non-root path", func(msg *waE2E.DocumentMessage) { msg.DirectPath = proto.String("media") }},
		{"nil key", func(msg *waE2E.DocumentMessage) { msg.MediaKey = nil }},
		{"empty key", func(msg *waE2E.DocumentMessage) { msg.MediaKey = []byte{} }},
		{"empty cipher hash", func(msg *waE2E.DocumentMessage) { msg.FileEncSHA256 = []byte{} }},
		{"missing plain hash", func(msg *waE2E.DocumentMessage) { msg.FileSHA256 = nil }},
		{"equal hashes (unencrypted)", func(msg *waE2E.DocumentMessage) { msg.FileEncSHA256 = msg.FileSHA256 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg, d := keyedDocument(t, []byte("payload"), whatsmeow.MediaImage)
			tc.change(msg)
			err := downloadWithMediaKeyType(t.Context(), d, msg, whatsmeow.MediaImage, nil)
			if tc.name == "URL only" {
				require.ErrorIs(t, err, whatsmeow.ErrNoURLPresent)
			} else {
				require.Error(t, err)
			}
			require.Empty(t, d.requests, "nothing may be requested")
		})
	}
}

func TestExtractMediaNilClient(t *testing.T) {
	dir := t.TempDir()
	got, err := ExtractMedia(t.Context(), nil, dir, nil)
	require.NoError(t, err)
	require.Equal(t, ExtractedMedia{}, got)
	got, err = ExtractMedia(t.Context(), nil, dir, &waE2E.DocumentMessage{})
	require.ErrorIs(t, err, whatsmeow.ErrClientIsNil)
	require.Equal(t, ExtractedMedia{}, got)
	require.Empty(t, mediaDirEntries(t, dir))
}

// The document's own keys fit: one download, no other key type is tried.
func TestExtractMediaOwnKeysNoRetry(t *testing.T) {
	dir := t.TempDir()
	plaintext := []byte("%PDF-1.7 a real document")
	msg, downloader := keyedDocument(t, plaintext, whatsmeow.MediaDocument)

	media, err := extractMedia(t.Context(), downloader, dir, msg)

	require.NoError(t, err)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument}, downloader.tried)
	stored, err := os.ReadFile(media.MediaPath)
	require.NoError(t, err)
	require.Equal(t, plaintext, stored)
}

// An image re-sent as a document: the document keys fail the HMAC, the image keys fit. The stored file is the
// plaintext only, and the failed attempt leaves no file behind.
func TestExtractMediaRetriesImageKeysOnInvalidHMAC(t *testing.T) {
	dir := t.TempDir()
	plaintext := []byte("\xff\xd8\xff\xe0 an image that was sent as a document")
	msg, downloader := keyedDocument(t, plaintext, whatsmeow.MediaImage)

	media, err := extractMedia(WithInlineMediaLimit(t.Context(), "document"), downloader, dir, msg)

	require.NoError(t, err)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, downloader.tried)
	require.Equal(t, []alternateMediaRequest{{
		path: msg.GetDirectPath(), encHash: msg.GetFileEncSHA256(), plainHash: msg.GetFileSHA256(),
		key: msg.GetMediaKey(), keyType: whatsmeow.MediaImage, mmsType: "document", allowNoHash: false,
	}}, downloader.requests)
	stored, err := os.ReadFile(media.MediaPath)
	require.NoError(t, err)
	require.Equal(t, plaintext, stored)
	require.Len(t, mediaDirEntries(t, dir), 1, "only the downloaded file")
}

// Two failed attempts before the one that fits: nothing of them stays in front of or behind the plaintext.
func TestExtractMediaRetriesInOrderUntilKeysFit(t *testing.T) {
	dir := t.TempDir()
	plaintext := []byte("short")
	msg, downloader := keyedDocument(t, plaintext, whatsmeow.MediaAudio)
	msg.Mimetype = proto.String("application/octet-stream")

	media, err := extractMedia(t.Context(), downloader, dir, msg)

	require.NoError(t, err)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage, whatsmeow.MediaVideo, whatsmeow.MediaAudio}, downloader.tried)
	stored, err := os.ReadFile(media.MediaPath)
	require.NoError(t, err)
	require.Equal(t, plaintext, stored)
	require.Len(t, mediaDirEntries(t, dir), 1)
}

// No key type fits (another media key): the original HMAC error is reported and no file is left.
func TestExtractMediaAllKeyTypesFailLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	msg, downloader := keyedDocument(t, []byte("payload"), whatsmeow.MediaImage)
	msg.Mimetype = nil
	msg.MediaKey[0] ^= 1

	_, err := extractMedia(t.Context(), downloader, dir, msg)

	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
	require.Len(t, downloader.tried, 4)
	require.Empty(t, mediaDirEntries(t, dir))
}

// Any error but the HMAC behaves as upstream: no other key type is tried, the error is passed on unchanged.
func TestExtractMediaOtherErrorsAreNotRetried(t *testing.T) {
	for _, failure := range []error{whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrInvalidMediaSHA256, whatsmeow.ErrInvalidMediaEncSHA256, errors.New("network down")} {
		dir := t.TempDir()
		msg, downloader := keyedDocument(t, []byte("payload"), whatsmeow.MediaDocument)
		switch failure {
		case whatsmeow.ErrInvalidMediaEncSHA256:
			msg.FileEncSHA256[0] ^= 1
		case whatsmeow.ErrInvalidMediaSHA256:
			msg.FileSHA256[0] ^= 1
		default:
			downloader.failWith = map[whatsmeow.MediaType]error{whatsmeow.MediaDocument: failure}
		}

		_, err := extractMedia(t.Context(), downloader, dir, msg)

		require.Equal(t, failure, err)
		require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument}, downloader.tried, "%v", failure)
		require.Empty(t, mediaDirEntries(t, dir), "%v", failure)
	}
}

// A retry cannot turn an integrity failure into success or trigger a re-upload
// by reporting a retry's 404 in place of the document's original error.
func TestExtractMediaRetryStopsOnOtherErrorAndReportsOriginal(t *testing.T) {
	for _, failure := range []error{whatsmeow.ErrInvalidMediaEncSHA256, whatsmeow.ErrInvalidMediaSHA256, whatsmeow.ErrMediaDownloadFailedWith404} {
		t.Run(failure.Error(), func(t *testing.T) {
			dir := t.TempDir()
			msg, d := keyedDocument(t, []byte("payload"), whatsmeow.MediaImage)
			msg.Mimetype = nil // all alternate labels are eligible
			switch failure {
			case whatsmeow.ErrInvalidMediaEncSHA256:
				// The primary fetch is intact; only the alternate response changed.
				d.beforeRetry = func() { d.encrypted[0] ^= 1 }
			case whatsmeow.ErrInvalidMediaSHA256:
				msg.FileSHA256[0] ^= 1
			default:
				d.failWith = map[whatsmeow.MediaType]error{whatsmeow.MediaImage: failure}
			}

			_, err := extractMedia(t.Context(), d, dir, msg)

			require.ErrorIs(t, d.retryErr, failure)
			require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
			require.False(t, IsExpiredMediaError(err))
			require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
			require.Empty(t, mediaDirEntries(t, dir))
		})
	}
}

func TestExtractMediaAlternateDownloadKeepsWireSizeLimit(t *testing.T) {
	dir := t.TempDir()
	msg, d := keyedDocument(t, []byte("image ciphertext"), whatsmeow.MediaImage)
	primaryBytes := len(d.encrypted)
	d.beforeRetry = func() { d.encrypted = make([]byte, InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+128) }
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, msg)

	require.EqualError(t, err, InlineMediaSizeError("document", InlineMediaMaxBytes+1, true).Error())
	require.ErrorIs(t, d.retryErr, errFileTooLarge)
	require.ErrorIs(t, d.retryErr, context.Canceled)
	require.EqualValues(t, primaryBytes+InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+1, d.wireBytes)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaStreamingDoesNotRetrySticker(t *testing.T) {
	dir := t.TempDir()
	msg, d := keyedDocument(t, []byte("sticker"), whatsmeow.MediaDocument)
	sticker := &waE2E.StickerMessage{DirectPath: msg.DirectPath, MediaKey: msg.MediaKey, FileSHA256: msg.FileSHA256, FileEncSHA256: msg.FileEncSHA256}
	_, err := extractMedia(t.Context(), d, dir, sticker)
	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaImage}, d.tried)
	require.Empty(t, d.requests)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaRetryPropagatesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	msg, d := keyedDocument(t, []byte("data"), whatsmeow.MediaVideo)
	d.beforeRetry = cancel
	d.failWith = map[whatsmeow.MediaType]error{whatsmeow.MediaImage: errors.Join(errFileTooLarge, context.Canceled)}
	_, err := extractMedia(ctx, d, dir, msg)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaSharesWireBudgetAcrossAttempts(t *testing.T) {
	dir := t.TempDir()
	msg, d := keyedDocument(t, make([]byte, 3<<20), whatsmeow.MediaImage)
	msg.Mimetype = nil
	msg.MediaKey[0] ^= 1
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, msg)

	require.ErrorIs(t, err, errMediaDownloadBudget)
	require.NotErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, errFileTooLarge, "a cross-attempt limit doesn't prove the file is too large")
	require.EqualValues(t, len(d.encrypted)+InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+1, d.wireBytes)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaFullSizeAlternateAfterPrimaryHostFailover(t *testing.T) {
	dir := t.TempDir()
	plaintext := bytes.Repeat([]byte{0x34}, InlineMediaMaxBytes)
	msg, d := keyedDocument(t, plaintext, whatsmeow.MediaImage)
	d.primaryHostFailures = 2
	ctx := WithInlineMediaLimit(t.Context(), "document")
	got, err := extractMedia(ctx, d, dir, msg)

	require.NoError(t, err)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaDocument, whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.Len(t, d.requests, 1)
	require.EqualValues(t, 4*len(d.encrypted), d.wireBytes)
	stored, err := os.ReadFile(got.MediaPath)
	require.NoError(t, err)
	require.Equal(t, plaintext, stored)
	require.Len(t, mediaDirEntries(t, dir), 1)
}

func TestExtractMediaAlternateKeysKeepPlaintextSizeLimit(t *testing.T) {
	dir := t.TempDir()
	msg, d := keyedDocument(t, make([]byte, InlineMediaMaxBytes+1), whatsmeow.MediaImage)
	require.LessOrEqual(t, len(d.encrypted), InlineMediaMaxBytes+aesBlockSize+mediaHMACLength)
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, msg)

	require.EqualError(t, err, InlineMediaSizeError("document", InlineMediaMaxBytes+1, false).Error())
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.EqualValues(t, 2*len(d.encrypted), d.wireBytes)
	require.Empty(t, mediaDirEntries(t, dir))
}
