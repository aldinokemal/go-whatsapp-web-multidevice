package usecase

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
)

const (
	maxAnimatedStickerBytes = 500 * 1024
	maxStickerDurationMS    = 10_000
	maxGIFFrames            = 300

	stickerFFmpeg  = "/usr/bin/ffmpeg"
	stickerWebPMux = "/usr/bin/webpmux"
	ffmpegPathEnv  = "GOWA_STICKER_FFMPEG_PATH"
	webpmuxPathEnv = "GOWA_STICKER_WEBPMUX_PATH"
)

// animatedStickerBytes returns nil when the regular still-image path should run.
func animatedStickerBytes(ctx context.Context, path string) ([]byte, error) {
	delays, err := stickerGIFDelays(ctx, path)
	if err != nil || len(delays) == 1 {
		return nil, err
	}
	if len(delays) > 1 {
		output := path + ".webp"
		defer os.Remove(output)
		if err := convertGIFSticker(ctx, path, output, delays); err != nil {
			return nil, err
		}
		path = output
	}

	infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var animated bool
	var width, height int
	var actualDelays []int
	if len(delays) > 1 {
		output, err := stickerToolOutput(exec.CommandContext(infoCtx, stickerWebPMux, "-info", path), webpmuxPathEnv)
		if err != nil {
			return nil, fmt.Errorf("inspecting converted GIF with webpmux: %w", err)
		}
		animated, width, height, actualDelays = parseWebPInfo(output)
	} else {
		animated, width, height, actualDelays = getWebPInfo(infoCtx, path)
	}
	if err := infoCtx.Err(); err != nil {
		return nil, err
	}
	if len(delays) > 1 && (!animated || !slices.Equal(delays, actualDelays)) {
		return nil, pkgError.InternalServerError("could not verify converted GIF frame timing")
	}
	if !animated {
		return nil, nil
	}
	if width != stickerMaxEdge || height != stickerMaxEdge {
		return nil, pkgError.ValidationError(fmt.Sprintf("animated WebP stickers must be exactly 512x512 pixels (got %dx%d). Please resize your sticker before uploading.", width, height))
	}
	var durationMS int64
	for _, ms := range actualDelays {
		durationMS += int64(ms)
	}
	if len(actualDelays) == 0 || durationMS > maxStickerDurationMS {
		return nil, pkgError.ValidationError("animated WebP duration must be readable and at most 10 seconds")
	}
	file, err := os.OpenInRoot(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, pkgError.InternalServerError(fmt.Sprintf("failed to open animated WebP: %v", err))
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxAnimatedStickerBytes))
	if err != nil {
		return nil, pkgError.InternalServerError(fmt.Sprintf("failed to read animated WebP: %v", err))
	}
	if len(data) >= maxAnimatedStickerBytes {
		return nil, pkgError.ValidationError("animated WebP stickers must be under 500 KB")
	}
	return data, nil
}

// stickerGIFDelays inspects block headers without decompressing any pixels.
// Each frame costs a full canvas even if its image descriptor is a small patch.
func stickerGIFDelays(ctx context.Context, path string) ([]int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	magic, err := r.Peek(6)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if string(magic) != "GIF87a" && string(magic) != "GIF89a" {
		return nil, nil
	}
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > config.WhatsappSettingMaxImageSize {
		return nil, pkgError.ValidationError("GIF exceeds the configured image size limit")
	}
	delays, err := readGIFFrameDelays(ctx, r)
	if err != nil && ctx.Err() == nil {
		return nil, pkgError.ValidationError(fmt.Sprintf("invalid sticker GIF: %v", err))
	}
	return delays, err
}

func readGIFFrameDelays(ctx context.Context, r *bufio.Reader) ([]int, error) {
	var header [13]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	word := binary.LittleEndian.Uint16
	width, height := int(word(header[6:8])), int(word(header[8:10]))
	if err := utils.ValidateImageDimensions(width, height); err != nil {
		return nil, err
	}
	skipPalette := func(flags byte) error {
		if flags&0x80 == 0 {
			return nil
		}
		_, err := r.Discard(3 * (2 << (flags & 7)))
		return err
	}
	if err := skipPalette(header[10]); err != nil {
		return nil, err
	}

	var delays []int
	totalMS, delayMS := 0, 100
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		block, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		switch block {
		case 0x3b: // trailer
			if len(delays) == 0 {
				return nil, fmt.Errorf("missing frames")
			}
			if len(delays) > 1 {
				if _, err := r.ReadByte(); err != io.EOF {
					return nil, fmt.Errorf("unexpected data after GIF trailer")
				}
			}
			return delays, nil
		case 0x21: // extension
			label, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			if label == 0x01 { // plain text consumes the pending graphic control
				delayMS = 100
			}
			if label == 0xf9 { // graphic control extension
				var control [6]byte
				if _, err := io.ReadFull(r, control[:]); err != nil {
					return nil, err
				}
				if control[0] != 4 || control[5] != 0 {
					return nil, fmt.Errorf("invalid graphic control block")
				}
				delayMS = int(word(control[2:4])) * 10
				if delayMS < 20 { // GIF playback convention used by FFmpeg
					delayMS = 100
				}
				continue
			}
		case 0x2c: // image descriptor
			var frame [9]byte
			if _, err := io.ReadFull(r, frame[:]); err != nil {
				return nil, err
			}
			w, h := int(word(frame[4:6])), int(word(frame[6:8]))
			if w == 0 || h == 0 || int(word(frame[:2]))+w > width || int(word(frame[2:4]))+h > height {
				return nil, fmt.Errorf("frame outside GIF canvas")
			}
			delays = append(delays, delayMS)
			totalMS += delayMS
			delayMS = 100
			if len(delays) > maxGIFFrames || int64(len(delays))*int64(width)*int64(height) > utils.MaxImagePixels {
				return nil, fmt.Errorf("GIF exceeds frame or pixel budget")
			}
			if len(delays) > 1 && totalMS > maxStickerDurationMS {
				return nil, fmt.Errorf("animation exceeds 10 seconds")
			}
			if err := skipPalette(frame[8]); err != nil {
				return nil, err
			}
			if _, err := r.ReadByte(); err != nil { // LZW code size
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown GIF block")
		}
		// Extensions and compressed image data both use length-prefixed sub-blocks.
		for {
			n, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			if n == 0 {
				break
			}
			if _, err := r.Discard(int(n)); err != nil {
				return nil, err
			}
		}
	}
}

