package rest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

// chatwootConfigRequest is the PUT body for a per-device Chatwoot config. An
// empty api_token normally keeps the stored token. Provisioning on another
// server requires its own token.
type chatwootConfigRequest struct {
	ChatwootURL string `json:"chatwoot_url"`
	AccountID   int    `json:"account_id"`
	InboxID     int    `json:"inbox_id"`
	APIToken    string `json:"api_token"`
	Enabled     *bool  `json:"enabled"`
	// WebhookSecret is the secret Chatwoot signs this inbox's webhooks with.
	// Provisioning supplies the default. An explicit empty string clears it.
	WebhookSecret *string `json:"webhook_secret"`
	// SignMsg and SignDelimiter replace CHATWOOT_SIGN_MSG and
	// CHATWOOT_SIGN_DELIMITER for this device. Omitted keeps the stored value;
	// null clears it (the global setting then applies).
	SignMsg       optionalField[bool]   `json:"sign_msg"`
	SignDelimiter optionalField[string] `json:"sign_delimiter"`
	// IgnoreJids adds to CHATWOOT_IGNORE_JIDS for this device. Omitted keeps
	// the stored list; an empty list clears it.
	IgnoreJids *[]string `json:"ignore_jids"`
	AutoCreate bool      `json:"auto_create"`
	InboxName  string    `json:"inbox_name"`
}

// optionalField tells an omitted JSON key (Set false) from an explicit null
// (Set true, Value nil).
type optionalField[T any] struct {
	Set   bool
	Value *T
}

func (o *optionalField[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	return json.Unmarshal(data, &o.Value)
}

// normalizeChatwootIgnoreJids trims, de-duplicates and validates a per-device
// ignore list. Entries follow CHATWOOT_IGNORE_JIDS: an exact JID
// ("user@server") or an address-space wildcard ("@g.us", "@s.whatsapp.net",
// "@lid"). Blank entries are dropped.
func normalizeChatwootIgnoreJids(jids []string) ([]string, error) {
	out := make([]string, 0, len(jids))
	seen := make(map[string]struct{}, len(jids))
	for _, jid := range jids {
		jid = strings.TrimSpace(jid)
		if jid == "" {
			continue
		}
		at := strings.Index(jid, "@")
		if at < 0 || at == len(jid)-1 || strings.Count(jid, "@") != 1 || strings.ContainsAny(jid, " \t\r\n,") {
			return nil, fmt.Errorf("invalid ignore_jids entry %q: expected a JID such as 628123456789@s.whatsapp.net or 120363000000000000@g.us, or a wildcard such as @g.us", jid)
		}
		if at == 0 && jid != "@g.us" && jid != "@s.whatsapp.net" && jid != "@lid" {
			return nil, fmt.Errorf("invalid ignore_jids wildcard %q: expected @g.us, @s.whatsapp.net or @lid", jid)
		}
		if _, dup := seen[jid]; dup {
			continue
		}
		seen[jid] = struct{}{}
		out = append(out, jid)
	}
	return out, nil
}

// maskAPIToken redacts a stored token for read responses, revealing only the
// last 4 characters so an operator can tell which token is set without exposing
// it.
func maskAPIToken(token string) string {
	if token == "" {
		return ""
	}
	if len(token) <= 4 {
		return "****"
	}
	return "****" + token[len(token)-4:]
}

// perDeviceWebhookURL returns the URL an operator must set on the device's
// Chatwoot inbox so agent replies route back to this device. Derived from the
// configured public webhook base, or a relative path when none is set.
func perDeviceWebhookURL(deviceID string) string {
	segment := url.PathEscape(deviceID)
	if base := strings.TrimSpace(config.ChatwootWebhookURL); base != "" {
		// The configured URL may carry the global ?secret= credential.
		// Display only the public endpoint, even for an invalid base URL.
		if u, err := url.Parse(base); err == nil && u.Opaque == "" {
			u.User, u.RawQuery, u.ForceQuery, u.Fragment = nil, "", false, ""
			return u.JoinPath(segment).String()
		}
	}
	return strings.TrimRight(config.AppBasePath, "/") + "/chatwoot/webhook/" + segment
}

func chatwootConfigView(cfg *domainChatStorage.ChatwootDeviceConfig) map[string]any {
	return map[string]any{
		"device_id":    cfg.DeviceID,
		"device_jid":   cfg.DeviceJID,
		"chatwoot_url": cfg.ChatwootURL,
		"account_id":   cfg.AccountID,
		"inbox_id":     cfg.InboxID,
		"api_token":    maskAPIToken(cfg.APIToken),
		"enabled":      cfg.Enabled,
		"webhook_url":  perDeviceWebhookURL(cfg.DeviceID),
		// The secret itself is never returned, only whether one is set.
		"webhook_secret_set": strings.TrimSpace(cfg.WebhookSecret) != "",
		// null while the global setting applies.
		"sign_msg":       cfg.SignMsg,
		"sign_delimiter": cfg.SignDelimiter,
		"ignore_jids":    append([]string{}, cfg.IgnoreJids...),
		"created_at":     cfg.CreatedAt,
		"updated_at":     cfg.UpdatedAt,
	}
}

// Configuration failures are server errors. Never echo SQL diagnostics to clients.
func chatwootStorageError(c fiber.Ctx, action string, err error) error {
	logrus.WithError(err).Errorf("Chatwoot: %s", action)
	return c.Status(fiber.StatusInternalServerError).JSON(utils.ResponseData{
		Code: "INTERNAL_SERVER_ERROR", Message: "Failed to access Chatwoot device settings",
	})
}

// ListChatwootConfigs returns a page of per-device Chatwoot configurations.
func (h *ChatwootHandler) ListChatwootConfigs(c fiber.Ctx) error {
	request := pageRequest(c)
	utils.PanicIfNeeded(validations.ValidatePage(&request.Limit, request.Offset))
	if h.ChatStorageRepo == nil {
		return chatwootStorageError(c, "storage not available", nil)
	}
	configs, err := h.ChatStorageRepo.ListChatwootDeviceConfigsPage(c.Context(), request)
	if err != nil {
		return chatwootStorageError(c, "failed to list configs", err)
	}
	result := pagination.Page[map[string]any]{
		Data:       make([]map[string]any, 0, len(configs.Data)),
		Pagination: configs.Pagination,
	}
	for _, cfg := range configs.Data {
		result.Data = append(result.Data, chatwootConfigView(cfg))
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device configs", Results: result})
}

// GetChatwootConfig returns one device's Chatwoot config (token masked).
// GET /devices/:device_id/chatwoot/config
func (h *ChatwootHandler) GetChatwootConfig(c fiber.Ctx) error {
	deviceID, ok := h.resolveConfigDeviceID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "DEVICE_NOT_FOUND", Message: "device not found"})
	}
	cfg, err := h.ChatStorageRepo.GetChatwootDeviceConfig(deviceID)
	if err != nil {
		return chatwootStorageError(c, "failed to load config", err)
	}
	if cfg == nil {
		return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "CONFIG_NOT_FOUND", Message: "no Chatwoot config for this device"})
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device config", Results: chatwootConfigView(cfg)})
}

