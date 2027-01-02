package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/disintegration/imaging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func writeOrientedJPEG(t *testing.T, path string, orientation byte) {
	t.Helper()
	var encoded bytes.Buffer
	require.NoError(t, jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 3)), &jpeg.Options{Quality: 100}))

	// Minimal little-endian EXIF APP1 segment containing only Orientation.
	exif := []byte{
		0xff, 0xe1, 0x00, 0x22,
		'E', 'x', 'i', 'f', 0x00, 0x00,
		'I', 'I', 0x2a, 0x00, 0x08, 0x00, 0x00, 0x00,
		0x01, 0x00,
		0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00,
		orientation, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	jpegData := encoded.Bytes()
	fixture := make([]byte, 0, len(jpegData)+len(exif))
	fixture = append(fixture, jpegData[:2]...)
	fixture = append(fixture, exif...)
	fixture = append(fixture, jpegData[2:]...)
	require.NoError(t, os.WriteFile(path, fixture, 0600))
}

func TestPrepareImageUploadAppliesEXIFOrientationForHD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orientation-6.jpg")
	writeOrientedJPEG(t, path, 6)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	_, got, err := prepareImageUpload(data, false, true)
	require.NoError(t, err)
	assert.Equal(t, 3, got.Bounds().Dx())
	assert.Equal(t, 2, got.Bounds().Dy())
}

func TestPrepareImageUploadReturnsResizedThumbnailSource(t *testing.T) {
	var data bytes.Buffer
	require.NoError(t, jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1200, 800)), nil))
	sent, source, err := prepareImageUpload(data.Bytes(), true, false)
	require.NoError(t, err)
	require.Equal(t, image.Pt(compressedImageMaxEdge, compressedImageMaxEdge*2/3), source.Bounds().Size())
	msg, err := imageMessageForUpload(sent, source)
	require.NoError(t, err)
	thumb, err := jpeg.DecodeConfig(bytes.NewReader(msg.JPEGThumbnail))
	require.NoError(t, err)
	require.Equal(t, utils.ThumbnailMaxWidth, thumb.Width)
}

func TestPrepareVideoCleansUpPrivateUploadOnFailure(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("TMPDIR", directory)
	t.Setenv("TMP", directory)
	t.Setenv(sendFFmpegPathEnv, filepath.Join(t.TempDir(), "missing.exe")) // Fail after staging.

	upload, cleanup, err := utils.NewMultipartFile("video", "private.mp4", "video/mp4", strings.NewReader("private bytes"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	_, err = prepareVideoForSend(context.Background(), domainSend.VideoRequest{Video: upload})
	require.ErrorContains(t, err, "ffmpeg not installed")
	files, err := os.ReadDir(directory)
	require.NoError(t, err)
	require.Empty(t, files)
}

func testAVI(t *testing.T) []byte {
	t.Helper()
	return testVideoClip(t, "rawvideo", "avi")
}

func testVideoClip(t *testing.T, codec, container string) []byte {
	t.Helper()
	cmd, err := sendFFmpegCommand(t.Context(), "-loglevel", "error", "-f", "lavfi", "-i", "color=size=48x32:rate=2", "-t", "1", "-c:v", codec, "-f", container, "pipe:1")
	if err != nil {
		t.Skip("ffmpeg is required to generate and prepare the video")
	}
	// A one-second clip has no frame at the one-second mark.
	original, err := cmd.Output()
	require.NoError(t, err)
	return original
}

func TestResolveVideoMIME(t *testing.T) {
	const ebml = "\x1a\x45\xdf\xa3"
	require.Equal(t, "video/x-matroska", resolveVideoMIME([]byte(ebml+"\x8b\x42\x82\x88matroska")))
	require.Equal(t, "video/x-matroska", resolveVideoMIME([]byte(ebml+"\x8c\x42\x82\x40\x08matroska")))
	require.Equal(t, "video/webm", resolveVideoMIME([]byte(ebml+"\x87\x42\x82\x84webm\x42\x82\x88matroska")))
	require.Equal(t, "video/webm", resolveVideoMIME([]byte(ebml+"\x42\x82\x01")))
	require.Equal(t, "video/mp4", resolveVideoMIME([]byte("\x00\x00\x00\x10ftypmp42\x00\x00\x00\x00")))
	require.Equal(t, "video/avi", resolveVideoMIME([]byte("RIFF\x00\x00\x00\x00AVI ")))
}

func TestPrepareVideoKeepsMediaUntilCleanup(t *testing.T) {
	original := testAVI(t)
	directory := t.TempDir()
	t.Setenv("TMPDIR", directory)
	t.Setenv("TMP", directory)
	upload, cleanup, err := utils.NewMultipartFile("video", "private.avi", "video/avi", bytes.NewReader(original))
	require.NoError(t, err)
	t.Cleanup(cleanup)

	video, err := prepareVideoForSend(context.Background(), domainSend.VideoRequest{Video: upload})
	require.NoError(t, err)
	sent, err := os.ReadFile(video.path)
	require.NoError(t, err)
	require.Equal(t, original, sent)
	require.Equal(t, "video/avi", video.mimeType)
	_, err = jpeg.Decode(bytes.NewReader(video.thumbnail))
	require.NoError(t, err)
	if _, err := mediaToolPath("/usr/bin/ffprobe", ffprobePathEnv); err == nil {
		require.EqualValues(t, 48, video.metadata.Width)
		require.EqualValues(t, 32, video.metadata.Height)
	}
	// A streamed URL is staged without a filename extension.
	t.Cleanup(utils.AllowUntrustedLoopbackForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "video/avi")
		_, _ = w.Write(original)
	}))
	defer server.Close()
	streamed, err := prepareVideoForSend(t.Context(), domainSend.VideoRequest{VideoURL: &server.URL})
	require.NoError(t, err)
	sent, err = os.ReadFile(streamed.path)
	require.NoError(t, err)
	require.Equal(t, original, sent)
	require.Equal(t, video.mimeType, streamed.mimeType)
	require.Equal(t, video.thumbnail, streamed.thumbnail)
	require.Equal(t, video.metadata, streamed.metadata)
	video.cleanup()
	streamed.cleanup()
	files, err := os.ReadDir(directory)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestVideoCommandsHonorCancellation(t *testing.T) {
	stubMediaTool(t, sendFFmpegPathEnv)
	stubMediaTool(t, ffprobePathEnv)
	upload, cleanup, err := utils.NewMultipartFile("video", "clip.mp4", "video/mp4", strings.NewReader("test"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = prepareVideoForSend(ctx, domainSend.VideoRequest{Video: upload})
	require.ErrorContains(t, err, context.Canceled.Error())
	_, err = runFFProbe(ctx, "-version")
	require.ErrorIs(t, err, context.Canceled)
}

func TestSendAppliesChatTimerAlongsideMessageOptions(t *testing.T) {
	f := newScopeFixture(t)
	f.storeChat(t, scopeDeviceA, 86400)
	f.storeMessage(t, domainChatStorage.Message{ID: "quote", DeviceID: scopeDeviceA, Sender: scopeMember.String(), Content: "original"})
	account, err := types.ParseJID(scopeDeviceA)
	require.NoError(t, err)
	client := scheduledPollClient(t, account)
	client.DangerousInternals().CacheGroupInfo(&types.GroupInfo{JID: scopeGroup, AddressingMode: types.AddressingModePN}, true)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance(scopeDeviceA, client, nil))
	service := NewSendService(f.repo)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) {
		return types.ParseJID(phone)
	}
	service.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{}, nil
	}
	var sent *waE2E.Message
	stop := errors.New("captured before send")
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = msg
		return whatsmeow.SendResponse{}, stop
	}

	base := domainSend.BaseRequest{Phone: scopeGroup.String(), IsForwarded: true}
	file, cleanup, err := utils.NewMultipartFile("file", "test.txt", "text/plain", strings.NewReader("test"))
	require.NoError(t, err)
	t.Cleanup(cleanup)
	_, err = service.SendFile(ctx, domainSend.FileRequest{
		BaseRequest: base, File: file, ReplyMessageID: proto.String("quote"), Mentions: []string{scopeMember.String()},
	})
	require.ErrorIs(t, err, stop)
	info := sent.GetDocumentMessage().GetContextInfo()
	require.EqualValues(t, 86400, info.GetExpiration())
	require.Equal(t, "quote", info.GetStanzaID())
	require.Equal(t, []string{scopeMember.String()}, info.GetMentionedJID())
	require.True(t, info.GetIsForwarded())

	poll := domainSend.PollRequest{BaseRequest: base, Question: "Tea?", Options: []string{"Yes", "No"}, MaxAnswer: 1}
	for _, duration := range []*int{nil, new(0), new(604800)} {
		poll.Duration = duration
		_, err = service.SendPoll(ctx, poll)
		require.ErrorIs(t, err, stop)
		info := sent.GetPollCreationMessage().GetContextInfo()
		want := 86400
		if duration != nil {
			want = *duration
		}
		require.EqualValues(t, want, info.GetExpiration())
		require.True(t, info.GetIsForwarded())
		require.EqualValues(t, 100, info.GetForwardingScore())
		require.Len(t, sent.GetMessageContextInfo().GetMessageSecret(), 32)
	}
}

