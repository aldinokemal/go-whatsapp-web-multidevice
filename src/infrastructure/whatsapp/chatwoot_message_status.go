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
const (
	pendingChatwootStatusTTL = 10 * time.Minute
	pendingChatwootStatusMax = 2048
)

type pendingChatwootStatus struct {
	status   string
	cw       *chatwoot.Client
	configID int64
	expires  time.Time
}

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

func rememberPendingChatwootStatus(deviceID, waMessageID, status string, cw *chatwoot.Client, configID int64) {
	now := pendingChatwootNow()
	key := pendingChatwootStatusKey(deviceID, waMessageID)
	pendingChatwootStatusMu.Lock()
	defer pendingChatwootStatusMu.Unlock()
	if existing, ok := pendingChatwootStatuses[key]; ok && now.Before(existing.expires) &&
		chatwootStatusRank(existing.status) >= chatwootStatusRank(status) {
		return
	}
	if len(pendingChatwootStatuses) >= pendingChatwootStatusMax {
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
	pendingChatwootStatuses[key] = pendingChatwootStatus{status: status, cw: cw, configID: configID, expires: now.Add(pendingChatwootStatusTTL)}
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
// stored. Callers invoke it right after persisting an outgoing message link.
func ApplyPendingChatwootStatus(link *domainChatStorage.ChatwootMessageLink) {
	if !config.ChatwootMessageStatus || link == nil {
		return
	}
	entry, ok := takePendingChatwootStatus(link.DeviceID, link.WhatsAppMessageID)
	if !ok {
		return
	}
	applyChatwootMessageStatus(entry.cw, entry.configID, link, entry.status)
}

// applyChatwootMessageStatus PATCHes one linked outgoing message, applying the
// same direction, config and exclusion checks to live and pending receipts.
func applyChatwootMessageStatus(cw *chatwoot.Client, configID int64, link *domainChatStorage.ChatwootMessageLink, status string) {
	if cw == nil || link.Direction != "outgoing" || link.ChatwootMessageID == 0 || link.ChatwootConversationID == 0 {
		return
	}
	if !chatwootLinkMatchesClient(link, cw, configID) || chatwootJIDExcluded(link.WhatsAppChatJID) {
		return
	}
	if err := cw.UpdateMessageStatus(link.ChatwootConversationID, link.ChatwootMessageID, status); err != nil {
		logrus.Warnf("Chatwoot: Failed to mark message %d as %s: %v", link.ChatwootMessageID, status, err)
		return
	}
	logrus.Debugf("Chatwoot: message %d marked as %s (wa id %s)", link.ChatwootMessageID, status, link.WhatsAppMessageID)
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
			rememberPendingChatwootStatus(deviceID, messageID, status, cw, configID)
			continue
		}
		applyChatwootMessageStatus(cw, configID, link, status)
	}
}
