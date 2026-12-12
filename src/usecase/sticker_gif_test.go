package usecase

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/webp"
)

func stickerGIF(t *testing.T, size int, delays ...int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White}
	animation := gif.GIF{Delay: delays}
	for i := range delays {
		frame := image.NewPaletted(image.Rect(0, 0, size, 2*size), palette)
		for j := range frame.Pix {
			frame.Pix[j] = uint8(i % 2)
		}
		animation.Image = append(animation.Image, frame)
	}
	var out bytes.Buffer
	require.NoError(t, gif.EncodeAll(&out, &animation))
	return out.Bytes()
}

func TestStickerGIFConversion(t *testing.T) {
	for name, env := range map[string]string{"ffmpeg": ffmpegPathEnv, "webpmux": webpmuxPathEnv} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is required for the conversion test", name)
		}
		if runtime.GOOS == "darwin" && name == "ffmpeg" {
			// Exercise the packaged converter even if PATH points at minimal FFmpeg.
			path = ""
		}
		t.Setenv(env, path)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(input, stickerGIF(t, 8, 18, 37, 90), 0600))
	sticker, err := animatedStickerBytes(t.Context(), input)
	require.NoError(t, err)
	require.NotEmpty(t, sticker)
	require.NoFileExists(t, input+".webp")
	native := filepath.Join(dir, "sticker.webp")
	require.NoError(t, os.WriteFile(native, sticker, 0600))
	animated, width, height, ms := getWebPInfo(t.Context(), native)
	require.True(t, animated)
	require.Equal(t, 512, width)
	require.Equal(t, 512, height)
	require.Equal(t, []int{180, 370, 900}, ms)
	require.Less(t, len(sticker), maxAnimatedStickerBytes)
	again, err := animatedStickerBytes(t.Context(), native)
	require.NoError(t, err)
	require.Equal(t, sticker, again)

	data, err := exec.Command("webpmux", "-get", "frame", "1", native, "-o", "-").Output()
	require.NoError(t, err)
	img, err := webp.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	_, _, _, edge := img.At(0, 256).RGBA()
	_, _, _, center := img.At(256, 256).RGBA()
	require.Zero(t, edge, "the letterbox padding must remain transparent")
	require.NotZero(t, center)

	// Two small patches on a narrow canvas must still scale to a visible pixel.
	thin := stickerGIF(t, 1, 10, 10)
	thin[8], thin[9] = 0, 8 // 2048 pixels high
	require.NoError(t, os.WriteFile(input, thin, 0600))
	resized, err := animatedStickerBytes(t.Context(), input)
	require.NoError(t, err)
	require.NotEmpty(t, resized)

	xmp := filepath.Join(dir, "metadata")
	require.NoError(t, os.WriteFile(xmp, make([]byte, maxAnimatedStickerBytes), 0600))
	large := filepath.Join(dir, "large.webp")
	require.NoError(t, exec.Command("webpmux", "-set", "xmp", xmp, native, "-o", large).Run())
	_, err = animatedStickerBytes(t.Context(), large)
	require.ErrorContains(t, err, "under 500")
	require.NoError(t, exec.Command("webpmux", "-duration", "10000,1", native, "-o", native).Run())
	_, err = animatedStickerBytes(t.Context(), native)
	require.ErrorContains(t, err, "10 seconds")
}

func TestStickerGIFToolsIgnorePATH(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("checks the Linux package defaults")
	}
	for _, binary := range []string{stickerFFmpeg, stickerWebPMux} {
		if _, err := os.Stat(binary); os.IsNotExist(err) {
			t.Skipf("package binary %s is not installed", binary)
		}
	}
	t.Setenv(ffmpegPathEnv, "")
	t.Setenv(webpmuxPathEnv, "")
	t.Setenv("PATH", t.TempDir())
	input := filepath.Join(t.TempDir(), "upload")
	require.NoError(t, os.WriteFile(input, stickerGIF(t, 2, 10, 20), 0600))
	data, err := animatedStickerBytes(t.Context(), input)
	require.NoError(t, err)
	require.NotEmpty(t, data)
	t.Setenv(ffmpegPathEnv, "ffmpeg")
	_, err = animatedStickerBytes(t.Context(), input)
	require.ErrorContains(t, err, "absolute executable path")
}