func TestImageMessageForUpload(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 180, 90))
	var pngFile bytes.Buffer
	require.NoError(t, png.Encode(&pngFile, src))

	msg, err := imageMessageForUpload(pngFile.Bytes(), src)
	require.NoError(t, err)
	require.Equal(t, "image/png", msg.GetMimetype())
	require.EqualValues(t, pngFile.Len(), msg.GetFileLength())
	require.EqualValues(t, 180, msg.GetWidth())
	require.EqualValues(t, 90, msg.GetHeight())
	thumb, err := jpeg.Decode(bytes.NewReader(msg.GetJPEGThumbnail()))
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 100, 50), thumb.Bounds())

	original, err := imageMessageForUpload(pngFile.Bytes(), nil)
	require.NoError(t, err)
	require.Nil(t, original.GetJPEGThumbnail())
}

func TestPrepareImageUploadUsesJPEGForHDPNG(t *testing.T) {
	var src bytes.Buffer
	require.NoError(t, png.Encode(&src, image.NewRGBA(image.Rect(0, 0, 32, 16))))
	data, _, err := prepareImageUpload(src.Bytes(), false, true)
	require.NoError(t, err)
	assert.Equal(t, "image/jpeg", http.DetectContentType(data))
}

func TestResizeImageForHDCapsLongestEdgeWithoutUpscaling(t *testing.T) {
	tests := []struct {
		name       string
		width      int
		height     int
		wantWidth  int
		wantHeight int
	}{
		{name: "landscape", width: 4000, height: 2000, wantWidth: 2560, wantHeight: 1280},
		{name: "portrait", width: 2000, height: 4000, wantWidth: 1280, wantHeight: 2560},
		{name: "small image is not upscaled", width: 1200, height: 800, wantWidth: 1200, wantHeight: 800},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resizeImageForHD(image.NewRGBA(image.Rect(0, 0, tt.width, tt.height)))
			assert.Equal(t, tt.wantWidth, got.Bounds().Dx())
			assert.Equal(t, tt.wantHeight, got.Bounds().Dy())
		})
	}
}

func TestPrepareImageForSendSelectsRequestedQuality(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 3000, 1500))
	tests := []struct {
		name          string
		compress      bool
		hd            bool
		wantWidth     int
		wantHeight    int
		wantProcessed bool
	}{
		{name: "HD overrides compression", compress: true, hd: true, wantWidth: 2560, wantHeight: 1280, wantProcessed: true},
		{name: "HD overrides original mode", compress: false, hd: true, wantWidth: 2560, wantHeight: 1280, wantProcessed: true},
		{name: "legacy compression stays unchanged", compress: true, wantWidth: 600, wantHeight: 300, wantProcessed: true},
		{name: "original mode stays unchanged", wantWidth: 3000, wantHeight: 1500, wantProcessed: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, processed := prepareImageForSend(source, tt.compress, tt.hd)
			assert.Equal(t, tt.wantWidth, got.Bounds().Dx())
			assert.Equal(t, tt.wantHeight, got.Bounds().Dy())
			assert.Equal(t, tt.wantProcessed, processed)
		})
	}
}

