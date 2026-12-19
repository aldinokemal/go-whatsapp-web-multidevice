package rest

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

type ChatwootHandler struct {
	AppUsecase      domainApp.IAppUsecase
	MessageUsecase  domainMessage.IMessageUsecase
	SendUsecase     domainSend.ISendUsecase
	DeviceManager   *whatsapp.DeviceManager
	ChatStorageRepo domainChatStorage.IChatStorageRepository
}

func NewChatwootHandler(
	appUsecase domainApp.IAppUsecase,
	sendUsecase domainSend.ISendUsecase,
	messageUsecase domainMessage.IMessageUsecase,
	dm *whatsapp.DeviceManager,
	chatStorageRepo domainChatStorage.IChatStorageRepository,
) *ChatwootHandler {
	return &ChatwootHandler{
		AppUsecase:      appUsecase,
		MessageUsecase:  messageUsecase,
		SendUsecase:     sendUsecase,
		DeviceManager:   dm,
		ChatStorageRepo: chatStorageRepo,
	}
}

// composeOutgoingText prepares a Chatwoot agent reply for WhatsApp delivery:
// it translates Chatwoot/GFM markdown (**bold**, *italic*, ~~strike~~, links,
// backslash escapes) into what WhatsApp displays, and — when CHATWOOT_SIGN_MSG
// is enabled — prefixes the agent's name (joined by CHATWOOT_SIGN_DELIMITER,
// with literal "\n" escapes expanded). Returns "" when the reply has no text
// body, which includes a message holding only Chatwoot's "--" signature
// separator; callers must not send an empty text.
func composeOutgoingText(payload chatwoot.WebhookPayload) string {
	text := utils.ChatwootToWhatsAppMarkdown(payload.Content)
	if config.ChatwootSignMsg && text != "" {
		if agent := strings.TrimSpace(payload.Sender.Name); agent != "" {
			delimiter := strings.ReplaceAll(config.ChatwootSignDelimiter, "\\n", "\n")
			text = "*" + agent + "*" + delimiter + text
		}
	}
	return text
}

// isEchoOfForwardedMessage reports whether a Chatwoot webhook message is one
// this app created when mirroring an outgoing WhatsApp message. The live
// forwarder stamps such messages with source_id "WAID:<id>" (see
// webhook_forward.go), so they must never be sent back to WhatsApp. This guard
// is timing-independent: the source_id is set in the create request itself,
// unlike the in-memory sent-message cache which is only populated after the
// create call returns — so it closes the race where Chatwoot delivers the
// message_created webhook before that cache entry exists.
func isEchoOfForwardedMessage(payload chatwoot.WebhookPayload) bool {
	return strings.HasPrefix(payload.SourceID, "WAID:")
}

func chatwootPayloadDeleted(payload chatwoot.WebhookPayload) bool {
	raw, ok := payload.ContentAttributes["deleted"]
	if !ok {
		return false
	}
	switch deleted := raw.(type) {
	case bool:
		return deleted
	case string:
		return strings.EqualFold(strings.TrimSpace(deleted), "true")
	default:
		return false
	}
}

func chatwootSecretMatches(expected, candidate string) bool {
	expected = strings.TrimSpace(expected)
	candidate = strings.TrimSpace(candidate)
	if expected == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(candidate)) == 1
}

func chatwootLinkChatJID(destination string) string {
	clean := utils.CleanPhoneForWhatsApp(destination)
	if clean == "" {
		return ""
	}
	if strings.Contains(clean, "@") {
		return clean
	}
	return clean + config.WhatsappTypeUser
}

// A phone contact can be registered under a different spelling. Keep explicit
// group and LID route keys, which read receipts and existing links also use.
func deliveredChatwootLinkJID(requestedJID, recipientJID string) string {
	if strings.HasSuffix(requestedJID, config.WhatsappTypeUser) {
		return recipientJID
	}
	return requestedJID
}

// resolveSendDestination computes the WhatsApp send target from a Chatwoot
// contact's stored destination (a JID or phone number). Group (@g.us) and
// privacy-masked (@lid) JIDs are returned verbatim so the send layer's JID
// parsing (ParseJID) and LID resolution (ValidateJidWithLogin) can handle them;
// a plain @s.whatsapp.net JID is reduced to its bare phone number, and a bare
// phone number passes through unchanged.
//
// Stripping the suffix for every non-group JID (the previous behavior) turned
// an @lid destination into a bare LID id, which ParseJID then misrouted into
// the @s.whatsapp.net space — never reaching ResolveLIDToPhone and breaking
// every agent reply to an @lid contact.
func resolveSendDestination(destination string) (sendDestination string, isGroup bool) {
	isGroup = utils.IsGroupJID(destination)
	sendDestination = utils.CleanPhoneForWhatsApp(destination)
	if isGroup {
		return sendDestination, true
	}
	if strings.HasSuffix(sendDestination, config.WhatsappTypeUser) {
		sendDestination = utils.ExtractPhoneFromJID(sendDestination)
	}
	return sendDestination, false
}

func chatwootStorageDeviceID(instance *whatsapp.DeviceInstance, fallback string) string {
	if instance == nil {
		return fallback
	}
	if jid := instance.JID(); jid != "" {
		return jid
	}
	return fallback
}

type chatwootWebhookRoute struct {
	DeviceID    string
	Destination string
	// Older direct imports used Chatwoot's internal conversation ID. Verify
	// these links against the webhook contact before using their destination.
	LegacyMirror *domainChatStorage.ChatwootMessageLink
	// Scope of the Chatwoot side this reply belongs to, used to store the
	// outbound link with the right config/account so future reverse lookups are
	// account-scoped. ConfigID 0 means the legacy/env config.
	ConfigID  int64
	AccountID int
	InboxID   int
	// Unroutable marks a payload that resolved to no device in per-device mode.
	// Delivery must be dropped (unless a forced per-device route overrides it):
	// an empty DeviceID would otherwise fall through to
	// DeviceManager.ResolveDevice's default-device fallback and send the reply
	// from an arbitrary device — the cross-account mis-delivery fail-fast exists
	// to prevent.
	Unroutable bool
}

func chatwootContactDestination(contact chatwoot.Contact) string {
	raw, _ := contact.CustomAttributes["gowa_whatsapp_jid"].(string)
	if jid := strings.TrimSpace(raw); jid != "" {
		return jid
	}
	if contact.PhoneNumber != "" {
		return contact.PhoneNumber
	}
	return contact.Identifier
}

func (route chatwootWebhookRoute) matchesLegacyContact(ctx context.Context, conversation chatwoot.ConversationWebhook) bool {
	link := route.LegacyMirror
	if link == nil {
		return true
	}
	if link.ChatwootInboxID != 0 && link.ChatwootInboxID != conversation.InboxID {
		return false
	}
	destination := chatwootContactDestination(conversation.Meta.Sender)
	return destination != "" && whatsapp.ChatwootSameChat(ctx, route.Destination, destination)
}