// UpsertChatwootConfig creates or updates a device's Chatwoot config.
// PUT /devices/:device_id/chatwoot/config
func (h *ChatwootHandler) UpsertChatwootConfig(c fiber.Ctx) error {
	slot := h.configDevice(c)
	if slot == nil {
		return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "DEVICE_NOT_FOUND", Message: "device not found"})
	}
	deviceID := slot.ID()

	var req chatwootConfigRequest
	if err := c.Bind().Body(&req); err != nil {
		return utils.ResponseError(c, "Invalid request body")
	}

	// Validate + canonicalize the URL (also enforces SSRF restrictions).
	if err := chatwoot.ValidateChatwootURL(req.ChatwootURL); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_CHATWOOT_URL", Message: err.Error()})
	}
	req.ChatwootURL, _ = chatwoot.CanonicalizeChatwootURL(req.ChatwootURL)
	if req.AccountID <= 0 || req.InboxID < 0 || (req.InboxID == 0 && !req.AutoCreate) {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "account_id and inbox_id must be positive (inbox_id may be omitted with auto_create)"})
	}
	if req.IgnoreJids != nil {
		normalized, err := normalizeChatwootIgnoreJids(*req.IgnoreJids)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: err.Error()})
		}
		req.IgnoreJids = &normalized
	}

	// Serialize manual and automatic saves from the first read through cache
	// invalidation. The slot lock also keeps a purge from racing provisioning.
	unlock, err := slot.LockLogin(c.Context())
	if err != nil {
		return err
	}
	defer unlock()
	if current, _ := h.DeviceManager.GetDevice(deviceID); current != slot {
		return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "DEVICE_NOT_FOUND", Message: "device not found"})
	}

	existing, err := h.ChatStorageRepo.GetChatwootDeviceConfig(deviceID)
	if err != nil {
		return chatwootStorageError(c, "failed to load existing config", err)
	}

	cfg := req.deviceConfig(deviceID, existing)
	// Refuse a rebind before creating anything in Chatwoot. Storage checks
	// again at save time in case a link arrived during provisioning.
	if existing != nil && (existing.ChatwootURL != cfg.ChatwootURL || existing.AccountID != cfg.AccountID || existing.InboxID != cfg.InboxID) {
		n, err := h.ChatStorageRepo.CountChatwootMessageLinksByConfig(existing.ID)
		if err != nil {
			return chatwootStorageError(c, "failed to check existing links", err)
		}
		if n > 0 {
			return chatwootConfigConflict(c)
		}
	}
	if cfg.APIToken == "" {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "api_token is required"})
	}

	provision := cfg.InboxID == 0
	var created bool
	if provision {
		var refusal *utils.ResponseData
		created, refusal = provisionDeviceInbox(cfg, req, slot.JID())
		if refusal != nil {
			return c.Status(refusal.Status).JSON(*refusal)
		}
	}
	cfg.DeviceJID = slot.JID()
	if err := h.ChatStorageRepo.SaveChatwootDeviceConfig(cfg); err != nil {
		if errors.Is(err, domainChatStorage.ErrChatwootConfigLinked) {
			return chatwootConfigConflict(c)
		}
		return chatwootStorageError(c, "failed to save config", err)
	}
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		reg.Invalidate(deviceID)
	}

	view := chatwootConfigView(cfg)
	if provision {
		view["inbox_created"] = created
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device config saved", Results: view})
}

