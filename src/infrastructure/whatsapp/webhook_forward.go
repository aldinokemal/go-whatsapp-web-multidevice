package whatsapp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

var (
	chatwootForwardSlots = make(chan struct{}, 16)
	submitWebhookFn      = submitWebhook
	// getChatwootClientFn resolves the per-device Chatwoot destination for the
	// forward path. Returns (nil, nil) when the device simply has no usable config
	// (caller skips silently). Returns ErrClientRegistryUnavailable when the
	// registry has not been initialized yet — a distinct condition that must NOT
	// be mistaken for "no config", or a due retry would be marked done and a live
	// forward dropped without delivery. Overridable in tests.
	getChatwootClientFn = func(deviceID string) (*chatwoot.ResolvedConfig, error) {
		reg := chatwoot.GetClientRegistry()
		if reg == nil {
			return nil, chatwoot.ErrClientRegistryUnavailable
		}
		return reg.Resolve(deviceID)
	}
	// contactDisplayNameFn resolves the operator-saved address-book name for a
	// 1:1 JID from the WhatsApp contact store. It is a seam so tests can stub
	// the lookup without a real client/store.
	contactDisplayNameFn = lookupContactDisplayName
	// deviceIDForJIDFn resolves the device ID registered via POST /devices
	// (e.g. "org_2") for a connected WhatsApp JID.
	// It is a seam so tests can stub the device-manager lookup.
	deviceIDForJIDFn = deviceIDForJID
)

// mutexShardCount is the number of mutex shards for contact synchronization.
// Using a fixed array avoids memory growth from sync.Map while still providing
// reasonable concurrency (64 shards means max 64 concurrent contact operations).
const mutexShardCount = 64

// contactMutexShards provides sharded locks to prevent race conditions when creating Chatwoot contacts.
// This approach prevents memory leaks that would occur with a sync.Map that grows indefinitely.
var contactMutexShards [mutexShardCount]sync.Mutex

// getContactMutex returns a mutex for the given phone number to serialize contact operations.
// Uses FNV-1a hash to distribute phones across shards for balanced lock contention.
func getContactMutex(phone string) *sync.Mutex {
	h := fnv.New32a()
	h.Write([]byte(phone))
	return &contactMutexShards[h.Sum32()%mutexShardCount]
}

// forwardPayloadToConfiguredWebhooks attempts to deliver the provided payload to every configured webhook URL.
// It returns a policy lookup error or a delivery error when every attempted webhook fails.
func forwardPayloadToConfiguredWebhooks(ctx context.Context, payload map[string]any, eventName string) error {
	return forwardPayload(ctx, payload, eventName, webhookOptions{})
}

// OutgoingWebhook binds a send to the slot's policy without retaining its
// credentials. A nil policy allows only the sending slot's WebSocket event.
type OutgoingWebhook struct {
	policy *[sha256.Size]byte
}

func webhookPolicy(cfg *domainChatStorage.DeviceWebhookConfig) ([sha256.Size]byte, error) {
	data, err := json.Marshal(cfg)
	return sha256.Sum256(data), err
}

// PrepareOutgoingWebhook runs before SendMessage. An unverifiable policy
// suppresses HTTP delivery without affecting the send or socket subscribers.
func PrepareOutgoingWebhook(ctx context.Context, sender *DeviceInstance) *OutgoingWebhook {
	cfg, err := slotWebhookConfig(ctx, sender.GetChatStorage(), sender.ID(), true)
	if err != nil {
		logrus.Warn("Skipping outgoing webhook: could not read the sending slot's policy")
		return &OutgoingWebhook{}
	}
	policy, err := webhookPolicy(cfg)
	if err != nil {
		logrus.Warn("Skipping outgoing webhook: could not fingerprint the sending slot's policy")
		return &OutgoingWebhook{}
	}
	return &OutgoingWebhook{policy: &policy}
}

type webhookOptions struct {
	outgoing      *OutgoingWebhook
	skipChatwoot  bool
	skipWebSocket bool
}

// API sends already have their own Chatwoot mirror and must still match
// the policy captured before dispatch, even if a lookup needed a retry.
func forwardPayload(ctx context.Context, payload map[string]any, eventName string, opts webhookOptions) error {
	deviceJID, _ := payload["device_jid"].(string)
	// Capture the emitting identities once: logout or re-pairing may change them during backoff.
	device := webhookDeviceIdentity{payloadID: deviceJID}
	if pinned, ok := ctx.Value(pinnedWebhookDeviceKey{}).(webhookDeviceIdentity); ok {
		device.slotID, device.ad, device.bare = pinned.slotID, pinned.ad, pinned.bare
	} else if inst, ok := DeviceFromContext(ctx); ok && inst != nil {
		inst.mu.RLock()
		device.slotID, device.ad, device.bare, device.repo = inst.id, inst.adJID, inst.jid, inst.chatStorageRepo
		inst.mu.RUnlock()
	}
	// Finish enriching the shared map before Chatwoot or either webhook leg can read it.
	// The emitting slot is exact; the JID lookup cannot tell sibling slots on one number apart.
	if _, set := payload["device_id"]; !set && device.slotID != "" {
		payload["device_id"] = device.slotID
	}
	addWebhookDeviceID(payload)
	if !opts.skipWebSocket {
		publishWebSocketEvent(ctx, device.slotID, eventName, payload)
	}
	if opts.outgoing != nil && opts.outgoing.policy == nil {
		return nil
	}

	lookup := func(ctx context.Context, retry bool) (*domainChatStorage.DeviceWebhookConfig, error) {
		if opts.outgoing != nil && device.repo != nil {
			return slotWebhookConfig(ctx, device.repo, device.slotID, true)
		}
		return device.webhookConfig(ctx, retry)
	}
	webhookConfig, err := lookup(ctx, false)
	ambiguous := errors.Is(err, errAmbiguousWebhookDevice)

	// Chatwoot has its own policy. An exact emitting slot is enough to route it
	// even if the webhook registry lost the companion record.
	if !opts.skipChatwoot && config.ChatwootEnabled && (!ambiguous || device.slotID != "") && shouldForwardEventToChatwoot(eventName) && isEventWhitelistedForChatwoot(eventName) {
		// The parent already holds a webhook slot. Use a separate pool so
		// Chatwoot can finish after webhook delivery releases its context.
		startChatwootForward(ctx, func(forwardCtx context.Context) {
			forwardToChatwoot(forwardCtx, payload, eventName)
		}, func() {
			deviceID, linkRepo := chatwootLinkStorageFromContext(ctx)
			enqueueChatwootForwardRetry(linkRepo, deviceID, eventName, payload, errNoChatwootForwardSlot)
		})
	} else if turn, _ := ctx.Value(chatwootTurnContextKey{}).(*chatwootTurn); turn != nil {
		// A skipped event must not hold up the chat during webhook retries.
		turn.finish()
	}

	if ambiguous {
		logrus.Warnf("Skipping webhook %s: %v (device_jid=%s)", eventName, err, deviceJID)
		return nil
	}
	if err != nil {
		webhookConfig, err = retryWebhookConfig(ctx, err, func(ctx context.Context) (*domainChatStorage.DeviceWebhookConfig, error) {
			return lookup(ctx, true)
		})
		if err != nil {
			return err
		}
	}
	if opts.outgoing != nil {
		current, err := webhookPolicy(webhookConfig)
		if err != nil || current != *opts.outgoing.policy {
			return errors.New("outgoing webhook skipped because the sending slot's policy changed")
		}
	}
	return forwardPayloadWithWebhookConfig(ctx, payload, eventName, webhookConfig)
}

// retryWebhookConfig retries a failed policy read before attempting any HTTP delivery.
func retryWebhookConfig(ctx context.Context, readErr error, lookup func(context.Context) (*domainChatStorage.DeviceWebhookConfig, error)) (*domainChatStorage.DeviceWebhookConfig, error) {
	logrus.Warnf("Webhook policy lookup failed, retrying: %v", readErr)
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("webhook policy lookup: %w: %w", readErr, ctx.Err())
	case <-time.After(time.Second):
	}
	cfg, err := lookup(ctx)
	if err != nil {
		return nil, fmt.Errorf("webhook policy lookup after retry: %w", err)
	}
	return cfg, nil
}

func forwardPayloadWithWebhookConfig(ctx context.Context, payload map[string]any, eventName string, webhookConfig *domainChatStorage.DeviceWebhookConfig) error {
	jidAllowed := !shouldIgnoreWebhookJID(payload)
	webhookAllowed := jidAllowed && isEventWhitelistedForDevice(eventName, webhookConfig)

	webhookURLs := getWebhookURLsFromConfig(webhookConfig)
	if len(webhookURLs) == 0 {
		webhookURLs = config.WhatsappWebhook
	}

	// With WHATSAPP_WEBHOOK_DEVICE_MERGE_GLOBAL a per-device webhook is an addition
	// to the global targets instead of a replacement: the global URLs still get the
	// event, signed with the global secret and filtered by the global event
	// whitelist, while the device URL keeps its own secret and event filter.
	var globalURLs []string
	if config.WhatsappWebhookDeviceMergeGlobal && webhookConfig != nil && jidAllowed &&
		isEventWhitelistedForDevice(eventName, nil) {
		// Only dedup against the device URLs when the device leg is actually going to
		// deliver. A global URL that happens to equal the device URL is still a global
		// subscription: if the device's own event filter rejects this event, excluding
		// it here would drop the event entirely for a target the global config accepts.
		deviceURLs := webhookURLs
		if !webhookAllowed {
			deviceURLs = nil
		}
		globalURLs = globalWebhookURLsExcluding(deviceURLs)
	}
	globalAllowed := len(globalURLs) > 0

	if !webhookAllowed && !globalAllowed {
		logrus.Debugf("Skipping event %s for configured webhooks", eventName)
		return nil
	}

	// Both legs read the same payload and run concurrently so a slow device
	// receiver cannot delay the global URLs. Each has its own delivery budget.
	var (
		globalErr  error
		globalDone chan struct{}
	)
	if globalAllowed {
		globalDone = make(chan struct{})
		go func() {
			defer close(globalDone)
			globalErr = forwardToWebhooks(ctx, payload, eventName, globalURLs, nil)
		}()
	}

	var webhookErr error
	if webhookAllowed {
		webhookErr = forwardToWebhooks(ctx, payload, eventName, webhookURLs, webhookConfig)
	}

	if globalAllowed {
		<-globalDone
		// Same contract as forwardToWebhooks: only report failure when every
		// target that was attempted failed.
		switch {
		case !webhookAllowed:
			webhookErr = globalErr
		case webhookErr != nil && globalErr != nil:
			webhookErr = fmt.Errorf("%w; global: %v", webhookErr, globalErr)
		default:
			webhookErr = nil
		}
	}

	return webhookErr
}

