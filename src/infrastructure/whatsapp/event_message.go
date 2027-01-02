package whatsapp

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

var reMention = regexp.MustCompile(`\B@\w+`)

// WebhookEvent is the top-level structure for webhook payloads
type WebhookEvent struct {
	Event     string         `json:"event"`
	DeviceJID string         `json:"device_jid"`
	Payload   map[string]any `json:"payload"`
}

type webhookContactPayload struct {
	DisplayName string `json:"display_name"`
	VCard       string `json:"vcard"`
	PhoneNumber string `json:"phone_number,omitempty"`
}

// isDualUploadCopy reports whether msg is the second copy WhatsApp sends for an
// HD photo or video (association types ending in _dual_upload). The parent
// already carries the media and caption, so only ordinary webhooks need the
// copy, not Chatwoot. msg is the event's message as whatsmeow delivers it: the
// copy may be wrapped in associatedChildMessage or sent as plain media. An
// envelope that also carries content of its own is not treated as a copy.
func isDualUploadCopy(msg *waE2E.Message) bool {
	a := utils.ExtractMessageAssociation(msg)
	return a != nil && utils.IsDualUploadAssociation(a.Type)
}

// forwardMessageToWebhook is a helper function to forward message event to webhook url
func forwardMessageToWebhook(ctx context.Context, client *whatsmeow.Client, evt *events.Message, preparedPoll ...*webhookPollPayload) error {
	webhookEvent := createWebhookEvent(ctx, client, evt, preparedPoll...)

	return forwardPayload(ctx, webhookEvent.body(), webhookEvent.Event, webhookOptions{skipChatwoot: isDualUploadCopy(evt.Message)})
}

// forwardUnavailableViewOnce reports a view-once message whose content WhatsApp
// keeps on the phone. Chatwoot is skipped: there is no content to post.
func forwardUnavailableViewOnce(ctx context.Context, evt *events.UndecryptableMessage, client *whatsmeow.Client) {
	// Same rule as handleWebhookForward: statuses never reach webhooks.
	if evt.Info.Chat.Server == types.BroadcastServer || evt.Info.Sender.Server == types.BroadcastServer {
		return
	}
	startMessageTask(ctx, messageWebhookSlots, MessageWebhookTimeout, func(ctx context.Context) {
		event := createWebhookEvent(ctx, client, &events.Message{Info: evt.Info, IsViewOnce: true})
		event.Payload["unavailable"] = true
		if err := forwardPayload(ctx, event.body(), event.Event, webhookOptions{skipChatwoot: true}); err != nil {
			logrus.Errorf("Failed to forward unavailable view-once message to webhook: %v", err)
		}
	})
}

// ForwardSentMessage sends a message this device sent through the API to the
// webhooks as a "message" event with is_from_me and source "api", when
// WHATSAPP_WEBHOOK_INCLUDE_OUTGOING is on. WhatsApp does not echo these sends back
// as events. Chatwoot is skipped: it already mirrors API sends itself.
func (hook *OutgoingWebhook) ForwardSentMessage(ctx context.Context, client *whatsmeow.Client, recipient types.JID, msg *waE2E.Message, resp whatsmeow.SendResponse) error {
	if hook == nil || !config.WhatsappWebhookIncludeOutgoing || client == nil || client.Store == nil || msg == nil {
		return nil
	}
	account, name := webhookAccount(ctx, client)
	if account.IsEmpty() {
		return nil
	}
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     recipient.ToNonAD(),
				Sender:   account,
				IsFromMe: true,
				IsGroup:  recipient.Server == types.GroupServer,
			},
			ID:        resp.ID,
			Timestamp: resp.Timestamp,
			PushName:  name,
		},
		Message: msg,
	}
	webhookEvent := createWebhookEvent(ctx, client, evt)
	webhookEvent.Payload["source"] = "api"
	return forwardPayload(ctx, webhookEvent.body(), webhookEvent.Event, webhookOptions{outgoing: hook, skipChatwoot: true})
}