func (req chatwootConfigRequest) deviceConfig(deviceID string, existing *domainChatStorage.ChatwootDeviceConfig) *domainChatStorage.ChatwootDeviceConfig {
	cfg := &domainChatStorage.ChatwootDeviceConfig{
		DeviceID: deviceID, ChatwootURL: req.ChatwootURL, AccountID: req.AccountID,
		InboxID: req.InboxID, APIToken: strings.TrimSpace(req.APIToken), Enabled: true,
	}
	if existing != nil {
		cfg.ID, cfg.CreatedAt, cfg.Enabled = existing.ID, existing.CreatedAt, existing.Enabled
		cfg.SignMsg, cfg.SignDelimiter, cfg.IgnoreJids = existing.SignMsg, existing.SignDelimiter, existing.IgnoreJids
		sameServer := existing.ChatwootURL == cfg.ChatwootURL
		if cfg.InboxID == 0 && sameServer && existing.AccountID == cfg.AccountID {
			cfg.InboxID = existing.InboxID
		}
		if cfg.InboxID != 0 {
			cfg.WebhookSecret = existing.WebhookSecret
		}
		// A masked token is a placeholder. Never send the stored credential
		// to a different server when provisioning a new inbox.
		if cfg.APIToken == maskAPIToken(existing.APIToken) {
			cfg.APIToken = ""
		}
		if cfg.APIToken == "" && (sameServer || cfg.InboxID != 0) {
			cfg.APIToken = existing.APIToken
		}
	}
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.WebhookSecret != nil {
		cfg.WebhookSecret = strings.TrimSpace(*req.WebhookSecret)
	}
	if req.IgnoreJids != nil {
		cfg.IgnoreJids = *req.IgnoreJids
	}
	if req.SignMsg.Set {
		cfg.SignMsg = req.SignMsg.Value
	}
	if req.SignDelimiter.Set {
		cfg.SignDelimiter = req.SignDelimiter.Value
	}
	return cfg
}

// publicDeviceWebhookURL returns the device's webhook URL and whether Chatwoot
// can call it. Without CHATWOOT_WEBHOOK_URL the URL is a relative path, so
// automatic inbox setup cannot register it.
func publicDeviceWebhookURL(deviceID string) (string, bool) {
	webhookURL := perDeviceWebhookURL(deviceID)
	u, err := url.Parse(webhookURL)
	return webhookURL, err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}

// canProvisionDeviceInboxes reports whether a device config can create or
// reuse its Chatwoot inbox (auto_create) on this server.
func canProvisionDeviceInboxes() bool {
	_, public := publicDeviceWebhookURL("device")
	return config.ChatwootEnabled && public
}

func chatwootConfigConflict(c fiber.Ctx) error {
	return c.Status(fiber.StatusConflict).JSON(utils.ResponseData{
		Status: fiber.StatusConflict, Code: "CONFIG_HAS_LINKED_CONVERSATIONS", Message: domainChatStorage.ErrChatwootConfigLinked.Error(),
	})
}