// webhookStorageForTest is injectable for unit testing without a real DeviceManager.
var webhookStorageForTest func(deviceJID string) (*domainChatStorage.DeviceRecord, error)

func webhookDeviceRecordByJID(deviceJID string) (*domainChatStorage.DeviceRecord, error) {
	if deviceJID == "" {
		return nil, nil
	}
	if webhookStorageForTest != nil {
		return webhookStorageForTest(deviceJID)
	}
	dm := GetDeviceManager()
	if dm != nil && dm.storage != nil {
		return dm.storage.GetDeviceRecordByJID(deviceJID)
	}
	return nil, nil
}

// errAmbiguousWebhookDevice means the event's account JID is shared by more
// than one companion slot and the originating slot could not be selected.
var errAmbiguousWebhookDevice = errors.New("webhook device identity is ambiguous across companion slots")
var errMissingWebhookDevice = errors.New("original webhook device could not be resolved")

type pinnedWebhookDeviceKey struct{}

// pinWebhookDevice captures the emitting slot's identities now, for a delivery
// that runs later (for example queued behind a slow one). Logout or re-pairing
// may change the instance meanwhile; forwardPayloadToConfiguredWebhooks then
// still looks up the policy of the slot that received the event.
func pinWebhookDevice(ctx context.Context) context.Context {
	inst, ok := DeviceFromContext(ctx)
	if !ok || inst == nil {
		return ctx
	}
	inst.mu.RLock()
	identity := webhookDeviceIdentity{slotID: inst.id, ad: inst.adJID, bare: inst.jid}
	inst.mu.RUnlock()
	return context.WithValue(ctx, pinnedWebhookDeviceKey{}, identity)
}

type webhookDeviceIdentity struct {
	payloadID, slotID, ad, bare string
	repo                        domainChatStorage.IChatStorageRepository
}

// A registered slot owns its policy even while pairing or after logout.
// Only events without a registry record (e.g. the temporary startup client)
// need JID resolution, where a bare JID might identify a sibling.
func (device webhookDeviceIdentity) webhookConfig(ctx context.Context, retry bool) (*domainChatStorage.DeviceWebhookConfig, error) {
	if device.repo != nil && device.slotID != "" {
		cfg, err := slotWebhookConfig(ctx, device.repo, device.slotID, true)
		if err != errMissingWebhookDevice {
			return cfg, err
		}
	}
	ad := strings.TrimSpace(device.ad)
	if ad != "" && ad != device.payloadID {
		rec, err := webhookDeviceRecordByJID(ad)
		if err != nil || rec != nil {
			return webhookConfigFromRecord(rec), err
		}
		if device.bare != device.payloadID && siblingCompanionCount(device.bare) > 1 {
			return nil, errAmbiguousWebhookDevice
		}
	}
	if siblingCompanionCount(device.payloadID) > 1 {
		return nil, errAmbiguousWebhookDevice
	}
	record, err := webhookDeviceRecordByJID(device.payloadID)
	if err != nil {
		return nil, fmt.Errorf("failed to get device record: %w", err)
	}
	if record != nil && device.slotID != "" && record.DeviceID != device.slotID {
		return nil, errAmbiguousWebhookDevice
	}
	if retry && !device.matchesBareRecord(record) {
		return nil, errMissingWebhookDevice
	}
	return webhookConfigFromRecord(record), nil
}

func (device webhookDeviceIdentity) matchesBareRecord(record *domainChatStorage.DeviceRecord) bool {
	if record == nil {
		return false
	}
	if device.slotID != "" {
		return record.DeviceID == device.slotID
	}
	// With no slot to compare, never downgrade a captured companion ID to a bare JID.
	return device.ad == "" || device.ad == device.payloadID
}

// siblingCompanionCount reports how many registered slots share a bare account
// JID. Zero means the manager is absent or the id is not a shared account JID.
func siblingCompanionCount(bareJID string) int {
	bareJID = strings.TrimSpace(bareJID)
	if bareJID == "" || !strings.Contains(bareJID, "@") {
		return 0
	}
	dm := GetDeviceManager()
	if dm == nil {
		return 0
	}
	n := 0
	for _, inst := range dm.ListDevices() {
		if inst != nil && inst.JID() == bareJID {
			n++
		}
	}
	return n
}

func webhookConfigFromRecord(record *domainChatStorage.DeviceRecord) *domainChatStorage.DeviceWebhookConfig {
	if record == nil || len(getWebhookURLsFromConfig(&domainChatStorage.DeviceWebhookConfig{WebhookURL: record.WebhookURL})) == 0 {
		return nil
	}
	logrus.Debugf("Using device-specific webhook config for %s", record.DeviceID)
	return &domainChatStorage.DeviceWebhookConfig{
		WebhookURL:                record.WebhookURL,
		WebhookSecret:             record.WebhookSecret,
		WebhookEvents:             record.WebhookEvents,
		WebhookInsecureSkipVerify: record.WebhookInsecureSkipVerify,
		WebhookHeaders:            record.WebhookHeaders,
	}
}

// getWebhookURLsFromConfig extracts the device's webhook URLs. webhook_url
// holds one URL or a comma-separated list, like WHATSAPP_WEBHOOK.
func getWebhookURLsFromConfig(config *domainChatStorage.DeviceWebhookConfig) []string {
	if config == nil || config.WebhookURL == nil {
		return nil
	}
	var urls []string
	for _, url := range strings.Split(*config.WebhookURL, ",") {
		if url = strings.TrimSpace(url); url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls
}

// globalWebhookURLsExcluding returns the global WHATSAPP_WEBHOOK targets minus any
// URL already covered by the device-specific delivery, so a device whose webhook
// duplicates a global URL is not hit twice for the same event.
func globalWebhookURLsExcluding(deviceURLs []string) []string {
	if len(config.WhatsappWebhook) == 0 {
		return nil
	}
	urls := make([]string, 0, len(config.WhatsappWebhook))
	for _, url := range config.WhatsappWebhook {
		if slices.Contains(deviceURLs, url) {
			continue
		}
		urls = append(urls, url)
	}
	return urls
}

// isEventWhitelistedForDevice checks if an event is whitelisted for a specific device.
// Uses device-specific events if set, otherwise falls back to global config.
func isEventWhitelistedForDevice(eventName string, deviceConfig *domainChatStorage.DeviceWebhookConfig) bool {
	if deviceConfig != nil && deviceConfig.WebhookEvents != "" {
		for _, allowed := range strings.Split(deviceConfig.WebhookEvents, ",") {
			if strings.EqualFold(strings.TrimSpace(allowed), eventName) {
				return true
			}
		}
		return false
	}
	return len(config.WhatsappWebhookEvents) == 0 || isEventWhitelisted(eventName)
}

// shouldIgnoreWebhookJID reports whether an event should be skipped for WHATSAPP_WEBHOOK
// forwarding because its chat or sender JID matches WHATSAPP_WEBHOOK_IGNORE_JIDS (e.g. the
// "@g.us" wildcard to drop all group traffic). The JID fields live in the nested inner
// payload, so it descends one level. Both the resolved phone JIDs (chat_id/from) and the
// LID forms (chat_lid/from_lid) are matched: a LID-migrated event keeps the @lid JID in the
// *_lid fields while chat_id/from hold the resolved phone JID, so an "@lid" pattern (or an
// exact ...@lid) only matches via the *_lid fields. It is a no-op when the ignore list is
// empty, the inner payload is absent, or no JID matches — so events without a JID and the
// default (no list configured) keep forwarding unchanged. This only gates the generic
// webhook; the Chatwoot path keeps its own CHATWOOT_IGNORE_JIDS filter.
//
// group_jid is matched too: a group call.offer carries the group only there, with
// from holding the caller.
func shouldIgnoreWebhookJID(payload map[string]any) bool {
	ignore := config.WhatsappWebhookIgnoreJids
	if len(ignore) == 0 {
		return false
	}
	data, ok := payload["payload"].(map[string]any)
	if !ok {
		return false
	}
	for _, key := range webhookIgnoreJIDKeys {
		if jid, _ := data[key].(string); utils.MatchesIgnoredJID(jid, ignore) {
			return true
		}
	}
	return false
}

// addWebhookDeviceID sets device_id, the same device ID REST uses, from the
// payload's device_jid. It is a no-op when the JID maps to no device (before
// login, or a JID the device manager does not track) or when device_id is set.
func addWebhookDeviceID(payload map[string]any) {
	if payload == nil {
		return
	}
	if _, exists := payload["device_id"]; exists {
		return
	}
	jid, _ := payload["device_jid"].(string)
	if deviceID := deviceIDForJIDFn(jid); deviceID != "" {
		payload["device_id"] = deviceID
	}
}

// deviceIDForJID resolves the device ID registered via POST /devices for a
// connected WhatsApp JID, using the global device manager. Returns "" when no
// manager or matching instance is available.
func deviceIDForJID(jid string) string {
	if jid == "" {
		return ""
	}
	dm := GetDeviceManager()
	if dm == nil {
		return ""
	}
	if inst, ok := dm.getDeviceByJID(jid); ok && inst != nil {
		return inst.ID()
	}
	return ""
}

// forwardToWebhooks delivers the payload to each URL in the webhookURLs slice.
// URLs are delivered in parallel so a slow or failing receiver does not hold up
// the others, each on webhookDeliveryBudget detached from the event handler's
// deadline. It logs successes and failures, returning an error only if all
// deliveries fail. Partial failures are logged but do not cause a return error.
func forwardToWebhooks(ctx context.Context, payload map[string]any, eventName string, webhookURLs []string, webhookConfig *domainChatStorage.DeviceWebhookConfig) error {
	total := len(webhookURLs)
	logrus.Infof("Forwarding %s to %d configured webhook(s)", eventName, total)

	if total == 0 {
		return nil
	}

	deliveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webhookDeliveryBudget())
	defer cancel()

	errs := make([]error, total)
	var wg sync.WaitGroup
	for i, url := range webhookURLs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = submitWebhookFn(deliveryCtx, payload, url, webhookConfig)
		}()
	}
	wg.Wait()

	successes := 0
	for i, err := range errs {
		if err != nil {
			logrus.Warnf("Failed forwarding %s to webhook %d of %d", eventName, i+1, total)
			continue
		}
		successes++
	}

	if successes < total {
		logrus.Warnf("Webhook deliveries for %s succeeded: %d/%d", eventName, successes, total)
		// Return error only if ALL webhooks failed
		if successes == 0 {
			return fmt.Errorf("all %d webhook(s) failed for %s", total, eventName)
		}
	} else {
		logrus.Infof("%s forwarded to all webhook(s)", eventName)
	}

	return nil
}

