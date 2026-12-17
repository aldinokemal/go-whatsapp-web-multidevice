package whatsapp

import (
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
// passing the Chatwoot client and configuration that stored it.
func ApplyPendingChatwootStatus(link *domainChatStorage.ChatwootMessageLink, cw *chatwoot.Client, configID int64) {
	if !config.ChatwootMessageStatus || link == nil {
		return
	}
	entry, ok := takePendingChatwootStatus(link.DeviceID, link.WhatsAppMessageID)
	if !ok {
		return
	}
	applyChatwootMessageStatus(cw, configID, link, entry.status)
}

// applyChatwootMessageStatus PATCHes one linked outgoing message, applying the
// same direction, config and exclusion checks to live and pending receipts.
func applyChatwootMessageStatus(cw *chatwoot.Client, configID int64, link *domainChatStorage.ChatwootMessageLink, status string) {
	applyChatwootMessageStatusAttempt(cw, configID, link, status, 0)
}

// applyChatwootMessageStatusAttempt runs one PATCH. message.ack is not in the
// forward retry queue, so a transient failure (network, 429, 5xx) puts the
// status back in the pending buffer and retries it on a short backoff, each
// time through the same checks. A status still pending after the last retry
// is applied by the next receipt for the message. Other 4xx answers (deleted
// message, invalid conversation) are final.
func applyChatwootMessageStatusAttempt(cw *chatwoot.Client, configID int64, link *domainChatStorage.ChatwootMessageLink, status string, attempt int) {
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
	rememberPendingChatwootStatus(link.DeviceID, link.WhatsAppMessageID, status)
	if attempt >= len(chatwootStatusRetryDelays) {
		logrus.Warnf("Chatwoot: Failed to mark message %d as %s, kept for its next receipt: %v", link.ChatwootMessageID, status, err)
		return
	}
	logrus.Debugf("Chatwoot: Failed to mark message %d as %s, retrying: %v", link.ChatwootMessageID, status, err)
	time.AfterFunc(chatwootStatusRetryDelays[attempt], func() {
		// Whoever takes the entry first applies it: this retry, a later
		// receipt, or a link write.
		if entry, ok := takePendingChatwootStatus(link.DeviceID, link.WhatsAppMessageID); ok {
			applyChatwootMessageStatusAttempt(cw, configID, link, entry.status, attempt+1)
		}
	})
}

// syncMessageStatusToChatwoot moves the linked outgoing Chatwoot messages to
// delivered/read so API-channel inboxes show WhatsApp's double and blue ticks.
// It covers agent replies and outgoing messages mirrored from WhatsApp or REST.
func syncMessageStatusToChatwoot(cw *chatwoot.Client, deviceID string, linkRepo domainChatStorage.IChatStorageRepository, configID int64, data map[string]any) {
	receiptType, _ := data["receipt_type"].(string)
	status := chatwootStatusForReceipt(receiptType)
	if status == "" || deviceID == "" || linkRepo == nil {
		return
	}
	if chatwootPayloadExcluded(data) {
		return
	}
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
				applyChatwootMessageStatus(cw, configID, link, entry.status)
			}
			continue
		}
		// A status kept from a failed PATCH is applied with this receipt,
		// whichever of the two is higher.
		linkStatus := status
		if entry, ok := takePendingChatwootStatus(deviceID, messageID); ok && chatwootStatusRank(entry.status) > chatwootStatusRank(linkStatus) {
			linkStatus = entry.status
		}
		applyChatwootMessageStatus(cw, configID, link, linkStatus)
	}
}
