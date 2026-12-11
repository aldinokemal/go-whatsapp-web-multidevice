package whatsapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// createGroupInfoPayload creates a webhook payload for group information events
func createGroupInfoPayload(ctx context.Context, evt *events.GroupInfo, actionType string, jids []types.JID, deviceID string, client *whatsmeow.Client) map[string]any {
	body := make(map[string]any)

	// Create payload structure matching the expected format
	payload := make(map[string]any)

	// Add group chat ID (groups use @g.us, not @lid, so no LID resolution needed)
	payload["chat_id"] = evt.JID.ToNonAD().String()

	// Add action type and affected users (with LID resolution)
	payload["type"] = actionType
	payload["jids"] = jidsToStrings(ctx, jids, client)

	// Wrap in payload structure
	body["payload"] = payload

	// Add metadata for webhook processing
	body["event"] = "group.participants"
	body["timestamp"] = evt.Timestamp.Format(time.RFC3339)
	if deviceID != "" {
		body["device_id"] = deviceID
	}

	return body
}

// jidsToStrings converts a slice of JIDs to a slice of strings, resolving LIDs to phone numbers
func jidsToStrings(ctx context.Context, jids []types.JID, client *whatsmeow.Client) []string {
	if len(jids) == 0 {
		return []string{} // Return empty array instead of nil for consistent JSON
	}

	result := make([]string, len(jids))
	for i, jid := range jids {
		// Resolve LID to phone number if possible
		normalizedJID := NormalizeJIDFromLID(ctx, jid, client)
		result[i] = normalizedJID.ToNonAD().String()
	}
	return result
}

// forwardGroupInfoToWebhook forwards group information events to the configured webhook URLs
func forwardGroupInfoToWebhook(ctx context.Context, evt *events.GroupInfo, deviceID string, client *whatsmeow.Client) error {
	// Send separate webhook events for each action type
	actions := []struct {
		actionType string
		jids       []types.JID
	}{
		{"join", evt.Join},
		{"leave", evt.Leave},
		{"promote", evt.Promote},
		{"demote", evt.Demote},
	}

	for _, action := range actions {
		if len(action.jids) > 0 {
			payload := createGroupInfoPayload(ctx, evt, action.actionType, action.jids, deviceID, client)

			if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "group.participants"); err != nil {
				logrus.Warnf("Failed to forward group %s event to webhook: %v", action.actionType, err)
			}
		}
	}

	if evt.Name != nil {
		payload := createGroupNamePayload(ctx, evt, deviceID, client)

		if err := forwardPayloadToConfiguredWebhooks(ctx, payload, "group.info"); err != nil {
			logrus.Warnf("Failed to forward group name change to webhook: %v", err)
		}
	}

	return nil
}

// createGroupNamePayload creates a group.info webhook payload for a group name (subject) change
func createGroupNamePayload(ctx context.Context, evt *events.GroupInfo, deviceID string, client *whatsmeow.Client) map[string]any {
	payload := map[string]any{
		"chat_id": evt.JID.ToNonAD().String(),
		"name":    evt.Name.Name,
	}
	if setBy := groupNameSetBy(ctx, evt.Name, client); setBy != "" {
		payload["name_set_by"] = setBy
	}

	body := map[string]any{
		"event":     "group.info",
		"payload":   payload,
		"timestamp": evt.Timestamp.Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_id"] = deviceID
	}

	return body
}

// groupNameSetBy returns the JID of the user who set the group name, preferring the phone
// number JID that WhatsApp sends next to a LID. Returns "" when WhatsApp did not say who.
func groupNameSetBy(ctx context.Context, name *types.GroupName, client *whatsmeow.Client) string {
	if !name.NameSetByPN.IsEmpty() {
		return name.NameSetByPN.ToNonAD().String()
	}
	if name.NameSetBy.IsEmpty() {
		return ""
	}
	return NormalizeJIDFromLID(ctx, name.NameSetBy, client).ToNonAD().String()
}

// handleJoinedGroup handles the event when the connected device is added to a new group
func handleJoinedGroup(ctx context.Context, evt *events.JoinedGroup, deviceID string, client *whatsmeow.Client) {
	log.Infof("Joined group %s (reason: %s, type: %s)", evt.JID, evt.Reason, evt.Type)
	recordJoinedGroupSubject(ctx, evt, client)

	// Forward joined group event to webhook
	go func(e *events.JoinedGroup, c *whatsmeow.Client) {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardJoinedGroupToWebhook(webhookCtx, e, deviceID, c); err != nil {
			logrus.Errorf("Failed to forward joined group event to webhook: %v", err)
		}
	}(evt, client)
}

// forwardJoinedGroupToWebhook forwards the JoinedGroup event to configured webhooks
func forwardJoinedGroupToWebhook(ctx context.Context, evt *events.JoinedGroup, deviceID string, client *whatsmeow.Client) error {
	// Get own JID to include in the payload
	ownJID := client.Store.ID
	if ownJID == nil {
		return fmt.Errorf("client store ID is nil")
	}

	payload := map[string]any{
		"chat_id": evt.JID.ToNonAD().String(),
		"type":    "join",
		"jids":    []string{ownJID.ToNonAD().String()},
		"reason":  evt.Reason, // "invite" if via invite link
	}

	// Include group name if available (GroupName.Name is embedded in GroupInfo)
	if evt.GroupName.Name != "" {
		payload["group_name"] = evt.GroupName.Name
	}

	body := map[string]any{
		"event":     "group.joined",
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_id"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, "group.joined")
}

// recordJoinedGroupSubject keeps the subject that arrives with a join. A join can
// be delivered late, after a rename, so it is used only when nothing newer is
// known: no rename, lookup result or running lookup is cached. Then it is cached
// for the group's first chat write and fills a placeholder row (a rejoined group).
func recordJoinedGroupSubject(ctx context.Context, evt *events.JoinedGroup, client *whatsmeow.Client) {
	subject := strings.TrimSpace(evt.GroupName.Name)
	storageID := groupNameCacheDeviceID(client)
	if subject == "" || storageID == "" {
		return
	}
	groupJID := evt.JID.ToNonAD().String()
	forgetNamelessGroup(storageID, groupJID)
	key := groupNameCacheKey{storageID, groupJID}
	// Serialize with the group's chat writes (StoreChatWithGroupSubject): the join
	// either is cached before a write reads the cache or fills the row it stored.
	mu := key.lock()
	mu.Lock()
	defer mu.Unlock()
	entry := groupNameCacheEntry{name: subject, expiresAt: time.Now().Add(groupNameCacheTTL)}
	for {
		existing, loaded := groupNameCache.LoadOrStore(key, entry)
		if !loaded {
			break
		}
		current := existing.(groupNameCacheEntry)
		if current.name != "" || current.awaitingStore || current.pending != nil {
			return // newer than the join, or about to be
		}
		// A lookup found no subject a moment ago; the join now has one.
		if groupNameCache.CompareAndSwap(key, current, entry) {
			break
		}
	}
	key.evictAtExpiry(entry)
	// FillGroupSubject replaces only a placeholder, so this cannot undo a rename.
	if instance, ok := DeviceFromContext(ctx); ok && instance != nil {
		if repo := instance.GetChatStorage(); repo != nil {
			if err := repo.FillGroupSubject(storageID, groupJID, subject); err != nil {
				logrus.Warnf("Failed to fill group subject for %s: %v", groupJID, err)
			}
		}
	}
}