// body wraps the event in the webhook envelope; timestamp sits at the top level
// as in every other event, next to the copy inside the payload.
func (e *WebhookEvent) body() map[string]any {
	return map[string]any{
		"event":      e.Event,
		"device_jid": e.DeviceJID,
		"timestamp":  e.Payload["timestamp"],
		"payload":    e.Payload,
	}
}

func isReactionMessage(evt *events.Message) bool {
	if evt == nil || evt.Message == nil {
		return false
	}

	return utils.UnwrapMessage(evt.Message).GetReactionMessage() != nil
}

// An acknowledged message can reach its webhook after a remote logout has
// cleared the client's identity and contact store. Keep the admitted sender.
func webhookAccount(ctx context.Context, client *whatsmeow.Client) (types.JID, string) {
	if slot, _ := DeviceFromContext(ctx); slot != nil {
		if sender := slot.PairedSender(); sender != nil && sender.GetClient() == client {
			return sender.accountJID(), sender.DisplayName()
		}
		return types.EmptyJID, ""
	}
	if client == nil || client.Store == nil {
		return types.EmptyJID, ""
	}
	return client.Store.GetJID().ToNonAD(), client.Store.PushName
}

func createWebhookEvent(ctx context.Context, client *whatsmeow.Client, evt *events.Message, preparedPoll ...*webhookPollPayload) *WebhookEvent {
	account, _ := webhookAccount(ctx, client)
	event := &WebhookEvent{DeviceJID: NormalizeJIDFromLID(ctx, account, client).ToNonAD().String()}
	event.Event, event.Payload = buildEventPayload(ctx, client, evt, preparedPoll...)
	if config.WhatsappWebhookIncludeRaw {
		event.Payload["raw"] = rawMessagePayload(evt)
	}
	return event
}

// rawMessagePayload is opt-in because whatsmeow's message carries media keys,
// direct paths and thumbnails that the parsed fields leave out. API sends keep
// their view-once wrapper, so unwrap like the parsed payload does.
func rawMessagePayload(evt *events.Message) map[string]any {
	raw := map[string]any{"info": evt.Info}
	msg := utils.UnwrapMessage(evt.Message)
	child := evt.Message.GetAssociatedChildMessage()
	// Keep the associatedChildMessage envelope: it holds the full link to the
	// parent (messageAssociation, with messageIndex).
	if child != nil {
		msg = evt.Message
	}
	// A sender-key distribution is the group's Signal key, never message content.
	if child != nil || msg.GetSenderKeyDistributionMessage() != nil || msg.GetFastRatchetKeySenderKeyDistributionMessage() != nil {
		msg = proto.Clone(msg).(*waE2E.Message)
		for _, m := range []*waE2E.Message{msg, msg.GetAssociatedChildMessage().GetMessage()} {
			if m != nil {
				m.SenderKeyDistributionMessage, m.FastRatchetKeySenderKeyDistributionMessage = nil, nil
			}
		}
	}
	if message, err := protojson.Marshal(msg); err == nil {
		raw["message"] = json.RawMessage(message)
	} else {
		logrus.Warnf("Omitting raw content of message %s: %v", sanitizeLogText(evt.Info.ID), err)
	}
	return raw
}

