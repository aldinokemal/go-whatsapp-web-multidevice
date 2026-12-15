package usecase

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"os/exec"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
)

const callFFmpegPathEnv = "GOWA_CALL_FFMPEG_PATH"

func (service serviceCall) ControlMedia(ctx context.Context, token string, req call.MediaRequest) (call.CallStatus, error) {
	if err := validations.ValidateCallMedia(ctx, req); err != nil {
		return call.CallStatus{}, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return call.CallStatus{}, err
	}
	var pcm []byte
	if req.Action == "play" {
		if err = calls.CheckPlayback(req.CallID, token); err != nil {
			return call.CallStatus{}, err
		}
		pcm, err = decodeCallUpload(ctx, req.Audio)
		if err != nil {
			return call.CallStatus{}, err
		}
	}
	return calls.ControlMedia(req.CallID, token, req.Action, pcm)
}

func (service serviceCall) Recording(ctx context.Context, id, token string) ([]byte, error) {
	if err := validations.ValidateCallID(ctx, id); err != nil {
		return nil, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return nil, err
	}
	return calls.Recording(id, token)
}

// Force an audio demuxer and pipe-only input. Names, local paths and URLs
// from the request are never passed to FFmpeg.
func decodeCallUpload(ctx context.Context, upload *multipart.FileHeader) ([]byte, error) {
	file, err := upload.Open()
	if err != nil {
		return nil, pkgError.ValidationError("cannot read audio upload")
	}
	defer file.Close()
	var header [12]byte
	if _, err = io.ReadFull(file, header[:]); err != nil {
		return nil, pkgError.ValidationError("invalid audio upload")
	}
	var format string
	switch {
	case string(header[:4]) == "RIFF" && string(header[8:]) == "WAVE":
		format = "wav"
	case string(header[:3]) == "ID3" || header[0] == 0xff && header[1]&0xe6 == 0xe2:
		format = "mp3"
	default:
		return nil, pkgError.ValidationError("expected a WAV or MP3 audio file")
	}
	ffmpeg, err := mediaToolPath(defaultFFmpeg, callFFmpegPathEnv)
	if err != nil {
		return nil, pkgError.InternalServerError("call playback requires FFmpeg")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-xerror",
		"-protocol_whitelist", "pipe", "-f", format, "-i", "pipe:0", "-map", "0:a:0",
		"-ac", "1", "-ar", "16000", "-t", "121", "-f", "s16le", "pipe:1")
	cmd.Stdin = io.MultiReader(bytes.NewReader(header[:]), file)
	pcm, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(pcm) == 0 {
		return nil, pkgError.ValidationError("could not decode audio")
	}
	if len(pcm) > 120*16000*2 {
		return nil, pkgError.ValidationError("call playback is limited to two minutes")
	}
	return pcm, nil
}