func TestPrepareImageForSendCompressCapsNarrowSource(t *testing.T) {
	narrow := image.NewRGBA(image.Rect(0, 0, 1, 8192))
	got, processed := prepareImageForSend(narrow, true, false)
	require.True(t, processed)
	require.LessOrEqual(t, got.Bounds().Dx(), compressedImageMaxEdge)
	require.LessOrEqual(t, got.Bounds().Dy(), hdImageMaxEdge)
	require.LessOrEqual(t, got.Bounds().Dx()*got.Bounds().Dy(), compressedImageMaxEdge*hdImageMaxEdge)

	photo := image.NewRGBA(image.Rect(0, 0, 3000, 1500))
	got, processed = prepareImageForSend(photo, true, false)
	require.True(t, processed)
	assert.Equal(t, 600, got.Bounds().Dx())
	assert.Equal(t, 300, got.Bounds().Dy())

	// A portrait screenshot keeps the 600 px width, as the fixed-width resize did.
	portrait := image.NewRGBA(image.Rect(0, 0, 1080, 2340))
	got, processed = prepareImageForSend(portrait, true, false)
	require.True(t, processed)
	assert.Equal(t, 600, got.Bounds().Dx())
	assert.Equal(t, 1300, got.Bounds().Dy())
}

func TestVideoThumbnailFFmpegArgsFitInsideBox(t *testing.T) {
	args := videoThumbnailFFmpegArgs("clip.mp4", "frame.png")
	assert.Contains(t, args, "scale=100:512:force_original_aspect_ratio=decrease")
	assert.NotContains(t, args, "scale=100:-1")
	joined := strings.Join(args, " ")
	assert.NotContains(t, joined, "100:0")
	assert.Contains(t, joined, "-threads 1 -i clip.mp4", "the limit must reach the decoder")
}

func TestBuildHDVideoFFmpegArgsUses1280BoundingBoxWithoutUpscaling(t *testing.T) {
	want := []string{
		"-i", "input.mp4",
		"-c:v", "libx264",
		"-crf", "23",
		"-preset", "fast",
		"-vf", "scale='min(1280,iw)':'min(1280,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-b:a", "128k",
		"-movflags", "+faststart",
		"-y",
		"output.mp4",
	}

	assert.Equal(t, want, buildHDVideoFFmpegArgs("input.mp4", "output.mp4"))
}

func TestBuildStickerWebPFFmpegArgs(t *testing.T) {
	want := []string{
		"-y",
		"-i", "input.png",
		"-vcodec", "libwebp",
		"-lossless", "0",
		"-compression_level", "6",
		"-q:v", "60",
		"-preset", "default",
		"-loop", "0",
		"-an",
		"output.webp",
	}

	got := buildStickerWebPFFmpegArgs("input.png", "output.webp")
	assert.Equal(t, want, got)
	assert.NotContains(t, got, "-vsync", "ffmpeg 9 removed -vsync; passing it fails the whole conversion")
}

// Give each mocked command a distinct absolute executable path. The hooks
// intercept execution so these tests do not need the actual media packages.
func stubMediaTool(t *testing.T, env string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mock tool.exe")
	require.NoError(t, os.WriteFile(path, nil, 0700))
	t.Setenv(env, path)
	resolved, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	return resolved
}

func TestStaticStickerConversion(t *testing.T) {
	_, ffmpegErr := mediaToolPath(defaultFFmpeg, ffmpegPathEnv)
	_, cwebpErr := mediaToolPath("/usr/bin/cwebp", cwebpPathEnv)
	if ffmpegErr != nil && cwebpErr != nil {
		t.Skip("ffmpeg or cwebp required")
	}

	dir := t.TempDir()
	pngPath := filepath.Join(dir, "sticker.png")

	require.NoError(t, imaging.Save(image.NewNRGBA(image.Rect(0, 0, 4, 4)), pngPath))

	webp, _, err := staticStickerBytes(t.Context(), pngPath)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(webp), 12)
	assert.Equal(t, "RIFF", string(webp[0:4]))
	assert.Equal(t, "WEBP", string(webp[8:12]))
}

func TestStaticStickerFallsBackWhenFFmpegCannotEncode(t *testing.T) {
	ffmpeg := stubMediaTool(t, ffmpegPathEnv)
	cwebp, err := mediaToolPath("/usr/bin/cwebp", cwebpPathEnv)
	if err != nil {
		t.Skip("cwebp required")
	}
	original := runExternalOutput
	t.Cleanup(func() { runExternalOutput = original })
	var commands []string
	runExternalOutput = func(cmd *exec.Cmd) ([]byte, error) {
		commands = append(commands, cmd.Path)
		if cmd.Path == ffmpeg {
			return nil, errors.New("unknown encoder libwebp")
		}
		require.Equal(t, cwebp, cmd.Path)
		return original(cmd)
	}
	input := filepath.Join(t.TempDir(), "input.png")
	require.NoError(t, imaging.Save(image.NewNRGBA(image.Rect(0, 0, 4, 4)), input))
	data, _, err := staticStickerBytes(t.Context(), input)
	require.NoError(t, err)
	require.Equal(t, []string{ffmpeg, cwebp}, commands)
	require.Equal(t, "image/webp", http.DetectContentType(data))
}

func TestStaticStickerKeepsFFmpegErrorWithoutCwebp(t *testing.T) {
	ffmpeg := stubMediaTool(t, ffmpegPathEnv)
	t.Setenv(cwebpPathEnv, filepath.Join(t.TempDir(), "missing.exe"))
	original := runExternalOutput
	t.Cleanup(func() { runExternalOutput = original })
	runExternalOutput = func(cmd *exec.Cmd) ([]byte, error) {
		require.Equal(t, ffmpeg, cmd.Path)
		return nil, errors.New("unknown encoder libwebp")
	}
	input := filepath.Join(t.TempDir(), "input.png")
	require.NoError(t, imaging.Save(image.NewNRGBA(image.Rect(0, 0, 4, 4)), input))
	_, _, err := staticStickerBytes(t.Context(), input)
	require.ErrorContains(t, err, "unknown encoder libwebp")
}