func buildEventPayload(ctx context.Context, client *whatsmeow.Client, evt *events.Message, preparedPoll ...*webhookPollPayload) (string, map[string]any) {
	payload := make(map[string]any)

	msg := utils.UnwrapMessage(evt.Message)

	// Common fields for all message types
	payload["id"] = evt.Info.ID
	payload["timestamp"] = evt.Info.Timestamp.Format(time.RFC3339)
	payload["is_from_me"] = evt.Info.IsFromMe

	// Build from/from_lid fields
	buildFromFields(ctx, client, evt, payload)
	addSenderDisplayName(ctx, client, payload, evt.Info.IsFromMe, evt.Info.PushName)

	// Set from_name (pushname)
	if pushname := evt.Info.PushName; pushname != "" {
		payload["from_name"] = pushname
	}
	buildBusinessFields(evt, payload)

	// Check for protocol messages (revoke, edit)
	if protocolMessage := msg.GetProtocolMessage(); protocolMessage != nil {
		protocolType := protocolMessage.GetType().String()

		switch protocolType {
		case "REVOKE":
			if key := protocolMessage.GetKey(); key != nil {
				payload["revoked_message_id"] = key.GetID()
				payload["revoked_from_me"] = key.GetFromMe()
				if key.GetRemoteJID() != "" {
					payload["revoked_chat"] = key.GetRemoteJID()
				}
			}
			return EventTypeMessageRevoked, payload

		case "MESSAGE_EDIT":
			if key := protocolMessage.GetKey(); key != nil {
				payload["original_message_id"] = key.GetID()
			}
			if editedMessage := protocolMessage.GetEditedMessage(); editedMessage != nil {
				if editedText := editedMessage.GetExtendedTextMessage(); editedText != nil {
					payload["body"] = editedText.GetText()
				} else if editedConv := editedMessage.GetConversation(); editedConv != "" {
					payload["body"] = editedConv
				}
			}
			return EventTypeMessageEdited, payload
		}
	}

	// Check for reaction message
	if reactionMessage := msg.GetReactionMessage(); reactionMessage != nil {
		payload["reaction"] = reactionMessage.GetText()
		if reactionMessage.GetText() == "" {
			if removed := removedReactionEmojiFromContext(ctx); removed != "" {
				payload["removed_reaction"] = removed
			}
		}
		if key := reactionMessage.GetKey(); key != nil {
			payload["reacted_message_id"] = key.GetID()
		}
		return EventTypeMessageReaction, payload
	}

	// Regular message - build body and media fields
	buildMessageBody(ctx, client, evt, payload)
	recognized := buildMessageContent(ctx, client, evt, msg, payload)

	if len(preparedPoll) > 0 && preparedPoll[0] != nil {
		payload["poll"] = preparedPoll[0]
		if _, hasBody := payload["body"]; !hasBody {
			payload["body"] = pollWebhookBody(preparedPoll[0])
		}
	}

	// A nil message is an unavailable view-once: there is no type to recognize.
	if msg != nil && !recognized && payload["body"] == nil {
		// Field names identify unsupported kinds without disclosing message
		// contents, media URLs or decryption keys.
		logrus.Warnf("Unrecognized message type from %s (id=%s): populated proto fields=%v", sanitizeLogText(evt.Info.Sender.String()), sanitizeLogText(evt.Info.ID), populatedMessageFields(msg))
	}

	return EventTypeMessage, payload
}

// populatedMessageFields lists the proto field names set on msg (e.g.
// "interactiveMessage", "templateMessage"), using reflection purely for
// field descriptors — never field values — so this is safe to log at warn
// level even though the message itself may carry customer content.
func populatedMessageFields(msg *waE2E.Message) []string {
	if msg == nil {
		return nil
	}
	var names []string
	msg.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		names = append(names, string(fd.Name()))
		return true
	})
	return names
}

func buildFromFields(ctx context.Context, client *whatsmeow.Client, evt *events.Message, payload map[string]any) {
	chatJID := evt.Info.Chat.ToNonAD()
	if chatJID.Server == "lid" {
		payload["chat_lid"] = chatJID.String()
		chatJID = NormalizeJIDFromLID(ctx, chatJID, client).ToNonAD()
	}
	payload["chat_id"] = chatJID.String()

	senderJID := evt.Info.Sender
	if senderJID.Server == "lid" {
		payload["from_lid"] = senderJID.ToNonAD().String()
	}

	normalizedSenderJID := NormalizeJIDFromLID(ctx, senderJID, client)
	payload["from"] = normalizedSenderJID.ToNonAD().String()
}

