package whatsapp

import (
	"context"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatwoot"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/types"
)

// A receipt can beat its message link: REST and phone mirrors write the link
// only after the Chatwoot POST returns, and agent replies after WhatsApp
// acknowledges the send. Such receipts wait here, keyed by device and WhatsApp
// message id, until the link is stored. Entries are bounded in age and count,
// since a receipt for a message that is never linked must not stay forever.
// An entry keeps only the status: the Chatwoot client is the one current when
// the link is stored, so a configuration change in between cannot send the
// PATCH to the previous server.
const (
	pendingChatwootStatusTTL = 10 * time.Minute
	pendingChatwootStatusMax = 2048
)

type pendingChatwootStatus struct {
	status  string
	expires time.Time
}

// chatwootStatusRetryDelays is the backoff before each retry of a status PATCH
// that failed with a transient error.
var chatwootStatusRetryDelays = []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}

var (
	pendingChatwootStatusMu sync.Mutex
	pendingChatwootStatuses = make(map[string]pendingChatwootStatus)
	pendingChatwootNow      = time.Now
)

func pendingChatwootStatusKey(deviceID, waMessageID string) string {
	return deviceID + "\x00" + waMessageID
}

// chatwootStatusRank orders statuses so a late delivered receipt never
// replaces a pending read one.
func chatwootStatusRank(status string) int {
	switch status {
	case "delivered":
		return 1
	case "read":
		return 2
	}
	return 0
}

// chatwootStatusForReceipt maps a WhatsApp receipt on a message we sent to the
// Chatwoot message status it implies, or "" when it implies none.
func chatwootStatusForReceipt(receiptType string) string {
	switch receiptType {
	case "delivered":
		return "delivered"
	case string(types.ReceiptTypeRead), string(types.ReceiptTypePlayed):
		return "read"
	}
	return ""
}

func rememberPendingChatwootStatus(deviceID, waMessageID, status string) {
	now := pendingChatwootNow()
	key := pendingChatwootStatusKey(deviceID, waMessageID)
	pendingChatwootStatusMu.Lock()
	defer pendingChatwootStatusMu.Unlock()
	existing, exists := pendingChatwootStatuses[key]
	if exists && now.Before(existing.expires) &&
		chatwootStatusRank(existing.status) >= chatwootStatusRank(status) {
		return
	}
	// Replacing an existing key does not grow the buffer, so the cap only
	// applies to new keys and a full buffer never blocks delivered -> read.
	if !exists && len(pendingChatwootStatuses) >= pendingChatwootStatusMax {
		for k, entry := range pendingChatwootStatuses {
			if !now.Before(entry.expires) {
				delete(pendingChatwootStatuses, k)
			}
		}
		if len(pendingChatwootStatuses) >= pendingChatwootStatusMax {
			logrus.Debugf("Chatwoot: pending status buffer full, dropping %s for %s", status, waMessageID)
			return
		}
	}
	pendingChatwootStatuses[key] = pendingChatwootStatus{status: status, expires: now.Add(pendingChatwootStatusTTL)}
}

func takePendingChatwootStatus(deviceID, waMessageID string) (pendingChatwootStatus, bool) {
	key := pendingChatwootStatusKey(deviceID, waMessageID)
	pendingChatwootStatusMu.Lock()
	defer pendingChatwootStatusMu.Unlock()
	entry, ok := pendingChatwootStatuses[key]
	if !ok {
		return entry, false
	}
	delete(pendingChatwootStatuses, key)
	return entry, pendingChatwootNow().Before(entry.expires)
}

// ApplyPendingChatwootStatus applies a receipt that arrived before link was
// stored. Callers invoke it right after persisting an outgoing message link,
// passing the Chatwoot client and configuration that stored it, the
// identifier that client was resolved by, and the repository holding the link.
// A retry of a failed PATCH resolves the route again through routeKey.
func ApplyPendingChatwootStatus(link *domainChatStorage.ChatwootMessageLink, cw *chatwoot.Client, configID int64, routeKey string, repo domainChatStorage.IChatStorageRepository) {
	if !config.ChatwootMessageStatus || link == nil {
		return
	}
	entry, ok := takePendingChatwootStatus(link.DeviceID, link.WhatsAppMessageID)
	if !ok {
		return
	}
	applyChatwootMessageStatus(cw, configID, link, entry.status, chatwootStatusRetry{routeKey: routeKey, repo: repo})
}

// chatwootStatusRetry is what a retry needs to find the message's current
// destination: the identifier its Chatwoot route is resolved by and the
// repository holding the message link.
type chatwootStatusRetry struct {
	routeKey string
	repo     domainChatStorage.IChatStorageRepository
}

// applyChatwootMessageStatus PATCHes one linked outgoing message, applying the
// same direction, config and exclusion checks to live and pending receipts.
func applyChatwootMessageStatus(cw *chatwoot.Client, configID int64, link *domainChatStorage.ChatwootMessageLink, status string, retry chatwootStatusRetry) {
	applyChatwootMessageStatusAttempt(cw, configID, link, status, 0, retry)
}