func TestBuildVideoTranscodeArgsSelectsRequestedQuality(t *testing.T) {
	hdArgs := buildHDVideoFFmpegArgs("input.mp4", "output.mp4")
	legacyArgs := []string{
		"-i", "input.mp4",
		"-c:v", "libx264",
		"-crf", "28",
		"-preset", "fast",
		"-vf", "scale=720:-2",
		"-c:a", "aac",
		"-b:a", "128k",
		"-movflags", "+faststart",
		"-y",
		"output.mp4",
	}

	tests := []struct {
		name       string
		compress   bool
		hd         bool
		wantArgs   []string
		wantOutput bool
	}{
		{name: "HD overrides compression", compress: true, hd: true, wantArgs: hdArgs, wantOutput: true},
		{name: "HD overrides original mode", hd: true, wantArgs: hdArgs, wantOutput: true},
		{name: "legacy compression stays unchanged", compress: true, wantArgs: legacyArgs, wantOutput: true},
		{name: "original mode stays unchanged"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotArgs, gotOutput := buildVideoTranscodeArgs("input.mp4", "output.mp4", tt.compress, tt.hd)
			assert.Equal(t, tt.wantArgs, gotArgs)
			assert.Equal(t, tt.wantOutput, gotOutput)
		})
	}
}

func TestParseVideoMetadataUsesContainerDuration(t *testing.T) {
	metadata, err := parseVideoMetadata([]byte(`{
		"streams": [{"width": 1280, "height": 720}],
		"format": {"duration": "13.040000"}
	}`))
	assert.NoError(t, err)
	assert.Equal(t, videoMetadata{Width: 1280, Height: 720, Seconds: 13}, metadata)
}

func TestParseVideoMetadataFallsBackToStreamDuration(t *testing.T) {
	metadata, err := parseVideoMetadata([]byte(`{
		"streams": [{"width": 720, "height": 1280, "duration": "9.750000"}],
		"format": {"duration": "N/A"}
	}`))
	assert.NoError(t, err)
	assert.Equal(t, uint32(9), metadata.Seconds)
}

type replyMessageRepo struct {
	sendStore
	message     *domainChatStorage.Message
	err         error
	gotID       string
	gotDeviceID string
}

func (r *replyMessageRepo) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	r.gotDeviceID = deviceID
	r.gotID = id
	return r.message, r.err
}

func TestWithoutCancelPreservesDeviceContext(t *testing.T) {
	deviceID := "6289605618749@s.whatsapp.net"
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()

	storeCtx := context.WithoutCancel(cancelledCtx)
	inst, ok := whatsapp.DeviceFromContext(storeCtx)
	if !ok || inst == nil {
		t.Fatal("expected device instance to remain in detached context")
	}
	if got := inst.ID(); got != deviceID {
		t.Fatalf("expected device id %q, got %q", deviceID, got)
	}
}

func TestSentPollIsReadyForVotingOnReturn(t *testing.T) {
	f := newScopeFixture(t)
	f.storeChat(t, scopeDeviceA, 0)
	repo := f.repo
	service := NewSendService(repo)
	t.Cleanup(service.Wait)
	ctx := scopeContext(scopeDeviceA)
	service.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeGroup, nil }
	service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: "POLL-SENT-1", Timestamp: time.Now().Truncate(time.Second)}, nil
	}
	req := domainSend.PollRequest{
		BaseRequest: domainSend.BaseRequest{Phone: scopeGroup.String()},
		Question:    "Lunch?", Options: []string{"Pizza", "Sushi"}, MaxAnswer: 1,
	}
	sent, err := service.SendPoll(ctx, req)
	require.NoError(t, err)
	message, err := repo.GetMessageByIDChatAndDevice(scopeDeviceA, scopeGroup.String(), sent.MessageID)
	require.NoError(t, err)
	require.NotNil(t, message)
	def, err := repo.GetPollDefinition(scopeDeviceA, scopeGroup.String(), sent.MessageID)
	require.NoError(t, err)
	require.NotNil(t, def)
	assert.Equal(t, req.Question, def.Question)
	assert.Equal(t, uint32(1), def.SelectableOptionCount)
	assert.Equal(t, "v1", def.Version)
	require.Len(t, def.Options, 2)
	assert.Equal(t, "Sushi", def.Options[1].Name)
	assert.NotEmpty(t, def.Options[1].Hash)

	require.NoError(t, repo.DeleteChatByDevice(scopeDeviceA, message.Timestamp, time.Now(), scopeGroup.String()))
	service.Wait()
	message, err = repo.GetMessageByIDChatAndDevice(scopeDeviceA, scopeGroup.String(), sent.MessageID)
	require.NoError(t, err)
	require.Nil(t, message, "a background write must not recreate the deleted poll")
	def, err = repo.GetPollDefinition(scopeDeviceA, scopeGroup.String(), sent.MessageID)
	require.NoError(t, err)
	require.Nil(t, def)
}