// buildBusinessFields exposes optional upstream verified-name certificate fields
// on incoming messages. Certificate absence does not establish account type,
// and the raw verification level does not guarantee an official badge.
func buildBusinessFields(evt *events.Message, payload map[string]any) {
	if evt.Info.IsFromMe || evt.Info.VerifiedName == nil {
		return
	}
	payload["is_business"] = true
	if name := evt.Info.VerifiedName.Details.GetVerifiedName(); name != "" {
		payload["verified_name"] = name
	}
	if level := evt.Info.VerifiedName.VerifiedLevel; level != "" {
		payload["verified_level"] = level
	}
}

func buildMessageBody(ctx context.Context, client *whatsmeow.Client, evt *events.Message, payload map[string]any) {
	message := utils.BuildEventMessage(evt)

	// Replace LID mentions with phone numbers in text
	if message.Text != "" {
		payload["body"] = replaceLIDMentions(ctx, client, message.Text)
	}

	// Fallback: extract caption from media messages if no text body was set.
	// Captions carry @mentions too, so they get the same LID replacement.
	if _, hasBody := payload["body"]; !hasBody {
		msg := utils.UnwrapMessage(evt.Message)
		if caption := utils.ExtractMediaCaption(msg); caption != "" {
			payload["body"] = replaceLIDMentions(ctx, client, caption)
		}
	}

	// Add reply context if present
	if message.RepliedId != "" {
		payload["replied_to_id"] = message.RepliedId
	}
	if message.QuotedMessage != "" {
		payload["quoted_body"] = message.QuotedMessage
	}
	if message.RepliedSender != "" {
		addJIDField(ctx, client, payload, "replied_to_sender", message.RepliedSender)
	}

	buildMentionFields(ctx, client, evt, payload)
}

// replaceLIDMentions rewrites @<lid> tags in text to @<phone> where the LID
// store knows the phone number, leaving any it cannot resolve as they are.
// Each complete tag is replaced in place, so a resolved tag never rewrites the
// prefix of a longer one.
func replaceLIDMentions(ctx context.Context, client *whatsmeow.Client, text string) string {
	if text == "" || client == nil || client.Store == nil || client.Store.LIDs == nil {
		return text
	}
	resolved := make(map[string]string)
	return reMention.ReplaceAllStringFunc(text, func(tag string) string {
		if replacement, ok := resolved[tag]; ok {
			return replacement
		}
		replacement := tag
		lid, err := types.ParseJID(tag[1:] + "@lid")
		if err != nil {
			logrus.Errorf("Error when parse jid: %v", err)
		} else {
			pn, err := client.Store.LIDs.GetPNForLID(ctx, lid)
			if err != nil {
				logrus.Errorf("Error when get pn for lid %s: %v", lid.ToNonAD().String(), err)
			}
			if !pn.IsEmpty() {
				replacement = "@" + pn.User
			}
		}
		resolved[tag] = replacement
		return replacement
	})
}

// addJIDField sets payload[key] to the JID with a LID resolved to its phone
// JID where the store knows it, and payload[key+"_lid"] to the LID, the same
// convention as from/from_lid. An unparseable JID is skipped.
func addJIDField(ctx context.Context, client *whatsmeow.Client, payload map[string]any, key, raw string) {
	jid, err := types.ParseJID(raw)
	if err != nil || jid.IsEmpty() {
		return
	}
	if jid.Server == types.HiddenUserServer {
		payload[key+"_lid"] = jid.ToNonAD().String()
	}
	payload[key] = NormalizeJIDFromLID(ctx, jid, client).ToNonAD().String()
}

