package usecase

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
)

// WTF: qrSubdir is the folder, inside a device's own media directory, that
// its login QR images are written to in multi-user mode.
const qrSubdir = "qrcode"

// loginQRImage is one QR image the login flow wrote: its path on disk and,
// in multi-user mode, the owner-checked URL it is fetched from.
type loginQRImage struct {
	path string
	url  string
}

// loginQRTarget returns where a login QR PNG named name is written, and the
// URL it is fetched from.
//
// Upstream (MediaRootHook nil, or declining) it is the flat statics/qrcode
// directory and no URL: the REST layer links it under /statics. Multi-user
// mode never mounts /statics, so there the QR goes under the device's own
// media directory (<media root>/<device id>/qrcode/<name>) and the URL is
// the owner-checked /files route for that file, the same route that serves
// the device's downloaded media.
func loginQRTarget(ctx context.Context, name string) (string, string) {
	if MediaRootHook != nil {
		if dir, prefix, ok := MediaRootHook(ctx); ok && dir != "" && prefix != "" {
			path := filepath.Join(dir, qrSubdir, name)
			if url := mediaFileURL(dir, prefix, path); url != "" {
				return path, url
			}
		}
	}
	return fmt.Sprintf("%s/%s", config.PathQrCode, name), ""
}