// chatwootContactInfo holds extracted contact information for Chatwoot sync
type chatwootContactInfo struct {
	Identifier string
	Name       string
	IsGroup    bool
	FromName   string
	IsFromMe   bool
	// ChatJID is the full WhatsApp chat JID. It is used as the conversation's
	// contact_inbox source_id so Chatwoot's contact endpoints (read receipts)
	// can resolve the conversation, matching the value stored on message links.
	ChatJID string
}

type chatwootSyncResult struct {
	MessageID      int
	ConversationID int
	InboxID        int
}

// extractChatwootContactInfo extracts contact identifier and name from message payload.
// For groups, uses the group JID as identifier and tries to fetch group name.
// For private chats, uses the sender's phone number.
func extractChatwootContactInfo(ctx context.Context, data map[string]any) (*chatwootContactInfo, error) {
	from, _ := data["from"].(string)
	fromName, _ := data["from_name"].(string)
	chatID, _ := data["chat_id"].(string)
	isFromMe, _ := data["is_from_me"].(bool)

	logrus.Infof("Chatwoot: Processing message from %s (from_name: %s, chat_id: %s, is_from_me: %v)", from, fromName, chatID, isFromMe)

	if from == "" {
		return nil, fmt.Errorf("empty 'from' field")
	}

	// System JIDs (status broadcasts and the WhatsApp service account) carry
	// no useful conversation context for an agent inbox — relaying them would
	// create a "Status" contact and a flood of status-update messages in
	// Chatwoot for every contact who posts a status. We filter these out
	// here for both incoming and outgoing flows.
	if utils.IsSystemBroadcastJID(chatID) || utils.IsSystemBroadcastJID(from) {
		return nil, fmt.Errorf("skipping system/broadcast JID chat=%s from=%s", chatID, from)
	}

	// Channel (newsletter) feeds are broadcast-only: no conversation for an
	// agent, and the channel id is not a phone number — relaying one would
	// fail Chatwoot contact creation with a 422 e164 error.
	if utils.IsNewsletterJID(chatID) || utils.IsNewsletterJID(from) {
		return nil, fmt.Errorf("skipping newsletter JID chat=%s from=%s", chatID, from)
	}

	// Operator-configured ignore list (CHATWOOT_IGNORE_JIDS) on top of the
	// always-ignored system JIDs — supports exact JIDs and the "@g.us" /
	// "@s.whatsapp.net" / "@lid" address-space wildcards. Phone-normalized
	// chat_id/from are not enough: a resolved LID keeps its original id in
	// chat_lid/from_lid, and an exclusion written against that alias must
	// still match.
	if chatwootPayloadExcluded(data) {
		return nil, fmt.Errorf("skipping ignored JID chat=%s from=%s", chatID, from)
	}

	isGroup := utils.IsGroupJID(chatID)
	info := &chatwootContactInfo{
		IsGroup:  isGroup,
		FromName: fromName,
		ChatJID:  chatID,
	}

	if isGroup {
		info.Identifier = chatID
		info.Name = getGroupName(ctx, chatID)
		if info.Name == "" {
			info.Name = "Group: " + utils.ExtractPhoneFromJID(chatID)
		}
		logrus.Infof("Chatwoot: Detected group message, using group contact: %s", info.Name)
	} else if isFromMe {
		info.Identifier = chatwootIdentifierForJID(chatID)
		// The contact is the recipient (chatID). Prefer the operator's saved
		// address-book name so an operator-initiated chat isn't created with a
		// bare phone number; there is no useful pushname for our own messages.
		info.Name = contactDisplayNameFn(ctx, chatID)
		if info.Name == "" {
			info.Name = info.Identifier
		}
	} else {
		info.Identifier = chatwootIdentifierForJID(from)
		// Prefer the operator's saved address-book name (FullName), then the
		// sender's pushname from the event, then the bare phone/identifier.
		// Using only the pushname meant a number the operator had saved under a
		// real name still surfaced in Chatwoot as its phone number (issue #688).
		info.Name = contactDisplayNameFn(ctx, from)
		if info.Name == "" {
			info.Name = fromName
		}
		if info.Name == "" {
			info.Name = info.Identifier
		}
	}

	return info, nil
}

// chatwootIdentifierForJID returns the value to pass as the Chatwoot contact
// identifier for a 1:1 chat. For @lid (privacy-masked) JIDs the full JID is
// preserved so the Chatwoot client at client.go:FindContactByIdentifier
// takes its identifier-based branch (HasSuffix "@lid"); for ordinary
// @s.whatsapp.net JIDs the suffix is stripped so the client takes its
// phone-normalization branch. Without this distinction, an @lid sender
// whose LID->phone resolution fails earlier in the pipeline would arrive
// here as e.g. "1234abcde@lid", get its suffix stripped to "1234abcde",
// and then be misclassified as a phone number — creating a Chatwoot
// contact with a garbage phone_number that subsequent messages from the
// same @lid sender cannot find.
func chatwootIdentifierForJID(jid string) string {
	if strings.HasSuffix(jid, "@lid") {
		return jid
	}
	return utils.ExtractPhoneFromJID(jid)
}