// resolveChatwootWebhookRoute resolves which WhatsApp device (and destination)
// a Chatwoot agent reply should be sent from. Resolution order, safest first:
//  1. Conversation link of the request's configuration (handles replies to
//     existing conversations).
//  2. Contact custom attribute gowa_device_id (explicit operator override).
//  3. Inbox+account reverse map (agent-initiated conversations).
//  4. Env config.ChatwootDeviceID — ONLY while no per-device config rows exist
//     (legacy single-device mode). Otherwise the device is left empty so an
//     unmapped conversation fails-fast instead of misrouting to the wrong inbox.
func (h *ChatwootHandler) resolveChatwootWebhookRoute(payload chatwoot.WebhookPayload, forced *chatwootWebhookRoute) chatwootWebhookRoute {
	route := chatwootWebhookRoute{
		AccountID: payload.Account.ID,
		InboxID:   payload.Conversation.InboxID,
	}

	// Legacy single-account mode also unlocks the account-id=0 wildcard for the
	// conversation lookup below (and the env device fallback in step 4). In
	// per-device mode it must stay false, or a colliding conversation id from
	// another account could match a legacy (account 0) link and misroute.
	legacy := h.legacyChatwootMode()

	// The configuration that owns the payload's (account, inbox), or nil when
	// none or more than one does. It scopes the shared-endpoint link lookup in
	// step 1 and routes agent-initiated conversations in step 3.
	var byInbox *chatwoot.ResolvedConfig
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		rc, err := reg.ResolveByInbox(payload.Account.ID, payload.Conversation.InboxID)
		if err != nil {
			logrus.Errorf("Chatwoot Webhook: inbox reverse lookup failed (account=%d inbox=%d): %v", payload.Account.ID, payload.Conversation.InboxID, err)
		}
		byInbox = rc
	}

	// 1) Account-scoped conversation link. Outside legacy mode the link must
	// also belong to the configuration the request is for: two separate
	// Chatwoot servers can collide on (conversation_id, account_id) — fresh
	// installs all start at account 1, conversation 1 — and an unscoped match
	// would take the destination chat JID from the other server's conversation.
	// The per-device endpoint forces its config. The shared endpoint uses the
	// config that owns the payload's (account, inbox), which also keeps out
	// legacy config-0 links; with no such config there is no link lookup.
	var scopeConfigID int64
	if forced != nil {
		scopeConfigID = forced.ConfigID
	} else if !legacy && byInbox != nil {
		scopeConfigID = byInbox.ConfigID
	}
	if h != nil && h.ChatStorageRepo != nil && payload.Conversation.ID != 0 && (legacy || scopeConfigID != 0) {
		link, err := h.ChatStorageRepo.GetLatestChatwootMessageLinkByConversation(payload.Conversation.ID, payload.Account.ID, legacy, scopeConfigID)
		if err != nil {
			logrus.Errorf("Chatwoot Webhook: Failed to lookup conversation route %d: %v", payload.Conversation.ID, err)
		} else if chatwoot.LinkMatchesRoute(link, scopeConfigID, payload.Account.ID) &&
			strings.TrimSpace(link.DeviceID) != "" && strings.TrimSpace(link.WhatsAppChatJID) != "" {
			route.DeviceID = link.DeviceID
			route.Destination = strings.TrimSpace(link.WhatsAppChatJID)
			if !legacy {
				route.ConfigID = link.ChatwootConfigID
			} else if strings.HasPrefix(link.SourceID, "WAID:") {
				route.LegacyMirror = link
			}
			if link.ChatwootAccountID != 0 {
				route.AccountID = link.ChatwootAccountID
			}
			return route
		}
	}

	// Destination is needed regardless of how the device is resolved below.
	contact := payload.Conversation.Meta.Sender
	route.Destination = chatwootContactDestination(contact)

	// 2) Explicit contact override. In per-device mode the named device must be
	// bound to the payload's own account+inbox: contact attributes are editable
	// by any agent of that Chatwoot account, so an unchecked override would let
	// account A send from a device belonging to account B.
	if deviceID, _ := contact.CustomAttributes["gowa_device_id"].(string); strings.TrimSpace(deviceID) != "" {
		if legacy {
			route.DeviceID = deviceID
			return route
		}
		if rc, err := chatwoot.GetClientRegistry().ResolveFresh(deviceID); err == nil && rc != nil && rc.ConfigID != 0 &&
			rc.Client.AccountID == payload.Account.ID && rc.Client.InboxID == payload.Conversation.InboxID {
			route.DeviceID = deviceID
			route.ConfigID = rc.ConfigID
			route.AccountID = rc.Client.AccountID
			route.InboxID = rc.Client.InboxID
			return route
		}
		logrus.Warnf("Chatwoot Webhook: ignoring gowa_device_id %q: device is not configured for account %d inbox %d",
			deviceID, payload.Account.ID, payload.Conversation.InboxID)
	}

	// 3) Inbox+account reverse map (agent-initiated conversation with no link yet).
	if byInbox != nil {
		route.DeviceID = byInbox.DeviceID
		route.ConfigID = byInbox.ConfigID
		return route
	}

	// 4) Legacy env fallback, only while there are no per-device configs.
	if legacy {
		route.DeviceID = config.ChatwootDeviceID
	} else {
		logrus.Warnf("Chatwoot Webhook: no device mapping for conversation %d (account=%d inbox=%d); failing fast to avoid cross-inbox delivery",
			payload.Conversation.ID, payload.Account.ID, payload.Conversation.InboxID)
		route.Unroutable = true
	}
	return route
}

// chatwootRouteEnabled reports whether the route's current Chatwoot
// configuration may send or revoke. A disabled or missing configuration fails
// closed. The check uses the route's configuration id when it has one: a
// conversation link is stored under the WhatsApp JID, which is not always the
// key the config row was saved with. Legacy single-account mode has no
// per-device enabled flag; the process-wide CHATWOOT_ENABLED gate covers it.
// There an empty device id is the documented single-device setup
// (CHATWOOT_DEVICE_ID unset), which sends from the only device.
func (h *ChatwootHandler) chatwootRouteEnabled(route chatwootWebhookRoute) bool {
	if h.legacyChatwootMode() {
		return true
	}
	if strings.TrimSpace(route.DeviceID) == "" {
		return false
	}
	if route.ConfigID != 0 {
		cfg, err := h.chatwootConfigByID(route.ConfigID)
		if err != nil {
			logrus.Errorf("Chatwoot Webhook: failed to load configuration %d: %v", route.ConfigID, err)
			return false
		}
		return cfg != nil && cfg.Enabled
	}
	rc := h.resolveChatwootForDevice(route.DeviceID)
	return rc != nil && rc.Client != nil
}

func (h *ChatwootHandler) chatwootConfigByID(id int64) (*domainChatStorage.ChatwootDeviceConfig, error) {
	if h == nil || h.ChatStorageRepo == nil || id == 0 {
		return nil, nil
	}
	configs, err := h.ChatStorageRepo.ListChatwootDeviceConfigs()
	if err != nil {
		return nil, err
	}
	for _, cfg := range configs {
		if cfg != nil && cfg.ID == id {
			return cfg, nil
		}
	}
	return nil, nil
}