// buildMentionFields adds the JIDs a message @mentions: "mentions" holds them
// with LIDs resolved to phone JIDs where known, and "mentions_lid" the LIDs
// as sent, mirroring from/from_lid. Duplicates are dropped and order is kept;
// both keys are omitted when nothing is mentioned. "mentions_everyone" is true
// when the message mentions the whole group, and omitted otherwise.
//
// "group_mentions" lists the community groups a message @mentions.
func buildMentionFields(ctx context.Context, client *whatsmeow.Client, evt *events.Message, payload map[string]any) {
	var mentions, lids []string
	seen := make(map[string]bool)
	seenLID := make(map[string]bool)
	for _, raw := range utils.ExtractMentionedJIDs(evt.Message) {
		jid, err := types.ParseJID(raw)
		if err != nil || jid.IsEmpty() {
			continue
		}
		if jid.Server == types.HiddenUserServer {
			if lid := jid.ToNonAD().String(); !seenLID[lid] {
				seenLID[lid] = true
				lids = append(lids, lid)
			}
		}
		if resolved := NormalizeJIDFromLID(ctx, jid, client).ToNonAD().String(); !seen[resolved] {
			seen[resolved] = true
			mentions = append(mentions, resolved)
		}
	}
	if len(mentions) > 0 {
		payload["mentions"] = mentions
	}
	if len(lids) > 0 {
		payload["mentions_lid"] = lids
	}
	if utils.MentionsEveryone(evt.Message) {
		payload["mentions_everyone"] = true
	}
	var groups []string
	for _, group := range utils.ExtractContextInfo(utils.UnwrapMessage(evt.Message)).GetGroupMentions() {
		raw := group.GetGroupJID()
		jid, err := types.ParseJID(raw)
		if err != nil || jid.Server != types.GroupServer || jid.User == "" || jid.ToNonAD().String() != raw {
			continue
		}
		if !slices.Contains(groups, raw) {
			groups = append(groups, raw)
		}
	}
	if len(groups) > 0 {
		payload["group_mentions"] = groups
	}
}

// Content builders register a type as they handle it. A failed download
// still identifies the message, without exposing a broken attachment.
func buildMessageContent(ctx context.Context, client *whatsmeow.Client, evt *events.Message, msg *waE2E.Message, payload map[string]any) bool {
	recognized := false
	put := func(key string, value any) {
		recognized = true
		if value != nil {
			payload[key] = value
		}
	}
	isGroupStatus := utils.IsGroupStatus(evt.Message)
	download := config.WhatsappAutoDownloadMedia && !(isGroupStatus && config.WhatsappIgnoreStatusMedia)
	buildMediaFields(ctx, client, msg, put, evt.Info.ID, download)
	buildOtherMessageTypes(msg, put)

	if isGroupStatus {
		payload["is_group_status"] = true
	}

	if evt.IsViewOnce {
		payload["view_once"] = true
	}

	if utils.BuildForwarded(evt) {
		payload["forwarded"] = true
	}

	if referral := utils.ExtractExternalAdReply(msg); referral != nil {
		payload["referral"] = referral
	}

	addMessageAssociation(evt, msg, payload)
	addMessageMetadataFields(ctx, client, msg, payload)
	return recognized
}

// A message tied to another one (an album item, a motion photo's clip, an HD
// copy, ...) carries the parent's ID and the kind of link, so consumers can
// pair or drop it. Album items also keep their historical album_id field.
func addMessageAssociation(evt *events.Message, msg *waE2E.Message, payload map[string]any) {
	if msg.GetAlbumMessage() != nil {
		return
	}
	association := utils.ExtractMessageAssociation(evt.Message)
	if association == nil {
		return
	}
	payload["association"] = map[string]any{"type": association.Type, "parent_id": association.ParentID}
	if association.Type == strings.ToLower(waE2E.MessageAssociation_MEDIA_ALBUM.String()) {
		payload["album_id"] = association.ParentID
	}
}

