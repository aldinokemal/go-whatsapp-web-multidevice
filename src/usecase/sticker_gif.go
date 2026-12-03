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
)

// animatedStickerBytes returns nil when the regular still-image path should run.
func animatedStickerBytes(ctx context.Context, path string) ([]byte, error) {
	delays, err := stickerGIFDelays(ctx, path)
	if err != nil || len(delays) == 1 {
		return nil, err
	}
	mux := "webpmux"
	if len(delays) > 1 {
		mux, err = stickerToolPath("webpmux")
		if err != nil {
			return nil, err
		}
		output := path + ".webp"
		defer os.Remove(output)
		if err := convertGIFSticker(ctx, mux, path, output, delays); err != nil {
			return nil, err
		}
		path = output
	}

	infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	animated, width, height, actualDelays := getWebPInfo(infoCtx, mux, path)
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

// Resolve host-installed tools once per conversion. Never execute from a
// relative PATH entry or a tool location writable by other Unix users.
func stickerToolPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s must be installed in an absolute PATH directory", name)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		for _, target := range []string{path, filepath.Dir(path)} {
			info, err := os.Stat(target)
			if err != nil {
				return "", err
			}
			if info.Mode().Perm()&0022 != 0 {
				return "", fmt.Errorf("%s installation must not be group- or world-writable", name)
			}
		}
	}
	return path, nil
}

func convertGIFSticker(ctx context.Context, mux, input, output string, delays []int) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ffmpeg, err := stickerToolPath("ffmpeg")
	if err != nil {
		return err
	}
	args := []string{"-v", "error", "-nostdin", "-y", "-xerror", "-f", "gif", "-ignore_loop", "1", "-i", input,
		"-vf", "scale='clip(round(512*a),1,512)':'clip(round(512/a),1,512)',format=rgba,pad=512:512:-1:-1:color=black@0",
		"-frames:v", strconv.Itoa(len(delays)), "-c:v", "libwebp", "-q:v", "40", "-loop", "0", "-enc_time_base", "1:100"}
	run := func(syncFlag, syncMode string) error {
		_, err := exec.CommandContext(ctx, ffmpeg, append(args, syncFlag, syncMode, output)...).Output()
		return err
	}
	err = run("-fps_mode", "passthrough")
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
	if err := exec.CommandContext(ctx, mux, args...).Run(); err != nil {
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