// lookupContactDisplayName returns the operator-saved address-book name for a
// 1:1 WhatsApp JID from the local contact store, preferring the saved FullName
// over the contact's self-set pushname and business name (the same priority and
// source used by the /user/my/contacts endpoint). It returns "" when no client
// is available or the contact is unknown, letting callers fall back to the live
// event pushname / phone number.
func lookupContactDisplayName(ctx context.Context, jid string) string {
	contacts := sessionContacts(ctx, ClientFromContext(ctx))
	if contacts == nil {
		return ""
	}
	parsed, err := types.ParseJID(jid)
	if err != nil || parsed.IsEmpty() {
		return ""
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	contact, err := contacts.GetContact(lookupCtx, parsed)
	if err != nil || !contact.Found {
		return ""
	}
	switch {
	case contact.FullName != "":
		return contact.FullName
	case contact.PushName != "":
		return contact.PushName
	case contact.BusinessName != "":
		return contact.BusinessName
	default:
		return ""
	}
}

// extractMediaPath returns the stored path for a media field in the
// webhook payload, handling both shapes that buildAutoDownloadPayload can
// emit: a bare string (no caption) or a map with a "path" key (when a
// caption rode along). Returns "" when neither shape applies — including
// when WhatsappAutoDownloadMedia is disabled and the field carries only
// {"url", ...} (Chatwoot can't render a remote URL as an attachment, so
// we skip rather than POST a URL it can't fetch).
func extractMediaPath(mediaData any) string {
	switch v := mediaData.(type) {
	case string:
		return v
	case map[string]any:
		if path, ok := v["path"].(string); ok {
			return path
		}
	}
	return ""
}

// buildChatwootMessageContent extracts message body and attachments from the payload.
// For group messages, prepends the sender name to the content.
func buildChatwootMessageContent(data map[string]any, isGroup bool, fromName string) (content string, attachments []string) {
	// Group sender attribution: label inbound participant messages so agents can
	// tell who spoke. Skip our own outgoing messages (the label would be the
	// operator's own pushname) and fall back to the participant's phone when no
	// pushname is available, matching the reaction path.
	fromMe := chatwootMessageTypeFromPayload(data) == "outgoing"
	senderLabel := fromName
	if senderLabel == "" {
		if from, ok := data["from"].(string); ok {
			senderLabel = utils.ExtractPhoneFromJID(from)
		}
	}
	prefixGroupSender := isGroup && !fromMe && senderLabel != ""

	// A poll creation or edit is rendered with its options: the webhook body
	// ("Poll: <question>") leaves them out, so the agent could not see the
	// choices. An edit that failed to decrypt lists the stored, pre-edit
	// options, so it keeps its body below like votes and added options.
	if poll := chatwootPollFromPayload(data); poll != nil &&
		(poll.Type == "creation" || (poll.Type == "edit" && poll.ResolutionStatus == "")) {
		content = formatChatwootPoll(poll)
	} else if interactive, ok := data["interactive"].(string); ok && interactive != "" {
		// Interactive messages carry the same summary as body, but it has always
		// been forwarded without the markdown pass below.
		content = interactive
	} else if body, ok := data["body"].(string); ok && body != "" {
		// Translate WhatsApp formatting (*bold*, _italic_, ~strike~) into the
		// GitHub-flavored markdown Chatwoot renders so emphasis survives the hop.
		content = utils.WhatsAppToChatwootMarkdown(body)
	}

	if content == "" {
		content = extractStructuredMessageContent(data)
	}

	// For group messages, prepend sender name to content
	if prefixGroupSender && content != "" {
		content = senderLabel + ": " + content
	}

	// Extract media attachments. The producer side (buildAutoDownloadPayload
	// in event_message.go) emits a string path when the media has no caption
	// and a {"path", "caption"} map when it does — the latter case applies
	// to image, video, and document fields, where WhatsApp lets the user
	// attach a body alongside the media. Without the map branch, captioned
	// images/videos/documents land in Chatwoot as a text caption with NO
	// attached file, since the string assertion silently fails. audio and
	// sticker are always plain strings, so the original branch covers them.
	mediaFields := []string{"image", "audio", "video", "document", "sticker", "video_note"}
	for _, field := range mediaFields {
		mediaData, ok := data[field]
		if !ok || mediaData == nil {
			continue
		}
		path := extractMediaPath(mediaData)
		if path == "" {
			continue
		}
		attachments = append(attachments, path)
		// The path embeds the sender's filename or caption; keep it out of logs.
		logrus.Infof("Chatwoot: Found %s attachment", field)
	}

	// interactive_media carries zero or more paths collected from an
	// InteractiveMessage's header and, for carousels, every card's header
	// (see collectInteractiveMedia in event_message.go) — a plain []string
	// rather than one of the singular mediaFields above, since a carousel
	// can have media on more than one card and reusing e.g. "image" would
	// have each extraction overwrite the last. []any covers the shape after
	// a JSON round-trip on the Chatwoot forward retry path.
	switch paths := data["interactive_media"].(type) {
	case []string:
		for _, path := range paths {
			if path != "" {
				attachments = append(attachments, path)
				logrus.Info("Chatwoot: Found interactive media attachment")
			}
		}
	case []any:
		for _, v := range paths {
			if path, ok := v.(string); ok && path != "" {
				attachments = append(attachments, path)
				logrus.Info("Chatwoot: Found interactive media attachment")
			}
		}
	}

	// Handle empty content
	if content == "" && len(attachments) == 0 {
		content = "(Unsupported message type)"
		logrus.Info("Chatwoot: Message content is empty/unsupported, using placeholder")
	}

	// For group messages with attachments but no text, still prepend sender name
	if prefixGroupSender && content == "" && len(attachments) > 0 {
		content = senderLabel + ": (media)"
	}

	return content, attachments
}

func shouldForwardEventToChatwoot(eventName string) bool {
	switch eventName {
	case EventTypeMessage, EventTypeMessageReaction:
		return true
	case EventTypeMessageAck:
		return config.ChatwootMessageRead
	case EventTypeMessageEdited:
		return config.ChatwootForwardEdits
	case EventTypeMessageRevoked, EventTypeMessageDeleted:
		// Either feature needs the event: ChatwootForwardDeletes posts a
		// tombstone note, ChatwootMessageDelete hard-deletes the linked Chatwoot
		// message. They are independent and gated separately downstream.
		return config.ChatwootForwardDeletes || config.ChatwootMessageDelete
	default:
		return false
	}
}

// isEventWhitelistedForChatwoot uses CHATWOOT_EVENTS when set, so a webhook
// limited to other events does not starve Chatwoot; otherwise it follows
// WHATSAPP_WEBHOOK_EVENTS.
func isEventWhitelistedForChatwoot(eventName string) bool {
	events := config.ChatwootEvents
	if len(events) == 0 {
		events = config.WhatsappWebhookEvents
	}
	if len(events) == 0 {
		return true
	}
	if eventInList(events, eventName) {
		return true
	}
	// Derived message sub-events (reactions, edits, deletes) ride along when the
	// base "message" event is whitelisted, so operators don't have to enumerate
	// every sub-event to get them mirrored to Chatwoot.
	switch eventName {
	case EventTypeMessageReaction, EventTypeMessageAck, EventTypeMessageEdited, EventTypeMessageRevoked, EventTypeMessageDeleted:
		return eventInList(events, "message")
	}
	return false
}

// ChatwootReceivesMessages reports whether the event filter lets WhatsApp
// messages through to Chatwoot.
func ChatwootReceivesMessages() bool {
	return isEventWhitelistedForChatwoot(EventTypeMessage)
}

// buildReactionChatwootContent renders the note posted for a reaction event.
// It never mentions the WhatsApp message id: whenever reacted_message_id is
// present, syncPayloadToChatwoot already threads this note onto the
// reacted-to message via ContentAttributes.in_reply_to_external_id, so
// Chatwoot nests it under that message's bubble - repeating the raw id in
// the text would just be noise. When reacted_message_id is absent the note
// is posted standalone, un-threaded, but still readable.
func buildReactionChatwootContent(data map[string]any, fromName string) string {
	reaction, _ := data["reaction"].(string)

	actor := "Someone"
	if fromName != "" {
		actor = fromName
	} else if from, ok := data["from"].(string); ok && from != "" {
		actor = utils.ExtractPhoneFromJID(from)
	}

	if reaction == "" {
		if removed, _ := data["removed_reaction"].(string); removed != "" {
			return fmt.Sprintf("%s removed %s", actor, removed)
		}
		return fmt.Sprintf("%s removed a reaction", actor)
	}
	return fmt.Sprintf("%s reacted %s", actor, reaction)
}

const quotedExcerptMaxRunes = 80

// oneLineExcerpt collapses whitespace/newlines into single spaces and truncates
// to maxRunes (appending an ellipsis), so quoted excerpts stay on one line.
func oneLineExcerpt(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > maxRunes {
		s = string(runes[:maxRunes]) + "…"
	}
	return s
}

// chatwootReplyTarget threads a WhatsApp reply or reaction onto the message it
// references. in_reply_to_external_id (WAID:<id>) is always set and resolves
// only for messages that carry that source_id, i.e. messages mirrored from
// WhatsApp. Agent replies sent from Chatwoot have none, so the stored link is
// kept to set the native in_reply_to once the target conversation is known
// (see apply).
type chatwootReplyTarget struct {
	link    *domainChatStorage.ChatwootMessageLink // nil when no usable link
	excerpt string                                 // "> ..." quote; empty for reactions
}

// resolveChatwootReplyTarget looks up the link for repliedToID. A link is used
// only when it was written for the current Chatwoot destination
// (chatwootLinkMatchesClient): Chatwoot message ids repeat across servers and
// accounts. quotedBody, when set, becomes the inline excerpt shown if the link
// cannot be used.
func resolveChatwootReplyTarget(cw *chatwoot.Client, configID int64, deviceID string, linkRepo domainChatStorage.IChatStorageRepository, repliedToID, quotedBody string) *chatwootReplyTarget {
	target := &chatwootReplyTarget{}
	if strings.TrimSpace(quotedBody) != "" {
		target.excerpt = "> " + oneLineExcerpt(quotedBody, quotedExcerptMaxRunes)
	}
	if linkRepo == nil || deviceID == "" {
		return target
	}
	link, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, repliedToID)
	if err != nil {
		logrus.Warnf("Chatwoot: Failed to resolve quoted message link for %s: %v", repliedToID, err)
		return target
	}
	if link != nil && link.ChatwootMessageID != 0 && chatwootLinkMatchesClient(link, cw, configID) {
		target.link = link
	}
	return target
}

// apply sets the native in_reply_to when the linked message is in
// conversationID: Chatwoot rejects a reference to another conversation, which
// happens when a returning contact gets a new conversation
// (CHATWOOT_REOPEN_CONVERSATION=false). Otherwise the excerpt, if any, is
// prepended to content. opts.ContentAttributes must already be set.
func (r *chatwootReplyTarget) apply(conversationID int, content string, opts *chatwoot.MessageOptions) string {
	if r == nil {
		return content
	}
	if r.link != nil && r.link.ChatwootConversationID == conversationID {
		// The next delivery attempt may need to apply the original attributes
		// to a different conversation.
		opts.ContentAttributes = maps.Clone(opts.ContentAttributes)
		opts.ContentAttributes["in_reply_to"] = r.link.ChatwootMessageID
		return content
	}
	if r.excerpt == "" {
		return content
	}
	if content == "" {
		return r.excerpt
	}
	return r.excerpt + "\n\n" + content
}

func chatwootMessageTypeFromPayload(data map[string]any) string {
	if isFromMe, ok := data["is_from_me"].(bool); ok && isFromMe {
		return "outgoing"
	}
	return "incoming"
}

// chatwootPollFromPayload reads data["poll"] in both shapes it reaches the
// forwarder in: *webhookPollPayload live, a JSON map after the retry queue.
func chatwootPollFromPayload(data map[string]any) *webhookPollPayload {
	switch v := data["poll"].(type) {
	case *webhookPollPayload:
		return v
	case map[string]any:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var poll webhookPollPayload
		if json.Unmarshal(raw, &poll) != nil {
			return nil
		}
		return &poll
	}
	return nil
}

// formatChatwootPoll renders a poll creation or edit for Chatwoot. Question and
// options go through WhatsAppToChatwootMarkdown one by one, like a message body,
// so WhatsApp emphasis survives without pairing markers across lines.
func formatChatwootPoll(poll *webhookPollPayload) string {
	var sb strings.Builder
	sb.WriteString("📊 Poll")
	if poll.Type == "edit" {
		sb.WriteString(" edited")
	}
	if poll.Question != "" {
		sb.WriteString(": ")
		sb.WriteString(utils.WhatsAppToChatwootMarkdown(poll.Question))
	}
	for _, opt := range poll.Options {
		if opt.Name != "" {
			sb.WriteString("\n• ")
			sb.WriteString(utils.WhatsAppToChatwootMarkdown(opt.Name))
		}
	}
	return sb.String()
}

func extractStructuredMessageContent(data map[string]any) string {
	if contact, ok := data["contact"]; ok && contact != nil {
		if name, phone, ok := extractContactDetails(contact); ok {
			return utils.FormatContactSummary(name, phone, false)
		}
		return "Contact shared"
	}

	if contactsArray, ok := data["contacts_array"]; ok && contactsArray != nil {
		switch contacts := contactsArray.(type) {
		case []webhookContactPayload:
			return structuredContactsArraySummary(contacts)
		case []*webhookContactPayload:
			normalized := make([]webhookContactPayload, 0, len(contacts))
			for _, contact := range contacts {
				if contact != nil {
					normalized = append(normalized, *contact)
				}
			}
			return structuredContactsArraySummary(normalized)
		case []any:
			if len(contacts) == 0 {
				return "Contacts shared"
			}
			if name, phone, ok := extractContactDetails(contacts[0]); ok {
				return utils.FormatContactSummary(name, phone, true)
			}
			return "Contacts shared"
		default:
			return "Contacts shared"
		}
	}

	if location := data["location"]; location != nil {
		return chatwootLocation(location, false)
	}
	if live := data["live_location"]; live != nil {
		return chatwootLocation(live, true)
	}
	if list := data["list"]; list != nil {
		fields, _ := list.(map[string]any)
		if title, _ := fields["title"].(string); title != "" {
			return "List: " + title
		}
		return "List message"
	}
	if order := data["order"]; order != nil {
		fields, _ := order.(map[string]any)
		title, _ := fields["title"].(string)
		if title == "" {
			title, _ = fields["orderTitle"].(string) // Queued before v10.
		}
		if title != "" {
			return "Order: " + title
		}
		return "Order message"
	}
	return ""
}