// legacyChatwootMode reports whether the integration is in single-device env
// mode (no per-device config rows). Only then may env config be used at routing
// time. On a storage error it conservatively returns false (fail-fast).
func (h *ChatwootHandler) legacyChatwootMode() bool {
	if h == nil || h.ChatStorageRepo == nil {
		return true
	}
	count, err := h.ChatStorageRepo.CountChatwootDeviceConfigs()
	if err != nil {
		logrus.Errorf("Chatwoot Webhook: failed to count device configs: %v", err)
		return false
	}
	return count == 0
}

// resolveChatwootForDevice resolves the Chatwoot client/config for a device id
// (or JID) via the registry. Returns nil when the registry is uninitialized or
// the device has no usable config.
func (h *ChatwootHandler) resolveChatwootForDevice(deviceID string) *chatwoot.ResolvedConfig {
	reg := chatwoot.GetClientRegistry()
	if reg == nil {
		return nil
	}
	rc, err := reg.Resolve(deviceID)
	if err != nil {
		logrus.Errorf("Chatwoot: failed to resolve client for device %s: %v", deviceID, err)
		return nil
	}
	return rc
}

// HandleWebhook is the shared (legacy / single-webhook) Chatwoot endpoint. The
// device is resolved from the payload (conversation link, contact attrs, inbox
// map, or env fallback).
func (h *ChatwootHandler) HandleWebhook(c fiber.Ctx) error {
	// The global secret is the default here, not the last word: a delivery is
	// protected by the secret of the device it is routed to
	// (chatwootWebhookRouteGate, applied once the route is known). A request
	// the global secret does not cover is only let through when it resolves to
	// a device and verifies against that device's secret.
	globalOK, nativeErr := chatwootWebhookVerify(c, config.ChatwootWebhookSecret)

	var payload chatwoot.WebhookPayload
	bindErr := c.Bind().Body(&payload)

	if !globalOK {
		route, routed := h.chatwootSharedWebhookRoute(payload, bindErr)
		if !routed {
			logChatwootSignatureRejection(nativeErr)
			logrus.Warn("Chatwoot Webhook: Rejected request with invalid secret")
			return c.SendStatus(fiber.StatusUnauthorized)
		}
		if status := h.chatwootWebhookRouteGate(c, &route); status != 0 && status != fiber.StatusOK {
			return c.SendStatus(status)
		}
	}

	logrus.Debugf("Chatwoot Webhook raw body: %s", string(c.Body()))

	if bindErr != nil {
		return utils.ResponseError(c, "Invalid payload")
	}
	return h.processChatwootWebhook(c, payload, nil)
}

// chatwootSharedWebhookRoute resolves the device a shared-endpoint payload is
// for, so a request the global secret does not cover can be checked against
// that device's secret. Only message events name an account and inbox to
// resolve; everything else stays under the global secret.
func (h *ChatwootHandler) chatwootSharedWebhookRoute(payload chatwoot.WebhookPayload, bindErr error) (chatwootWebhookRoute, bool) {
	if bindErr != nil || (payload.Event != "message_created" && payload.Event != "message_updated") {
		return chatwootWebhookRoute{}, false
	}
	route := h.resolveChatwootWebhookRoute(payload, nil)
	return route, !route.Unroutable
}

