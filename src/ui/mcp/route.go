package mcp

import (
	"context"
	"net/http"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp/oauth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gofiber/fiber/v3/middleware/basicauth"
	"github.com/mark3labs/mcp-go/server"
	"github.com/sirupsen/logrus"
)

type inlineMediaAuthKey struct{}

// Look up only the verified account. Both auth routers use the last configured
// password for duplicate usernames. An unrelated incomplete entry does not
// invalidate a request authenticated with a different account.
func inlineMediaAuthenticated(ctx context.Context) bool {
	user := oauth.MCPSubject(ctx)
	if user == "" {
		user = basicauth.UsernameFromContext(ctx)
	}
	if user == "" {
		return false
	}
	for i := len(config.AppBasicAuthCredential) - 1; i >= 0; i-- {
		account, password, ok := strings.Cut(config.AppBasicAuthCredential[i], ":")
		if account == user {
			return ok && password != ""
		}
	}
	return false
}

// Register mounts the MCP streamable-HTTP endpoint at /mcp on the given
// router (which already carries AppBasePath and the basic-auth middleware).
//
// Device scoping mirrors REST: the X-Device-Id header picks the device for
// the connection (empty resolves the default device, same as
// DeviceMiddleware); a per-call device_id tool argument overrides it (see
// resolveDeviceContext).
func Register(router fiber.Router, dm *whatsapp.DeviceManager, deps Deps) {
	// dm is typed here, but handlers take the deviceResolver interface;
	// a nil *DeviceManager must become a nil interface, not a typed nil.
	var resolver deviceResolver
	if dm != nil {
		resolver = dm
	}

	httpServer := server.NewStreamableHTTPServer(
		NewServer(deps, resolver),
		// Stateless: no server-initiated notifications or subscriptions are
		// used, and it avoids tying a session store to Fiber's shutdown.
		server.WithStateLess(true),
		// No server-initiated notifications are used, so the standalone GET
		// SSE stream is never needed. Without this, a GET reaches mcp-go's
		// "for { select { case <-writeChan: ...; case <-ctx.Done(): } }"
		// loop; ctx there is the *fasthttp.RequestCtx, whose Done() channel
		// only closes on server shutdown (not client disconnect), so the
		// goroutine, the fasthttp body-stream writer, and the connection/FD
		// would all be pinned forever through the fasthttp adaptor.
		server.WithDisableStreaming(true),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			// Fiber stores the validated key in c.Context(), separate from
			// the request context holding the OAuth grant and Basic Auth user.
			if local, ok := adaptor.LocalContextFromHTTPRequest(r); ok {
				ctx = whatsapp.ContextWithIdempotencyKey(ctx, whatsapp.IdempotencyKeyFromContext(local))
			}
			if inlineMediaAuthenticated(ctx) {
				ctx = context.WithValue(ctx, inlineMediaAuthKey{}, true)
			}
			if dm == nil {
				return ctx
			}
			deviceID := strings.TrimSpace(r.Header.Get(middleware.DeviceIDHeader))
			inst, _, err := dm.ResolveDevice(deviceID)
			if err != nil {
				// Leave the context empty; handlers surface a tool error
				// ("device identification required") on use.
				logrus.Debugf("MCP device resolution failed for %q: %v", deviceID, err)
				return ctx
			}
			return whatsapp.ContextWithDevice(ctx, inst)
		}),
	)

	handler := adaptor.HTTPHandlerWithContext(httpServer)
	// Let mcp-go reject standalone SSE probes with 405 before they reach
	// the REST device middleware.
	router.Get("/mcp", handler)
	router.Post("/mcp", handler)
	router.Delete("/mcp", handler)
}