func provisionDeviceInbox(cfg *domainChatStorage.ChatwootDeviceConfig, req chatwootConfigRequest, jid string) (bool, *utils.ResponseData) {
	if cfg.DeviceID == "." || cfg.DeviceID == ".." {
		return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "a dot segment cannot identify a device in a webhook URL"}
	}
	if req.WebhookSecret != nil && cfg.WebhookSecret == "" && strings.TrimSpace(config.ChatwootWebhookSecret) == "" {
		return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "omit webhook_secret to use the inbox signing secret"}
	}
	webhookURL, public := publicDeviceWebhookURL(cfg.DeviceID)
	if !public {
		return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "WEBHOOK_URL_REQUIRED", Message: "auto_create needs a public HTTP(S) webhook URL for this device"}
	}
	client := chatwoot.NewClientFromConfig(cfg.ChatwootURL, cfg.APIToken, cfg.AccountID, 0)
	if client == nil {
		return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_CHATWOOT_URL", Message: "chatwoot url host is not in the allowed hosts list"}
	}
	name := strings.TrimSpace(req.InboxName)
	if name == "" {
		name = "WhatsApp " + deviceInboxLabel(cfg.DeviceID, jid)
	}
	inbox, created, err := client.EnsureDeviceInbox(name, webhookURL)
	if status, ok := errors.AsType[*chatwoot.HTTPStatusError](err); ok && (status.StatusCode == fiber.StatusUnauthorized || status.StatusCode == fiber.StatusForbidden) {
		return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "CHATWOOT_UNAUTHORIZED", Message: "Chatwoot refused inbox access; use an administrator token"}
	}
	if err != nil || inbox.ID <= 0 {
		return false, &utils.ResponseData{Status: fiber.StatusBadGateway, Code: "CHATWOOT_UNAVAILABLE", Message: "Chatwoot could not resolve the inbox"}
	}
	cfg.InboxID = inbox.ID
	if req.WebhookSecret == nil {
		cfg.WebhookSecret = strings.TrimSpace(inbox.Secret)
		if cfg.WebhookSecret == "" {
			return false, &utils.ResponseData{Status: fiber.StatusBadRequest, Code: "CHATWOOT_UNAUTHORIZED", Message: "Chatwoot did not return the inbox signing secret; use an administrator token or supply webhook_secret"}
		}
	}
	return created, nil
}

func deviceInboxLabel(deviceID, jid string) string {
	if phone, err := utils.ParsePhoneJID(jid); err == nil {
		return phone.User
	}
	return deviceID
}

// DeleteChatwootConfig removes a device's Chatwoot config, along with the
// message links written under it. Stale links must not survive the config:
// after a delete-and-recreate rebind they would still win the account-scoped
// reverse lookup and hijack reply destinations toward the old mapping.
// DELETE /devices/:device_id/chatwoot/config
func (h *ChatwootHandler) DeleteChatwootConfig(c fiber.Ctx) error {
	// Resolve aliases/JIDs the same way GET and PUT do — a raw JID param would
	// otherwise delete nothing and still report success. Fall back to the raw
	// param so a config orphaned by device removal stays deletable.
	deviceID := pathDeviceID(c)
	if slot := h.configDevice(c); slot != nil {
		unlock, err := slot.LockLogin(c.Context())
		if err != nil {
			return err
		}
		defer unlock()
		deviceID = slot.ID()
		if current, _ := h.DeviceManager.GetDevice(deviceID); current != slot {
			return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "DEVICE_NOT_FOUND", Message: "device not found"})
		}
	}
	if deviceID == "" {
		return utils.ResponseError(c, "device_id is required")
	}
	if err := h.ChatStorageRepo.DeleteChatwootDeviceConfig(deviceID); err != nil {
		return chatwootStorageError(c, "failed to delete config and message links", err)
	}
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		reg.Invalidate(deviceID)
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device config deleted", Results: map[string]any{"device_id": deviceID}})
}

// Use the slot ID for both aliases and JIDs. The request path buffer is
// recycled after the response and must not be retained in the registry.
func (h *ChatwootHandler) configDevice(c fiber.Ctx) *whatsapp.DeviceInstance {
	id := pathDeviceID(c)
	if id == "" || h.DeviceManager == nil {
		return nil
	}
	slot, _, _ := h.DeviceManager.ResolveDevice(id)
	return slot
}

func (h *ChatwootHandler) resolveConfigDeviceID(c fiber.Ctx) (string, bool) {
	if slot := h.configDevice(c); slot != nil {
		return slot.ID(), true
	}
	return "", false
}