// HandleDeviceWebhook is the per-device endpoint (/chatwoot/webhook/:device_id)
// provisioned on each device's Chatwoot inbox. It is route-BY-config, not
// trust-by-path: in addition to the shared secret it verifies that the payload's
// account and inbox match the device's configured account and inbox, so a
// webhook for one device cannot be delivered through another device's path.
func (h *ChatwootHandler) HandleDeviceWebhook(c fiber.Ctx) error {
	secret, err := h.deviceWebhookSecret(c)
	if err != nil {
		// Fail closed: without the device's config it is unknown whether the
		// device has its own secret, and the global one may be empty.
		logrus.Errorf("Chatwoot Webhook: cannot authenticate per-device request: %v", err)
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	if !chatwootWebhookAuthorizedWith(c, secret) {
		logrus.Warn("Chatwoot Webhook: Rejected per-device request with invalid secret")
		return c.SendStatus(fiber.StatusUnauthorized)
	}

	var payload chatwoot.WebhookPayload
	if err := c.Bind().Body(&payload); err != nil {
		return utils.ResponseError(c, "Invalid payload")
	}

	// Only message events carry the account/inbox fields the route-by-config
	// check below relies on. Everything else (conversation_*, webhook
	// verification pings, ...) is ignored by processChatwootWebhook anyway, so
	// acknowledge it here instead of 401-ing on missing fields.
	if payload.Event != "message_created" && payload.Event != "message_updated" {
		return c.SendStatus(fiber.StatusOK)
	}

	// Resolve the path device id against known devices (it may be an alias or a
	// JID). Unknown ids are acknowledged without processing — this endpoint can
	// be reached unauthenticated, so it must neither leak which device ids exist
	// nor grow the client-registry cache with arbitrary identifiers.
	deviceID := pathDeviceID(c)
	if h.DeviceManager != nil {
		resolved, ok := h.resolveConfigDeviceID(c)
		if !ok {
			logrus.Warnf("Chatwoot Webhook: unknown device %q on per-device webhook", deviceID)
			return c.SendStatus(fiber.StatusOK)
		}
		deviceID = resolved
	}
	rc := h.resolveChatwootForDevice(deviceID)
	if rc == nil || rc.Client == nil {
		logrus.Warnf("Chatwoot Webhook: no Chatwoot config for device %q on per-device webhook", deviceID)
		return c.SendStatus(fiber.StatusOK)
	}

	// Route-by-config check: reject payloads whose account/inbox do not match
	// this device's configured destination.
	if payload.Account.ID != rc.Client.AccountID || payload.Conversation.InboxID != rc.Client.InboxID {
		logrus.Warnf("Chatwoot Webhook: payload account/inbox (%d/%d) does not match device %q config (%d/%d); rejecting",
			payload.Account.ID, payload.Conversation.InboxID, deviceID, rc.Client.AccountID, rc.Client.InboxID)
		return c.SendStatus(fiber.StatusUnauthorized)
	}

	forced := &chatwootWebhookRoute{
		DeviceID:  rc.DeviceID,
		ConfigID:  rc.ConfigID,
		AccountID: rc.Client.AccountID,
		InboxID:   rc.Client.InboxID,
	}
	return h.processChatwootWebhook(c, payload, forced)
}

// deviceWebhookSecret returns the secret that authenticates the per-device
// endpoint for the device named in the path: the device config's own
// webhook_secret when it has one (each Chatwoot API channel has its own
// secret), otherwise the global CHATWOOT_WEBHOOK_SECRET. An unknown device
// uses the global secret, so it is authenticated exactly as before per-device
// secrets existed. A storage error is returned so the caller can refuse the
// request instead of guessing.
func (h *ChatwootHandler) deviceWebhookSecret(c fiber.Ctx) (string, error) {
	if h == nil || h.ChatStorageRepo == nil {
		return config.ChatwootWebhookSecret, nil
	}
	deviceID := pathDeviceID(c)
	if h.DeviceManager != nil {
		resolved, ok := h.resolveConfigDeviceID(c)
		if !ok {
			return config.ChatwootWebhookSecret, nil
		}
		deviceID = resolved
	}
	return h.chatwootRouteWebhookSecret(chatwootWebhookRoute{DeviceID: deviceID})
}

// processChatwootWebhook performs the event gating shared by both webhook
// endpoints, then delivers an agent reply using either the forced route (when
// set by the per-device endpoint) or one resolved from the payload.
func (h *ChatwootHandler) processChatwootWebhook(c fiber.Ctx, payload chatwoot.WebhookPayload, forced *chatwootWebhookRoute) error {
	contact := payload.Conversation.Meta.Sender
	logrus.Debugf("Chatwoot Webhook: event=%s message_type=%s contact_id=%d contact_phone=%s",
		payload.Event, payload.MessageType, contact.ID, contact.PhoneNumber)

	if payload.Event != "message_created" {
		if payload.Event == "message_updated" && chatwootPayloadDeleted(payload) {
			return h.handleDeletedChatwootMessage(c, payload, forced)
		}
		return c.SendStatus(fiber.StatusOK)
	}

	if payload.MessageType != "outgoing" {
		return c.SendStatus(fiber.StatusOK)
	}

	if payload.Private {
		return c.SendStatus(fiber.StatusOK)
	}

	// Our live forwarder stamps mirrored
	// outgoing messages with source_id "WAID:<id>". Skipping them here closes
	// the race where Chatwoot delivers this webhook before MarkMessageAsSent
	// has recorded the new message id.
	if isEchoOfForwardedMessage(payload) {
		logrus.Debugf("Chatwoot Webhook: Skipping echo message %d (source_id=%s)", payload.ID, payload.SourceID)
		return c.SendStatus(fiber.StatusOK)
	}

	// Resolve the destination from the payload, then let the forced route (if
	// any) override the device/config scope.
	route := h.resolveChatwootWebhookRoute(payload, forced)
	if forced != nil {
		route.DeviceID = forced.DeviceID
		route.ConfigID = forced.ConfigID
		route.AccountID = forced.AccountID
		route.InboxID = forced.InboxID
		route.Unroutable = false
	}
	// Nothing below may act on the request before this: the delivery is
	// protected by the routed device's secret, whichever endpoint it came in on.
	if status := h.chatwootWebhookRouteGate(c, &route); status != 0 {
		return c.SendStatus(status)
	}
	if route.Unroutable {
		// Fail-fast for real: without this, the empty DeviceID would resolve to
		// the default device below and the reply would go out from the wrong
		// WhatsApp account.
		return c.SendStatus(fiber.StatusOK)
	}
	if chatwoot.IsMessageSentByUs(route.ConfigID, route.AccountID, payload.ID) {
		logrus.Debugf("Chatwoot Webhook: Skipping echo message %d (created by our API)", payload.ID)
		return c.SendStatus(fiber.StatusOK)
	}
	if !h.chatwootRouteEnabled(route) {
		logrus.Warnf("Chatwoot Webhook: configuration for device %s is disabled; not sending", route.DeviceID)
		return c.SendStatus(fiber.StatusOK)
	}
	return h.deliverChatwootReply(c, payload, route, contact)
}

func (h *ChatwootHandler) deliverChatwootReply(c fiber.Ctx, payload chatwoot.WebhookPayload, route chatwootWebhookRoute, contact chatwoot.Contact) error {
	if h.DeviceManager == nil {
		err := fmt.Errorf("device manager not initialized")
		logrus.Errorf("Chatwoot Webhook: Failed to resolve device: %v", err)
		h.notifySendFailure(payload, route, err)
		return c.SendStatus(fiber.StatusOK)
	}
	instance, resolvedID, err := h.DeviceManager.ResolveDevice(route.DeviceID)
	if err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to resolve device: %v", err)
		h.notifySendFailure(payload, route, fmt.Errorf("no WhatsApp device available: %w", err))
		return c.SendStatus(fiber.StatusOK)
	}
	logrus.Debugf("Chatwoot Webhook: Using device %s", resolvedID)
	storageDeviceID := chatwootStorageDeviceID(instance, resolvedID)
	// The Chatwoot server, account and inbox the reply belongs to, captured
	// before sending: the link is stored only if the config still points there.
	// The env route (ConfigID 0) cannot change while the process runs.
	var chatwootTarget chatwootReplyTarget
	if route.ConfigID != 0 {
		cw, routeKey, err := h.chatwootClientForRoute(route, storageDeviceID, payload)
		if err != nil {
			logrus.Warnf("Chatwoot Webhook: Could not read the Chatwoot config of message %d before sending: %v", payload.ID, err)
		}
		chatwootTarget = chatwootReplyTarget{client: cw, routeKey: routeKey}
	}

	// Send and read usecases require the routed device on c.Context().
	ctx := whatsapp.ContextWithDevice(c.Context(), instance)
	c.SetContext(ctx)
	if !route.matchesLegacyContact(ctx, payload.Conversation) {
		logrus.Warnf("Chatwoot Webhook: cannot verify contact on legacy link for conversation %d; not sending", payload.Conversation.ID)
		return c.SendStatus(fiber.StatusOK)
	}

	destination := route.Destination
	if destination == "" {
		logrus.Warnf("Chatwoot Webhook: No destination phone for contact ID %d", contact.ID)
		return c.SendStatus(fiber.StatusOK)
	}

	requestedChatJID := chatwootLinkChatJID(destination)

	// Resolve the WhatsApp send target. Groups (@g.us) and privacy-masked (@lid)
	// JIDs are preserved verbatim so the send layer's JID parsing and LID
	// resolution can handle them; only a plain @s.whatsapp.net JID is reduced to
	// its bare phone number.
	sendDestination, isGroup := resolveSendDestination(destination)

	logrus.Debugf("Chatwoot Webhook: Sending to destination=%s isGroup=%v", sendDestination, isGroup)

	// Translate Chatwoot markdown to WhatsApp formatting and apply the optional
	// agent signature once, so both the attachment caption and the text path use
	// the same composed body.
	outgoingText := composeOutgoingText(payload)

	// The message the agent replied to, quoted by the text and by every
	// attachment; nil sends them without a quote.
	replyMessageID, linkChat := h.chatwootReplyMessageID(payload, route, storageDeviceID)
	if replyMessageID != nil {
		ctx = whatsapp.WithChatwootQuote(ctx, linkChat)
	}

	// Handle attachments if present
	if len(payload.Attachments) > 0 {
		var deliveredChatJID string
		for i, attachment := range payload.Attachments {
			// The caption belongs to the message as a whole, so it rides on the
			// first attachment only — otherwise a multi-file reply repeats the
			// same caption under every file.
			caption := ""
			if i == 0 {
				caption = outgoingText
			}
			resp, err := h.handleAttachment(ctx, sendDestination, attachment, caption, replyMessageID)
			if err != nil {
				logrus.Errorf("Chatwoot Webhook: Failed to send attachment %d: %v", attachment.ID, err)
				h.notifySendFailure(payload, route, fmt.Errorf("attachment %d failed: %w", attachment.ID, err))
				continue
			}
			deliveredChatJID = deliveredChatwootLinkJID(requestedChatJID, resp.RecipientJID)
			h.storeChatwootOutboundLink(route, chatwootTarget, storageDeviceID, deliveredChatJID, payload, resp.MessageID)
		}
		if deliveredChatJID != "" {
			h.markLatestInboundAsRead(c, storageDeviceID, deliveredChatJID)
		}
		// Return early after sending attachments - caption was already included
		return c.SendStatus(fiber.StatusOK)
	}

	// If content is present (and not just an attachment caption), send it as text
	if outgoingText != "" {
		req := domainSend.MessageRequest{
			Message:        outgoingText,
			ReplyMessageID: replyMessageID,
		}
		req.Phone = sendDestination

		resp, err := h.SendUsecase.SendText(ctx, req)
		if err != nil {
			// Log with more context but still return 200 to prevent Chatwoot retries
			logrus.WithFields(logrus.Fields{
				"destination": sendDestination,
				"is_group":    isGroup,
				"error":       err.Error(),
			}).Error("Chatwoot Webhook: Failed to send message (returning 200 to prevent retry)")
			h.notifySendFailure(payload, route, err)
			return c.SendStatus(fiber.StatusOK)
		}
		deliveredChatJID := deliveredChatwootLinkJID(requestedChatJID, resp.RecipientJID)
		logrus.Infof("Chatwoot Webhook: Sent text message to %s", deliveredChatJID)
		h.storeChatwootOutboundLink(route, chatwootTarget, storageDeviceID, deliveredChatJID, payload, resp.MessageID)
		h.markLatestInboundAsRead(c, storageDeviceID, deliveredChatJID)
	}

	return c.SendStatus(fiber.StatusOK)
}