func TestBuildDocumentMessageMIME(t *testing.T) {
	withSendItemsDir(t)
	pdf := pdfWithMediaBox(100, 100)
	req := domainSend.FileRequest{MIMEType: "application/pdf", Caption: "invoice"}
	hash := sha256.Sum256(pdf)
	upload := whatsmeow.UploadResponse{URL: "https://example.org/fixture", DirectPath: "/fixture", FileSHA256: hash[:], FileLength: uint64(len(pdf))}
	msg := buildDocumentMessage(req, "report.txt", pdf, upload)
	assert.Equal(t, "application/pdf", msg.GetMimetype())
	assert.Equal(t, "report.txt", msg.GetTitle())
	assert.Equal(t, "report.txt", msg.GetFileName())
	assert.Equal(t, uint64(len(pdf)), msg.GetFileLength())
	assert.Equal(t, hash[:], msg.GetFileSHA256())
	assert.Equal(t, upload.URL, msg.GetURL())
	assert.Equal(t, upload.DirectPath, msg.GetDirectPath())
	assert.Equal(t, req.Caption, msg.GetCaption())

	url := "https://example.com/report.txt"
	req.FileURL = &url
	msg = buildDocumentMessage(req, "report.txt", pdf, whatsmeow.UploadResponse{})
	assert.Equal(t, "text/plain; charset=utf-8", msg.GetMimetype())

	msg = buildDocumentMessage(domainSend.FileRequest{}, "report", pdf, whatsmeow.UploadResponse{})
	assert.Equal(t, "application/pdf", msg.GetMimetype())

	var pngFile bytes.Buffer
	require.NoError(t, png.Encode(&pngFile, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	msg = buildDocumentMessage(domainSend.FileRequest{MIMEType: "image/png"}, "scan.pdf", pngFile.Bytes(), whatsmeow.UploadResponse{})
	_, err := jpeg.Decode(bytes.NewReader(msg.GetJPEGThumbnail()))
	require.NoError(t, err)
}

func TestResolveDocumentMIME(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		wantMIME string
	}{
		{
			name:     "Docx",
			filename: "document.docx",
			wantMIME: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		},
		{
			name:     "Xlsx",
			filename: "spreadsheet.xlsx",
			wantMIME: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		},
		{
			name:     "Pptx",
			filename: "presentation.pptx",
			wantMIME: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		},
		{
			name:     "Zip",
			filename: "archive.zip",
			wantMIME: "application/zip",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveDocumentMIME(tt.filename, []byte("dummy"))
			if got != tt.wantMIME {
				t.Fatalf("resolveDocumentMIME() = %q, want %q", got, tt.wantMIME)
			}
		})
	}
}

func TestBuildLinkMessageText(t *testing.T) {
	tests := []struct {
		name    string
		caption string
		link    string
		want    string
	}{
		{
			name: "returns link when caption is empty",
			link: "https://example.com",
			want: "https://example.com",
		},
		{
			name:    "joins caption and link with newline",
			caption: "Check this out",
			link:    "https://example.com",
			want:    "Check this out\nhttps://example.com",
		},
		{
			name:    "ignores blank caption",
			caption: "   ",
			link:    "https://example.com",
			want:    "https://example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildLinkMessageText(tt.caption, tt.link)
			if got != tt.want {
				t.Fatalf("buildLinkMessageText() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizeSendErrorMapsReachoutTimelock(t *testing.T) {
	err := normalizeSendError(errors.Join(whatsmeow.ErrServerReturnedError, errors.New("server returned error 463")))

	genericErr, ok := err.(pkgError.GenericError)
	if !ok {
		t.Fatalf("expected generic error, got %T", err)
	}
	if got := genericErr.ErrCode(); got != "WA_REACHOUT_TIMELOCK" {
		t.Fatalf("expected WA_REACHOUT_TIMELOCK code, got %q", got)
	}
	if got := genericErr.StatusCode(); got != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, got)
	}
	if got := genericErr.Error(); got != string(pkgError.ErrWaReachoutTimelock) {
		t.Fatalf("unexpected error message: %q", got)
	}
}

func TestMergeReplyContextAddsQuoteFields(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"
	repo := &replyMessageRepo{
		sendStore: newScopeFixture(t).repo,
		message: &domainChatStorage.Message{
			Sender:  "628123456789@s.whatsapp.net",
			Content: "quoted message body",
		},
	}
	service := serviceSend{chatStorageRepo: repo}
	contextInfo := &waE2E.ContextInfo{}

	deviceID := "6289605618749@s.whatsapp.net"
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))
	got := service.mergeReplyContext(ctx, contextInfo, &replyID, types.JID{})

	if got != contextInfo {
		t.Fatal("expected existing context info to be reused")
	}
	if repo.gotID != replyID {
		t.Fatalf("expected lookup for reply ID %q, got %q", replyID, repo.gotID)
	}
	if repo.gotDeviceID != deviceID {
		t.Fatalf("expected device-scoped lookup for %q, got %q", deviceID, repo.gotDeviceID)
	}
	if got.GetStanzaID() != replyID {
		t.Fatalf("expected stanza ID %q, got %q", replyID, got.GetStanzaID())
	}
	if got.GetParticipant() != "628123456789@s.whatsapp.net" {
		t.Fatalf("unexpected participant: %q", got.GetParticipant())
	}
	if got.GetQuotedMessage().GetConversation() != "quoted message body" {
		t.Fatalf("unexpected quoted body: %q", got.GetQuotedMessage().GetConversation())
	}
}

func TestMergeReplyContextChecksActualChatwootRecipient(t *testing.T) {
	const requested = "5500912345678@s.whatsapp.net"
	recipient := types.NewJID("550012345678", types.DefaultUserServer)
	ctx := whatsapp.WithChatwootQuote(t.Context(), recipient.String())
	replyID := "previous"
	row := &domainChatStorage.Message{ChatJID: requested}
	service := serviceSend{chatStorageRepo: &replyMessageRepo{sendStore: newScopeFixture(t).repo, message: row}}
	require.Nil(t, service.mergeReplyContext(ctx, nil, &replyID, recipient))
	row.ChatJID = recipient.String()
	require.Equal(t, replyID, service.mergeReplyContext(ctx, nil, &replyID, recipient).GetStanzaID())
}