// Use the packaged binary by default, or an absolute path set by the operator.
// Neither request data nor the process search path selects a GIF converter.
func stickerToolOutput(cmd *exec.Cmd, overrideEnv string) ([]byte, error) {
	path := os.Getenv(overrideEnv)
	if path == "" {
		path = cmd.Path
		switch runtime.GOOS {
		case "darwin":
			prefix := "/usr/local"
			if runtime.GOARCH == "arm64" {
				prefix = "/opt/homebrew"
			}
			path = filepath.Join(prefix, "bin", filepath.Base(path))
			// Homebrew's standard FFmpeg may lack the animated WebP encoder.
			if overrideEnv == ffmpegPathEnv {
				if full, err := exec.LookPath(filepath.Join(prefix, "opt/ffmpeg-full/bin/ffmpeg")); err == nil {
					path = full
				}
			}
		case "windows":
			return nil, fmt.Errorf("set %s to the absolute executable path", overrideEnv)
		}
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%s must be an absolute executable path", overrideEnv)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("locating sticker tool (configure %s for a custom installation): %w", overrideEnv, err)
	}
	if runtime.GOOS != "windows" {
		for _, target := range []string{path, filepath.Dir(path)} {
			info, err := os.Stat(target)
			if err != nil {
				return nil, err
			}
			if info.Mode().Perm()&0022 != 0 {
				return nil, fmt.Errorf("sticker tool installation must not be group- or world-writable")
			}
		}
	}
	cmd.Path, cmd.Args[0] = path, path
	return cmd.Output()
}

func convertGIFSticker(ctx context.Context, input, output string, delays []int) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	args := []string{"-v", "error", "-nostdin", "-y", "-xerror", "-f", "gif", "-ignore_loop", "1", "-i", input,
		"-vf", "scale='clip(round(512*a),1,512)':'clip(round(512/a),1,512)',format=rgba,pad=512:512:-1:-1:color=black@0",
		"-frames:v", strconv.Itoa(len(delays)), "-c:v", "libwebp", "-q:v", "40", "-loop", "0", "-enc_time_base", "1:100"}
	run := func(syncFlag, syncMode string) error {
		_, err := stickerToolOutput(exec.CommandContext(ctx, stickerFFmpeg, append(args, syncFlag, syncMode, output)...), ffmpegPathEnv)
		return err
	}
	err := run("-fps_mode", "passthrough")
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && strings.Contains(string(exitErr.Stderr), "Unrecognized option 'fps_mode'") {
		// FFmpeg before 5.1 uses -vsync; FFmpeg 9 removed it.
		err = run("-vsync", "0")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if errors.As(err, &exitErr) && len(exitErr.Stderr) != 0 {
			return fmt.Errorf("GIF sticker conversion with ffmpeg: %w: %.300s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return fmt.Errorf("GIF sticker conversion with ffmpeg: %w", err)
	}
	info, err := os.Stat(output)
	if err != nil {
		return err
	}
	if info.Size() >= maxAnimatedStickerBytes {
		return pkgError.ValidationError("animated WebP stickers must be under 500 KB")
	}

	// FFmpeg's WebP muxer can guess the final frame's duration. Restore the
	// GIF delays explicitly, including for encoders that round timestamps.
	args = nil
	for i, ms := range delays {
		args = append(args, "-duration", fmt.Sprintf("%d,%d", ms, i+1))
	}
	args = append(args, output, "-o", output)
	if _, err := stickerToolOutput(exec.CommandContext(ctx, stickerWebPMux, args...), webpmuxPathEnv); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("setting GIF sticker frame delays with webpmux: %w", err)
	}
	return nil
}

func webPFrameDelays(info string) []int {
	var delays []int
	for line := range strings.SplitSeq(info, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0][0] < '0' || fields[0][0] > '9' || !strings.HasSuffix(fields[0], ":") {
			continue
		}
		if len(fields) < 7 {
			return nil
		}
		ms, err := strconv.Atoi(fields[6])
		if err != nil || ms < 0 {
			return nil
		}
		delays = append(delays, ms)
	}
	return delays
}
