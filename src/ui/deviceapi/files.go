package deviceapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
)

// Shared file names carry no ownership. Sign only the path returned by a
// successful login or download. The URL alone never authenticates a request.
func (a access) fileMAC(slot *whatsapp.DeviceInstance, path string) []byte {
	hash := ""
	if a.key != nil {
		hash = a.key.Hash
	}
	mac := hmac.New(sha256.New, a.policy.fileKey)
	fmt.Fprintf(mac, "%q %d %q %q %q", slot.ID(), slot.CreatedAt().UnixNano(), slot.JID(), hash, path)
	return mac.Sum(nil)
}

func StaticPath(ctx context.Context, path string) string {
	if !Active(ctx) {
		return path
	}
	slot, ok := whatsapp.DeviceFromContext(ctx)
	if !ok || slot == nil {
		return ""
	}
	return path + "?device_id=" + url.QueryEscape(slot.ID()) + "&sig=" + hex.EncodeToString(from(ctx).fileMAC(slot, path))
}

func AuthorizeStatic(c fiber.Ctx) error {
	ctx := c.Context()
	if !Active(ctx) {
		return c.Next()
	}
	a := from(ctx)
	slot, ok := a.policy.dm.GetDevice(c.Query("device_id"))
	sig, err := hex.DecodeString(c.Query("sig"))
	if !ok || err != nil || !hmac.Equal(sig, a.fileMAC(slot, c.Path())) || !AllowsDevice(ctx, slot) {
		return Forbidden(c)
	}
	scope := oauth.ScopeRead
	if strings.HasPrefix(c.Path(), config.StaticPrefix()+"/qrcode/") {
		scope = oauth.ScopeSession
	}
	if !Allows(ctx, scope) {
		return Forbidden(c)
	}
	return c.Next()
}