// chatwootReplyMessageID returns the candidate quote and, for numeric Chatwoot
// references, the chat on its link. The send layer checks the actual recipient.
func (h *ChatwootHandler) chatwootReplyMessageID(payload chatwoot.WebhookPayload, route chatwootWebhookRoute, deviceID string) (*string, string) {
	if h.ChatStorageRepo == nil {
		return nil, ""
	}
	// A message mirrored from WhatsApp carries its id as "WAID:<id>". Quote it
	// only if it is stored for this device and belongs to the reply's chat.
	if ref, _ := payload.ContentAttributes["in_reply_to_external_id"].(string); strings.HasPrefix(ref, "WAID:") {
		waMessageID := strings.TrimPrefix(ref, "WAID:")
		return &waMessageID, ""
	}

	// An earlier agent reply has no source_id, only its Chatwoot id. Find the
	// link stored when it was delivered, in the scope storeChatwootOutboundLink
	// writes. JSON numbers decode as float64; take exact positive integers only.
	number, _ := payload.ContentAttributes["in_reply_to"].(float64)
	quotedID := int(number)
	if number < 1 || number >= 1<<53 || float64(quotedID) != number {
		return nil, ""
	}
	inboxID := route.InboxID
	if inboxID == 0 {
		inboxID = payload.Conversation.InboxID
	}
	link, err := h.ChatStorageRepo.GetChatwootMessageLinkForReply(domainChatStorage.ChatwootReplyLinkFilter{
		DeviceID:               deviceID,
		ChatwootMessageID:      quotedID,
		ChatwootConversationID: payload.Conversation.ID,
		ChatwootAccountID:      route.AccountID,
		ChatwootInboxID:        inboxID,
		ChatwootConfigID:       route.ConfigID,
		AllowLegacyAccountZero: h.legacyChatwootMode(),
	})
	if err != nil {
		logrus.Warnf("Chatwoot Webhook: failed to look up quoted Chatwoot message %d: %v", quotedID, err)
		return nil, ""
	}
	if link == nil || link.WhatsAppChatJID == "" {
		return nil, ""
	}
	return &link.WhatsAppMessageID, link.WhatsAppChatJID
}

