package utils

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/util/hkdfutil"
	"google.golang.org/protobuf/proto"
)

func TestAlternateMediaKeyTypesImageFirst(t *testing.T) {
	for _, c := range []struct {
		own  whatsmeow.MediaType
		want []whatsmeow.MediaType
	}{
		{whatsmeow.MediaDocument, []whatsmeow.MediaType{whatsmeow.MediaImage, whatsmeow.MediaVideo, whatsmeow.MediaAudio}},
		{whatsmeow.MediaImage, []whatsmeow.MediaType{whatsmeow.MediaVideo, whatsmeow.MediaAudio, whatsmeow.MediaDocument}},
		{whatsmeow.MediaVideo, []whatsmeow.MediaType{whatsmeow.MediaImage, whatsmeow.MediaAudio, whatsmeow.MediaDocument}},
		{whatsmeow.MediaHistory, nil},
	} {
		require.Equal(t, c.want, alternateMediaKeyTypes(c.own), "%s", c.own)
	}
}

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

// Like whatsmeow, serve copies wire bytes through ReadFrom, reads the stored
// ciphertext and removes the trailing MAC before validating with the selected key.
type fakeKeyedDownloader struct {
	encrypted           []byte
	mediaKey            []byte
	failWith            map[whatsmeow.MediaType]error
	beforeRetry         func()
	primaryHostFailures int
	tried               []whatsmeow.MediaType
	requests            []alternateMediaRequest
	wireBytes           int64
}

func (f *fakeKeyedDownloader) DownloadToFile(_ context.Context, msg whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	keyType := whatsmeow.GetMediaType(msg)
	for range f.primaryHostFailures {
		// Simulate a transport failure after the body was read, before any
		// cryptographic checks. The next host reuses the same destination.
		f.tried = append(f.tried, keyType)
		if _, err := f.copyWire(file); err != nil {
			return err
		}
	}
	return f.serve(keyType, file, f.primaryHostFailures == 0)
}

func (f *fakeKeyedDownloader) DownloadMediaWithPathToFile(_ context.Context, path string, encHash, plainHash, key []byte, keyType whatsmeow.MediaType, mmsType string, allowNoHash bool, file whatsmeow.File) error {
	f.requests = append(f.requests, alternateMediaRequest{path, bytes.Clone(encHash), bytes.Clone(plainHash), bytes.Clone(key), keyType, mmsType, allowNoHash})
	if f.beforeRetry != nil {
		f.beforeRetry()
	}
	return f.serve(keyType, file, true)
}

func (f *fakeKeyedDownloader) copyWire(file whatsmeow.File) (int64, error) {
	n, err := io.Copy(file, io.LimitReader(bytes.NewReader(f.encrypted), int64(len(f.encrypted))))
	f.wireBytes += n
	return n, err
}

func (f *fakeKeyedDownloader) serve(keyType whatsmeow.MediaType, file whatsmeow.File, expectEmpty bool) error {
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
	if len(f.encrypted) <= mediaHMACLength {
		return whatsmeow.ErrTooShortFile
	}
	n, err := f.copyWire(file)
	if err != nil {
		return err
	}
	if failure := f.failWith[keyType]; failure != nil {
		return failure
	}
	wire, err := io.ReadAll(io.NewSectionReader(file, 0, n))
	if err != nil {
		return err
	}
	if err := file.Truncate(n - mediaHMACLength); err != nil {
		return err
	}
	data, err := decryptAuthenticatedMedia(wire, f.mediaKey, keyType)
	if errors.Is(err, ErrInvalidReuploadedMediaHMAC) {
		return whatsmeow.ErrInvalidMediaHMAC
	}
	if err != nil {
		return err
	}
	if _, err = file.WriteAt(data, 0); err != nil {
		return err
	}
	return file.Truncate(int64(len(data)))
}

var fallbackTestMediaKey = []byte("0123456789abcdef0123456789abcdef")

func fallbackTestDocument() *waE2E.DocumentMessage {
	encHash := sha256.Sum256([]byte("ciphertext hash fixture"))
	plainHash := sha256.Sum256([]byte("plaintext hash fixture"))
	return &waE2E.DocumentMessage{
		Mimetype:      proto.String("image/jpeg"),
		FileName:      proto.String("photo.jpg"),
		DirectPath:    proto.String("/v/t62.7119-24/x?oh=1"),
		MediaKey:      bytes.Clone(fallbackTestMediaKey),
		FileEncSHA256: encHash[:],
		FileSHA256:    plainHash[:],
		FileLength:    proto.Uint64(64),
	}
}

