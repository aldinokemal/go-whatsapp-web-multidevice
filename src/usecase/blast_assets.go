package usecase

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
)

// BlastAssetCleanup binds device purge to the same managed root as the worker.
func BlastAssetCleanup(mediaRoot string) func(id, assetJSON string) {
	root := filepath.Join(mediaRoot, "blasts")
	return func(id, assetJSON string) { removeBlastAsset(root, id, assetJSON) }
}

func (s *BlastService) releaseUpload(slot *whatsapp.DeviceInstance, assetJSON string) {
	// Cancelling a queued blast must not evict another blast's upload.
	if saved, ok := s.uploads.Load(slot); ok && saved.(*blastUpload).asset == assetJSON {
		s.uploads.CompareAndDelete(slot, saved)
	}
}

func (s *BlastService) removeAsset(slot *whatsapp.DeviceInstance, id, assetJSON string) {
	s.releaseUpload(slot, assetJSON)
	removeBlastAsset(s.root, id, assetJSON)
}

func removeBlastAsset(root, id, assetJSON string) {
	var asset scheduledAsset
	if json.Unmarshal([]byte(assetJSON), &asset) != nil || asset.Path == "" {
		logrus.Warn("invalid blast asset metadata during cleanup")
		return
	}
	removeBlastUploads(root, id, asset.Path)
}

func removeOrphanBlastAssets(root, id string) {
	removeBlastUploads(root, id, "")
}

var (
	keyedBlastID      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	legacyBlastUpload = regexp.MustCompile(`^(file|image|video)-.+$`)
)

func isBlastUUID(name string) bool {
	id, err := uuid.Parse(name)
	return err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && id.String() == name
}

// IsBlastJobID recognizes generated job directories for startup checks and cleanup.
func IsBlastJobID(name string) bool {
	return isBlastUUID(name) || keyedBlastID.MatchString(name)
}

// Startup may collect every orphan generation. Purge and completion can only
// remove the asset recorded for that job, since its ID may already be reused.
func removeBlastUploads(root, id, assetPath string) {
	if !IsBlastJobID(id) {
		return
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		logrus.Warn("blast media cleanup failed")
		return
	}
	defer dir.Close()
	if info, err := dir.Lstat(id); err != nil || !info.IsDir() {
		return
	}
	uploads, err := fs.ReadDir(dir.FS(), id)
	if err != nil {
		logrus.Warn("blast media cleanup failed")
		return
	}
	for _, upload := range uploads {
		if !upload.IsDir() || !isBlastUUID(upload.Name()) {
			continue
		}
		generation := filepath.Join(id, upload.Name())
		if assetPath != "" && filepath.Dir(assetPath) != filepath.Join(root, generation) {
			continue
		}
		files, err := fs.ReadDir(dir.FS(), filepath.ToSlash(generation))
		if err != nil {
			logrus.Warn("blast media cleanup failed")
			continue
		}
		// GOWA writes one file per generation. Without job metadata,
		// ownership of a mixed directory is ambiguous, even on later runs.
		if assetPath == "" && len(files) > 1 {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !file.Type().IsRegular() || name != "attachment" && !legacyBlastUpload.MatchString(name) {
				continue
			}
			if assetPath != "" && assetPath != filepath.Join(root, generation, name) {
				continue
			}
			if err := dir.Remove(filepath.Join(generation, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				logrus.Warn("blast media cleanup failed")
			}
		}
		_ = dir.Remove(generation) // Remove only empty directories.
	}
	_ = dir.Remove(id)
}