func buildMediaFields(ctx context.Context, client *whatsmeow.Client, msg *waE2E.Message, put func(string, any), messageID string, download bool) {
	add := func(key string, media whatsmeow.DownloadableMessage, reference map[string]any) {
		if !download {
			put(key, reference)
			return
		}
		// Keep the body and caption when an attachment has expired.
		extracted, err := utils.ExtractMedia(ctx, client, config.PathMedia, media)
		if err != nil {
			logrus.Errorf("Failed to download %s for message %s: %v", key, sanitizeLogText(messageID), utils.MediaErrorForLog(err))
			put(key, nil)
			return
		}
		put(key, buildAutoDownloadPayload(extracted))
	}

	if media := msg.GetAudioMessage(); media != nil {
		add("audio", media, map[string]any{"url": media.GetURL()})
	}
	if media := msg.GetDocumentMessage(); media != nil {
		add("document", media, map[string]any{"url": media.GetURL(), "filename": media.GetFileName()})
	}
	if media := msg.GetImageMessage(); media != nil {
		add("image", media, map[string]any{"url": media.GetURL(), "caption": media.GetCaption()})
	}
	if media := msg.GetStickerMessage(); media != nil {
		add("sticker", media, map[string]any{"url": media.GetURL()})
	}
	if media := msg.GetVideoMessage(); media != nil {
		add("video", media, map[string]any{"url": media.GetURL(), "caption": media.GetCaption()})
	}
	if media := msg.GetPtvMessage(); media != nil {
		add("video_note", media, map[string]any{"url": media.GetURL(), "caption": media.GetCaption()})
	}

	if mediaPaths := collectInteractiveMedia(ctx, client, msg.GetInteractiveMessage(), messageID); len(mediaPaths) > 0 {
		// Stored separately from the singular image/video/document fields
		// above (rather than reusing them) because a carousel can carry
		// media on *every* card: reusing those fields would have each card's
		// extraction silently overwrite the previous one, dropping all but
		// the last image. []string (not a proto or map) survives the JSON
		// round-trip the Chatwoot forward retry queue performs, same
		// reasoning as the "interactive" field below.
		put("interactive_media", mediaPaths)
	}
}

// collectInteractiveMedia extracts every image/video/document reachable from
// an InteractiveMessage: the root header (common for marketing CTA messages —
// a product photo above the button) and, recursively, each carousel card's
// own header (a carousel's cards are themselves full InteractiveMessage
// values). Without this, buildMediaFields only looks at the top-level
// message — which is empty for InteractiveMessage, since it's a distinct
// oneof case from GetImageMessage()/GetVideoMessage()/GetDocumentMessage() —
// so header media silently never reached Chatwoot. Returns nil when
// WHATSAPP_AUTO_DOWNLOAD_MEDIA is disabled: as with top-level media, a
// URL-only reference isn't something Chatwoot can fetch itself, so there's
// nothing usable to attach (see extractMediaPath in webhook_forward.go).
// header.GetLocationMessage()/GetProductMessage()/GetJPEGThumbnail() are not
// handled: no existing payload field/attachment path covers them here.
func collectInteractiveMedia(ctx context.Context, client *whatsmeow.Client, im *waE2E.InteractiveMessage, messageID string) []string {
	if im == nil || !config.WhatsappAutoDownloadMedia {
		return nil
	}

	var paths []string
	header := im.GetHeader()
	var media whatsmeow.DownloadableMessage
	switch {
	case header.GetImageMessage() != nil:
		media = header.GetImageMessage()
	case header.GetVideoMessage() != nil:
		media = header.GetVideoMessage()
	case header.GetDocumentMessage() != nil:
		media = header.GetDocumentMessage()
	}
	if media != nil {
		if extracted, err := utils.ExtractMedia(ctx, client, config.PathMedia, media); err != nil {
			logrus.Errorf("Failed to download interactive header for message %s: %v", sanitizeLogText(messageID), utils.MediaErrorForLog(err))
		} else {
			paths = append(paths, extracted.MediaPath)
		}
	}
	for _, card := range im.GetCarouselMessage().GetCards() {
		paths = append(paths, collectInteractiveMedia(ctx, client, card, messageID)...)
	}
	return paths
}

// buildAutoDownloadPayload builds the media payload for auto-downloaded media.
// Returns just the path string if no caption (backward compatible), or a map with path+caption.
func buildAutoDownloadPayload(extracted utils.ExtractedMedia) any {
	if extracted.Caption != "" {
		return map[string]any{
			"path":    extracted.MediaPath,
			"caption": extracted.Caption,
		}
	}
	return extracted.MediaPath
}