func fallbackUnknownMIMEDocument() *waE2E.DocumentMessage {
	msg := fallbackTestDocument()
	msg.Mimetype = proto.String("application/octet-stream")
	return msg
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
	d := &fakeKeyedDownloader{}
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
			msg := fallbackTestDocument()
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
	got, err = ExtractMedia(t.Context(), nil, dir, fallbackTestDocument())
	require.ErrorIs(t, err, whatsmeow.ErrClientIsNil)
	require.Equal(t, ExtractedMedia{}, got)
	require.Empty(t, mediaDirEntries(t, dir))
}

// The document's own keys fit: one download, no other key type is tried.
func TestExtractMediaOwnKeysNoRetry(t *testing.T) {
	dir := t.TempDir()
	plaintext := []byte("%PDF-1.7 a real document")
	downloader := &fakeKeyedDownloader{mediaKey: fallbackTestMediaKey, encrypted: encryptTestMedia(t, plaintext, fallbackTestMediaKey, whatsmeow.MediaDocument)}

	media, err := extractMedia(t.Context(), downloader, dir, fallbackTestDocument())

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
	downloader := &fakeKeyedDownloader{mediaKey: fallbackTestMediaKey, encrypted: encryptTestMedia(t, plaintext, fallbackTestMediaKey, whatsmeow.MediaImage)}

	msg := fallbackTestDocument()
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
	downloader := &fakeKeyedDownloader{mediaKey: fallbackTestMediaKey, encrypted: encryptTestMedia(t, plaintext, fallbackTestMediaKey, whatsmeow.MediaAudio)}

	media, err := extractMedia(t.Context(), downloader, dir, fallbackUnknownMIMEDocument())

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
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	downloader := &fakeKeyedDownloader{mediaKey: fallbackTestMediaKey, encrypted: encryptTestMedia(t, []byte("payload"), otherKey, whatsmeow.MediaImage)}

	_, err := extractMedia(t.Context(), downloader, dir, fallbackUnknownMIMEDocument())

	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
	require.Len(t, downloader.tried, 4)
	require.Empty(t, mediaDirEntries(t, dir))
}

// Any error but the HMAC behaves as upstream: no other key type is tried, the error is passed on unchanged.
func TestExtractMediaOtherErrorsAreNotRetried(t *testing.T) {
	for _, failure := range []error{whatsmeow.ErrMediaDownloadFailedWith404, whatsmeow.ErrInvalidMediaSHA256, whatsmeow.ErrInvalidMediaEncSHA256, errors.New("network down")} {
		dir := t.TempDir()
		downloader := &fakeKeyedDownloader{
			mediaKey:  fallbackTestMediaKey,
			encrypted: encryptTestMedia(t, []byte("payload"), fallbackTestMediaKey, whatsmeow.MediaImage),
			failWith:  map[whatsmeow.MediaType]error{whatsmeow.MediaDocument: failure},
		}

		_, err := extractMedia(t.Context(), downloader, dir, fallbackTestDocument())

		require.Equal(t, failure, err)
		require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument}, downloader.tried, "%v", failure)
		require.Empty(t, mediaDirEntries(t, dir), "%v", failure)
	}
}

// A retry that fails with something other than the HMAC ends the retries; the original HMAC error is reported, so
// the caller does not take the retry's error for the message's own (an expired-media error would start a re-upload).
func TestExtractMediaRetryStopsOnOtherErrorAndReportsOriginal(t *testing.T) {
	dir := t.TempDir()
	downloader := &fakeKeyedDownloader{
		mediaKey:  fallbackTestMediaKey,
		encrypted: encryptTestMedia(t, []byte("payload"), fallbackTestMediaKey, whatsmeow.MediaVideo),
		failWith:  map[whatsmeow.MediaType]error{whatsmeow.MediaImage: whatsmeow.ErrMediaDownloadFailedWith404},
	}

	_, err := extractMedia(t.Context(), downloader, dir, fallbackUnknownMIMEDocument())

	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
	require.False(t, IsExpiredMediaError(err))
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, downloader.tried)
	require.Empty(t, mediaDirEntries(t, dir))
}

