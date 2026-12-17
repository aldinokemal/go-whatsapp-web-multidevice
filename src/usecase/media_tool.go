package usecase

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

const defaultFFmpeg = "/usr/bin/ffmpeg"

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
	if runtime.GOOS != "windows" {
		for _, target := range []string{path, filepath.Dir(path)} {
			info, err := os.Stat(target)
			if err != nil {
				return "", err
			}
			if info.Mode().Perm()&0022 != 0 {
				return "", fmt.Errorf("media tool installation must not be group- or world-writable")
			}
		}
	}
	// An absolute name checks executability without searching PATH.
	return exec.LookPath(path)
}