func chatwootLocation(location any, live bool) string {
	fields, _ := location.(map[string]any)
	lat, hasLat := fields["latitude"].(float64)
	lon, hasLon := fields["longitude"].(float64)
	if !hasLat && !hasLon { // Queued before v10.
		lat, hasLat = fields["degreesLatitude"].(float64)
		lon, hasLon = fields["degreesLongitude"].(float64)
	}
	if !hasLat || !hasLon {
		if live {
			return "Live location shared"
		}
		return "Location shared"
	}
	if live {
		return fmt.Sprintf("Live Location: %.6f, %.6f", lat, lon)
	}
	if name, _ := fields["name"].(string); name != "" {
		return fmt.Sprintf("Location: %s (%.6f, %.6f)", name, lat, lon)
	}
	return fmt.Sprintf("Location: %.6f, %.6f", lat, lon)
}

func extractContactDetails(contact any) (name string, phone string, ok bool) {
	switch c := contact.(type) {
	case webhookContactPayload:
		return c.DisplayName, c.PhoneNumber, true
	case *webhookContactPayload:
		if c == nil {
			return "", "", false
		}
		return c.DisplayName, c.PhoneNumber, true
	case map[string]any:
		if v, ok := c["displayName"].(string); ok {
			name = v
		} else if v, ok := c["display_name"].(string); ok {
			name = v
		}
		if v, ok := c["phone_number"].(string); ok {
			phone = v
		}
		if phone == "" {
			if v, ok := c["vcard"].(string); ok {
				phone = utils.ExtractPhoneFromVCard(v)
			}
		}
		return name, phone, name != "" || phone != ""
	case interface {
		GetDisplayName() string
		GetVcard() string
	}:
		name = c.GetDisplayName()
		phone = utils.ExtractPhoneFromVCard(c.GetVcard())
		return name, phone, true
	default:
		return "", "", false
	}
}

func structuredContactsArraySummary(contacts []webhookContactPayload) string {
	if len(contacts) == 0 {
		return "Contacts shared"
	}
	first := contacts[0]
	return utils.FormatContactSummary(first.DisplayName, first.PhoneNumber, true)
}

func deliveredChatwootReplyLink(resolved *chatwoot.ResolvedConfig, deviceID, chatJID string, repo domainChatStorage.IChatStorageRepository, reply *chatwootReplyTarget) (*domainChatStorage.ChatwootMessageLink, error) {
	cw := resolved.Client
	if reply != nil {
		link := reply.link
		if link != nil && link.DeviceID == deviceID && link.WhatsAppChatJID == chatJID &&
			link.ChatwootConfigID == resolved.ConfigID && link.ChatwootAccountID == cw.AccountID && link.ChatwootInboxID == cw.InboxID &&
			link.Direction == "outgoing" && link.ChatwootMessageID > 0 && link.ChatwootConversationID > 0 && !strings.HasPrefix(link.SourceID, "WAID:") {
			return link, nil
		}
	}
	return latestDeliveredChatwootReply(repo, deviceID, chatJID, resolved.ConfigID, cw.AccountID, cw.InboxID)
}

func findChatwootConversation(resolved *chatwoot.ResolvedConfig, info *chatwootContactInfo, deviceID string, linkRepo domainChatStorage.IChatStorageRepository, reply *chatwootReplyTarget) (conversationID int, fromLink bool, err error) {
	// Lock per-identifier mutex to prevent duplicate contact/conversation creation
	mu := getContactMutex(info.Identifier)
	mu.Lock()
	defer mu.Unlock()

	cw := resolved.Client
	contact, err := cw.FindContactByIdentifier(info.Identifier, info.IsGroup)
	if err != nil {
		return 0, false, fmt.Errorf("failed to find/create contact for %s: %w", info.Identifier, err)
	}
	if contact == nil && linkRepo != nil && deviceID != "" && !info.IsFromMe && !info.IsGroup &&
		strings.HasSuffix(info.ChatJID, "@"+types.DefaultUserServer) && !strings.HasSuffix(info.Identifier, "@"+types.HiddenUserServer) {
		link, err := deliveredChatwootReplyLink(resolved, deviceID, info.ChatJID, linkRepo, reply)
		if err != nil {
			return 0, false, fmt.Errorf("failed to look up delivered Chatwoot reply: %w", err)
		}
		if link != nil {
			contact, err = cw.ContactForConversation(link.ChatwootConversationID)
			if err != nil {
				return 0, false, fmt.Errorf("failed to resolve linked Chatwoot contact: %w", err)
			}
			fromLink = contact != nil
		}
	}
	contact, err = cw.ReuseOrCreateContact(info.Name, info.Identifier, info.IsGroup, contact)
	if err != nil {
		return 0, false, fmt.Errorf("failed to find/create contact for %s: %w", info.Identifier, err)
	}
	logrus.Infof("Chatwoot: Contact ID: %d", contact.ID)

	conversation, err := cw.FindOrCreateConversation(contact.ID, info.ChatJID)
	if err != nil {
		return 0, fromLink, fmt.Errorf("failed to find/create conversation for contact %d: %w", contact.ID, err)
	}
	return conversation.ID, fromLink, nil
}

// syncMessageToChatwoot creates or finds contact/conversation and sends the message.
func syncMessageToChatwoot(resolved *chatwoot.ResolvedConfig, info *chatwootContactInfo, content string, attachments []chatwoot.MessageAttachment, opts chatwoot.MessageOptions, reply *chatwootReplyTarget, deviceID string, linkRepo domainChatStorage.IChatStorageRepository) (*chatwootSyncResult, error) {
	cw := resolved.Client

	messageType := "incoming"
	if info.IsFromMe {
		messageType = "outgoing"
	}
	post := func(conversationID int) (int, error) {
		logrus.Infof("Chatwoot: Conversation ID: %d", conversationID)
		attemptOpts := opts
		body := reply.apply(conversationID, content, &attemptOpts)
		logrus.Infof("Chatwoot: Creating message (Length: %d, Attachments: %d)", len(body), len(attachments))
		return cw.CreateMessage(conversationID, body, messageType, attachments, attemptOpts)
	}
	conversationID, fromLink, err := findChatwootConversation(resolved, info, deviceID, linkRepo, reply)
	var msgID int
	if err == nil {
		msgID, err = post(conversationID)
	}
	var statusErr *chatwoot.HTTPStatusError
	if fromLink && errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
		// Resolve normally once after a stale selection or post. Looking up
		// the same delivered link again can select the missing route.
		conversationID, _, err = findChatwootConversation(resolved, info, deviceID, nil, nil)
		if err == nil {
			msgID, err = post(conversationID)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to forward message: %w", err)
	}
	chatwoot.MarkMessageAsSent(resolved.ConfigID, cw.AccountID, msgID)

	logrus.Infof("Chatwoot: Message synced successfully for %s", info.Identifier)
	return &chatwootSyncResult{
		MessageID:      msgID,
		ConversationID: conversationID,
		InboxID:        cw.InboxID,
	}, nil
}

func chatwootLinkStorageFromContext(ctx context.Context) (string, domainChatStorage.IChatStorageRepository) {
	instance, ok := DeviceFromContext(ctx)
	if !ok || instance == nil {
		return "", nil
	}

	deviceID := instance.JID()
	if deviceID == "" {
		if client := instance.GetClient(); client != nil && client.Store != nil && client.Store.ID != nil {
			deviceID = client.Store.ID.ToNonAD().String()
		}
	}
	if deviceID == "" {
		deviceID = instance.ID()
	}
	return deviceID, instance.GetChatStorage()
}

func buildChatwootForwardMessageLink(deviceID string, configID int64, accountID int, data map[string]any, opts chatwoot.MessageOptions, result *chatwootSyncResult) *domainChatStorage.ChatwootMessageLink {
	if result == nil || deviceID == "" || result.MessageID == 0 {
		return nil
	}
	waMessageID, _ := data["id"].(string)
	if waMessageID == "" {
		return nil
	}
	chatJID, _ := data["chat_id"].(string)

	return &domainChatStorage.ChatwootMessageLink{
		DeviceID:                     deviceID,
		WhatsAppMessageID:            waMessageID,
		WhatsAppChatJID:              chatJID,
		ChatwootMessageID:            result.MessageID,
		ChatwootConversationID:       result.ConversationID,
		ChatwootInboxID:              result.InboxID,
		ChatwootContactInboxSourceID: chatJID,
		SourceID:                     opts.SourceID,
		Direction:                    chatwootMessageTypeFromPayload(data),
		IsRead:                       false,
		ChatwootConfigID:             configID,
		ChatwootAccountID:            accountID,
	}
}

func extractReceiptMessageIDs(data map[string]any) []string {
	rawIDs, ok := data["ids"]
	if !ok {
		return nil
	}

	switch ids := rawIDs.(type) {
	case []string:
		return ids
	case []any:
		result := make([]string, 0, len(ids))
		for _, raw := range ids {
			if id, ok := raw.(string); ok && id != "" {
				result = append(result, id)
			}
		}
		return result
	case string:
		if ids == "" {
			return nil
		}
		return []string{ids}
	default:
		return nil
	}
}

func deleteTargetMessageID(eventName string, data map[string]any) string {
	switch eventName {
	case EventTypeMessageRevoked:
		if id, _ := data["revoked_message_id"].(string); id != "" {
			return id
		}
	case EventTypeMessageDeleted:
		if id, _ := data["deleted_message_id"].(string); id != "" {
			return id
		}
		if id, _ := data["id"].(string); id != "" {
			return id
		}
	}
	return ""
}

// payloadIdentityKeys are the original and normalized JIDs a webhook event can
// carry. An exclusion configured against a LID must still match after that LID
// is resolved to a phone JID and stored beside it. The first two are the
// addresses the event is delivered under; the rest are aliases.
var payloadIdentityKeys = []string{"chat_id", "from", "chat_lid", "from_lid", "sender_alt", "recipient_alt"}

// webhookIgnoreJIDKeys are the fields WHATSAPP_WEBHOOK_IGNORE_JIDS is matched
// against. group_jid stays out of payloadIdentityKeys so CHATWOOT_IGNORE_JIDS
// keeps its current semantics.
var webhookIgnoreJIDKeys = append(slices.Clone(payloadIdentityKeys), "group_jid")