// The re-upload path (media expired on the server, the phone uploaded it again) decrypts in memory with the same rule.
func TestDownloadReuploadedMediaRetriesImageKeysOnInvalidHMAC(t *testing.T) {
	dir := t.TempDir()
	plaintext := []byte("\xff\xd8\xff\xe0 the image the phone uploaded again")
	encrypted := encryptTestMedia(t, plaintext, fallbackTestMediaKey, whatsmeow.MediaImage)
	downloader := &fakeMediaDownloader{
		hosts:     []string{"mmg.example"},
		responses: map[string]func() (*http.Response, error){"mmg.example": okResponse(bytes.Clone(encrypted))},
	}

	media, err := downloadReuploadedMedia(t.Context(), downloader, "/v/t62.7119-24/fresh.enc?oh=x", fallbackTestDocument(), dir)

	require.NoError(t, err)
	stored, err := os.ReadFile(media.MediaPath)
	require.NoError(t, err)
	require.Equal(t, plaintext, stored)
	wantPlain, wantEnc := sha256.Sum256(plaintext), sha256.Sum256(encrypted)
	require.Equal(t, wantPlain[:], media.FileSHA256)
	require.Equal(t, wantEnc[:], media.FileEncSHA256)
	require.Len(t, downloader.requested, 1, "the other keys are tried on the same download")
	request, err := url.Parse(downloader.requested[0])
	require.NoError(t, err)
	require.Equal(t, "document", request.Query().Get("mms-type"))
	require.Len(t, mediaDirEntries(t, dir), 1)
}

func TestDownloadReuploadedMediaAllKeyTypesFailStoresNothing(t *testing.T) {
	dir := t.TempDir()
	encrypted := encryptTestMedia(t, []byte("payload"), []byte("fedcba9876543210fedcba9876543210"), whatsmeow.MediaImage)
	downloader := &fakeMediaDownloader{
		hosts:     []string{"mmg.example"},
		responses: map[string]func() (*http.Response, error){"mmg.example": okResponse(encrypted)},
	}

	_, err := downloadReuploadedMedia(t.Context(), downloader, "/v/t62.7119-24/fresh.enc", fallbackTestDocument(), dir)

	require.ErrorIs(t, err, ErrInvalidReuploadedMediaHMAC)
	require.Empty(t, mediaDirEntries(t, dir))
}

// Return a small first response with an invalid HMAC, then let the alternate
// response overrun the wire limit. Track the copy before any hash or decryption.
type oversizedAlternateMediaDownloader struct {
	fakeKeyedDownloader
	wireBytes int64
	wireErr   error
}

func (f *oversizedAlternateMediaDownloader) DownloadMediaWithPathToFile(_ context.Context, _ string, _, _, _ []byte, mediaType whatsmeow.MediaType, _ string, _ bool, file whatsmeow.File) error {
	f.tried = append(f.tried, mediaType)
	wire := strings.NewReader(strings.Repeat("a", InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+128))
	// As with the upstream HTTP stream, ensure io.Copy uses the file's ReadFrom.
	f.wireBytes, f.wireErr = io.Copy(file, io.LimitReader(wire, int64(wire.Len())))
	return f.wireErr
}