func (h *ChatwootHandler) handleDeletedChatwootMessage(c fiber.Ctx, payload chatwoot.WebhookPayload, forced *chatwootWebhookRoute) error {
	if !config.ChatwootMessageDelete && !config.ChatwootRevokeOnDelete {
		return c.SendStatus(fiber.StatusOK)
	}
	if h.MessageUsecase == nil || h.ChatStorageRepo == nil || h.DeviceManager == nil {
		logrus.Warn("Chatwoot Webhook: Cannot handle deleted message without message usecase, storage, and device manager")
		return c.SendStatus(fiber.StatusOK)
	}

	route := h.resolveChatwootWebhookRoute(payload, forced)
	if forced != nil {
		// The per-device endpoint forces the device and its configuration so a
		// revoke cannot keep a disabled or foreign config from the payload.
		route.DeviceID = forced.DeviceID
		route.ConfigID = forced.ConfigID
		route.AccountID = forced.AccountID
		route.InboxID = forced.InboxID
		route.Unroutable = false
	}
	// A delete revokes a WhatsApp message: same gate as a send.
	if status := h.chatwootWebhookRouteGate(c, &route); status != 0 {
		return c.SendStatus(status)
	}
	if route.Unroutable {
		return c.SendStatus(fiber.StatusOK)
	}
	if !h.chatwootRouteEnabled(route) {
		logrus.Warnf("Chatwoot Webhook: configuration for device %s is disabled; not revoking", route.DeviceID)
		return c.SendStatus(fiber.StatusOK)
	}
	instance, resolvedID, err := h.DeviceManager.ResolveDevice(route.DeviceID)
	// A logout keeps the slot but clears its JID, while the conversation's link
	// keeps the old one: its outgoing links are reported as not deleted, with
	// the send path's error, instead of dropping the delete.
	var resolveErr error
	if err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to resolve device for delete: %v", err)
		resolveErr = fmt.Errorf("no WhatsApp device available: %w", err)
	}

	storageDeviceID := chatwootStorageDeviceID(instance, resolvedID)
	links, err := h.ChatStorageRepo.ListChatwootMessageLinksByChatwootID(storageDeviceID, payload.ID)
	if err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to lookup deleted Chatwoot message %d: %v", payload.ID, err)
		return c.SendStatus(fiber.StatusOK)
	}

	ctx := whatsapp.ContextWithDevice(c.Context(), instance)
	if !route.matchesLegacyContact(ctx, payload.Conversation) {
		logrus.Warnf("Chatwoot Webhook: cannot verify contact on legacy link for conversation %d; not revoking", payload.Conversation.ID)
		return c.SendStatus(fiber.StatusOK)
	}
	total, failed := 0, 0
	var firstErr error
	for _, link := range links {
		if link.Direction != "outgoing" {
			logrus.Debugf("Chatwoot Webhook: Not revoking inbound WhatsApp message %s for Chatwoot delete %d", link.WhatsAppMessageID, payload.ID)
			continue
		}
		if !chatwoot.LinkMatchesRoute(link, route.ConfigID, route.AccountID) {
			logrus.Warnf("Chatwoot Webhook: Not revoking WhatsApp message %s for Chatwoot delete %d: its link belongs to another Chatwoot configuration", link.WhatsAppMessageID, payload.ID)
			continue
		}
		total++
		err := resolveErr
		if err == nil {
			_, err = h.MessageUsecase.RevokeMessage(ctx, domainMessage.RevokeRequest{
				MessageID: link.WhatsAppMessageID,
				Phone:     link.WhatsAppChatJID,
			})
		}
		if err != nil {
			logrus.Errorf("Chatwoot Webhook: Failed to revoke WhatsApp message %s for Chatwoot delete %d: %v", link.WhatsAppMessageID, payload.ID, err)
			failed++
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if failed > 0 {
		h.notifyChatwoot(payload, route, chatwootDeleteFailureContent(failed, total, firstErr))
	}
	return c.SendStatus(fiber.StatusOK)
}

// discardPendingChatwootStatus and applyPendingChatwootStatus act on buffered
// receipt statuses. Seams for tests.
var (
	discardPendingChatwootStatus = whatsapp.DiscardPendingChatwootStatus
	applyPendingChatwootStatus   = whatsapp.ApplyPendingChatwootStatus
	// chatwootConfigReadRetryDelay is the pause before the one retry of a
	// failed config read when an agent reply's link is stored.
	chatwootConfigReadRetryDelay = 100 * time.Millisecond
)

// chatwootReplyTarget is the Chatwoot client an agent reply's route resolved
// to before the send, and the identifier a status retry resolves it by. A
// zero value means nothing was captured.
type chatwootReplyTarget struct {
	client   *chatwoot.Client
	routeKey string
}

// storeChatwootOutboundLink stores the link of a delivered agent reply.
// target is the route's Chatwoot destination captured before the send. The
// config is read again right before the write:
//   - same server, account and inbox: the link is stored;
//   - another destination, or the config is gone or disabled (same config ID):
//     the reply's Chatwoot IDs belong to the old destination, so no link is
//     stored and the pending status is dropped;
//   - the read fails, also on its one retry: nothing shows the destination
//     changed and the reply was delivered, so the link is stored with the
//     captured destination and a warning is logged.
func (h *ChatwootHandler) storeChatwootOutboundLink(route chatwootWebhookRoute, target chatwootReplyTarget, deviceID, chatJID string, payload chatwoot.WebhookPayload, waMessageID string) {
	if h.ChatStorageRepo == nil || deviceID == "" || chatJID == "" || payload.ID == 0 || waMessageID == "" {
		return
	}
	var cw *chatwoot.Client
	var routeKey string
	var err error
	if target.client != nil || config.ChatwootMessageStatus {
		cw, routeKey, err = h.chatwootClientForRoute(route, deviceID, payload)
		if err != nil {
			time.Sleep(chatwootConfigReadRetryDelay)
			cw, routeKey, err = h.chatwootClientForRoute(route, deviceID, payload)
		}
	}
	if target.client != nil {
		switch {
		case err != nil:
			logrus.Warnf("Chatwoot Webhook: Could not confirm the Chatwoot destination of message %d (%v); linking WhatsApp %s to the destination it was sent from", payload.ID, err, waMessageID)
			cw, routeKey = target.client, target.routeKey
		case chatwootDestination(cw) != chatwootDestination(target.client):
			logrus.Warnf("Chatwoot Webhook: Not linking Chatwoot message %d to WhatsApp %s: its config now points to another Chatwoot server, account or inbox", payload.ID, waMessageID)
			discardPendingChatwootStatus(deviceID, waMessageID)
			return
		}
	} else if err != nil {
		logrus.Warnf("Chatwoot Webhook: Could not read the Chatwoot config of message %d: %v", payload.ID, err)
	}
	// Record the Chatwoot scope (config/account/inbox) this reply belongs to so
	// future reverse lookups are account-scoped. Fall back to the payload's inbox
	// when the route did not carry one (legacy single-account mode).
	inboxID := route.InboxID
	if inboxID == 0 {
		inboxID = payload.Conversation.InboxID
	}
	link := &domainChatStorage.ChatwootMessageLink{
		DeviceID:                     deviceID,
		WhatsAppMessageID:            waMessageID,
		WhatsAppChatJID:              chatJID,
		ChatwootMessageID:            payload.ID,
		ChatwootConversationID:       payload.Conversation.ID,
		ChatwootInboxID:              inboxID,
		ChatwootContactInboxSourceID: chatJID,
		SourceID:                     payload.SourceID,
		Direction:                    "outgoing",
		IsRead:                       true,
		CreatedAt:                    time.Now(),
		ChatwootConfigID:             route.ConfigID,
		ChatwootAccountID:            route.AccountID,
	}
	if err := h.ChatStorageRepo.UpsertChatwootMessageLink(link); err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to store outbound message link for Chatwoot %d / WhatsApp %s: %v", payload.ID, waMessageID, err)
		return
	}
	// A delivered receipt can arrive before the link exists; apply it now with
	// the client of the route that stored the link.
	if config.ChatwootMessageStatus && cw != nil {
		applyPendingChatwootStatus(link, cw, route.ConfigID, routeKey, h.ChatStorageRepo)
	}
}

// chatwootDestination identifies the Chatwoot server, account and inbox a
// client posts to, or "" for no client.
func chatwootDestination(cw *chatwoot.Client) string {
	if cw == nil {
		return ""
	}
	return fmt.Sprintf("%s|%d|%d", cw.BaseURL, cw.AccountID, cw.InboxID)
}