// addChatwootIdentityAliases copies original LID chats and alt JIDs onto a
// webhook payload. chat_id/from may already be the phone; exclusion still has
// to see 111@lid when that is only the original chat or an alt address.
func addChatwootIdentityAliases(payload map[string]any, chat, sender, senderAlt, recipientAlt types.JID) {
	if payload == nil {
		return
	}
	setLID := func(key string, jid types.JID) {
		if jid.IsEmpty() || jid.Server != types.HiddenUserServer {
			return
		}
		if _, exists := payload[key]; exists {
			return
		}
		payload[key] = jid.ToNonAD().String()
	}
	setLID("chat_lid", chat)
	setLID("from_lid", sender)
	if !senderAlt.IsEmpty() {
		payload["sender_alt"] = senderAlt.ToNonAD().String()
		setLID("from_lid", senderAlt)
	}
	if !recipientAlt.IsEmpty() {
		payload["recipient_alt"] = recipientAlt.ToNonAD().String()
		// In a 1:1 chat the recipient alt is the chat's other address.
		setLID("chat_lid", recipientAlt)
	}
}

func chatwootPayloadExcluded(data map[string]any) bool {
	if len(config.ChatwootIgnoreJids) == 0 || data == nil {
		return false
	}
	for i, key := range payloadIdentityKeys {
		jid, _ := data[key].(string)
		// Wildcards such as "@lid" apply to chat_id and from, as before the
		// aliases were added; an alias matches exact entries only.
		if i < 2 && utils.MatchesIgnoredJID(jid, config.ChatwootIgnoreJids) ||
			i >= 2 && utils.MatchesIgnoredAliasJID(jid, config.ChatwootIgnoreJids) {
			return true
		}
	}
	return false
}

func chatwootJIDExcluded(jid string) bool {
	return utils.MatchesIgnoredJID(jid, config.ChatwootIgnoreJids)
}

// IsGroupAdmin reports whether any of one user's addresses (LID or phone) is
// currently an admin of group, asking WhatsApp as client. A failed lookup is
// not an admin.
func IsGroupAdmin(ctx context.Context, client *whatsmeow.Client, group types.JID, user ...types.JID) bool {
	if client == nil {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	info, err := fetchGroupInfoFn(lookupCtx, client, group)
	if err != nil || info == nil {
		logrus.Warnf("Could not load admins of group %s: %v", group, err)
		return false
	}
	for _, p := range info.Participants {
		if !p.IsAdmin && !p.IsSuperAdmin {
			continue
		}
		for _, u := range user {
			u = u.ToNonAD()
			if !u.IsEmpty() && (u == p.JID.ToNonAD() || u == p.LID.ToNonAD() || u == p.PhoneNumber.ToNonAD()) {
				return true
			}
		}
	}
	return false
}

type revokeAuthRecord struct {
	authorized bool
	expires    time.Time
}

// authNotesSweptAt is when expired decisions were last swept, in Unix nanoseconds.
var authNotesSweptAt atomic.Int64

// sweepAuthNotes drops expired decisions at most every five minutes. A read
// removes only the expired entry it looks up.
func sweepAuthNotes() {
	now := time.Now()
	last := authNotesSweptAt.Load()
	if now.UnixNano()-last < int64(5*time.Minute) || !authNotesSweptAt.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	dropAuthNotes(func(_ string, rec revokeAuthRecord) bool { return now.After(rec.expires) })
}

// ForgetMessageAuthorizationsForTest drops every decision noted for deviceID,
// so tests in other packages can clean up the decisions StoreMessageEvent records.
func ForgetMessageAuthorizationsForTest(deviceID string) {
	dropAuthNotes(func(key string, _ revokeAuthRecord) bool { return strings.HasPrefix(key, deviceID+"\n") })
}

func dropAuthNotes(drop func(key string, rec revokeAuthRecord) bool) {
	for _, notes := range []*sync.Map{&revokeAuthNotes, &messageEventAuthNotes} {
		notes.Range(func(key, value any) bool {
			k, _ := key.(string)
			if rec, _ := value.(revokeAuthRecord); drop(k, rec) {
				notes.CompareAndDelete(key, value)
			}
			return true
		})
	}
}

var revokeAuthNotes sync.Map

func revokeAuthKey(deviceID, chatJID, messageID string) string {
	return deviceID + "\n" + chatJID + "\n" + messageID
}

// NoteMessageRevokeAuthorization remembers whether a revoke was authorized
// against the stored author. Chatwoot forwarding runs after that row is
// deleted and would otherwise be unable to tell a real revoke from a forged one.
// A later missing-row or unauthorized attempt must not clear an authorization
// already recorded for this message: the forwarder may not have read it yet.
// Only Chatwoot forwarding reads it, so nothing is kept while Chatwoot is off.
func NoteMessageRevokeAuthorization(deviceID, chatJID, messageID string, authorized bool) {
	messageID = strings.TrimSpace(messageID)
	if !config.ChatwootEnabled || strings.TrimSpace(deviceID) == "" || messageID == "" {
		return
	}
	if !authorized {
		if prev, ok := MessageRevokeAuthorized(deviceID, chatJID, messageID); ok && prev {
			return
		}
	}
	sweepAuthNotes()
	revokeAuthNotes.Store(revokeAuthKey(deviceID, chatJID, messageID), revokeAuthRecord{
		authorized: authorized,
		expires:    time.Now().Add(24 * time.Hour),
	})
}

var messageEventAuthNotes sync.Map

func messageEventAuthKey(deviceID, eventID string) string {
	return deviceID + "\n" + eventID
}

// NoteMessageEventAuthorization records whether this protocol event was applied.
// Chatwoot forwarding is asynchronous and keys off the event id in the payload,
// so an unauthorized edit or revoke can be skipped without erasing an earlier
// authorization of the same target message.
func NoteMessageEventAuthorization(deviceID, eventID string, authorized bool) {
	eventID = strings.TrimSpace(eventID)
	if !config.ChatwootEnabled || strings.TrimSpace(deviceID) == "" || eventID == "" {
		return
	}
	sweepAuthNotes()
	messageEventAuthNotes.Store(messageEventAuthKey(deviceID, eventID), revokeAuthRecord{
		authorized: authorized,
		expires:    time.Now().Add(24 * time.Hour),
	})
}

// MessageEventAuthorized reports the decision recorded for one protocol event.
func MessageEventAuthorized(deviceID, eventID string) (authorized bool, ok bool) {
	key := messageEventAuthKey(deviceID, strings.TrimSpace(eventID))
	v, found := messageEventAuthNotes.Load(key)
	if !found {
		return false, false
	}
	rec, _ := v.(revokeAuthRecord)
	if time.Now().After(rec.expires) {
		messageEventAuthNotes.Delete(key)
		return false, false
	}
	return rec.authorized, true
}

// chatwootEventDenied reports whether an edit or revoke must not reach
// Chatwoot. Without a recorded decision (storage failed or never saw the
// event) only this account's own event passes: it may edit or revoke
// anything it sent.
func chatwootEventDenied(deviceID string, data map[string]any) bool {
	eventID, _ := data["id"].(string)
	authorized, ok := MessageEventAuthorized(deviceID, eventID)
	if !ok {
		isFromMe, _ := data["is_from_me"].(bool)
		return !isFromMe
	}
	return !authorized
}

// MessageRevokeAuthorized reports a previously recorded revoke decision.
func MessageRevokeAuthorized(deviceID, chatJID, messageID string) (authorized bool, ok bool) {
	key := revokeAuthKey(deviceID, chatJID, strings.TrimSpace(messageID))
	v, found := revokeAuthNotes.Load(key)
	if !found {
		return false, false
	}
	rec, _ := v.(revokeAuthRecord)
	if time.Now().After(rec.expires) {
		revokeAuthNotes.Delete(key)
		return false, false
	}
	return rec.authorized, true
}

func chatwootEventChatMatches(data map[string]any, chatJID string) bool {
	chatJID = strings.TrimSpace(chatJID)
	if chatJID == "" || data == nil {
		return false
	}
	for _, key := range []string{"chat_id", "chat_lid", "revoked_chat"} {
		if v, _ := data[key].(string); strings.TrimSpace(v) == chatJID {
			return true
		}
	}
	return false
}

func chatwootRevokeAuthorized(deviceID string, linkRepo domainChatStorage.IChatStorageRepository, data map[string]any, link *domainChatStorage.ChatwootMessageLink, targetID string) bool {
	if link == nil || !chatwootEventChatMatches(data, link.WhatsAppChatJID) {
		return false
	}
	if authorized, ok := MessageRevokeAuthorized(deviceID, link.WhatsAppChatJID, targetID); ok {
		return authorized
	}
	if linkRepo == nil {
		return false
	}
	msg, err := linkRepo.GetMessageByIDChatAndDevice(deviceID, link.WhatsAppChatJID, targetID)
	if err != nil || msg == nil {
		return false
	}
	from, _ := data["from"].(string)
	alias, _ := data["from_lid"].(string)
	isFromMe, _ := data["is_from_me"].(bool)
	return domainChatStorage.MessageAuthorMatches(msg.Sender, msg.IsFromMe, from, alias, isFromMe)
}

func syncReadReceiptsToChatwoot(cw *chatwoot.Client, deviceID string, linkRepo domainChatStorage.IChatStorageRepository, configID int64, data map[string]any) {
	receiptType, _ := data["receipt_type"].(string)
	if receiptType != string(types.ReceiptTypeRead) && receiptType != string(types.ReceiptTypeReadSelf) {
		return
	}
	if deviceID == "" || linkRepo == nil {
		logrus.Warn("Chatwoot: Cannot sync read receipt without message-link storage")
		return
	}
	if chatwootPayloadExcluded(data) {
		logrus.Debugf("Chatwoot: skipping read receipt for excluded chat")
		return
	}

	for _, messageID := range extractReceiptMessageIDs(data) {
		link, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, messageID)
		if err != nil {
			logrus.Errorf("Chatwoot: Failed to lookup read receipt link for %s: %v", messageID, err)
			continue
		}
		if link == nil || link.ChatwootConversationID == 0 {
			continue
		}
		if !chatwootLinkMatchesClient(link, cw, configID) {
			// The link was written under a different Chatwoot account or server
			// (e.g. before a delete-and-recreate rebind): its conversation id
			// means nothing on the current destination.
			continue
		}
		if chatwootJIDExcluded(link.WhatsAppChatJID) {
			logrus.Debugf("Chatwoot: skipping read receipt for excluded chat %s", link.WhatsAppChatJID)
			continue
		}

		sourceID := link.ChatwootContactInboxSourceID
		if sourceID == "" {
			sourceID = link.WhatsAppChatJID
		}
		if sourceID == "" {
			logrus.Debugf("Chatwoot: Skipping read receipt %s without contact inbox source", messageID)
			continue
		}
		if err := cw.UpdateLastSeen(link.ChatwootConversationID, sourceID); err != nil {
			logrus.Errorf("Chatwoot: Failed to update last seen for message %s: %v", messageID, err)
			continue
		}
		link.IsRead = true
		if err := linkRepo.UpsertChatwootMessageLink(link); err != nil {
			logrus.Errorf("Chatwoot: Failed to mark link read for %s: %v", messageID, err)
		}
	}
}

