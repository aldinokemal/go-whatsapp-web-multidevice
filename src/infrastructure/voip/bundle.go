package voip

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"time"
)

// Bundle prepares the image's read-only plugin outside the storage volume.
// The Docker build must fail if verification or the protocol probe fails.
func Bundle(ctx context.Context, source, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return err
	}
	l := loader{base: releases, root: os.TempDir(), key: key}
	return l.bundle(ctx, source, dest)
}

func (l *loader) bundle(ctx context.Context, source, dest string) error {
	if err := os.Mkdir(dest, 0755); err != nil {
		return err
	}
	if err := l.fetch(ctx, dest, source, true); err != nil {
		return err
	}
	path := filepath.Join(dest, assetName())
	if _, err := l.probe(ctx, path, pinnedVersion); err != nil {
		return err
	}
	for _, suffix := range []string{"", ".json", ".sig"} {
		if err := os.Rename(path+suffix, filepath.Join(dest, "worker"+suffix)); err != nil {
			return err
		}
	}
	return nil
}