// chatwootClientForRoute returns the Chatwoot client of route's config and
// the identifier a status retry resolves that config by. It tries the route's
// own slot, then the storage device, then the payload's account and inbox.
// Companion slots sharing an account JID make the JID ambiguous, so the slot
// is tried first. It returns a nil client when none belongs to the route, so a
// pending status is never sent to another config's server. The error is set
// only when no lookup matched and one of them failed, so the caller can tell
// "no such config" from "could not read it".
func (h *ChatwootHandler) chatwootClientForRoute(route chatwootWebhookRoute, deviceID string, payload chatwoot.WebhookPayload) (*chatwoot.Client, string, error) {
	belongs := func(rc *chatwoot.ResolvedConfig) bool {
		return rc != nil && rc.Client != nil && rc.ConfigID == route.ConfigID &&
			(route.AccountID == 0 || rc.Client.AccountID == route.AccountID)
	}
	var readErr error
	reg := chatwoot.GetClientRegistry()
	if reg != nil {
		// Read the stored config, not the cache: a config written a moment
		// ago may not be invalidated yet.
		for _, id := range []string{route.DeviceID, deviceID} {
			if id == "" {
				continue
			}
			rc, err := reg.ResolveFresh(id)
			if err != nil {
				readErr = errors.Join(readErr, err)
				continue
			}
			if belongs(rc) {
				return rc.Client, whatsapp.ChatwootStatusRouteKey(rc, id), nil
			}
		}
		rc, err := reg.ResolveByInbox(payload.Account.ID, payload.Conversation.InboxID)
		if err != nil {
			readErr = errors.Join(readErr, err)
		} else if belongs(rc) {
			return rc.Client, whatsapp.ChatwootStatusRouteKey(rc, deviceID), nil
		}
	}
	if route.ConfigID == 0 && h.legacyChatwootMode() {
		return chatwoot.NewClient(), deviceID, nil
	}
	return nil, "", readErr
}

func (h *ChatwootHandler) markLatestInboundAsRead(c fiber.Ctx, deviceID, chatJID string) {
	if !config.ChatwootMessageRead || h.MessageUsecase == nil || h.ChatStorageRepo == nil || chatJID == "" {
		return
	}

	link, err := h.ChatStorageRepo.GetLatestUnreadChatwootMessageLinkByChat(deviceID, chatJID)
	if err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to lookup latest unread message for %s: %v", chatJID, err)
		return
	}
	if link == nil {
		return
	}

	if _, err := h.MessageUsecase.MarkAsRead(c.Context(), domainMessage.MarkAsReadRequest{
		MessageID: link.WhatsAppMessageID,
		Phone:     link.WhatsAppChatJID,
	}); err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to mark WhatsApp message %s read: %v", link.WhatsAppMessageID, err)
		return
	}
	link.IsRead = true
	if err := h.ChatStorageRepo.UpsertChatwootMessageLink(link); err != nil {
		logrus.Errorf("Chatwoot Webhook: Failed to persist read state for %s: %v", link.WhatsAppMessageID, err)
	}
}

// chatwootDeleteFailureContent is the note for revokes WhatsApp refused. It is
// not the send-failure note, which would tell the agent to send again the
// message they just deleted.
func chatwootDeleteFailureContent(failed, total int, err error) string {
	return fmt.Sprintf("Message was not deleted on WhatsApp (%d of %d).\n\nError: %v", failed, total, err)
}

func chatwootSendFailureContent(err error) string {
	content := "Message was not sent to WhatsApp."
	if err != nil {
		content += "\n\nError: " + err.Error()
	}
	return content
}

// chatwootClientForPayload returns the Chatwoot client that owns the payload's
// account/inbox, so notes are posted to the correct account in multi-account
// setups. Falls back to the env client only in legacy mode (no per-device
// configs). Returns nil when no client can be safely chosen.
func (h *ChatwootHandler) chatwootClientForPayload(payload chatwoot.WebhookPayload) *chatwoot.Client {
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		if rc, err := reg.ResolveByInbox(payload.Account.ID, payload.Conversation.InboxID); err == nil && rc != nil && rc.Client != nil {
			return rc.Client
		}
	}
	if h.legacyChatwootMode() {
		return chatwoot.NewClient()
	}
	return nil
}

func (h *ChatwootHandler) notifySendFailure(payload chatwoot.WebhookPayload, route chatwootWebhookRoute, sendErr error) {
	h.notifyChatwoot(payload, route, chatwootSendFailureContent(sendErr))
}

// notifyChatwoot posts content as a private note in the payload's conversation.
func (h *ChatwootHandler) notifyChatwoot(payload chatwoot.WebhookPayload, route chatwootWebhookRoute, content string) {
	conversationID := payload.Conversation.ID
	if conversationID == 0 {
		logrus.Warn("Chatwoot Webhook: Cannot create note without conversation id")
		return
	}

	// Prefer the routed device's own client: when the reply came through the
	// per-device endpoint the payload's (account, inbox) may be ambiguous across
	// configs (ResolveByInbox returns nil on ambiguity), which is exactly the
	// deployment shape the per-device route exists for.
	var cwClient *chatwoot.Client
	if route.DeviceID != "" {
		if rc := h.resolveChatwootForDevice(route.DeviceID); rc != nil && rc.Client != nil &&
			rc.Client.AccountID == payload.Account.ID {
			cwClient = rc.Client
		}
	}
	if cwClient == nil {
		cwClient = h.chatwootClientForPayload(payload)
	}
	if cwClient == nil || !cwClient.IsConfigured() {
		logrus.Warn("Chatwoot Webhook: Cannot create note because no Chatwoot client is configured for this account/inbox")
		return
	}

	if _, err := cwClient.CreateMessage(conversationID, content, "outgoing", nil, chatwoot.MessageOptions{Private: true}); err != nil {
		logrus.Warnf("Chatwoot Webhook: Failed to create note: %v", err)
	}
}

// handleAttachment sends one Chatwoot attachment; replyMessageID (nil for none)
// is quoted by every request, including the audio-to-file fallback.
func (h *ChatwootHandler) handleAttachment(ctx context.Context, phone string, att chatwoot.Attachment, caption string, replyMessageID *string) (domainSend.GenericResponse, error) {
	// Chatwoot serves attachments from its own, possibly private, host.
	ctx = utils.WithChatwootAttachmentFetch(ctx)
	switch att.FileType {
	case "image":
		req := domainSend.ImageRequest{
			BaseRequest:    domainSend.BaseRequest{Phone: phone},
			Caption:        caption,
			ImageURL:       &att.DataURL,
			ReplyMessageID: replyMessageID,
		}
		resp, err := h.SendUsecase.SendImage(ctx, req)
		if err == nil {
			logrus.Infof("Chatwoot Webhook: Sent image attachment to %s", phone)
		}
		return resp, err

	case "audio":
		req := domainSend.AudioRequest{
			BaseRequest:    domainSend.BaseRequest{Phone: phone},
			AudioURL:       &att.DataURL,
			PTT:            true, // Send as PTT (Voice Note) for better mobile experience
			ReplyMessageID: replyMessageID,
		}
		resp, err := h.SendUsecase.SendAudio(ctx, req)
		if err == nil {
			logrus.Infof("Chatwoot Webhook: Sent audio attachment to %s", phone)
			return resp, nil
		}

		logrus.Warnf("Chatwoot Webhook: Failed to send as audio (%v), retrying as file...", err)
		// Fallback to sending as file
		reqFile := domainSend.FileRequest{
			BaseRequest:    domainSend.BaseRequest{Phone: phone},
			FileURL:        &att.DataURL,
			Caption:        caption,
			ReplyMessageID: replyMessageID,
		}
		resp, err = h.SendUsecase.SendFile(ctx, reqFile)
		if err == nil {
			logrus.Infof("Chatwoot Webhook: Sent audio as file attachment to %s", phone)
		}
		return resp, err

	case "video":
		req := domainSend.VideoRequest{
			BaseRequest:    domainSend.BaseRequest{Phone: phone},
			Caption:        caption,
			VideoURL:       &att.DataURL,
			ReplyMessageID: replyMessageID,
		}
		resp, err := h.SendUsecase.SendVideo(ctx, req)
		if err == nil {
			logrus.Infof("Chatwoot Webhook: Sent video attachment to %s", phone)
		}
		return resp, err

	default:
		// Default to file for other types
		req := domainSend.FileRequest{
			BaseRequest:    domainSend.BaseRequest{Phone: phone},
			FileURL:        &att.DataURL,
			Caption:        caption,
			ReplyMessageID: replyMessageID,
		}
		resp, err := h.SendUsecase.SendFile(ctx, req)
		if err == nil {
			logrus.Infof("Chatwoot Webhook: Sent file attachment to %s", phone)
		}
		return resp, err
	}
}

