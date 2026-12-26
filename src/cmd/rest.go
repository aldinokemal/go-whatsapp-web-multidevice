package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/uiasset"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/deviceapi"
	uimcp "github.com/aldinokemal/go-whatsapp-web-multidevice/ui/mcp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/helpers"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/rest/middleware"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/ui/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/basicauth"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

// rootCmd represents the base command when called without any subcommands
var restCmd = &cobra.Command{
	Use:   "rest",
	Short: "Send whatsapp API over http",
	Long:  `This application is from clone https://github.com/aldinokemal/go-whatsapp-web-multidevice`,
	Run:   restServer,
}

func init() {
	rootCmd.AddCommand(restCmd)
	rootCmd.PersistentFlags().BoolVar(
		&config.AppAllowUnauthenticated,
		"allow-unauthenticated",
		config.AppAllowUnauthenticated,
		"expose the API without Basic Auth on a non-loopback bind (INSECURE). Use only behind a reverse proxy that authenticates clients",
	)
	rootCmd.PersistentFlags().StringSliceVar(
		&config.AppTrustedOrigins,
		"trusted-origins",
		config.AppTrustedOrigins,
		"extra browser origins allowed to perform state-changing requests, alongside the request host and APP_CORS_ALLOWED_ORIGINS",
	)
	rootCmd.PersistentFlags().BoolVar(
		&config.ChatwootWebhookAllowUnsigned,
		"chatwoot-webhook-allow-unsigned",
		config.ChatwootWebhookAllowUnsigned,
		"accept Chatwoot webhooks when no webhook secret is configured (INSECURE)",
	)
}

func restFiberConfig() fiber.Config {
	return fiber.Config{
		BodyLimit:          int(config.WhatsappSettingMaxVideoSize),
		TrustProxy:         true,
		TrustProxyConfig:   fiber.TrustProxyConfig{Proxies: config.AppTrustedProxies},
		ProxyHeader:        fiber.HeaderXForwardedFor,
		EnableIPValidation: true,
	}
}

func restServer(_ *cobra.Command, _ []string) {
	initEnvConfig()
	loadMcpOAuthEnvConfig()
	loadHTTPHardeningConfig()
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	ensureWebhookSigningSecret()
	enforceAuthenticationPolicy()
	// A second launch on the same address must fail before startup recovery
	// can mark a live worker's in-flight recipients as interrupted.
	listener, err := net.Listen("tcp", config.AppHost+":"+config.AppPort)
	if err != nil {
		logrus.WithError(err).Fatal("Failed to bind HTTP server")
	}
	defer listener.Close()
	if config.WhatsappVoIPEnabled {
		voip.Start(workerCtx, config.PathStorages, config.WhatsappVoIPPluginPath)
	}
	svc := initApp(workerCtx)
	app, err := buildApp(workerCtx, svc)
	if err != nil {
		logrus.WithError(err).Fatal("Failed to build HTTP server")
	}

	var workers sync.WaitGroup
	if config.ChatwootEnabled {
		initChatwootForwarding(svc.repo)
		workers.Go(func() { whatsapp.RunChatwootForwardRetryWorker(workerCtx, svc.repo) })
	}
	go websocket.RunHub()

	workers.Go(func() { helpers.SetAutoConnectAfterBooting(workerCtx, svc.App) })
	startPresencePulseSchedulerIfEnabled(workerCtx, svc.dm)

	// Listen in a goroutine so we can trap SIGINT/SIGTERM and drain the
	// server cleanly. Without this, Fiber's Listen blocks until the OS
	// kills the process, leaking the Chatwoot Postgres importer pool and
	// the chat storage DB connection.
	listenErr := make(chan error, 1)
	go func() {
		listenErr <- app.Listener(listener)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-listenErr:
		if err != nil {
			logrus.Fatalln("Failed to start: ", err.Error())
		}
	case sig := <-sigCh:
		logrus.Infof("Received %s — shutting down", sig)
	}

	stopWorkers()
	// Interrupted send jobs are recovered on the next boot.
	select {
	case <-svc.sendWorkersDone:
	case <-time.After(10 * time.Second):
		logrus.Warn("Timed out waiting for scheduled sends and blasts")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := svc.shutdown(shutdownCtx, app.ShutdownWithContext, &workers); err != nil {
		logrus.WithError(err).Warn("HTTP server or sender shutdown incomplete")
		return // A handler could still be using storage or starting an async send.
	}
	if err := chatwoot.CloseAllSyncServices(); err != nil {
		logrus.Warnf("Chatwoot sync close: %v", err)
	}
	if err := svc.db.Close(); err != nil {
		logrus.Warnf("Chat storage close: %v", err)
	}
}

func (svc services) shutdown(ctx context.Context, stopHTTP func(context.Context) error, workers *sync.WaitGroup) error {
	drained := make(chan error, 1)
	go func() {
		if err := stopHTTP(ctx); err != nil {
			drained <- err
			return
		}
		// Wait for the boot reconnect before taking the final client snapshot.
		workers.Wait()
		svc.dm.DisconnectAll()
		<-svc.sendWorkersDone
		svc.waitSends()
		drained <- nil
	}()

	// The worker no longer ticks. Save restrictions before a slow handler or
	// writer uses up the shutdown window, then catch late events on every exit.
	_ = svc.flushShutdownPauses(ctx)
	var err error
	select {
	case err = <-drained:
	case <-ctx.Done():
		err = ctx.Err()
	}
	// Give late pauses their own bounded flush even if the HTTP drain timed out.
	return errors.Join(err, svc.flushShutdownPauses(context.WithoutCancel(ctx)))
}

// A SQLite busy handler can outlive its context. Bound the wait as well as
// the retries, and leave storage open if a writer is still using it at exit.
func (svc services) flushShutdownPauses(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		for svc.repo.FlushBlastPauses(ctx) != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("persist blast pauses: %w", ctx.Err())
	}
}