func TestStickerGIFSources(t *testing.T) {
	data := stickerGIF(t, 4, 12, 34)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="sticker"; filename="upload.gif"`},
		"Content-Type":        {"image/gif"},
	})
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	form, err := multipart.NewReader(&body, writer.Boundary()).ReadForm(1024)
	require.NoError(t, err)
	defer form.RemoveAll()

	t.Cleanup(utils.AllowUntrustedLoopbackForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/gif")
		http.ServeContent(w, r, "sticker.gif", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	url := server.URL + "/sticker%2EGIF?source=/media"
	for _, request := range []domainSend.StickerRequest{
		{Sticker: form.File["sticker"][0]}, {StickerURL: &url},
	} {
		request.Phone = "+6281234567890"
		require.NoError(t, validations.ValidateSendSticker(t.Context(), request))
		path := filepath.Join(t.TempDir(), "input")
		require.NoError(t, saveStickerInput(t.Context(), request, path))
		delays, err := stickerGIFDelays(t.Context(), path)
		require.NoError(t, err)
		require.Equal(t, []int{120, 340}, delays)
	}
	old := config.WhatsappSettingMaxImageSize
	config.WhatsappSettingMaxImageSize = int64(len(data) - 1)
	t.Cleanup(func() { config.WhatsappSettingMaxImageSize = old })
	header := form.File["sticker"][0]
	for _, typ := range []string{"image/gif", "image/png"} {
		header.Header.Set("Content-Type", typ)
		req := domainSend.StickerRequest{BaseRequest: domainSend.BaseRequest{Phone: "+6281234567890"}, Sticker: header}
		require.ErrorContains(t, validations.ValidateSendSticker(t.Context(), req), "configured image size")
	}
}

func TestSingleFrameStickerGIFUsesStaticPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload")
	require.NoError(t, os.WriteFile(path, append(stickerGIF(t, 8, 2000), 0), 0600))
	t.Setenv("PATH", t.TempDir())
	animated, err := animatedStickerBytes(t.Context(), path)
	require.NoError(t, err)
	require.Nil(t, animated)
	still, err := openStickerImage(path)
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 8, 16), still.Bounds())
}

func TestStickerGIFPlainTextConsumesItsDelay(t *testing.T) {
	data := stickerGIF(t, 4, 990, 20)
	control := bytes.Index(data, []byte{0x21, 0xf9, 4})
	require.NotEqual(t, -1, control)
	after := control + 8
	text := []byte{0x21, 0x01, 12, 0, 0, 0, 0, 4, 0, 8, 0, 1, 1, 1, 0, 1, 'A', 0}
	path := filepath.Join(t.TempDir(), "upload")
	require.NoError(t, os.WriteFile(path, bytes.Join([][]byte{data[:after], text, data[after:]}, nil), 0600))
	delays, err := stickerGIFDelays(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, []int{100, 200}, delays)
}

func TestStickerGIFInputLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload")
	t.Setenv("PATH", t.TempDir())
	shortDelays := make([]int, 301)
	for i := range shortDelays {
		shortDelays[i] = 2
	}
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"duration", stickerGIF(t, 4, 990, 11), "10 seconds"},
		{"frames", stickerGIF(t, 1, shortDelays...), "frame or pixel budget"},
		{"truncated", stickerGIF(t, 4, 10, 20)[:28], "invalid sticker GIF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, tc.data, 0600))
			_, err := animatedStickerBytes(t.Context(), path)
			require.ErrorContains(t, err, tc.want)
		})
	}
	// Small frame patches on a larger, otherwise valid logical canvas.
	patches := stickerGIF(t, 4, 10, 20, 30)
	patches[6], patches[7], patches[8], patches[9] = 0, 16, 0, 16
	require.NoError(t, os.WriteFile(path, patches, 0600))
	_, err := animatedStickerBytes(t.Context(), path)
	require.ErrorContains(t, err, "frame or pixel budget")

	old := config.WhatsappSettingMaxImageSize
	config.WhatsappSettingMaxImageSize = int64(len(patches) - 1)
	t.Cleanup(func() { config.WhatsappSettingMaxImageSize = old })
	_, err = animatedStickerBytes(t.Context(), path)
	require.ErrorContains(t, err, "configured image size")
}

func TestStickerGIFConversionFailureCleansUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the failing encoder fixture uses /bin/sh")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(path, stickerGIF(t, 2, 10, 20), 0600))
	t.Setenv(ffmpegPathEnv, filepath.Join(dir, "ffmpeg"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\nfor output do :; done\necho partial > \"$output\"\necho wrote-partial-output >&2\nexit 1\n"), 0700))
	sticker, err := animatedStickerBytes(t.Context(), path)
	require.ErrorContains(t, err, "wrote-partial-output")
	require.Empty(t, sticker)
	require.NoFileExists(t, path+".webp")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = animatedStickerBytes(ctx, path)
	require.ErrorIs(t, err, context.Canceled)
}

func TestStickerToolPathRejectsWritableInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(input, stickerGIF(t, 2, 10, 20), 0600))
	tool := filepath.Join(dir, "ffmpeg")
	require.NoError(t, os.WriteFile(tool, []byte("fixture"), 0700))
	t.Setenv(ffmpegPathEnv, tool)
	require.NoError(t, os.Chmod(tool, 0720))
	_, err := animatedStickerBytes(t.Context(), input)
	require.ErrorContains(t, err, "writable")
	require.NoError(t, os.Chmod(tool, 0700))
	require.NoError(t, os.Chmod(dir, 0730))
	_, err = animatedStickerBytes(t.Context(), input)
	require.ErrorContains(t, err, "writable")
}
