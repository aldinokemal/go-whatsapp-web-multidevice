package usecase

import (
	"bytes"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func callUpload(t *testing.T, data []byte) *multipart.FileHeader {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("audio", "untrusted.mp3")
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	form, err := multipart.NewReader(&body, w.Boundary()).ReadForm(1 << 20)
	require.NoError(t, err)
	t.Cleanup(func() { _ = form.RemoveAll() })
	return form.File["audio"][0]
}

func TestCallPlaybackDecoder(t *testing.T) {
	_, err := decodeCallUpload(t.Context(), callUpload(t, []byte("https://example.org/playlist")))
	require.Error(t, err)
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	t.Setenv(callFFmpegPathEnv, ffmpeg)
	t.Setenv("PATH", t.TempDir())
	mp3, err := os.ReadFile("../pkg/utils/testdata/no-id3.mp3")
	require.NoError(t, err)
	pcm, err := decodeCallUpload(t.Context(), callUpload(t, mp3))
	require.NoError(t, err)
	require.NotEmpty(t, pcm)
	require.Zero(t, len(pcm)%2)
	// Use a seekable output so the WAV header contains the final data length.
	path := filepath.Join(t.TempDir(), "tone.wav")
	require.NoError(t, exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-ac", "2", path).Run())
	wav, err := os.ReadFile(path)
	require.NoError(t, err)
	pcm, err = decodeCallUpload(t.Context(), callUpload(t, wav))
	require.NoError(t, err)
	require.Len(t, pcm, 16000*2)
	_, err = decodeCallUpload(t.Context(), callUpload(t, []byte("RIFFxxxxWAVEfake")))
	require.Error(t, err)
	path = filepath.Join(t.TempDir(), "long.wav")
	require.NoError(t, exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "122", path).Run())
	long, err := os.ReadFile(path)
	require.NoError(t, err)
	_, err = decodeCallUpload(t.Context(), callUpload(t, long))
	require.ErrorContains(t, err, "two minutes")
}

func TestCallPlaybackRejectsRelativeFFmpeg(t *testing.T) {
	t.Setenv(callFFmpegPathEnv, "ffmpeg")
	_, err := decodeCallUpload(t.Context(), callUpload(t, []byte("RIFFxxxxWAVEfake")))
	require.ErrorContains(t, err, "call playback requires FFmpeg")
}

func TestCallPlaybackDefaultIgnoresPATH(t *testing.T) {
	t.Setenv(callFFmpegPathEnv, "")
	t.Setenv("PATH", t.TempDir())
	if _, err := mediaToolPath(defaultFFmpeg, callFFmpegPathEnv); err != nil {
		t.Skipf("packaged FFmpeg unavailable: %v", err)
	}
	mp3, err := os.ReadFile("../pkg/utils/testdata/no-id3.mp3")
	require.NoError(t, err)
	pcm, err := decodeCallUpload(t.Context(), callUpload(t, mp3))
	require.NoError(t, err)
	require.NotEmpty(t, pcm)
}