func deleteLinkedChatwootMessage(cw *chatwoot.Client, deviceID string, linkRepo domainChatStorage.IChatStorageRepository, configID int64, eventName string, data map[string]any) bool {
	if !config.ChatwootMessageDelete || deviceID == "" || linkRepo == nil {
		return false
	}
	if chatwootPayloadExcluded(data) {
		logrus.Debugf("Chatwoot: skipping linked delete for excluded chat")
		return false
	}

	targetID := deleteTargetMessageID(eventName, data)
	if targetID == "" {
		return false
	}

	link, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, targetID)
	if err != nil {
		logrus.Errorf("Chatwoot: Failed to lookup delete link for %s: %v", targetID, err)
		return false
	}
	if link == nil || link.ChatwootConversationID == 0 || link.ChatwootMessageID == 0 {
		return false
	}
	if !chatwootLinkMatchesClient(link, cw, configID) {
		// Cross-account or cross-server link (pre-rebind): the (conversation,
		// message) ids would address an unrelated message on the current destination.
		return false
	}
	if chatwootJIDExcluded(link.WhatsAppChatJID) {
		logrus.Debugf("Chatwoot: skipping linked delete for excluded chat %s", link.WhatsAppChatJID)
		return false
	}
	if eventName == EventTypeMessageRevoked && !chatwootRevokeAuthorized(deviceID, linkRepo, data, link, targetID) {
		logrus.Warnf("Chatwoot: not deleting linked message %s; revoke is not authorized", targetID)
		return false
	}

	if err := cw.DeleteMessage(link.ChatwootConversationID, link.ChatwootMessageID); err != nil {
		logrus.Errorf("Chatwoot: Failed to delete Chatwoot message %d for WhatsApp %s: %v", link.ChatwootMessageID, targetID, err)
		return false
	}
	return true
}

func chatwootLinkMatchesClient(link *domainChatStorage.ChatwootMessageLink, cw *chatwoot.Client, configID int64) bool {
	return cw != nil && chatwoot.LinkMatchesRoute(link, configID, cw.AccountID)
}

func chatwootForwardMessageID(payload map[string]any) string {
	data, ok := payload["payload"].(map[string]any)
	if !ok {
		return ""
	}
	messageID, _ := data["id"].(string)
	return strings.TrimSpace(messageID)
}

func chatwootForwardRetryDelay(attempts int) time.Duration {
	if attempts < 0 {
		attempts = 0
	}
	delay := time.Minute
	for i := 0; i < attempts; i++ {
		delay *= 2
		if delay >= time.Hour {
			return time.Hour
		}
	}
	return delay
}

func truncateChatwootForwardError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) > 2000 {
		return msg[:2000]
	}
	return msg
}

// isRetryableChatwootForwardEvent reports whether a forward event is durable
// enough to enqueue for retry on a transient failure. Base messages and their
// edit/delete/reaction sub-events all carry a unique WhatsApp message id, so the
// retry queue can replay them and dedup correctly. Read receipts (message.ack)
// are intentionally excluded — they are best-effort and self-heal on the next
// receipt.
func isRetryableChatwootForwardEvent(eventName string) bool {
	switch eventName {
	case EventTypeMessage, EventTypeMessageEdited, EventTypeMessageRevoked, EventTypeMessageDeleted, EventTypeMessageReaction:
		return true
	default:
		return false
	}
}

// queuedAuthorizationKey carries an edit or revoke decision in a queued payload.
const queuedAuthorizationKey = "chatwoot_authorized"

var errNoChatwootForwardSlot = errors.New("no Chatwoot forward slot became free in time")

func enqueueChatwootForwardRetry(linkRepo domainChatStorage.IChatStorageRepository, deviceID, eventName string, payload map[string]any, syncErr error) bool {
	if !isRetryableChatwootForwardEvent(eventName) || linkRepo == nil || strings.TrimSpace(deviceID) == "" || !chatwoot.Retryable(syncErr) {
		return false
	}

	messageID := chatwootForwardMessageID(payload)
	if messageID == "" {
		return false
	}

	// Chatwoot never reads the raw message. Keep its keys out of the durable
	// queue, on copies so the webhook legs still send it.
	if data, ok := payload["payload"].(map[string]any); ok && data["raw"] != nil {
		data = maps.Clone(data)
		delete(data, "raw")
		payload = maps.Clone(payload)
		payload["payload"] = data
	}

	// Edit and revoke decisions live in memory. Queue this one with the event,
	// on a copy so the live map is not changed. It follows the live rule, so this
	// account's own event without a recorded decision stays authorized.
	if eventName == EventTypeMessageEdited || eventName == EventTypeMessageRevoked {
		data, _ := payload["payload"].(map[string]any)
		authorized := !chatwootEventDenied(deviceID, data)
		payload = maps.Clone(payload)
		payload[queuedAuthorizationKey] = authorized
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		logrus.Errorf("Chatwoot: Failed to serialize retry payload for %s: %v", messageID, err)
		return false
	}

	event := &domainChatStorage.ChatwootForwardEvent{
		DeviceID:          deviceID,
		EventName:         eventName,
		WhatsAppMessageID: messageID,
		PayloadJSON:       string(payloadJSON),
		LastError:         truncateChatwootForwardError(syncErr),
		NextAttemptAt:     time.Now().Add(chatwootForwardRetryDelay(0)),
	}
	if err := linkRepo.EnqueueChatwootForwardEvent(event); err != nil {
		logrus.Errorf("Chatwoot: Failed to enqueue retry for %s: %v", messageID, err)
		return false
	}
	logrus.Warnf("Chatwoot: Queued retry for WhatsApp message %s after transient failure", messageID)
	return true
}

func syncPayloadToChatwoot(ctx context.Context, payload map[string]any, eventName, deviceID string, linkRepo domainChatStorage.IChatStorageRepository) error {
	// In WhatsApp a vote only updates the tally on the poll, so one Chatwoot
	// message per vote floods the conversation. Webhooks still get every vote.
	// Checked before the client lookup so a lookup failure never queues a vote.
	voteData, _ := payload["payload"].(map[string]any)
	if poll := chatwootPollFromPayload(voteData); eventName == EventTypeMessage && poll != nil && poll.Type == "vote" {
		logrus.Debugf("Chatwoot: Skipping poll vote %v", voteData["id"])
		return nil
	}

	ctx, resolved, err := resolveChatwootMessageRoute(ctx, deviceID, payload)
	if err != nil {
		// Transient resolution failure (e.g. storage error): let the caller retry.
		logrus.Warnf("Chatwoot: failed to resolve client for device %s: %v", deviceID, err)
		return err
	}
	if resolved == nil || resolved.Client == nil {
		// No Chatwoot config maps to this device (and env fallback does not apply).
		// Skip silently — this is fail-fast, not an error to retry.
		logrus.Debugf("Chatwoot: no Chatwoot config for device %s; skipping forward", deviceID)
		return nil
	}
	cw := resolved.Client
	if !cw.IsConfigured() {
		logrus.Warn("Chatwoot: Client is not configured (check CHATWOOT_* env vars or device config)")
		return nil
	}

	data, ok := payload["payload"].(map[string]any)
	if !ok {
		logrus.Error("Chatwoot: Invalid payload format (missing 'payload' object)")
		return nil
	}

	// An unauthorized edit or revoke is a storage no-op. Do not post the
	// "Edited" or "This message was deleted" note, and do not hard-delete.
	if (eventName == EventTypeMessageEdited || eventName == EventTypeMessageRevoked) && chatwootEventDenied(deviceID, data) {
		logrus.Warnf("Chatwoot: skipping %s; sender is not the author", eventName)
		return nil
	}
	// Exclusion covers the normalized phone and every original or alt LID
	// carried on the payload. It runs before read receipts, hard deletes, and
	// tombstone notes.
	if chatwootPayloadExcluded(data) {
		logrus.Debugf("Chatwoot: skipping %s for excluded chat", eventName)
		return nil
	}

	if isAlbumHeaderPayload(eventName, data) {
		// The album header only announces how many items follow; each photo or
		// video arrives as its own message, so there is nothing to post.
		logrus.Debugf("Chatwoot: Skipping album header %v", data["id"])
		return nil
	}

	switch eventName {
	case EventTypeMessageAck:
		syncReadReceiptsToChatwoot(cw, deviceID, linkRepo, resolved.ConfigID, data)
		return nil
	case EventTypeMessageRevoked, EventTypeMessageDeleted:
		// The stored chat may be excluded under an address this payload does not
		// carry (LID vs phone). Then skip both the hard delete and the tombstone.
		if targetID := deleteTargetMessageID(eventName, data); targetID != "" && linkRepo != nil {
			if link, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, targetID); err == nil && link != nil && chatwootJIDExcluded(link.WhatsAppChatJID) {
				logrus.Debugf("Chatwoot: skipping %s for excluded chat %s", eventName, link.WhatsAppChatJID)
				return nil
			}
		}
		if deleteLinkedChatwootMessage(cw, deviceID, linkRepo, resolved.ConfigID, eventName, data) {
			return nil
		}
		// The hard delete was attempted (or there was no link to delete). The
		// tombstone note that follows is a separate feature; only fall through to
		// it when note forwarding is enabled, so ChatwootMessageDelete alone never
		// posts a note the operator disabled.
		if !config.ChatwootForwardDeletes {
			return nil
		}
	}

	// Extract contact information
	info, err := extractChatwootContactInfo(ctx, data)
	if err != nil {
		logrus.Warnf("Chatwoot: Skipping message: %v", err)
		return nil
	}

	// Build message content. msgOpts threads WhatsApp identifiers into Chatwoot:
	// SourceID stamps the live message with WAID:<id> (unifying dedup with the
	// importer and anchoring future replies); ContentAttributes.in_reply_to_external_id
	// threads reactions/edits/deletes/replies onto the message they reference.
	var (
		content     string
		attachments []string
		msgOpts     chatwoot.MessageOptions
		reply       *chatwootReplyTarget // resolved against the conversation in syncMessageToChatwoot
	)
	switch eventName {
	case EventTypeMessageReaction:
		content = buildReactionChatwootContent(data, info.FromName)
		if id, _ := data["id"].(string); id != "" {
			msgOpts.SourceID = "WAID:" + id
		}
		if rid, _ := data["reacted_message_id"].(string); rid != "" {
			msgOpts.ContentAttributes = map[string]any{"in_reply_to_external_id": "WAID:" + rid}
			reply = resolveChatwootReplyTarget(cw, resolved.ConfigID, deviceID, linkRepo, rid, "")
		}
	case EventTypeMessageEdited, EventTypeMessageRevoked, EventTypeMessageDeleted:
		var threadID string
		content, threadID = buildEditDeleteChatwootContent(eventName, data, info.IsGroup, info.FromName)
		if content == "" {
			logrus.Debugf("Chatwoot: Skipping %s with no renderable content", eventName)
			return nil
		}
		if threadID != "" {
			msgOpts.ContentAttributes = map[string]any{"in_reply_to_external_id": "WAID:" + threadID}
		}
	default:
		content, attachments = buildChatwootMessageContent(data, info.IsGroup, info.FromName)
		if id, _ := data["id"].(string); id != "" {
			msgOpts.SourceID = "WAID:" + id
		}
		if rid, _ := data["replied_to_id"].(string); rid != "" {
			msgOpts.ContentAttributes = map[string]any{"in_reply_to_external_id": "WAID:" + rid}
			quoted, _ := data["quoted_body"].(string)
			reply = resolveChatwootReplyTarget(cw, resolved.ConfigID, deviceID, linkRepo, rid, quoted)
		}
	}
	info.IsFromMe = chatwootMessageTypeFromPayload(data) == "outgoing"

	// Sync to Chatwoot
	if eventName == EventTypeMessage && deviceID != "" && linkRepo != nil {
		if waMessageID, _ := data["id"].(string); waMessageID != "" {
			existing, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID)
			if err != nil {
				logrus.Errorf("Chatwoot: Failed to lookup message link for %s: %v", waMessageID, err)
				return err
			}
			if existing != nil && existing.ChatwootMessageID != 0 {
				logrus.Debugf("Chatwoot: Skipping already-linked message %s -> %d", waMessageID, existing.ChatwootMessageID)
				return nil
			}
		}
	}

	var deliveredLinkRepo domainChatStorage.IChatStorageRepository
	if eventName == EventTypeMessage {
		deliveredLinkRepo = linkRepo
	}
	messageAttachments := make([]chatwoot.MessageAttachment, 0, len(attachments))
	document, _ := data["document"].(map[string]any)
	for _, path := range attachments {
		attachment := chatwoot.MessageAttachment{Path: path, FileName: utils.StoredMediaDisplayName(path)}
		if original, ok := document["filename"].(string); ok && original != "" && path == extractMediaPath(document) {
			attachment.FileName = original
			_, attachment.PreserveFileName = payload[restSendSlotKey]
		}
		messageAttachments = append(messageAttachments, attachment)
	}
	result, err := syncMessageToChatwoot(resolved, info, content, messageAttachments, msgOpts, reply, deviceID, deliveredLinkRepo)
	if err != nil {
		return err
	}
	if eventName == EventTypeMessage && linkRepo != nil {
		if link := buildChatwootForwardMessageLink(deviceID, resolved.ConfigID, cw.AccountID, data, msgOpts, result); link != nil {
			if err := linkRepo.UpsertChatwootMessageLink(link); err != nil {
				logrus.Errorf("Chatwoot: Failed to store message link for %s: %v", link.WhatsAppMessageID, err)
			}
		}
	}
	return nil
}