// applyChatwootMessageStatusAttempt runs one PATCH. message.ack is not in the
// forward retry queue, so a transient failure (network, 429, 5xx) puts the
// status back in the pending buffer and schedules a retry on a short backoff.
// A status still pending after the last retry is applied by the next receipt
// for the message. Other 4xx answers (deleted message, invalid conversation)
// are final.
func applyChatwootMessageStatusAttempt(cw *chatwoot.Client, configID int64, link *domainChatStorage.ChatwootMessageLink, status string, attempt int, retry chatwootStatusRetry) {
	if !cw.IsConfigured() || link.Direction != "outgoing" || link.ChatwootMessageID == 0 || link.ChatwootConversationID == 0 {
		return
	}
	// A config edited to another server or inbox keeps its ID; only a client
	// of the link's inbox may address the message.
	if link.ChatwootInboxID != 0 && link.ChatwootInboxID != cw.InboxID {
		return
	}
	if !chatwootLinkMatchesClient(link, cw, configID) || chatwootJIDExcluded(link.WhatsAppChatJID) {
		return
	}
	err := cw.UpdateMessageStatus(link.ChatwootConversationID, link.ChatwootMessageID, status)
	if err == nil {
		logrus.Debugf("Chatwoot: message %d marked as %s (wa id %s)", link.ChatwootMessageID, status, link.WhatsAppMessageID)
		return
	}
	if !chatwoot.Retryable(err) {
		logrus.Warnf("Chatwoot: Failed to mark message %d as %s, not retrying: %v", link.ChatwootMessageID, status, err)
		return
	}
	logrus.Debugf("Chatwoot: Failed to mark message %d as %s: %v", link.ChatwootMessageID, status, err)
	scheduleChatwootStatusRetry(link.DeviceID, link.WhatsAppMessageID, status, attempt, retry)
}

// Pending status retries. A timer only schedules: the retry itself runs
// through startMessageTask, so it shares the Chatwoot forward pool and
// DisconnectAll waits for it. DisconnectAll stops the timers that have not
// fired, and the generation drops a timer that fired just before.
var (
	chatwootStatusRetryMu     sync.Mutex
	chatwootStatusRetryTimers = make(map[*time.Timer]struct{})
	chatwootStatusRetryGen    uint64
	// chatwootStatusRetryFiring counts fired timers still handing their retry
	// to startMessageTask, so a cancel never races that hand-off.
	chatwootStatusRetryFiring sync.WaitGroup
	// chatwootStatusRetryStopped is set by DisconnectAll. A PATCH still in
	// flight then fails without scheduling a retry that would outlive shutdown.
	chatwootStatusRetryStopped bool
)

func scheduleChatwootStatusRetry(deviceID, waMessageID, status string, attempt int, retry chatwootStatusRetry) {
	rememberPendingChatwootStatus(deviceID, waMessageID, status)
	if attempt >= len(chatwootStatusRetryDelays) {
		logrus.Warnf("Chatwoot: Status %s for %s kept for its next receipt after %d retries", status, waMessageID, attempt)
		return
	}
	chatwootStatusRetryMu.Lock()
	defer chatwootStatusRetryMu.Unlock()
	if chatwootStatusRetryStopped {
		return // shutting down: the status stays buffered
	}
	gen := chatwootStatusRetryGen
	var timer *time.Timer
	timer = time.AfterFunc(chatwootStatusRetryDelays[attempt], func() {
		chatwootStatusRetryMu.Lock()
		delete(chatwootStatusRetryTimers, timer)
		if gen != chatwootStatusRetryGen {
			chatwootStatusRetryMu.Unlock()
			return
		}
		chatwootStatusRetryFiring.Add(1)
		chatwootStatusRetryMu.Unlock()
		defer chatwootStatusRetryFiring.Done()
		startMessageTask(context.Background(), chatwootForwardSlots, 30*time.Second, func(context.Context) {
			retryChatwootMessageStatus(deviceID, waMessageID, attempt+1, retry)
		})
	})
	chatwootStatusRetryTimers[timer] = struct{}{}
}

// cancelChatwootStatusRetries stops every scheduled status retry, refuses new
// ones, and waits until a timer that already fired has admitted its task, so
// the caller's incomingMessageTasks.Wait covers it. The statuses stay buffered
// until they expire or a later receipt applies them.
func cancelChatwootStatusRetries() {
	chatwootStatusRetryMu.Lock()
	chatwootStatusRetryStopped = true
	chatwootStatusRetryGen++
	for timer := range chatwootStatusRetryTimers {
		timer.Stop()
	}
	chatwootStatusRetryTimers = make(map[*time.Timer]struct{})
	chatwootStatusRetryMu.Unlock()
	chatwootStatusRetryFiring.Wait()
}

