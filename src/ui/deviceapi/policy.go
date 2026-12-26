// Package deviceapi applies slot credentials to REST, WebSocket and MCP.
package deviceapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/gofiber/fiber/v3"
)

const Prefix = "gowa_dev_"

var (
	ErrAccessDenied = errors.New("ACCESS_DENIED")
	// ErrUnavailable is a temporary server fault, not a verdict on the caller.
	ErrUnavailable = errors.New("DEVICE_API_UNAVAILABLE")
)

type Policy struct {
	repo    chatstorage.DeviceAPIKeyRepository
	dm      *whatsapp.DeviceManager
	fileKey []byte
}

func New(repo chatstorage.DeviceAPIKeyRepository, dm *whatsapp.DeviceManager) *Policy {
	if repo == nil {
		return nil
	}
	return &Policy{repo: repo, dm: dm, fileKey: []byte(rand.Text())}
}

type accessKey struct{}

type access struct {
	policy *Policy
	key    *chatstorage.DeviceAPIKey
	grant  oauth.Grant
}

func from(ctx context.Context) access {
	a, _ := ctx.Value(accessKey{}).(access)
	return a
}

// WithAccessFrom carries the Fiber credentials across the net/http adapter.
func WithAccessFrom(ctx, src context.Context) context.Context {
	return context.WithValue(ctx, accessKey{}, from(src))
}

func Grant(ctx context.Context) (oauth.Grant, bool) {
	a := from(ctx)
	return a.grant, a.key != nil
}

func Allows(ctx context.Context, scope string) bool {
	g, keyed := Grant(ctx)
	return !keyed || g.Allows(scope)
}

func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ValidateScopes deliberately does not use the forgiving OAuth scope parser.
// Device selectors come exclusively from the database row.
func ValidateScopes(scopes []string) bool {
	if len(scopes) == 0 || len(scopes) > len(oauth.SupportedScopes) {
		return false
	}
	for i, s := range scopes {
		if !slices.Contains(oauth.SupportedScopes, s) || slices.Contains(scopes[:i], s) {
			return false
		}
	}
	return true
}

func Forbidden(c fiber.Ctx) error {
	return c.Status(403).JSON(utils.ResponseData{Status: 403, Code: "ACCESS_DENIED", Message: "Access denied"})
}

// Refuse answers a failed CheckDevice.
func Refuse(c fiber.Ctx, err error) error {
	if errors.Is(err, ErrUnavailable) {
		return Unavailable(c)
	}
	return Forbidden(c)
}

func Unavailable(c fiber.Ctx) error {
	return c.Status(503).JSON(utils.ResponseData{Status: 503, Code: "DEVICE_API_UNAVAILABLE", Message: "Device authorization unavailable"})
}

// Authenticate wraps either Basic Auth or the OAuth-or-Basic MCP challenge.
// An invalid device token must never be retried as a different identity.
func (p *Policy) Authenticate(next fiber.Handler) fiber.Handler {
	return func(c fiber.Ctx) error {
		a := access{policy: p}
		if len(c.Request().Header.PeekAll(fiber.HeaderAuthorization)) > 1 {
			return Forbidden(c)
		}
		scheme, token, _ := strings.Cut(strings.TrimSpace(c.Get(fiber.HeaderAuthorization)), " ")
		if !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, Prefix) {
			c.SetContext(context.WithValue(c.Context(), accessKey{}, a))
			if next != nil {
				return next(c)
			}
			return c.Next()
		}
		if p != nil {
			key, err := p.repo.DeviceAPIKeyByHash(c.Context(), Hash(token))
			if err != nil {
				return Unavailable(c)
			}
			if key != nil {
				scopes := strings.Fields(key.Scopes)
				if !ValidateScopes(scopes) || key.DeviceID == "" {
					return Forbidden(c)
				}
				a.key = key
				a.grant = oauth.Grant{Scopes: scopes, Devices: []string{key.DeviceID}}
				c.SetContext(context.WithValue(c.Context(), accessKey{}, a))
				return c.Next()
			}
		}
		c.Set(fiber.HeaderWWWAuthenticate, "Bearer")
		return c.Status(401).JSON(utils.ResponseData{Status: 401, Code: "INVALID_DEVICE_API_KEY", Message: "Invalid device API key"})
	}
}