// isAlbumHeaderPayload reports whether a message event is the AlbumMessage that
// precedes the items of a media album.
func isAlbumHeaderPayload(eventName string, data map[string]any) bool {
	if eventName != EventTypeMessage {
		return false
	}
	_, ok := data["album"]
	return ok
}

// forwardToChatwoot reports whether the existing retry queue now owns the delivery.
func forwardToChatwoot(ctx context.Context, payload map[string]any, eventName string) bool {
	logrus.Infof("Chatwoot: Attempting to forward %s...", eventName)
	deviceID, linkRepo := chatwootLinkStorageFromContext(ctx)
	if err := syncPayloadToChatwoot(ctx, payload, eventName, deviceID, linkRepo); err != nil {
		logrus.Errorf("Chatwoot: Failed to forward WhatsApp message %s: %v", chatwootForwardMessageID(payload), utils.MediaErrorForLog(err))
		return enqueueChatwootForwardRetry(linkRepo, deviceID, eventName, payload, err)
	}
	return false
}

func processChatwootForwardRetryEvent(repo domainChatStorage.IChatStorageRepository, event *domainChatStorage.ChatwootForwardEvent) error {
	if event == nil {
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(event.PayloadJSON), &payload); err != nil {
		return fmt.Errorf("decode retry payload %d: %w", event.ID, err)
	}
	// resolveChatwootMessageRoute restores and verifies the original slot.
	// Only older jobs need a JID lookup: a shared account is ambiguous.
	ctx := context.Background()
	if slot, _ := chatwootEventSlot(payload); slot == "" {
		instance, _, err := GetDeviceManager().ResolveDevice(event.DeviceID)
		if err != nil {
			return fmt.Errorf("chatwoot retry: device %s is not available: %w", event.DeviceID, err)
		}
		ctx = ContextWithDevice(ctx, instance)
	}
	if event.EventName == EventTypeMessageEdited || event.EventName == EventTypeMessageRevoked {
		// The in-memory decision may be gone after a restart or its TTL. Restore
		// the one queued with the event; a queued edit or revoke without one is denied.
		authorized, _ := payload[queuedAuthorizationKey].(bool)
		data, _ := payload["payload"].(map[string]any)
		eventID, _ := data["id"].(string)
		NoteMessageEventAuthorization(event.DeviceID, eventID, authorized)
		if event.EventName == EventTypeMessageRevoked {
			chatJID, _ := data["chat_id"].(string)
			NoteMessageRevokeAuthorization(event.DeviceID, chatJID, deleteTargetMessageID(event.EventName, data), authorized)
		}
	}
	return syncPayloadToChatwoot(ctx, payload, event.EventName, event.DeviceID, repo)
}

// removeQueuedRESTDocument deletes a finished job's staged REST copy. Call it only
// after the job is recorded done, so a replayed job can still upload the file.
func removeQueuedRESTDocument(payloadJSON string) {
	var payload map[string]any
	if json.Unmarshal([]byte(payloadJSON), &payload) != nil {
		return
	}
	if _, rest := payload[restSendSlotKey]; !rest {
		return
	}
	data, _ := payload["payload"].(map[string]any)
	if path := extractMediaPath(data["document"]); path != "" {
		removeStagedRESTDocument(path)
	}
}

func processDueChatwootForwardRetries(ctx context.Context, repo domainChatStorage.IChatStorageRepository) {
	if repo == nil || ctx.Err() != nil {
		return
	}
	events, err := repo.ListDueChatwootForwardEvents(time.Now(), 20)
	if err != nil {
		logrus.Errorf("Chatwoot: Failed to list retry queue: %v", err)
		return
	}
	for _, event := range events {
		if ctx.Err() != nil {
			return
		}
		if err := processChatwootForwardRetryEvent(repo, event); err != nil {
			nextAttempt := time.Now().Add(chatwootForwardRetryDelay(event.Attempts + 1))
			if markErr := repo.MarkChatwootForwardEventFailed(event.ID, truncateChatwootForwardError(err), nextAttempt); markErr != nil {
				logrus.Errorf("Chatwoot: Failed to reschedule retry job %d: %v", event.ID, markErr)
			}
			logrus.Warnf("Chatwoot: Retry job %d for WhatsApp message %s failed, next attempt at %s: %v", event.ID, event.WhatsAppMessageID, nextAttempt.Format(time.RFC3339), utils.MediaErrorForLog(err))
			continue
		}
		if err := repo.MarkChatwootForwardEventDone(event.ID); err != nil {
			logrus.Errorf("Chatwoot: Failed to delete completed retry job %d: %v", event.ID, err)
			continue
		}
		removeQueuedRESTDocument(event.PayloadJSON)
	}
}

// RunChatwootForwardRetryWorker stops between jobs so an in-flight delivery
// can be recorded before chat storage closes.
func RunChatwootForwardRetryWorker(ctx context.Context, repo domainChatStorage.IChatStorageRepository) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		processDueChatwootForwardRetries(ctx, repo)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// buildEditDeleteChatwootContent renders a WhatsApp edit or delete event into a
// Chatwoot note and the WhatsApp id of the message it refers to (for threading).
// Edits carry the new text in "body"; deletes/revokes carry only the original
// message id. Returns ("", "") when there is nothing to render.
func buildEditDeleteChatwootContent(eventName string, data map[string]any, isGroup bool, fromName string) (content, threadID string) {
	switch eventName {
	case EventTypeMessageEdited:
		threadID, _ = data["original_message_id"].(string)
		body, _ := data["body"].(string)
		body = utils.WhatsAppToChatwootMarkdown(strings.TrimSpace(body))
		if isGroup && fromName != "" && body != "" {
			body = fromName + ": " + body
		}
		if body == "" {
			return "✏️ _(message edited)_", threadID
		}
		return "✏️ **Edited:** " + body, threadID
	case EventTypeMessageRevoked:
		threadID, _ = data["revoked_message_id"].(string)
		return "🗑️ _This message was deleted._", threadID
	case EventTypeMessageDeleted:
		threadID, _ = data["deleted_message_id"].(string)
		return "🗑️ _This message was deleted._", threadID
	}
	return "", ""
}

// isEventWhitelisted checks if the given event name is in the configured whitelist
func isEventWhitelisted(eventName string) bool {
	return eventInList(config.WhatsappWebhookEvents, eventName)
}

func eventInList(events []string, eventName string) bool {
	for _, allowed := range events {
		if strings.EqualFold(strings.TrimSpace(allowed), eventName) {
			return true
		}
	}
	return false
}

// getGroupName keeps the Chatwoot path scoped to an explicit device context.
func getGroupName(ctx context.Context, groupJID string) string {
	if instance, ok := DeviceFromContext(ctx); !ok || instance == nil {
		return ""
	}
	jid, err := types.ParseJID(groupJID)
	if err != nil {
		return ""
	}
	return ResolveGroupSubject(ctx, jid)
}
