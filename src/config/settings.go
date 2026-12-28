package config

import (
	"path"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waCompanionReg"
)

var (
	AppVersion             = "v10.10.0"
	AppPort                = "3000"
	AppHost                = "0.0.0.0"
	AppDebug               = false
	AppOs                  = "GOWA"
	DeviceName             = AppOs + " " + AppVersion
	AppPlatform            = waCompanionReg.DeviceProps_PlatformType(1)
	AppBasicAuthCredential []string
	AppStaticsRequireAuth  = false
	// AppAllowUnauthenticated exposes device admin, send, logout, and MCP
	// routes without Basic Auth. It is required when credentials are empty and
	// AppHost is not a loopback address (the default 0.0.0.0). Loopback binds
	// stay open for local development. Intended for a reverse proxy that
	// authenticates in front of this process.
	AppAllowUnauthenticated = false
	// AppTrustedOrigins lists browser origins allowed to call state-changing
	// routes, in addition to the request's own host and any specific
	// AppCORSAllowedOrigins. A CORS wildcard does not allow cross-site mutations.
	AppTrustedOrigins     []string
	AppBasePath           = ""
	AppTrustedProxies     []string // Trusted proxy IP ranges (e.g., "0.0.0.0/0" for all, or specific CIDRs)
	AppCORSAllowedOrigins []string // CORS allowed origins; empty means "*" (any origin)
	// AppTimezone is the IANA zone for chat, message and newsletter timestamps in
	// REST and MCP responses. Storage and webhooks stay in UTC.
	AppTimezone = "UTC"
	AppLocation = time.UTC // AppTimezone, resolved at startup

	// Web UI (gowa-ui) runtime download settings. The dashboard is a separate
	// project released as a single HTML file; gowa fetches the latest release
	// asset and serves it at "/".
	AppUIEnabled        = true
	AppUIAutoUpdate     = true
	AppUIRepo           = "aldinokemal/gowa-ui"
	AppUIAssetName      = "gowa-ui.html"
	AppUIUpdateInterval = 3 * time.Hour
	AppUIGithubToken    = "" // optional, raises the GitHub API rate limit
	AppUIAssetSHA256    = "" // optional supply-chain pin: only serve the asset with this sha256

	// MCP (Model Context Protocol) endpoint, served at {AppBasePath}/mcp on
	// the REST server. Streamable HTTP transport; inherits basic auth.
	McpEnabled = true

	PathQrCode    = "statics/qrcode"
	PathSendItems = "statics/senditems"
	PathMedia     = "statics/media"
	MediaStorage  = "local"
	PathStorages  = "storages"
	PathUICache   = "storages/ui"

	DBURI     = "file:storages/whatsapp.db"
	DBKeysURI = ""

	WhatsappAutoReplyMessage  string
	WhatsappAutoMarkRead      = false // Auto-mark incoming messages as read
	WhatsappAutoDownloadMedia = true  // Auto-download media from incoming messages
	WhatsappIgnoreStatusMedia = false // Ignore downloading status media
	WhatsappSendExactNumber   = false // Reject a number registered under another spelling instead of sending to that spelling
	WhatsappWebhook           []string
	// WhatsappWebhookSecret signs outbound webhooks. Empty, and the published
	// default "secret", are replaced at startup with a random per-process key
	// so receivers are not asked to trust a key that ships in the documentation.
	WhatsappWebhookSecret             = ""
	WhatsappWebhookInsecureSkipVerify = false                    // Skip TLS certificate verification for webhooks (insecure)
	WhatsappWebhookEvents             []string                   // Whitelist of events to forward to webhook (empty = all events except device.qr)
	WhatsappWebhookIgnoreJids         []string                   // JIDs (or "@g.us"/"@s.whatsapp.net"/"@lid" wildcards) to skip when forwarding to webhooks
	WhatsappWebhookAllDeviceReceipts  = false                    // Forward receipts from all linked devices, not only the primary device
	WhatsappWebhookIncludeOutgoing    = false                    // Forward messages sent through the API as message events with source "api"
	WhatsappWebhookIncludeRaw         = false                    // Add whatsmeow's MessageInfo and protojson message as "raw" to message events
	WhatsappWebhookDeviceMergeGlobal  = false                    // Per-device webhook adds to the global WHATSAPP_WEBHOOK targets instead of replacing them
	WhatsappWebhookMaxAttempts        = 5                        // Delivery attempts per webhook URL, including the first
	WhatsappWebhookTimeout            = 10 * time.Second         // HTTP timeout of one delivery attempt
	WhatsappWebhookHeaders            map[string]string          // Extra headers sent to the global WHATSAPP_WEBHOOK URLs only
	WhatsappAutoRejectCall                               = false // Auto-reject incoming calls
	WhatsappVoIPEnabled                                  = false // Optional direct voice plugin
	WhatsappVoIPPluginPath                               = ""
	WhatsappLogLevel                                     = "ERROR"
	WhatsappSettingMaxImageSize       int64              = 20000000  // 20MB
	WhatsappSettingMaxFileSize        int64              = 50000000  // 50MB
	WhatsappSettingMaxVideoSize       int64              = 100000000 // 100MB
	WhatsappSettingMaxDownloadSize    int64              = 500000000 // 500MB
	WhatsappTypeUser                                     = "@s.whatsapp.net"
	WhatsappTypeGroup                                    = "@g.us"
	WhatsappTypeLid                                      = "@lid"
	WhatsappTypeNewsletter                               = "@newsletter"
	WhatsappPresenceOnConnect                            = "unavailable" // Presence to send on connect: "available", "unavailable", or "none"
	WhatsappPresencePulseEnabled                         = true          // Periodically pulse presence available, then unavailable
	WhatsappPresencePulseInterval                        = 24 * time.Hour
	WhatsappPresencePulseDuration                        = 5 * time.Minute

	// WhatsappProxy is forwarded to whatsmeow's *Client.SetProxyAddress before
	// Connect. Accepts SOCKS5/HTTP/HTTPS schemes, e.g.
	// "socks5://user:pass@host:1080" or "http://host:8080". Empty = direct
	// (no proxy). Useful for self-hosted deployments behind DPI / network
	// egress restrictions where standard HTTP_PROXY env vars do not apply
	// to the WhatsApp WebSocket dialer.
	WhatsappProxy = ""

	// Blank keeps the existing chat file or follows a PostgreSQL DBURI on fresh installs.
	ChatStorageURI               string
	ChatStorageEnableForeignKeys = true
	ChatStorageEnableWAL         = true
	ChatStorageMaxOpenConns      = 5 // Application pool only. WhatsApp and OAuth own their connections.

	ChatwootEnabled   = false
	ChatwootURL       = ""
	ChatwootAPIToken  = ""
	ChatwootAccountID = 0
	ChatwootInboxID   = 0
	ChatwootDeviceID  = "" // Device ID for outbound messages (required for multi-device)

	// Chatwoot History Sync settings
	ChatwootImportMessages          = false // Enable message history import to Chatwoot
	ChatwootDaysLimitImportMessages = 3     // Days of history to import (default: 3)

	// ChatwootImportDBURI, when set, enables the direct-Postgres import path.
	// Historical sync will INSERT directly into
	// Chatwoot's schema instead of using the public REST API, which preserves
	// original WhatsApp timestamps, senders, and group subjects.
	//
	// Format: postgresql://user:pass@host:5432/chatwoot_production[?sslmode=disable]
	// When empty, the REST path is used (unchanged behavior). Live message
	// forwarding and inbound handling always use REST, regardless of this flag.
	ChatwootImportDBURI = ""

	// ChatwootImportPlaceholderMediaMessage controls what is inserted as the
	// message body for media messages when the importer could not download
	// the media file (e.g., URL expired). When true, inserts a localized
	// placeholder; when false, leaves the body empty.
	ChatwootImportPlaceholderMediaMessage = true
	// ChatwootImportMediaWithREST sends media history rows through Chatwoot's
	// REST attachment endpoint while direct-DB import handles non-media rows.
	// This preserves attachments at the cost of Chatwoot assigning media-row
	// timestamps at upload time.
	ChatwootImportMediaWithREST = false

	// Chatwoot auto-provisioning. When ChatwootAutoCreate
	// is true, the integration creates — or reuses, matched by name — an
	// API-channel inbox on startup and resolves ChatwootInboxID automatically,
	// so operators only need URL + token + account id. ChatwootWebhookURL is the
	// publicly reachable URL of this app's /chatwoot/webhook endpoint; when set
	// it is registered on the inbox so Chatwoot agent replies reach WhatsApp.
	ChatwootAutoCreate = false
	ChatwootInboxName  = "WhatsApp"
	ChatwootWebhookURL = ""
	// Optional shared secret for incoming Chatwoot webhooks. An empty effective
	// secret rejects the request. ChatwootWebhookAllowUnsigned restores the
	// previous open behavior and must be set explicitly.
	ChatwootWebhookSecret        = ""
	ChatwootWebhookAllowUnsigned = false
	// ChatwootWebhookSignatureTolerance bounds the age (and clock skew) of the
	// X-Chatwoot-Timestamp accepted with Chatwoot's signed webhooks, which
	// limits how long a captured request can be replayed.
	ChatwootWebhookSignatureTolerance = 5 * time.Minute

	// ChatwootAllowedHosts optionally restricts which Chatwoot hosts a
	// per-device config may point at. When non-empty, a config's chatwoot_url
	// host must match one of these entries (exact, case-insensitive). It hardens
	// the SSRF surface introduced by operator-supplied per-device URLs in
	// deployments where authenticated API users are not fully trusted.
	ChatwootAllowedHosts []string

	// Chatwoot conversation handling. ChatwootReopenConversation reuses (and
	// reopens) a resolved conversation for a returning contact instead of
	// opening a new one; ChatwootConversationPending opens freshly-created
	// conversations in "pending" rather than "open" so they land in the agent's
	// unassigned queue. Both settings keep the REST and direct-DB paths
	// consistent.
	ChatwootReopenConversation  = true
	ChatwootConversationPending = false

	// ChatwootIgnoreJids lists WhatsApp JIDs — or the wildcards "@g.us" /
	// "@s.whatsapp.net" — that must never be mirrored to Chatwoot, on top of the
	// always-ignored system JIDs (status@broadcast, 0@s.whatsapp.net).
	ChatwootIgnoreJids []string

	// Chatwoot outbound signature. When ChatwootSignMsg is true, agent replies
	// sent from Chatwoot are prefixed with the agent's name (joined to the body
	// by ChatwootSignDelimiter) before delivery to WhatsApp.
	ChatwootSignMsg       = false
	ChatwootSignDelimiter = "\n\n"

	// Opt in to mirroring immediate REST text and file sends to Chatwoot.
	ChatwootForwardRESTSends = false

	// Chatwoot edit/delete propagation. When enabled, WhatsApp message edits and
	// delete-for-everyone events are mirrored into the Chatwoot conversation as
	// threaded notes referencing the original message.
	ChatwootForwardEdits   = true
	ChatwootForwardDeletes = true

	// ChatwootEvents is the event whitelist for Chatwoot forwarding. Empty means
	// Chatwoot follows WhatsappWebhookEvents.
	ChatwootEvents []string

	// Chatwoot Evolution-compatible state propagation. Read sync updates
	// Chatwoot last-seen from WhatsApp receipts and marks WhatsApp messages read
	// after agent replies. Delete sync removes the linked Chatwoot/WhatsApp
	// message when the opposite side reports deletion.
	ChatwootMessageRead   = false
	ChatwootMessageDelete = false

	// ChatwootRevokeOnDelete is the Chatwoot-to-WhatsApp half of
	// ChatwootMessageDelete alone: a message the agent deletes in Chatwoot is
	// revoked on WhatsApp, and nothing deleted on WhatsApp is deleted in
	// Chatwoot.
	ChatwootRevokeOnDelete = false
)

// MediaUploadLimit returns the maximum bytes per send input across REST,
// MCP and URL downloads. Non-media fields have no upload allowance.
func MediaUploadLimit(field string) int64 {
	switch field {
	case "image", "sticker":
		return WhatsappSettingMaxImageSize
	case "audio", "file":
		return WhatsappSettingMaxFileSize
	case "video":
		return WhatsappSettingMaxVideoSize
	default:
		return 0
	}
}

// StaticPrefix is shared by file URL generation, authorization and serving.
func StaticPrefix() string {
	return path.Join("/", strings.TrimSpace(AppBasePath), "statics")
}