func TestMergeReplyContextPrivateReplyCarriesGroupRemoteJID(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"
	group := "120363025555555555@g.us"
	author := types.NewJID("628123456789", types.DefaultUserServer)

	tests := []struct {
		name       string
		chatJID    string
		recipient  types.JID
		wantRemote string
	}{
		{name: "group message quoted in the author's chat", chatJID: group, recipient: author, wantRemote: group},
		{name: "group message quoted in the same group", chatJID: group, recipient: types.NewJID("120363025555555555", types.GroupServer)},
		{name: "1:1 message stored under the LID", chatJID: "123456789012345@lid", recipient: author},
		{name: "1:1 message in the same chat", chatJID: author.String(), recipient: author},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := serviceSend{chatStorageRepo: &replyMessageRepo{sendStore: newScopeFixture(t).repo, message: &domainChatStorage.Message{
				ChatJID: tt.chatJID,
				Sender:  author.String(),
				Content: "quoted message body",
			}}}

			got := service.mergeReplyContext(context.Background(), nil, &replyID, tt.recipient)

			if got.GetRemoteJID() != tt.wantRemote {
				t.Fatalf("expected remote JID %q, got %q", tt.wantRemote, got.GetRemoteJID())
			}
			if got.GetStanzaID() != replyID {
				t.Fatalf("expected stanza ID %q, got %q", replyID, got.GetStanzaID())
			}
		})
	}
}

func TestMergeReplyContextPreservesExistingContext(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"
	repo := &replyMessageRepo{
		sendStore: newScopeFixture(t).repo,
		message: &domainChatStorage.Message{
			Sender:  "628123456789@s.whatsapp.net",
			Content: "quoted message body",
		},
	}
	service := serviceSend{chatStorageRepo: repo}
	contextInfo := &waE2E.ContextInfo{
		IsForwarded:     proto.Bool(true),
		ForwardingScore: proto.Uint32(100),
		Expiration:      proto.Uint32(3600),
		MentionedJID:    []string{"628999999999@s.whatsapp.net"},
	}

	got := service.mergeReplyContext(context.Background(), contextInfo, &replyID, types.JID{})

	if !got.GetIsForwarded() {
		t.Fatal("expected forwarded flag to be preserved")
	}
	if got.GetForwardingScore() != 100 {
		t.Fatalf("expected forwarding score 100, got %d", got.GetForwardingScore())
	}
	if got.GetExpiration() != 3600 {
		t.Fatalf("expected expiration 3600, got %d", got.GetExpiration())
	}
	if len(got.GetMentionedJID()) != 1 || got.GetMentionedJID()[0] != "628999999999@s.whatsapp.net" {
		t.Fatalf("expected mentioned JIDs to be preserved, got %#v", got.GetMentionedJID())
	}
	if got.GetQuotedMessage().GetConversation() != "quoted message body" {
		t.Fatalf("unexpected quoted body: %q", got.GetQuotedMessage().GetConversation())
	}
}

func TestMergeReplyContextLeavesExistingContextWhenReplyUnavailable(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"

	tests := []struct {
		name    string
		replyID *string
		message *domainChatStorage.Message
		err     error
	}{
		{
			name: "nil reply ID",
		},
		{
			name:    "empty reply ID",
			replyID: proto.String(""),
		},
		{
			name:    "message not found",
			replyID: &replyID,
		},
		{
			name:    "lookup error",
			replyID: &replyID,
			err:     errors.New("storage unavailable"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contextInfo := &waE2E.ContextInfo{Expiration: proto.Uint32(3600)}
			service := serviceSend{chatStorageRepo: &replyMessageRepo{
				sendStore: newScopeFixture(t).repo,
				message:   tt.message,
				err:       tt.err,
			}}

			got := service.mergeReplyContext(context.Background(), contextInfo, tt.replyID, types.JID{})

			if got != contextInfo {
				t.Fatal("expected existing context info to be reused")
			}
			if got.GetExpiration() != 3600 {
				t.Fatalf("expected expiration to remain 3600, got %d", got.GetExpiration())
			}
			if got.GetStanzaID() != "" {
				t.Fatalf("expected no stanza ID, got %q", got.GetStanzaID())
			}
			if got.GetQuotedMessage() != nil {
				t.Fatalf("expected no quoted message, got %#v", got.GetQuotedMessage())
			}
		})
	}
}

func TestSendForwardMessageNotFound(t *testing.T) {
	repo := &replyMessageRepo{sendStore: newScopeFixture(t).repo}
	service := serviceSend{chatStorageRepo: repo}
	deviceID := "6289605618749@s.whatsapp.net"
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))

	_, err := service.SendForward(ctx, domainSend.ForwardRequest{
		MessageID: "missing-id",
		Phone:     "628123456789@s.whatsapp.net",
	})
	if err == nil {
		t.Fatal("expected error for missing message")
	}
	if repo.gotID != "missing-id" {
		t.Fatalf("expected lookup for missing-id, got %q", repo.gotID)
	}
	if repo.gotDeviceID != deviceID {
		t.Fatalf("expected device-scoped lookup for %q, got %q", deviceID, repo.gotDeviceID)
	}
}

func TestForwardDurationOptionExplicitZero(t *testing.T) {
	zero := 0
	got := forwardDurationOption(context.Background(), &serviceSend{}, domainSend.ForwardRequest{
		Phone:    "628123456789@s.whatsapp.net",
		Duration: &zero,
	}, types.NewJID("628123456789", types.DefaultUserServer))
	if got == nil || *got != 0 {
		t.Fatalf("expected explicit duration 0 to be honored, got %v", got)
	}
}

func TestSendForwardUnsupportedType(t *testing.T) {
	repo := &replyMessageRepo{
		sendStore: newScopeFixture(t).repo,
		message: &domainChatStorage.Message{
			MediaType: "call",
			Content:   "incoming call",
		},
	}
	service := serviceSend{chatStorageRepo: repo}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("6289605618749@s.whatsapp.net", nil, nil))

	_, err := service.SendForward(ctx, domainSend.ForwardRequest{
		MessageID: "call-msg-id",
		Phone:     "628123456789@s.whatsapp.net",
	})
	if err == nil {
		t.Fatal("expected error for unsupported type")
	}
	genericErr, ok := err.(pkgError.GenericError)
	if !ok {
		t.Fatalf("expected validation error, got %T: %v", err, err)
	}
	if genericErr.Error() != utils.ErrUnsupportedForwardType {
		t.Fatalf("error = %q, want %q", genericErr.Error(), utils.ErrUnsupportedForwardType)
	}
}