// retryChatwootMessageStatus re-applies a buffered status against the current
// state: the feature must still be on, the device's Chatwoot config must still
// resolve (a disabled or deleted config resolves to nothing), and the link is
// read again so a removed or re-routed link drops the status.
func retryChatwootMessageStatus(deviceID, waMessageID string, attempt int, retry chatwootStatusRetry) {
	entry, ok := takePendingChatwootStatus(deviceID, waMessageID)
	if !ok {
		return // applied by a later receipt or link write, or expired
	}
	if !config.ChatwootMessageStatus || retry.repo == nil {
		return
	}
	route, err := getChatwootClientFn(retry.routeKey)
	if err != nil {
		logrus.Debugf("Chatwoot: status retry for %s cannot resolve its config: %v", waMessageID, err)
		scheduleChatwootStatusRetry(deviceID, waMessageID, entry.status, attempt, retry)
		return
	}
	if route == nil || route.Client == nil {
		logrus.Debugf("Chatwoot: dropping status %s for %s: its Chatwoot config is disabled or removed", entry.status, waMessageID)
		return
	}
	link, err := retry.repo.GetChatwootMessageLinkByWhatsAppID(deviceID, waMessageID)
	if err != nil {
		logrus.Debugf("Chatwoot: status retry for %s cannot read its link: %v", waMessageID, err)
		scheduleChatwootStatusRetry(deviceID, waMessageID, entry.status, attempt, retry)
		return
	}
	if link == nil {
		return
	}
	applyChatwootMessageStatusAttempt(route.Client, route.ConfigID, link, entry.status, attempt, retry)
}

// syncMessageStatusToChatwoot moves the linked outgoing Chatwoot messages to
// delivered/read so API-channel inboxes show WhatsApp's double and blue ticks.
// It covers agent replies and outgoing messages mirrored from WhatsApp or REST.
func syncMessageStatusToChatwoot(cw *chatwoot.Client, deviceID, routeKey string, linkRepo domainChatStorage.IChatStorageRepository, configID int64, data map[string]any) {
	receiptType, _ := data["receipt_type"].(string)
	status := chatwootStatusForReceipt(receiptType)
	if status == "" || deviceID == "" || linkRepo == nil {
		return
	}
	if chatwootPayloadExcluded(data) {
		return
	}
	retry := chatwootStatusRetry{routeKey: routeKey, repo: linkRepo}
	for _, messageID := range extractReceiptMessageIDs(data) {
		link, err := linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, messageID)
		if err != nil {
			logrus.Errorf("Chatwoot: Failed to lookup status link for %s: %v", messageID, err)
			continue
		}
		if link == nil {
			rememberPendingChatwootStatus(deviceID, messageID, status)
			// The link may have been stored between the lookup and the insert,
			// and its ApplyPendingChatwootStatus would then have found nothing.
			// Look again; whichever side takes the entry first applies it.
			link, err = linkRepo.GetChatwootMessageLinkByWhatsAppID(deviceID, messageID)
			if err != nil || link == nil {
				continue
			}
			if entry, ok := takePendingChatwootStatus(deviceID, messageID); ok {
				applyChatwootMessageStatus(cw, configID, link, entry.status, retry)
			}
			continue
		}
		// A status kept from a failed PATCH is applied with this receipt,
		// whichever of the two is higher.
		linkStatus := status
		if entry, ok := takePendingChatwootStatus(deviceID, messageID); ok && chatwootStatusRank(entry.status) > chatwootStatusRank(linkStatus) {
			linkStatus = entry.status
		}
		applyChatwootMessageStatus(cw, configID, link, linkStatus, retry)
	}
}

// chatwootEventRouteKey is the identifier an event's Chatwoot route was
// resolved by: the emitting slot when the payload carries one, else the account.
func chatwootEventRouteKey(deviceID string, payload map[string]any) string {
	if slot, _ := chatwootEventSlot(payload); slot != "" {
		return slot
	}
	return deviceID
}

// ChatwootStatusRouteKey is the identifier a status retry resolves its route
// by: the slot that owns the resolved config. Companion slots can share one
// account JID with a config each, so the JID is ambiguous to the registry and
// only identifies the message link. The env route (ConfigID 0) has no config
// row and keeps fallback, the identifier the caller resolved it by.
func ChatwootStatusRouteKey(resolved *chatwoot.ResolvedConfig, fallback string) string {
	if resolved != nil && resolved.ConfigID != 0 && resolved.DeviceID != "" {
		return resolved.DeviceID
	}
	return fallback
}

// DiscardPendingChatwootStatus drops a buffered status for a message whose
// link will not be stored, so no later link write or retry applies it.
func DiscardPendingChatwootStatus(deviceID, waMessageID string) {
	takePendingChatwootStatus(deviceID, waMessageID)
}
