package chatwoot

import (
	"errors"
	"strings"
	"sync"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
)

// ErrClientRegistryUnavailable is returned when a Chatwoot forward is attempted
// before the process-wide client registry has been initialized. It is a wiring/
// startup condition, not a transient network failure, so callers surface it
// loudly instead of treating a nil registry as "device has no config" and
// silently dropping the message: the retry worker reschedules the job (rather
// than marking it done and deleting it), and the live forward path logs without
// enqueuing a doomed retry (Retryable reports false for it).
var ErrClientRegistryUnavailable = errors.New("chatwoot: client registry not initialized")

// ResolvedConfig is the outcome of resolving a device (or inbox) to a Chatwoot
// destination. ConfigID is the chatwoot_device_configs row id, or 0 for the
// legacy/env config used when no per-device config rows exist.
type ResolvedConfig struct {
	ConfigID int64
	DeviceID string
	Client   *Client
	// SignMsg and SignDelimiter are the device's own signature settings, nil
	// when it inherits the global ones. Read them through Signature.
	SignMsg       *bool
	SignDelimiter *string
	// IgnoreJids is the device's own ignore list. Read it through IgnoredJIDs.
	IgnoreJids []string
}

// Signature reports whether agent replies from this device are prefixed with
// the agent's name, and the raw delimiter that follows it. Settings the device
// does not set come from CHATWOOT_SIGN_MSG and CHATWOOT_SIGN_DELIMITER.
func (rc *ResolvedConfig) Signature() (enabled bool, delimiter string) {
	enabled, delimiter = config.ChatwootSignMsg, config.ChatwootSignDelimiter
	if rc != nil && rc.SignMsg != nil {
		enabled = *rc.SignMsg
	}
	if rc != nil && rc.SignDelimiter != nil {
		delimiter = *rc.SignDelimiter
	}
	return enabled, delimiter
}

// LinkMatchesRoute checks both directions of a Chatwoot message link. An
// account number alone cannot distinguish servers. Only the env route may
// accept legacy links whose account has not been backfilled.
func LinkMatchesRoute(link *domainChatStorage.ChatwootMessageLink, configID int64, accountID int) bool {
	return link != nil && link.ChatwootConfigID == configID &&
		(configID != 0 || link.ChatwootAccountID == 0 || link.ChatwootAccountID == accountID)
}

type registryStore interface {
	GetChatwootDeviceConfigByIdentifier(identifier string) (*domainChatStorage.ChatwootDeviceConfig, error)
	GetChatwootDeviceConfigByInbox(accountID, inboxID int) (*domainChatStorage.ChatwootDeviceConfig, error)
	CountChatwootDeviceConfigs() (int, error)
}

// ClientRegistry resolves a per-device Chatwoot *Client (plus its scope) from
// the chatwoot_device_configs table, caching built clients. It replaces the
// process-global GetDefaultClient singleton.
//
// Resolution is fail-fast: once any per-device config row exists, an unmapped
// device resolves to nil (caller skips / errors) rather than silently falling
// back to the global env inbox — which would mis-deliver across accounts. The
// env config is only used as a single "legacy" config while the table is empty.
type ClientRegistry struct {
	mu         sync.Mutex
	cache      map[string]*ResolvedConfig
	repo       registryStore
	generation uint64
}

func NewClientRegistry(repo registryStore) *ClientRegistry {
	return &ClientRegistry{
		cache: make(map[string]*ResolvedConfig),
		repo:  repo,
	}
}

// Resolve maps a device identifier (user-facing device id OR WhatsApp JID) to a
// Chatwoot client. Returns (nil, nil) when the device has no usable config and
// the env fallback does not apply (fail-fast).
func (r *ClientRegistry) Resolve(identifier string) (*ResolvedConfig, error) {
	// The identifier is retained past this call (cache map key, ResolvedConfig
	// DeviceID). Callers on the fiber paths hand us c.Params()/body-derived
	// strings whose backing buffer fasthttp recycles after the request — without
	// a copy the cached key's bytes would silently mutate under the next request.
	identifier = strings.Clone(strings.TrimSpace(identifier))

	// Load outside the lock, then cache only if Invalidate has not run since
	// the load started. A result that lost that race is discarded and the
	// lookup is repeated so a disabled or replaced destination is not pinned.
	for attempt := 0; attempt < 2; attempt++ {
		r.mu.Lock()
		if rc, ok := r.cache[identifier]; ok {
			r.mu.Unlock()
			return rc, nil
		}
		gen := r.generation
		r.mu.Unlock()

		rc, err := r.ResolveFresh(identifier)
		if err != nil {
			return nil, err
		}
		if r.remember(identifier, gen, rc) {
			return rc, nil
		}
	}
	// Invalidation is still racing the load. Return the current row without
	// caching it; the next Resolve reads again.
	return r.ResolveFresh(identifier)
}