// buildApp mounts the production routes without listening or connecting devices.
func buildApp(ctx context.Context, svc services) (*fiber.App, error) {
	app := fiber.New(restFiberConfig())
	dm := svc.dm

	// CORS must precede the static routes so cross-origin UIs (gowa-ui) can
	// fetch media under /statics and authenticate with the headers below.
	app.Use(newCORSMiddleware())

	accounts, err := parseBasicAuthAccounts(config.AppBasicAuthCredential)
	if err != nil {
		return nil, err
	}
	keys := deviceapi.New(svc.repo, dm)
	keyAdmin := basicAuthComplete(config.AppBasicAuthCredential) && config.AppStaticsRequireAuth
	if svc.repo != nil {
		active, err := svc.repo.HasDeviceAPIKeys(ctx)
		if err != nil {
			return nil, fmt.Errorf("check device API keys: %w", err)
		}
		if active && !keyAdmin {
			return nil, errors.New("device API keys require complete APP_BASIC_AUTH credentials and APP_STATICS_REQUIRE_AUTH=true")
		}
	}
	if config.AppStaticsRequireAuth {
		app.Use(storedStaticPrefix(), keys.Authenticate(newBasicAuthMiddleware(accounts)), func(c fiber.Ctx) error {
			// Shared paths have no trustworthy slot owner, even for QR codes.
			if deviceapi.Active(c.Context()) {
				return deviceapi.Forbidden(c)
			}
			return c.Next()
		})
	}
	registerStoredStatic(app)

	app.Use(middleware.Recovery())
	app.Use(middleware.RequestTimeout(middleware.DefaultRequestTimeout))
	if config.AppDebug {
		app.Use(logger.New())
	}

	// Health check endpoint (public, no auth)
	// Registered at root path (ignoring AppBasePath) to ensure fixed availability
	// for infrastructure health probes (Kubernetes liveness/readiness, Docker healthcheck, etc.)
	app.Get("/health", func(c fiber.Ctx) error {
		if dm != nil && dm.IsHealthy() {
			return c.SendString("OK")
		}
		return c.Status(http.StatusServiceUnavailable).SendString("Service Unavailable")
	})

	// Chatwoot webhook - registered BEFORE basic auth middleware so Chatwoot can
	// reach it. The handler rejects an empty effective secret unless
	// CHATWOOT_WEBHOOK_ALLOW_UNSIGNED is set. It is shared with the
	// authenticated sync routes registered below.
	var chatwootHandler *rest.ChatwootHandler
	if config.ChatwootEnabled {
		if config.ChatwootWebhookAllowUnsigned {
			logrus.Warn("CHATWOOT_WEBHOOK_ALLOW_UNSIGNED is enabled: Chatwoot webhooks are accepted when the effective secret is empty. Leave this off unless the endpoint is only reachable on a trusted network.")
		}
		chatwootHandler = rest.NewChatwootHandler(svc.App, svc.Send, svc.Message, dm, svc.repo)
		webhookPath := "/chatwoot/webhook"
		if config.AppBasePath != "" {
			webhookPath = config.AppBasePath + webhookPath
		}
		// Both webhook routes read the body before checking a secret, so refuse
		// compressed bodies Fiber would expand up to the app BodyLimit.
		app.Use(webhookPath, middleware.RejectCompressedBody())
		// In front of both webhook routes: a Chatwoot-signed request is only
		// remembered as delivered once it has been answered 2xx.
		app.Use(webhookPath, rest.ChatwootWebhookReplayGuard())
		app.Post(webhookPath, chatwootHandler.HandleWebhook)
		// Per-device webhook: each device's Chatwoot inbox is configured to POST
		// here so agent replies route deterministically to the right device.
		app.Post(webhookPath+"/:device_id", chatwootHandler.HandleDeviceWebhook)
	}

	// OAuth discovery/login/token routes and the OAuth-protected MCP route must
	// be registered before the global Basic Auth middleware. When OAuth is off,
	// existing grants are reconciled and MCP is mounted in its historical location below.
	oauthServer, err := registerMcpOAuth(app, dm, svc.Deps, accounts, keys)
	if err != nil {
		return nil, fmt.Errorf("initialize MCP OAuth: %w", err)
	}
	if oauthServer != nil {
		app.Hooks().OnPostShutdown(func(error) error { return oauthServer.Close() })
	}

	var basic fiber.Handler
	if len(accounts) > 0 {
		app.Use(middleware.WebsocketQueryAuth())
		basic = newBasicAuthMiddleware(accounts)
	}
	app.Use(keys.Authenticate(basic))
	app.Use(deviceapi.AuthorizeRoute)

	// State-changing browser requests must come from a trusted origin. Routes
	// registered above (health, stored files, Chatwoot webhooks, OAuth) are
	// unchanged. Non-browser clients that send no Origin or Referer are still
	// accepted.
	app.Use(middleware.BrowserOriginGuard())
	app.Use(middleware.IdempotencyKey())

	// Create base path group or use app directly
	var apiGroup fiber.Router = app
	if config.AppBasePath != "" {
		apiGroup = app.Group(config.AppBasePath)
	}

	// Device management routes (no device_id required)
	rest.InitRestDevice(apiGroup, svc.Device)
	rest.InitDeviceAPI(apiGroup, keys, keyAdmin)

	// App info (version, limits) for standalone UIs; no device required
	rest.InitRestAppInfo(apiGroup, dm)

	// MCP endpoint — same usecase instances as REST, so both surfaces share
	// one whatsmeow session. With OAuth disabled it keeps the existing global
	// Basic Auth behavior; OAuth-enabled MCP was already mounted above.
	if config.McpEnabled && oauthServer == nil {
		uimcp.Register(apiGroup, dm, svc.Deps)
	}

	// Chatwoot sync and per-device configuration require authentication but
	// select their own device, so mount them before DeviceMiddleware.
	if config.ChatwootEnabled {
		apiGroup.Post("/chatwoot/sync", chatwootHandler.SyncHistory)
		apiGroup.Get("/chatwoot/sync/status", chatwootHandler.SyncStatus)
		apiGroup.Get("/chatwoot/configs", chatwootHandler.ListChatwootConfigs)
		apiGroup.Get("/devices/:device_id/chatwoot/config", chatwootHandler.GetChatwootConfig)
		apiGroup.Put("/devices/:device_id/chatwoot/config", chatwootHandler.UpsertChatwootConfig)
		apiGroup.Delete("/devices/:device_id/chatwoot/config", chatwootHandler.DeleteChatwootConfig)
	}

	// Dashboard: gowa-ui is a separate project released as one HTML file;
	// serve the runtime-downloaded copy at "/" (behind basic auth like the
	// rest of the API surface).
	registerUIRoute(apiGroup, ctx)

	// Device-scoped operations (header-based). This must stay the LAST
	// registration on apiGroup: Group("") registers a root "use" route that
	// matches every path, so DeviceMiddleware would also run for anything
	// mounted after it. TestAdminListsPagination pins the order.
	r := apiGroup.Group("", middleware.DeviceMiddleware(dm))
	rest.InitRestCall(r, svc.Call)
	if config.WhatsappVoIPEnabled {
		websocket.RegisterCallAudio(r, svc.Call)
		websocket.RegisterCallVideo(r, svc.Call)
	}
	rest.InitRestChat(r, svc.Chat)
	rest.InitRestSend(r, svc.Send)
	rest.InitRestSchedule(r, svc.Schedule)
	rest.InitRestBlast(r, svc.Blast)
	rest.InitRestUser(r, svc.User)
	rest.InitRestMessage(r, svc.Message, svc.Send)
	rest.InitRestGroup(r, svc.Group)
	rest.InitRestNewsletter(r, svc.Newsletter)
	websocket.RegisterRoutes(r, svc.Device)
	return app, nil
}

