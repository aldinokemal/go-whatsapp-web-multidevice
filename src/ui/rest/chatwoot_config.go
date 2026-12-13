package rest

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

// chatwootConfigRequest is the PUT body for a per-device Chatwoot config. An
// empty api_token on update keeps the stored token (so other fields can be
// changed without re-sending the secret). enabled defaults to true on create.
type chatwootConfigRequest struct {
	ChatwootURL string `json:"chatwoot_url"`
	AccountID   int    `json:"account_id"`
	InboxID     int    `json:"inbox_id"`
	APIToken    string `json:"api_token"`
	Enabled     *bool  `json:"enabled"`
	// WebhookSecret is the secret Chatwoot signs this inbox's webhooks with.
	// Omitted keeps the stored value; an empty string clears it (the global
	// CHATWOOT_WEBHOOK_SECRET then applies).
	WebhookSecret *string `json:"webhook_secret"`
	// SignMsg and SignDelimiter replace CHATWOOT_SIGN_MSG and
	// CHATWOOT_SIGN_DELIMITER for this device. Omitted keeps the stored value;
	// null clears it (the global setting then applies).
	SignMsg       optionalField[bool]   `json:"sign_msg"`
	SignDelimiter optionalField[string] `json:"sign_delimiter"`
	// IgnoreJids adds to CHATWOOT_IGNORE_JIDS for this device. Omitted keeps
	// the stored list; an empty list clears it.
	IgnoreJids *[]string `json:"ignore_jids"`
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
	deviceID, ok := h.resolveConfigDeviceID(c)
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(utils.ResponseData{Status: fiber.StatusNotFound, Code: "DEVICE_NOT_FOUND", Message: "device not found"})
	}

	var req chatwootConfigRequest
	if err := c.Bind().Body(&req); err != nil {
		return utils.ResponseError(c, "Invalid request body")
	}

	// Validate + canonicalize the URL (also enforces SSRF restrictions).
	if err := chatwoot.ValidateChatwootURL(req.ChatwootURL); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_CHATWOOT_URL", Message: err.Error()})
	}
	canonicalURL, _ := chatwoot.CanonicalizeChatwootURL(req.ChatwootURL)
	if req.AccountID <= 0 || req.InboxID <= 0 {
		return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "account_id and inbox_id must be positive"})
	}

	h.configWrites.Lock()
	defer h.configWrites.Unlock()
	existing, err := h.ChatStorageRepo.GetChatwootDeviceConfig(deviceID)
	if err != nil {
		return chatwootStorageError(c, "failed to load existing config", err)
	}

	// Token: keep the stored token when omitted on update; required on create.
	// A client that echoes back the masked value from a GET response also keeps
	// the stored token — otherwise the mask itself would silently become the
	// credential and every Chatwoot call would start failing with 401s.
	apiToken := strings.TrimSpace(req.APIToken)
	if apiToken == "" {
		if existing == nil {
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: "api_token is required"})
		}
		apiToken = existing.APIToken
	} else if existing != nil && apiToken == maskAPIToken(existing.APIToken) {
		apiToken = existing.APIToken
	}

	// Guard against silently repointing historical conversations: changing the
	// routing identity (url/account/inbox) of a config that already has links is
	// rejected — create a new device config instead.
	if existing != nil {
		routingChanged := existing.ChatwootURL != canonicalURL || existing.AccountID != req.AccountID || existing.InboxID != req.InboxID
		if routingChanged {
			n, cErr := h.ChatStorageRepo.CountChatwootMessageLinksByConfig(existing.ID)
			if cErr != nil {
				return chatwootStorageError(c, "failed to check existing links", cErr)
			}
			if n > 0 {
				return c.Status(fiber.StatusConflict).JSON(utils.ResponseData{
					Status:  fiber.StatusConflict,
					Code:    "CONFIG_HAS_LINKED_CONVERSATIONS",
					Message: "cannot change chatwoot_url/account_id/inbox_id while linked conversations exist; delete and recreate the device config to rebind",
				})
			}
		}
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}

	webhookSecret := ""
	if req.WebhookSecret != nil {
		webhookSecret = strings.TrimSpace(*req.WebhookSecret)
	} else if existing != nil {
		webhookSecret = existing.WebhookSecret
	}

	cfg := &domainChatStorage.ChatwootDeviceConfig{
		DeviceID:      deviceID,
		DeviceJID:     h.deviceJID(deviceID),
		ChatwootURL:   canonicalURL,
		AccountID:     req.AccountID,
		InboxID:       req.InboxID,
		APIToken:      apiToken,
		Enabled:       enabled,
		WebhookSecret: webhookSecret,
	}
	if existing != nil {
		cfg.ID = existing.ID
		cfg.CreatedAt = existing.CreatedAt
		cfg.SignMsg = existing.SignMsg
		cfg.SignDelimiter = existing.SignDelimiter
		cfg.IgnoreJids = existing.IgnoreJids
	}
	if req.IgnoreJids != nil {
		if cfg.IgnoreJids, err = normalizeChatwootIgnoreJids(*req.IgnoreJids); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(utils.ResponseData{Status: fiber.StatusBadRequest, Code: "INVALID_REQUEST", Message: err.Error()})
		}
	}
	if req.SignMsg.Set {
		cfg.SignMsg = req.SignMsg.Value
	}
	if req.SignDelimiter.Set {
		cfg.SignDelimiter = req.SignDelimiter.Value
	}

	if err := h.ChatStorageRepo.SaveChatwootDeviceConfig(cfg); err != nil {
		return chatwootStorageError(c, "failed to save config", err)
	}
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		reg.Invalidate(deviceID)
	}

	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device config saved", Results: chatwootConfigView(cfg)})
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
	deviceID, ok := h.resolveConfigDeviceID(c)
	if !ok {
		deviceID = pathDeviceID(c)
	}
	if deviceID == "" {
		return utils.ResponseError(c, "device_id is required")
	}
	h.configWrites.Lock()
	defer h.configWrites.Unlock()
	if err := h.ChatStorageRepo.DeleteChatwootDeviceConfig(deviceID); err != nil {
		return chatwootStorageError(c, "failed to delete config and message links", err)
	}
	if reg := chatwoot.GetClientRegistry(); reg != nil {
		reg.Invalidate(deviceID)
	}
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: "Chatwoot device config deleted", Results: map[string]any{"device_id": deviceID}})
}

// resolveConfigDeviceID resolves the :device_id path param to a known device id
// (DeviceMiddleware reads only header/query, so config routes resolve manually).
//
// The result is cloned: when ResolveDevice matches by exact id it returns the
// param-derived string itself, whose backing buffer fasthttp recycles after the
// request. Handlers persist this id (config rows, registry cache), so an
// uncopied value would mutate under the next request.
func (h *ChatwootHandler) resolveConfigDeviceID(c fiber.Ctx) (string, bool) {
	deviceID := pathDeviceID(c)
	if deviceID == "" || h.DeviceManager == nil {
		return "", false
	}
	_, resolvedID, err := h.DeviceManager.ResolveDevice(deviceID)
	if err != nil {
		return "", false
	}
	return strings.Clone(resolvedID), true
}

// deviceJID returns the WhatsApp storage JID for a device, used so the registry
// can resolve a config by either the device id or the JID. Empty before login.
func (h *ChatwootHandler) deviceJID(deviceID string) string {
	if h.DeviceManager == nil {
		return ""
	}
	instance, _, err := h.DeviceManager.ResolveDevice(deviceID)
	if err != nil || instance == nil {
		return ""
	}
	return instance.JID()
}