// ResolveFresh bypasses the client cache for webhook routing decisions.
// An agent-supplied override must not select a disabled destination.
func (r *ClientRegistry) ResolveFresh(identifier string) (*ResolvedConfig, error) {
	if r == nil || r.repo == nil {
		return nil, nil
	}

	cfg, err := r.repo.GetChatwootDeviceConfigByIdentifier(identifier)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		return resolveStoredConfig(cfg), nil
	}

	// No per-device row. Fall back to the env config ONLY while the table is
	// empty (pure legacy/single-device mode).
	count, err := r.repo.CountChatwootDeviceConfigs()
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return &ResolvedConfig{ConfigID: 0, DeviceID: identifier, Client: NewClient()}, nil
	}
	return nil, nil
}

// remember caches rc when gen is still current. A nil rc is not cached.
// It reports false when Invalidate bumped the generation during the load.
func (r *ClientRegistry) remember(identifier string, gen uint64, rc *ResolvedConfig) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.generation != gen {
		return false
	}
	if rc != nil {
		r.cache[identifier] = rc
	}
	return true
}

// ResolveByInbox maps a Chatwoot (account, inbox) to a device config. Used by
// the reverse path for agent-initiated conversations. Returns nil when there is
// no unambiguous match (the underlying repo returns nil on ambiguity).
func (r *ClientRegistry) ResolveByInbox(accountID, inboxID int) (*ResolvedConfig, error) {
	if r.repo == nil {
		return nil, nil
	}
	cfg, err := r.repo.GetChatwootDeviceConfigByInbox(accountID, inboxID)
	if err != nil {
		return nil, err
	}
	return resolveStoredConfig(cfg), nil
}

func resolveStoredConfig(cfg *domainChatStorage.ChatwootDeviceConfig) *ResolvedConfig {
	if cfg == nil || !cfg.Enabled {
		return nil
	}
	client := NewClientFromConfig(cfg.ChatwootURL, cfg.APIToken, cfg.AccountID, cfg.InboxID)
	if client == nil {
		return nil
	}
	return &ResolvedConfig{
		ConfigID:      cfg.ID,
		DeviceID:      cfg.DeviceID,
		Client:        client,
		SignMsg:       cfg.SignMsg,
		SignDelimiter: cfg.SignDelimiter,
		IgnoreJids:    cfg.IgnoreJids,
	}
}

// Invalidate drops every cached entry for a device so the next Resolve rebuilds
// the client with fresh credentials. Called after a config write/delete.
//
// Env-fallback entries (ConfigID 0) are always purged too: they were cached
// while the config table was empty, under whatever identifier the caller used
// (often a JID, with DeviceID set to that same identifier), so a device-id
// match can never find them. Leaving them would keep routing forwards to the
// env inbox after the first per-device config is written — exactly the
// mis-delivery the fail-fast contract exists to prevent.
func (r *ClientRegistry) Invalidate(deviceID string) {
	deviceID = strings.TrimSpace(deviceID)
	r.mu.Lock()
	defer r.mu.Unlock()
	// Bump even when the cache is empty so a load already in flight cannot
	// insert the client it read before this invalidation.
	r.generation++
	for key, rc := range r.cache {
		if key == deviceID || rc == nil || rc.DeviceID == deviceID || rc.ConfigID == 0 {
			delete(r.cache, key)
		}
	}
}

// Package-global registry, initialized at boot from the chat storage repo.
var (
	globalRegistry   *ClientRegistry
	globalRegistryMu sync.RWMutex
)

// InitClientRegistry installs the process-wide registry. Call once at startup.
func InitClientRegistry(repo registryStore) {
	globalRegistryMu.Lock()
	defer globalRegistryMu.Unlock()
	globalRegistry = NewClientRegistry(repo)
}

// GetClientRegistry returns the process-wide registry (nil before init).
func GetClientRegistry() *ClientRegistry {
	globalRegistryMu.RLock()
	defer globalRegistryMu.RUnlock()
	return globalRegistry
}