// CheckPath covers lifecycle handlers registered before DeviceMiddleware.
// Resolve the parameter once and make the handler use that exact slot.
func CheckPath(c fiber.Ctx, id string) error {
	ctx := c.Context()
	p := from(ctx).policy
	if p == nil {
		return c.Next()
	}
	_, keyed := Grant(ctx)
	inst, _, err := p.dm.ResolveDevice(id)
	if err != nil || id == "" {
		if keyed {
			return Forbidden(c)
		}
		missing := pkgError.ErrDeviceNotFound
		return c.Status(missing.StatusCode()).JSON(utils.ResponseData{Status: missing.StatusCode(), Code: missing.ErrCode(), Message: missing.Error()})
	}
	if err := CheckDevice(ctx, inst); err != nil {
		return Refuse(c, err)
	}
	if keyed {
		// A lifecycle request can carry selectors in addition to its path.
		// Reject an ambiguous target before entering any pairing operation.
		header, err := url.QueryUnescape(c.Get("X-Device-Id"))
		if err != nil || len(c.Request().Header.PeekAll("X-Device-Id")) > 1 ||
			len(c.Request().URI().QueryArgs().PeekMulti("device_id")) > 1 {
			return Forbidden(c)
		}
		for _, selector := range []string{header, c.Query("device_id")} {
			if selector != "" {
				other, _, err := p.dm.ResolveDevice(selector)
				if err != nil || other != inst {
					return Forbidden(c)
				}
			}
		}
		c.Locals("device_id", inst.ID())
		c.Set(fiber.HeaderCacheControl, "no-store")
	}
	c.SetContext(whatsapp.ContextWithDevice(ctx, inst))
	return c.Next()
}

func (p *Policy) Protected(ctx context.Context, id string) (bool, error) {
	if p == nil {
		return false, nil
	}
	key, err := p.repo.DeviceAPIKey(ctx, id)
	return key != nil, err
}

// Active is used for legacy responses that would otherwise disclose slot IDs.
func Active(ctx context.Context) bool {
	a := from(ctx)
	if a.policy == nil {
		return false
	}
	if a.key != nil {
		return true
	}
	active, err := a.policy.repo.HasDeviceAPIKeys(ctx)
	return active || err != nil
}

type accountKey struct{}

// Bind limits account history on both sides of the key boundary. A different,
// unprotected slot may itself have an alias equal to the protected account JID.
// It also names the account for file links, even if the slot pairs another one.
func Bind(ctx context.Context, inst *whatsapp.DeviceInstance) context.Context {
	if Active(ctx) {
		ctx = whatsapp.WithConfirmedStorage(ctx)
		ctx = context.WithValue(ctx, accountKey{}, inst.JID())
	}
	return whatsapp.ContextWithDevice(ctx, inst)
}

// CheckDevice compares the resolved slot, never the supplied ID or JID.
// Recheck the hash in case a key changed during authentication. An unreadable
// registry cannot prove that a slot has no key, so access stays closed.
func CheckDevice(ctx context.Context, inst *whatsapp.DeviceInstance) error {
	a := from(ctx)
	if a.policy == nil {
		return nil
	}
	if inst == nil || (a.key != nil && !a.grant.AllowsDevice(inst.ID())) {
		return ErrAccessDenied
	}
	if registered, _ := a.policy.dm.GetDevice(inst.ID()); registered != inst {
		return ErrAccessDenied
	}
	current, err := a.policy.repo.DeviceAPIKey(ctx, inst.ID())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ErrUnavailable
	}
	if err != nil || (a.key == nil && current != nil) || (a.key != nil &&
		(current == nil || current.Hash != a.key.Hash || !current.CreatedAt.Equal(inst.CreatedAt()))) {
		return ErrAccessDenied
	}
	return nil
}
