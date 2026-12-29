package usecase

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	defaultFFmpeg     = "/usr/bin/ffmpeg"
	sendFFmpegPathEnv = "GOWA_FFMPEG_PATH"
	ffprobePathEnv    = "GOWA_FFPROBE_PATH"
	pdfinfoPathEnv    = "GOWA_PDFINFO_PATH"
	pdftoppmPathEnv   = "GOWA_PDFTOPPM_PATH"
	convertPathEnv    = "GOWA_CONVERT_PATH"
	cwebpPathEnv      = "GOWA_STICKER_CWEBP_PATH"
	dwebpPathEnv      = "GOWA_STICKER_DWEBP_PATH"
)

// Build commands with a fixed package path so os/exec never searches PATH.
// Resolve platform defaults and operator overrides before handing the command
// to an execution hook. Keep the original context and arguments intact.
func mediaCommand(cmd *exec.Cmd, overrideEnv string) (*exec.Cmd, error) {
	path, err := mediaToolPath(cmd.Path, overrideEnv)
	if err != nil {
		return nil, err
	}
	cmd.Path, cmd.Args[0] = path, path
	return cmd, nil
}

func sendFFmpegCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return mediaCommand(exec.CommandContext(ctx, "/usr/bin/ffmpeg", args...), sendFFmpegPathEnv)
}

// Use the packaged binary by default, or an absolute path set by the operator.
// Neither request data nor the process search path selects a media tool.
func mediaToolPath(defaultPath, overrideEnv string) (string, error) {
	path := os.Getenv(overrideEnv)
	if path == "" {
		path = defaultPath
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
			return "", fmt.Errorf("set %s to the absolute executable path", overrideEnv)
		}
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s must be an absolute executable path", overrideEnv)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("locating media tool (configure %s for a custom installation): %w", overrideEnv, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must point to a regular file", overrideEnv)
	}
	if runtime.GOOS == "windows" {
		// Validate the exact executable, without allowing PATHEXT to select another file.
		if !strings.EqualFold(filepath.Ext(path), ".exe") {
			return "", fmt.Errorf("%s must point to an .exe file", overrideEnv)
		}
	} else {
		dir, err := os.Stat(filepath.Dir(path))
		if err != nil {
			return "", err
		}
		if (info.Mode()|dir.Mode()).Perm()&0022 != 0 {
			return "", fmt.Errorf("media tool installation must not be group- or world-writable")
		}
	}
	// An absolute name checks executability without searching PATH.
	return exec.LookPath(path)
}