// A sender persisted before senders were normalised on the way in still carries
// AD/device identity. The quote reader must not trust it: a device-suffixed JID
// matches no participant of a chat, so the recipient cannot attribute the quote.
func TestMergeReplyContextNormalizesALegacyDeviceSuffixedSender(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"
	repo := &replyMessageRepo{
		sendStore: newScopeFixture(t).repo,
		message: &domainChatStorage.Message{
			Sender:  "628123456789:32@s.whatsapp.net", // written before the fix
			Content: "quoted message body",
		},
	}
	service := serviceSend{chatStorageRepo: repo}

	ctx := whatsapp.ContextWithDevice(context.Background(),
		whatsapp.NewDeviceInstance("6289605618749@s.whatsapp.net", nil, nil))
	got := service.mergeReplyContext(ctx, &waE2E.ContextInfo{}, &replyID, types.JID{})

	if got.GetParticipant() != "628123456789@s.whatsapp.net" {
		t.Fatalf("expected the stored sender to be normalized, got %q", got.GetParticipant())
	}
}

// A stored value that will not parse must pass through rather than be dropped:
// a wrong participant is recoverable, an empty one loses the quote entirely.
func TestMergeReplyContextPassesThroughAnUnparseableSender(t *testing.T) {
	replyID := "3EB089B9D6ADD58153C561"
	repo := &replyMessageRepo{
		sendStore: newScopeFixture(t).repo,
		message:   &domainChatStorage.Message{Sender: "not-a-jid", Content: "body"},
	}
	service := serviceSend{chatStorageRepo: repo}

	ctx := whatsapp.ContextWithDevice(context.Background(),
		whatsapp.NewDeviceInstance("6289605618749@s.whatsapp.net", nil, nil))
	got := service.mergeReplyContext(ctx, &waE2E.ContextInfo{}, &replyID, types.JID{})

	if got.GetParticipant() != "not-a-jid" {
		t.Fatalf("expected the raw sender to survive, got %q", got.GetParticipant())
	}
}

func TestWithAllowReshare(t *testing.T) {
	assert.Nil(t, withAllowReshare(nil, false))

	got := withAllowReshare(nil, true)
	require.NotNil(t, got)
	assert.True(t, got.GetFeatureEligibilities().GetCanBeReshared())

	existing := &waE2E.ContextInfo{MentionedJID: []string{"628123456789@s.whatsapp.net"}}
	got = withAllowReshare(existing, true)
	assert.Same(t, existing, got)
	assert.Equal(t, []string{"628123456789@s.whatsapp.net"}, got.GetMentionedJID())
	assert.True(t, got.GetFeatureEligibilities().GetCanBeReshared())
}

func TestSentMessageDeviceKeepsTheSendingAccountAfterRepair(t *testing.T) {
	first := types.NewADJID("15550100001", types.WhatsAppDomain, 11)
	second := types.NewADJID("15550100002", types.WhatsAppDomain, 12)
	client := whatsmeow.NewClient(&store.Device{ID: &first}, nil)
	repo := newScopeFixture(t).repo
	slot := whatsapp.NewDeviceInstance("sales", client, repo)
	sender := sentMessageDevice(whatsapp.ContextWithDevice(t.Context(), slot), client)

	slot.SetClient(whatsmeow.NewClient(&store.Device{ID: &second}, nil))
	storeCtx := whatsapp.ContextWithDevice(t.Context(), sender)
	require.Equal(t, first.ToNonAD().String(), storageDeviceID(storeCtx))
	require.Equal(t, "sales", sender.ID())
	require.Same(t, repo, sender.GetChatStorage(), "outgoing webhooks must use the slot policy even when AD lookup is ambiguous")
	require.Same(t, client, whatsapp.ClientFromContext(storeCtx))
}

func TestStyledStatusAndCustomPreview(t *testing.T) {
	ctx := scopeContext(scopeDeviceA)
	service := NewSendService(newScopeFixture(t).repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
	var sent *waE2E.ExtendedTextMessage
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = msg.GetExtendedTextMessage()
		return whatsmeow.SendResponse{ID: sent.GetText()}, nil
	}
	req := domainSend.MessageRequest{BaseRequest: domainSend.BaseRequest{Phone: types.StatusBroadcastJID.String()}, Message: "Hello", AllowReshare: true, BackgroundColor: "#00aa33", TextColor: "#FFFFFF", Font: "system"}
	_, err := service.SendText(ctx, req)
	require.NoError(t, err)
	require.Equal(t, uint32(0xff00aa33), sent.GetBackgroundArgb())
	require.Equal(t, uint32(0xffffffff), sent.GetTextArgb())
	require.NotNil(t, sent.Font)
	require.Equal(t, waE2E.ExtendedTextMessage_SYSTEM, sent.GetFont())
	require.True(t, sent.GetContextInfo().GetFeatureEligibilities().GetCanBeReshared())
	req.AllowReshare = false
	req.Phone = scopeMember.String()
	_, err = service.SendText(ctx, req)
	require.Error(t, err)
	req.Phone, req.Font = types.StatusBroadcastJID.String(), "unknown"
	_, err = service.SendText(ctx, req)
	require.Error(t, err)
	req.Font, req.TextColor = "system_bold", "#123"
	_, err = service.SendText(ctx, req)
	require.Error(t, err)

	link := domainSend.LinkRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeMember.String()}, Link: "https://example.com/offer", Caption: "Summer", PreviewTitle: "Offer", PreviewDescription: "Ends today"}
	_, err = service.SendLink(ctx, link)
	require.NoError(t, err)
	require.Equal(t, link.Link, sent.GetMatchedText())
	require.Equal(t, link.PreviewTitle, sent.GetTitle())
	require.Equal(t, link.PreviewDescription, sent.GetDescription())
	require.Nil(t, sent.Font)
	require.Nil(t, sent.BackgroundArgb)
	link.PreviewThumbnailURL = "file:///invalid"
	_, err = service.SendLink(ctx, link)
	require.Error(t, err)
}

