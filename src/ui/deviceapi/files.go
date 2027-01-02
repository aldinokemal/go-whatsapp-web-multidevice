package deviceapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
)

// Shared file names carry no ownership. Sign only the path returned by a
// successful login or download. The URL alone never authenticates a request.
func (a access) fileMAC(slot *whatsapp.DeviceInstance, account, path string) []byte {
	hash := ""
	if a.key != nil {
		hash = a.key.Hash
	}
	mac := hmac.New(sha256.New, a.policy.fileKey)
	fmt.Fprintf(mac, "%q %d %q %q %q", slot.ID(), slot.CreatedAt().UnixNano(), account, hash, path)
	return mac.Sum(nil)
}

// StoredFilePath converts a server-returned storage path into a same-origin
// URL for REST and MCP, escaping each segment before signing it.
func StoredFilePath(ctx context.Context, filePath string) string {
	if filePath == "" {
		return ""
	}

	normalizedPath := filepath.FromSlash(strings.ReplaceAll(filePath, "\\", "/"))
	rel, err := filepath.Rel("statics", normalizedPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	path := config.StaticPrefix() + "/" + strings.Join(parts, "/")
	if !Active(ctx) {
		return path
	}
	slot, ok := whatsapp.DeviceFromContext(ctx)
	if !ok || slot == nil {
		return ""
	}
	account, bound := ctx.Value(accountKey{}).(string)
	if !bound {
		account = slot.JID()
	}
	return path + "?device_id=" + url.QueryEscape(slot.ID()) + "&sig=" + hex.EncodeToString(from(ctx).fileMAC(slot, account, path))
}

func AuthorizeStatic(c fiber.Ctx) error {
	ctx := c.Context()
	if !Active(ctx) {
		return c.Next()
	}
	a := from(ctx)
	slot, ok := a.policy.dm.GetDevice(c.Query("device_id"))
	sig, err := hex.DecodeString(c.Query("sig"))
	if !ok || err != nil || !hmac.Equal(sig, a.fileMAC(slot, slot.JID(), c.Path())) {
		return Forbidden(c)
	}
	if err := CheckDevice(ctx, slot); err != nil {
		return Refuse(c, err)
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