func registerUIRoute(apiGroup fiber.Router, ctx context.Context) {
	if !config.AppUIEnabled {
		apiGroup.Get("/", func(c fiber.Ctx) error {
			return c.JSON(utils.ResponseData{
				Status:  200,
				Code:    "SUCCESS",
				Message: fmt.Sprintf("gowa %s — UI disabled", config.AppVersion),
			})
		})
		return
	}

	uiManager := uiasset.New(uiasset.Config{
		Repo:         config.AppUIRepo,
		AssetName:    config.AppUIAssetName,
		CacheDir:     config.PathUICache,
		GithubToken:  config.AppUIGithubToken,
		Interval:     config.AppUIUpdateInterval,
		PinnedSHA256: config.AppUIAssetSHA256,
	})
	if err := uiManager.LoadCache(); err != nil {
		logrus.Infof("[UI_ASSET] no cached dashboard yet: %v", err)
	}
	if config.AppUIAutoUpdate {
		go func() {
			if err := uiManager.EnsureLatest(ctx); err != nil {
				logrus.Warnf("[UI_ASSET] initial dashboard download failed: %v", err)
			}
		}()
		go uiManager.StartAutoUpdate(ctx)
	}

	apiGroup.Get("/", func(c fiber.Ctx) error {
		content, etag, ok := uiManager.Content()
		if !ok {
			c.Type("html")
			return c.Send(uiasset.FallbackHTML(config.AppVersion, config.AppUIRepo))
		}
		quoted := `"` + etag + `"`
		c.Set(fiber.HeaderCacheControl, "no-cache")
		c.Set(fiber.HeaderETag, quoted)
		if c.Get(fiber.HeaderIfNoneMatch) == quoted {
			return c.SendStatus(fiber.StatusNotModified)
		}
		c.Type("html")
		return c.Send(content)
	})
}