func buildOtherMessageTypes(msg *waE2E.Message, put func(string, any)) {
	if album := msg.GetAlbumMessage(); album != nil {
		put("album", map[string]any{
			"expected_image_count": album.GetExpectedImageCount(),
			"expected_video_count": album.GetExpectedVideoCount(),
		})
	}

	if contactMessage := msg.GetContactMessage(); contactMessage != nil {
		put("contact", buildWebhookContactPayload(contactMessage))
	}

	if contactsArrayMessage := msg.GetContactsArrayMessage(); contactsArrayMessage != nil {
		put("contacts_array", buildWebhookContactsArrayPayload(contactsArrayMessage.GetContacts()))
	}

	if list := msg.GetListMessage(); list != nil {
		put("list", buildWebhookList(list))
	}

	if live := msg.GetLiveLocationMessage(); live != nil {
		fields := webhookCoordinates(live.DegreesLatitude, live.DegreesLongitude, live.AccuracyInMeters, live.SpeedInMps, live.DegreesClockwiseFromMagneticNorth)
		putWebhookField(fields, "caption", live.Caption)
		putWebhookField(fields, "sequence_number", live.SequenceNumber)
		putWebhookField(fields, "time_offset", live.TimeOffset)
		put("live_location", fields)
	}

	if loc := msg.GetLocationMessage(); loc != nil {
		fields := webhookCoordinates(loc.DegreesLatitude, loc.DegreesLongitude, loc.AccuracyInMeters, loc.SpeedInMps, loc.DegreesClockwiseFromMagneticNorth)
		putWebhookField(fields, "name", loc.Name)
		putWebhookField(fields, "address", loc.Address)
		putWebhookField(fields, "url", loc.URL)
		putWebhookField(fields, "is_live", loc.IsLive)
		putWebhookField(fields, "comment", loc.Comment)
		put("location", fields)
	}

	if order := utils.ExtractOrder(msg); order != nil {
		put("order", order)
	}

	if template := utils.BuildTemplatePayload(msg); template != nil {
		put("template", *template)
	}
	if buttons := utils.BuildButtonsPayload(msg); buttons != nil {
		put("buttons", *buttons)
	}
	if product := utils.BuildProductPayload(msg); product != nil {
		put("product", *product)
	}
	if selection := utils.BuildSelectionPayload(msg); selection != nil {
		put("selection", *selection)
	}

	if interactiveMessage := msg.GetInteractiveMessage(); interactiveMessage != nil {
		// Business/Cloud API messages with native buttons (cta_url "visit
		// website", cta_call, single/multi-select, etc.) arrive as this type
		// instead of Conversation/ExtendedTextMessage. body carries the same
		// summary, but buildChatwootMessageContent forwards this copy without
		// its markdown pass.
		//
		// Rendered to a string here, not stored as the raw proto: a failed
		// live forward gets re-marshaled through JSON for the retry queue
		// (see enqueueChatwootForwardRetry/replayChatwootForwardEvent), which
		// turns *waE2E.InteractiveMessage into a generic map[string]any.
		put("interactive", utils.FormatInteractiveMessageSummary(interactiveMessage))
	}
}

func buildWebhookContactPayload(contact *waE2E.ContactMessage) webhookContactPayload {
	if contact == nil {
		return webhookContactPayload{}
	}

	vcard := contact.GetVcard()
	return webhookContactPayload{
		DisplayName: contact.GetDisplayName(),
		VCard:       vcard,
		PhoneNumber: utils.ExtractPhoneFromVCard(vcard),
	}
}

func buildWebhookContactsArrayPayload(contacts []*waE2E.ContactMessage) []webhookContactPayload {
	result := make([]webhookContactPayload, 0, len(contacts))
	for _, contact := range contacts {
		if contact == nil {
			continue
		}
		result = append(result, buildWebhookContactPayload(contact))
	}
	return result
}