func TestCustomLinkThumbnailUsesImageOnly(t *testing.T) {
	t.Cleanup(utils.AllowUntrustedLoopbackForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/thumb", r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
		assert.NoError(t, png.Encode(w, image.NewRGBA(image.Rect(0, 0, 24, 24))))
	}))
	t.Cleanup(server.Close)
	client := whatsmeow.NewClient(&store.Device{}, nil)
	request := domainSend.LinkRequest{Link: server.URL + "/page", PreviewThumbnailURL: server.URL + "/thumb", PreviewTitle: "Lunch"}
	msg, err := buildLinkPreviewMessage(t.Context(), client, scopeMember, request.Link, request)
	require.NoError(t, err)
	preview := msg.GetExtendedTextMessage()
	require.Equal(t, "image/jpeg", http.DetectContentType(preview.GetJPEGThumbnail()))
	require.Equal(t, "Lunch", preview.GetTitle())
	require.Equal(t, request.Link, preview.GetMatchedText())
}

func TestPreviewThumbnailErrorsKeepSignedURLPrivate(t *testing.T) {
	t.Cleanup(utils.AllowUntrustedLoopbackForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/denied":
			w.WriteHeader(http.StatusForbidden)
		case "/large":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", "999999999999")
		default:
			w.Header().Set("Content-Type", "image/private-value")
		}
	}))
	t.Cleanup(server.Close)
	for path, reason := range map[string]string{"/denied": "403", "/large": "maximum allowed size", "/type": "unsupported file type"} {
		req := domainSend.LinkRequest{PreviewThumbnailURL: server.URL + path + "?signature=private-value"}
		_, err := buildLinkPreviewMessage(t.Context(), nil, scopeMember, "", req)
		require.ErrorContains(t, err, reason)
		require.NotContains(t, err.Error(), "private-value")
	}
}

func TestSendLocationOptionalMetadata(t *testing.T) {
	f := newScopeFixture(t)
	ctx := scopeContext(scopeDeviceA)
	service := NewSendService(f.repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
	var sent *waE2E.Message
	sends := 0
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent, sends = msg, sends+1
		return whatsmeow.SendResponse{ID: fmt.Sprintf("SENT-%d", sends), Timestamp: time.Now().Truncate(time.Second)}, nil
	}
	base := domainSend.BaseRequest{Phone: scopeMember.String(), Duration: new(86400)}
	location := domainSend.LocationRequest{BaseRequest: base, Latitude: "-7.797068", Longitude: "110.370529"}
	const coords = "📍 -7.797068, 110.370529"
	const mapsURL = "https://maps.google.com/?q=-7.797068,110.370529"
	for _, tt := range []struct{ name, address, content string }{
		{"", "", coords},
		{"Tugu", "", coords + " — Tugu"},
		{"", "Jl. Jend. Sudirman", coords + " — Jl. Jend. Sudirman"},
		{"Tugu", "Jl. Jend. Sudirman", coords + " — Tugu — Jl. Jend. Sudirman"},
		{"  ", " Jl. Jend. Sudirman ", coords + " — Jl. Jend. Sudirman"},
		{"Tugu", mapsURL, coords + " — Tugu — " + mapsURL},
	} {
		location.Name, location.Address = tt.name, tt.address
		resp, err := service.SendLocation(ctx, location)
		require.NoError(t, err)
		service.Wait()
		pin := sent.GetLocationMessage()
		require.NotNil(t, pin)
		require.Equal(t, tt.name != "", pin.Name != nil)
		require.Equal(t, tt.address != "", pin.Address != nil)
		require.Equal(t, tt.name, pin.GetName())
		require.Equal(t, tt.address, pin.GetAddress())
		require.EqualValues(t, -7.797068, pin.GetDegreesLatitude())
		require.EqualValues(t, 86400, pin.GetContextInfo().GetExpiration())

		stored, err := f.repo.GetMessageByIDChatAndDevice(scopeDeviceA, base.Phone, resp.MessageID)
		require.NoError(t, err)
		require.NotNil(t, stored)
		require.Equal(t, tt.content, stored.Content)

		forward := domainSend.ForwardRequest{Phone: base.Phone, MessageID: resp.MessageID}
		scheduler := ScheduleService{repo: f.repo}
		require.NoError(t, scheduler.validateScheduledForward(ctx, forward))
		_, err = service.SendForward(ctx, forward)
		require.NoError(t, err)
		require.Equal(t, stored.Content, sent.GetExtendedTextMessage().GetText())
	}
}

func TestSendVideoNote(t *testing.T) {
	f := newScopeFixture(t)
	ctx := scopeContext(scopeDeviceA)
	service := NewSendService(f.repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return types.ParseJID(phone) }
	service.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		return whatsmeow.UploadResponse{URL: "https://mmg.example/v", DirectPath: "/v", FileLength: 4}, nil
	}
	var sent *waE2E.Message
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sent = msg
		return whatsmeow.SendResponse{ID: "NOTE", Timestamp: time.Now().Truncate(time.Second)}, nil
	}
	upload, cleanup, err := utils.NewMultipartFile("video", "note.avi", "video/avi", bytes.NewReader(testAVI(t)))
	require.NoError(t, err)
	t.Cleanup(cleanup)

	base := domainSend.BaseRequest{Phone: scopeMember.String(), Duration: new(86400)}
	_, err = service.SendVideo(ctx, domainSend.VideoRequest{BaseRequest: base, Video: upload, AsNote: true})
	require.NoError(t, err)
	require.Nil(t, sent.VideoMessage)
	note := sent.GetPtvMessage()
	require.NotNil(t, note)
	require.Equal(t, "/v", note.GetDirectPath())
	require.NotEmpty(t, note.GetJPEGThumbnail())
	require.EqualValues(t, 86400, note.GetContextInfo().GetExpiration())

	service.Wait()
	stored, err := f.repo.GetMessageByIDChatAndDevice(scopeDeviceA, base.Phone, "NOTE")
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, "video_note", stored.MediaType)
}

// client.SendMessage cannot send channel polls, and both answer alike while offline.
func TestSendServiceUsesTheChannelAwareSender(t *testing.T) {
	require.Equal(t, reflect.ValueOf(whatsapp.SendMessage).Pointer(), reflect.ValueOf(NewSendService(nil).sendMessage).Pointer())
}