func TestExtractMediaAlternateDownloadKeepsWireSizeLimit(t *testing.T) {
	dir := t.TempDir()
	d := &oversizedAlternateMediaDownloader{fakeKeyedDownloader: fakeKeyedDownloader{
		mediaKey:  fallbackTestMediaKey,
		encrypted: encryptTestMedia(t, []byte("image ciphertext"), fallbackTestMediaKey, whatsmeow.MediaImage),
	}}
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, fallbackTestDocument())

	require.EqualError(t, err, InlineMediaSizeError("document", InlineMediaMaxBytes+1, true).Error())
	require.ErrorIs(t, d.wireErr, errFileTooLarge)
	require.ErrorIs(t, d.wireErr, context.Canceled)
	require.EqualValues(t, InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+1, d.wireBytes)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestDownloadReuploadedMediaAlternateKeysKeepPlaintextSizeLimit(t *testing.T) {
	dir := t.TempDir()
	encrypted := encryptTestMedia(t, make([]byte, InlineMediaMaxBytes+1), fallbackTestMediaKey, whatsmeow.MediaImage)
	// The encrypted response fits the wire limit; decrypted bytes do not fit.
	require.LessOrEqual(t, len(encrypted), InlineMediaMaxBytes+aesBlockSize+mediaHMACLength)
	downloader := &fakeMediaDownloader{
		hosts:     []string{"mmg.example"},
		responses: map[string]func() (*http.Response, error){"mmg.example": okResponse(encrypted)},
	}
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := downloadReuploadedMedia(ctx, downloader, "/v/t62.7119-24/fresh.enc", fallbackTestDocument(), dir)

	require.EqualError(t, err, InlineMediaSizeError("document", InlineMediaMaxBytes+1, false).Error())
	require.Len(t, downloader.requested, 1)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaStreamingDoesNotRetrySticker(t *testing.T) {
	dir := t.TempDir()
	d := &fakeKeyedDownloader{
		encrypted: encryptTestMedia(t, []byte("sticker"), fallbackTestMediaKey, whatsmeow.MediaDocument),
		mediaKey:  fallbackTestMediaKey,
	}
	_, err := extractMedia(t.Context(), d, dir, &waE2E.StickerMessage{})
	require.ErrorIs(t, err, whatsmeow.ErrInvalidMediaHMAC)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaImage}, d.tried)
	require.Empty(t, d.requests)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaRetryPropagatesCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	d := &fakeKeyedDownloader{
		encrypted:   encryptTestMedia(t, []byte("data"), fallbackTestMediaKey, whatsmeow.MediaVideo),
		mediaKey:    fallbackTestMediaKey,
		beforeRetry: cancel,
	}
	_, err := extractMedia(ctx, d, dir, fallbackUnknownMIMEDocument())
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaSharesWireBudgetAcrossAttempts(t *testing.T) {
	dir := t.TempDir()
	otherKey := []byte("fedcba9876543210fedcba9876543210")
	d := &fakeKeyedDownloader{
		encrypted: encryptTestMedia(t, make([]byte, 3<<20), otherKey, whatsmeow.MediaImage),
		mediaKey:  fallbackTestMediaKey,
	}
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, fallbackUnknownMIMEDocument())

	require.ErrorIs(t, err, errMediaDownloadBudget)
	require.NotErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, errFileTooLarge, "a cross-attempt limit doesn't prove the file is too large")
	require.EqualValues(t, len(d.encrypted)+InlineMediaMaxBytes+aesBlockSize+mediaHMACLength+1, d.wireBytes)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestExtractMediaFullSizeAlternateAfterPrimaryHostFailover(t *testing.T) {
	dir := t.TempDir()
	plaintext := bytes.Repeat([]byte{0x34}, InlineMediaMaxBytes)
	d := &fakeKeyedDownloader{
		encrypted:           encryptTestMedia(t, plaintext, fallbackTestMediaKey, whatsmeow.MediaImage),
		mediaKey:            fallbackTestMediaKey,
		primaryHostFailures: 2,
	}
	ctx := WithInlineMediaLimit(t.Context(), "document")
	got, err := extractMedia(ctx, d, dir, fallbackTestDocument())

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
	d := &fakeKeyedDownloader{
		encrypted: encryptTestMedia(t, make([]byte, InlineMediaMaxBytes+1), fallbackTestMediaKey, whatsmeow.MediaImage),
		mediaKey:  fallbackTestMediaKey,
	}
	require.LessOrEqual(t, len(d.encrypted), InlineMediaMaxBytes+aesBlockSize+mediaHMACLength)
	ctx := WithInlineMediaLimit(t.Context(), "document")
	_, err := extractMedia(ctx, d, dir, fallbackTestDocument())

	require.EqualError(t, err, InlineMediaSizeError("document", InlineMediaMaxBytes+1, false).Error())
	require.Equal(t, []whatsmeow.MediaType{whatsmeow.MediaDocument, whatsmeow.MediaImage}, d.tried)
	require.EqualValues(t, 2*len(d.encrypted), d.wireBytes)
	require.Empty(t, mediaDirEntries(t, dir))
}

func TestDownloadReuploadedMediaPropagatesAuthenticatedDecryptError(t *testing.T) {
	dir := t.TempDir()
	// A synthetic image-label fixture with the correct MAC but an invalid CBC length.
	ciphertext := []byte{1}
	keys := hkdfutil.SHA256(fallbackTestMediaKey, nil, []byte(whatsmeow.MediaImage), 112)
	mac := hmac.New(sha256.New, keys[48:80])
	mac.Write(keys[:16])
	mac.Write(ciphertext)
	encrypted := append(ciphertext, mac.Sum(nil)[:mediaHMACLength]...)
	d := &fakeMediaDownloader{
		hosts:     []string{"mmg.example"},
		responses: map[string]func() (*http.Response, error){"mmg.example": okResponse(encrypted)},
	}
	_, err := downloadReuploadedMedia(t.Context(), d, "/v/fixture", fallbackTestDocument(), dir)

	require.ErrorContains(t, err, "failed to decrypt re-uploaded media")
	require.NotErrorIs(t, err, ErrInvalidReuploadedMediaHMAC)
	require.Len(t, d.requested, 1)
	require.Empty(t, mediaDirEntries(t, dir))
}
