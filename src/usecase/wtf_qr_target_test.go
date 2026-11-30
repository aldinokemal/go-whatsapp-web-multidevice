package usecase

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/files"
	"github.com/stretchr/testify/require"
)

// WTF: where a login QR PNG is written, and the URL it is fetched from.
// Multi-user mode closes the plain /statics route, so a QR written to the
// flat statics/qrcode directory had a link that 404ed every time.

// Behaviour: upstream (hook nil) keeps the flat statics/qrcode file and no
// URL, so the REST layer builds its own /statics link exactly as before.
func TestLoginQRTargetUpstream(t *testing.T) {
	require.Nil(t, MediaRootHook)
	path, url := loginQRTarget(context.Background(), "scan-qr-abc.png")
	require.Equal(t, config.PathQrCode+"/scan-qr-abc.png", path)
	require.Empty(t, url)
}

// Behaviour: with the real multi-user hook, the QR lands in the device's own
// directory under the media root, and its URL is the owner-checked /files
// route for that same file.
func TestLoginQRTargetMultiUser(t *testing.T) {
	t.Cleanup(func() { MediaRootHook = nil })
	MediaRootHook = files.MediaRoot(filepath.Join("statics", "media"), "https://wtf.example.com/")

	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("d_alice", nil, nil))
	path, url := loginQRTarget(ctx, "scan-qr-abc.png")
	require.Equal(t, filepath.Join("statics", "media", "d_alice", "qrcode", "scan-qr-abc.png"), path)
	require.Equal(t, "https://wtf.example.com/files/d_alice/qrcode/scan-qr-abc.png", url)
}

// Behaviour: a hook that declines (no device in context) falls back to the
// upstream location rather than writing somewhere with no URL.
func TestLoginQRTargetHookDeclines(t *testing.T) {
	t.Cleanup(func() { MediaRootHook = nil })
	MediaRootHook = files.MediaRoot(filepath.Join("statics", "media"), "https://wtf.example.com")

	path, url := loginQRTarget(context.Background(), "scan-qr-abc.png")
	require.Equal(t, config.PathQrCode+"/scan-qr-abc.png", path)
	require.Empty(t, url)
}