func newCORSMiddleware() fiber.Handler {
	origins := []string{"*"}
	if len(config.AppCORSAllowedOrigins) > 0 {
		origins = config.AppCORSAllowedOrigins
	}
	oauthAuthorizePath := ""
	if config.McpOAuthEnabled {
		if issuer, err := url.Parse(strings.TrimSpace(config.McpOAuthIssuerURL)); err == nil {
			oauthAuthorizePath = strings.TrimRight(issuer.Path, "/") + "/oauth/authorize"
		}
	}
	return cors.New(cors.Config{
		AllowOrigins:  origins,
		AllowMethods:  []string{"GET", "POST", "HEAD", "PUT", "PATCH", "DELETE"},
		AllowHeaders:  []string{"Origin", "Content-Type", "Accept", "Authorization", middleware.DeviceIDHeader, "X-Call-Token", "Idempotency-Key", "Mcp-Session-Id", "Mcp-Protocol-Version"},
		ExposeHeaders: []string{"Mcp-Session-Id"},
		Next: func(c fiber.Ctx) bool {
			return oauthAuthorizePath != "" && c.Path() == oauthAuthorizePath
		},
	})
}

func newBasicAuthMiddleware(accounts basicAuthAccounts) fiber.Handler {
	return basicauth.New(basicauth.Config{
		Authorizer: func(username, password string, _ fiber.Ctx) bool {
			return accounts.validate(username, password)
		},
	})
}