// SyncHistory triggers a message history sync to Chatwoot
// POST /chatwoot/sync
func (h *ChatwootHandler) SyncHistory(c fiber.Ctx) error {
	var req chatwoot.SyncRequest
	if strings.TrimSpace(string(c.Body())) != "" {
		if err := c.Bind().Body(&req); err != nil {
			return utils.ResponseError(c, "Invalid payload")
		}
	}

	if req.DeviceID == "" {
		req.DeviceID = c.Query("device_id", config.ChatwootDeviceID)
	}
	if req.DaysLimit <= 0 {
		req.DaysLimit = fiber.Query[int](c, "days", config.ChatwootDaysLimitImportMessages)
	}

	// Resolve device
	instance, resolvedID, err := h.DeviceManager.ResolveDevice(req.DeviceID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  fiber.StatusBadRequest,
			Code:    "DEVICE_NOT_FOUND",
			Message: fmt.Sprintf("Failed to resolve device: %v", err),
		})
	}

	// Resolve the per-device Chatwoot client (legacy/env client when the config
	// table is empty). Sync runs against this device's own Chatwoot destination.
	resolved := h.resolveChatwootForDevice(resolvedID)
	if resolved == nil || resolved.Client == nil || !resolved.Client.IsConfigured() {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  fiber.StatusBadRequest,
			Code:    "CHATWOOT_NOT_CONFIGURED",
			Message: "Chatwoot is not configured for this device. Set per-device config via /devices/:device_id/chatwoot/config or the CHATWOOT_* env vars.",
		})
	}

	// Get or create the per-device sync service.
	syncService := chatwoot.GetSyncServiceForDevice(chatwoot.SyncServiceKeyFor(resolved), resolved.Client, h.ChatStorageRepo, resolved.ConfigID == 0, resolved.ConfigID)
	waClient := instance.GetClient()

	// Use JID as the storage device ID since chats are stored with the full JID
	// (e.g. "628xxx@s.whatsapp.net"), not the user-assigned device alias (e.g. "busine").
	storageDeviceID := instance.JID()
	if storageDeviceID == "" {
		// resolvedID may alias the request buffer (it derives from the request
		// body/params), and this id outlives the request as the sync progress-map
		// key — copy it so the key doesn't mutate when fasthttp recycles the buffer.
		storageDeviceID = strings.Clone(resolvedID)
	}

	// Check if already running
	if syncService.IsRunning(storageDeviceID) {
		progress := syncService.GetProgress(storageDeviceID)
		return c.Status(fiber.StatusConflict).JSON(utils.ResponseData{
			Status:  fiber.StatusConflict,
			Code:    "SYNC_ALREADY_RUNNING",
			Message: "A sync is already in progress for this device",
			Results: map[string]any{
				"progress": progress,
			},
		})
	}

	// Build sync options
	opts := chatwoot.DefaultSyncOptions()
	opts.DaysLimit = req.DaysLimit
	if req.IncludeMedia != nil {
		opts.IncludeMedia = *req.IncludeMedia
	} else if c.Query("media") != "" {
		opts.IncludeMedia = fiber.Query[bool](c, "media", opts.IncludeMedia)
	}
	if req.IncludeGroups != nil {
		opts.IncludeGroups = *req.IncludeGroups
	} else if c.Query("groups") != "" {
		opts.IncludeGroups = fiber.Query[bool](c, "groups", opts.IncludeGroups)
	}

	// One recovery per run: it stops asking a phone that does not answer.
	opts.RecoverExpiredMedia = whatsapp.NewBulkMediaRecovery(h.ChatStorageRepo).Recover

	// Start async sync
	go func() {
		ctx := context.Background()
		progress, err := syncService.SyncHistory(ctx, storageDeviceID, waClient, opts)
		if err != nil {
			logrus.Errorf("Chatwoot Sync: Failed for device %s: %v", storageDeviceID, err)
		} else {
			logrus.Infof("Chatwoot Sync: Completed for device %s - %d/%d messages synced",
				storageDeviceID, progress.SyncedMessages, progress.TotalMessages)
		}
	}()

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SYNC_STARTED",
		Message: "History sync initiated in background",
		Results: map[string]any{
			"device_id":      resolvedID,
			"days_limit":     opts.DaysLimit,
			"include_media":  opts.IncludeMedia,
			"include_groups": opts.IncludeGroups,
		},
	})
}

// SyncStatus returns the current sync progress
// GET /chatwoot/sync/status
func (h *ChatwootHandler) SyncStatus(c fiber.Ctx) error {
	deviceID := c.Query("device_id", config.ChatwootDeviceID)

	instance, resolvedID, err := h.DeviceManager.ResolveDevice(deviceID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{
			Status:  fiber.StatusBadRequest,
			Code:    "DEVICE_NOT_FOUND",
			Message: fmt.Sprintf("Failed to resolve device: %v", err),
		})
	}

	storageDeviceID := instance.JID()
	if storageDeviceID == "" {
		storageDeviceID = resolvedID
	}

	// Look up this device's sync service (legacy key when no per-device config).
	syncKey := chatwoot.SyncServiceKeyFor(h.resolveChatwootForDevice(resolvedID))
	syncService := chatwoot.LookupSyncServiceForDevice(syncKey)
	if syncService == nil {
		return c.JSON(utils.ResponseData{
			Status:  200,
			Code:    "SUCCESS",
			Message: "No sync has been initiated yet",
			Results: map[string]any{
				"device_id": resolvedID,
				"status":    "idle",
			},
		})
	}

	progress := syncService.GetProgress(storageDeviceID)
	if progress == nil {
		return c.JSON(utils.ResponseData{
			Status:  200,
			Code:    "SUCCESS",
			Message: "No sync progress found for this device",
			Results: map[string]any{
				"device_id": resolvedID,
				"status":    "idle",
			},
		})
	}

	return c.JSON(utils.ResponseData{
		Status:  200,
		Code:    "SUCCESS",
		Message: "Sync status retrieved",
		Results: progress,
	})
}
