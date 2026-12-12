package whatsapp

import (
	"context"
	"fmt"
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
	body["event"] = EventTypeGroupParticipants
	body["timestamp"] = evt.Timestamp.Format(time.RFC3339)
	if deviceID != "" {
		body["device_jid"] = deviceID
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

			if err := forwardPayloadToConfiguredWebhooks(ctx, payload, EventTypeGroupParticipants); err != nil {
				logrus.Warnf("Failed to forward group %s event to webhook: %v", action.actionType, err)
			}
		}
	}

	if body := createGroupUpdatePayload(ctx, evt, deviceID, client); body != nil {
		if err := forwardPayloadToConfiguredWebhooks(ctx, body, EventTypeGroupInfo); err != nil {
			logrus.Warnf("Failed to forward group info change to webhook: %v", err)
		}
	}

	return nil
}

// createGroupUpdatePayload creates one group.info webhook payload for every setting
// change in the notification, listed in "changes". It returns nil when the
// notification only changed participants.
func createGroupUpdatePayload(ctx context.Context, evt *events.GroupInfo, deviceID string, client *whatsmeow.Client) map[string]any {
	payload := map[string]any{"chat_id": evt.JID.ToNonAD().String()}
	var changes []string
	if evt.Name != nil {
		changes = append(changes, "name")
		payload["name"] = evt.Name.Name
		if setBy := groupNameSetBy(ctx, evt.Name, client); setBy != "" {
			payload["name_set_by"] = setBy
		}
	}
	if evt.Topic != nil {
		changes = append(changes, "topic")
		payload["topic"] = evt.Topic.Topic
		payload["topic_deleted"] = evt.Topic.TopicDeleted
		if setBy := preferPhoneJID(ctx, evt.Topic.TopicSetByPN, evt.Topic.TopicSetBy, client); setBy != "" {
			payload["topic_set_by"] = setBy
		}
	}
	if evt.Locked != nil {
		changes = append(changes, "locked")
		payload["locked"] = evt.Locked.IsLocked
	}
	if evt.Announce != nil {
		changes = append(changes, "announce")
		payload["announce"] = evt.Announce.IsAnnounce
	}
	if evt.Ephemeral != nil {
		changes = append(changes, "ephemeral")
		timer := uint32(0)
		if evt.Ephemeral.IsEphemeral {
			timer = evt.Ephemeral.DisappearingTimer
		}
		payload["disappearing_timer"] = timer
	}
	if evt.MembershipApprovalMode != nil {
		changes = append(changes, "join_approval")
		payload["join_approval_required"] = evt.MembershipApprovalMode.IsJoinApprovalRequired
	}
	if evt.NewInviteLink != nil {
		changes = append(changes, "invite_link")
		payload["invite_link"] = *evt.NewInviteLink
	}
	if evt.Delete != nil {
		changes = append(changes, "deleted")
		payload["deleted"] = evt.Delete.Deleted
		if evt.Delete.DeleteReason != "" {
			payload["delete_reason"] = evt.Delete.DeleteReason
		}
	}
	if evt.Suspended || evt.Unsuspended {
		changes = append(changes, "suspended")
		payload["suspended"] = evt.Suspended
	}
	if len(changes) == 0 {
		return nil
	}
	payload["changes"] = changes
	if evt.Sender != nil || evt.SenderPN != nil {
		var pn, sender types.JID
		if evt.SenderPN != nil {
			pn = *evt.SenderPN
		}
		if evt.Sender != nil {
			sender = *evt.Sender
		}
		if changedBy := preferPhoneJID(ctx, pn, sender, client); changedBy != "" {
			payload["changed_by"] = changedBy
		}
	}
	return groupInfoBody(payload, evt.Timestamp, deviceID)
}

// createGroupPicturePayload reports a group photo change as group.info; profile
// photo changes of users are not forwarded.
func createGroupPicturePayload(ctx context.Context, evt *events.Picture, deviceID string, client *whatsmeow.Client) map[string]any {
	if evt.JID.Server != types.GroupServer {
		return nil
	}
	payload := map[string]any{
		"chat_id":         evt.JID.ToNonAD().String(),
		"changes":         []string{"picture"},
		"picture_removed": evt.Remove,
	}
	if !evt.Remove && evt.PictureID != "" {
		payload["picture_id"] = evt.PictureID
	}
	if changedBy := preferPhoneJID(ctx, types.EmptyJID, evt.Author, client); changedBy != "" {
		payload["changed_by"] = changedBy
	}
	return groupInfoBody(payload, evt.Timestamp, deviceID)
}

func groupInfoBody(payload map[string]any, timestamp time.Time, deviceID string) map[string]any {
	body := map[string]any{
		"event":     EventTypeGroupInfo,
		"payload":   payload,
		"timestamp": timestamp.Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}
	return body
}

// handleGroupPicture forwards a group photo change to the webhooks.
func handleGroupPicture(ctx context.Context, evt *events.Picture, deviceID string, client *whatsmeow.Client) {
	body := createGroupPicturePayload(ctx, evt, deviceID, client)
	if body == nil {
		return
	}
	go func() {
		webhookCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := forwardPayloadToConfiguredWebhooks(webhookCtx, body, EventTypeGroupInfo); err != nil {
			logrus.Errorf("Failed to forward group picture change to webhook: %v", err)
		}
	}()
}

// preferPhoneJID returns the phone number JID WhatsApp sent next to a LID, else the
// other JID resolved from its LID when possible. Returns "" when both are empty.
func preferPhoneJID(ctx context.Context, pn, other types.JID, client *whatsmeow.Client) string {
	if !pn.IsEmpty() {
		return pn.ToNonAD().String()
	}
	if other.IsEmpty() {
		return ""
	}
	return NormalizeJIDFromLID(ctx, other, client).ToNonAD().String()
}

// groupNameSetBy returns the JID of the user who set the group name, preferring the phone
// number JID that WhatsApp sends next to a LID. Returns "" when WhatsApp did not say who.
func groupNameSetBy(ctx context.Context, name *types.GroupName, client *whatsmeow.Client) string {
	return preferPhoneJID(ctx, name.NameSetByPN, name.NameSetBy, client)
}

// handleJoinedGroup handles the event when the connected device is added to a new group
func handleJoinedGroup(ctx context.Context, evt *events.JoinedGroup, deviceID string, client *whatsmeow.Client) {
	log.Infof("Joined group %s (reason: %s, type: %s)", evt.JID, evt.Reason, evt.Type)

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
		"event":     EventTypeGroupJoined,
		"payload":   payload,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	if deviceID != "" {
		body["device_jid"] = deviceID
	}

	return forwardPayloadToConfiguredWebhooks(ctx, body, EventTypeGroupJoined)
}
