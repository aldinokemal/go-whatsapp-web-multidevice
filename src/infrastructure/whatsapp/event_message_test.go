package whatsapp

import (
	"context"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/assert"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waVnameCert"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestBuildEventPayloadIncludesIsFromMe(t *testing.T) {
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("123", types.DefaultUserServer),
				IsFromMe: true,
			},
			ID:        "MSG123",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			Conversation: protoString("hello"),
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessage {
		t.Fatalf("expected event type %s, got %s", EventTypeMessage, eventType)
	}
	if value, ok := payload["is_from_me"]; !ok {
		t.Fatalf("expected is_from_me in payload")
	} else if isFromMe, ok := value.(bool); !ok || !isFromMe {
		t.Fatalf("expected is_from_me=true, got %v", value)
	}
}

func TestBuildEventPayloadBusinessFields(t *testing.T) {
	businessName := "Acme Store"
	newEvent := func(isFromMe bool, verified *types.VerifiedName) *events.Message {
		return &events.Message{
			Info: types.MessageInfo{
				MessageSource: types.MessageSource{
					Chat:     types.NewJID("123", types.DefaultUserServer),
					Sender:   types.NewJID("123", types.DefaultUserServer),
					IsFromMe: isFromMe,
				},
				ID:           "MSG123",
				Timestamp:    time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
				VerifiedName: verified,
			},
			Message: &waE2E.Message{Conversation: protoString("hello")},
		}
	}
	withName := &types.VerifiedName{
		Details: &waVnameCert.VerifiedNameCertificate_Details{VerifiedName: &businessName},
	}
	official := &types.VerifiedName{
		Details:       &waVnameCert.VerifiedNameCertificate_Details{VerifiedName: &businessName},
		VerifiedLevel: "high",
	}

	tests := []struct {
		name         string
		evt          *events.Message
		wantBusiness bool
		wantName     string
		wantLevel    string
	}{
		{name: "regular sender", evt: newEvent(false, nil)},
		{name: "business sender", evt: newEvent(false, withName), wantBusiness: true, wantName: businessName},
		{name: "business sender without details", evt: newEvent(false, &types.VerifiedName{}), wantBusiness: true},
		{name: "officially verified business", evt: newEvent(false, official), wantBusiness: true, wantName: businessName, wantLevel: "high"},
		{name: "own message", evt: newEvent(true, withName)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, payload := buildEventPayload(context.Background(), nil, tt.evt)

			isBusiness, ok := payload["is_business"]
			assert.Equal(t, tt.wantBusiness, ok)
			if tt.wantBusiness {
				assert.Equal(t, true, isBusiness)
			}

			name, ok := payload["verified_name"]
			assert.Equal(t, tt.wantName != "", ok)
			if tt.wantName != "" {
				assert.Equal(t, tt.wantName, name)
			}

			level, ok := payload["verified_level"]
			assert.Equal(t, tt.wantLevel != "", ok)
			if tt.wantLevel != "" {
				assert.Equal(t, tt.wantLevel, level)
			}
		})
	}
}

func TestBuildEventPayloadIncludesPreparedPollAndStableBody(t *testing.T) {
	selected := []string{"Sushi"}
	hashes := []string{pollOptionHash("Sushi")}
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("120363000000", types.GroupServer),
				Sender: types.NewJID("628222", types.DefaultUserServer),
			},
			ID:        "VOTE-1",
			Timestamp: time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{PollUpdateMessage: &waE2E.PollUpdateMessage{}},
	}
	poll := &webhookPollPayload{
		Type:                 "vote",
		PollID:               "POLL-1",
		Question:             "Lunch?",
		SelectedOptions:      &selected,
		SelectedOptionHashes: &hashes,
		ResolutionStatus:     pollResolutionResolved,
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt, poll)
	if eventType != EventTypeMessage {
		t.Fatalf("event type = %q, want %q", eventType, EventTypeMessage)
	}
	if payload["poll"] != poll {
		t.Fatalf("poll payload = %#v, want prepared payload", payload["poll"])
	}
	if payload["body"] != "Poll vote: Sushi" {
		t.Fatalf("body = %v, want stable poll summary", payload["body"])
	}
}

func TestBuildEventPayloadRevokedIncludesIsFromMe(t *testing.T) {
	key := &waCommon.MessageKey{
		RemoteJID: protoString("123@s.whatsapp.net"),
		FromMe:    protoBool(true),
		ID:        protoString("REV123"),
	}
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("123", types.DefaultUserServer),
				IsFromMe: true,
			},
			ID:        "MSG124",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ProtocolMessage: &waE2E.ProtocolMessage{
				Type: protoProtocolMessageType(waE2E.ProtocolMessage_REVOKE),
				Key:  key,
			},
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessageRevoked {
		t.Fatalf("expected event type %s, got %s", EventTypeMessageRevoked, eventType)
	}
	if value, ok := payload["is_from_me"]; !ok {
		t.Fatalf("expected is_from_me in payload")
	} else if isFromMe, ok := value.(bool); !ok || !isFromMe {
		t.Fatalf("expected is_from_me=true, got %v", value)
	}
}

func TestBuildEventPayloadReactionIncludesTargetMessageID(t *testing.T) {
	evt := reactionEventForTest("reaction-event-1", "MSG100", "\U0001f44d")

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessageReaction {
		t.Fatalf("expected event type %s, got %s", EventTypeMessageReaction, eventType)
	}
	if got := payload["reaction"]; got != "\U0001f44d" {
		t.Fatalf("expected reaction payload, got %v", got)
	}
	if got := payload["reacted_message_id"]; got != "MSG100" {
		t.Fatalf("expected reacted message id MSG100, got %v", got)
	}
}

func TestBuildEventPayloadReactionWithoutKeyDoesNotPanic(t *testing.T) {
	evt := reactionEventForTest("reaction-event-2", "MSG101", "\U0001f44d")
	evt.Message.ReactionMessage.Key = nil

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessageReaction {
		t.Fatalf("expected event type %s, got %s", EventTypeMessageReaction, eventType)
	}
	if _, ok := payload["reacted_message_id"]; ok {
		t.Fatalf("expected no reacted_message_id when reaction key is missing")
	}
}

func protoString(value string) *string {
	return &value
}

func protoBool(value bool) *bool {
	return &value
}

func protoProtocolMessageType(value waE2E.ProtocolMessage_Type) *waE2E.ProtocolMessage_Type {
	return &value
}

// disableAutoDownloadMedia turns media auto-download off for one test and
// restores the previous setting when it ends.
func disableAutoDownloadMedia(t *testing.T) {
	t.Helper()
	previous := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = previous })
}

func TestMessageContentDistinguishesFailedMediaFromUnknownKinds(t *testing.T) {
	originalDownload, originalPath := config.WhatsappAutoDownloadMedia, config.PathMedia
	config.WhatsappAutoDownloadMedia, config.PathMedia = true, t.TempDir()
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia, config.PathMedia = originalDownload, originalPath })

	evt := businessEvent("expired", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}})
	payload := map[string]any{}
	assert.True(t, buildMessageContent(t.Context(), nil, evt, evt.Message, payload))
	assert.NotContains(t, payload, "image")
	evt.Message = &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{}}
	assert.False(t, buildMessageContent(t.Context(), nil, evt, evt.Message, payload))
}

func TestBuildEventPayloadImageWithCaption(t *testing.T) {
	disableAutoDownloadMedia(t)
	caption := "Check this out!"
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG200",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{
				Caption: &caption,
			},
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessage {
		t.Fatalf("expected event type %s, got %s", EventTypeMessage, eventType)
	}
	body, ok := payload["body"]
	if !ok {
		t.Fatal("expected body in payload for image with caption")
	}
	if body != "Check this out!" {
		t.Fatalf("expected body='Check this out!', got %v", body)
	}
}

func TestBuildEventPayloadVideoWithCaption(t *testing.T) {
	disableAutoDownloadMedia(t)
	caption := "Watch this video"
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG201",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{
				Caption: &caption,
			},
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessage {
		t.Fatalf("expected event type %s, got %s", EventTypeMessage, eventType)
	}
	body, ok := payload["body"]
	if !ok {
		t.Fatal("expected body in payload for video with caption")
	}
	if body != "Watch this video" {
		t.Fatalf("expected body='Watch this video', got %v", body)
	}
}

func TestBuildEventPayloadImageWithoutCaption(t *testing.T) {
	disableAutoDownloadMedia(t)
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG202",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{},
		},
	}

	_, payload := buildEventPayload(context.Background(), nil, evt)
	if _, ok := payload["body"]; ok {
		t.Fatal("expected no body in payload for image without caption")
	}
}

func TestBuildEventPayloadDocumentWithCaption(t *testing.T) {
	disableAutoDownloadMedia(t)
	caption := "Important document"
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG203",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			DocumentMessage: &waE2E.DocumentMessage{
				Caption: &caption,
			},
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	if eventType != EventTypeMessage {
		t.Fatalf("expected event type %s, got %s", EventTypeMessage, eventType)
	}
	body, ok := payload["body"]
	if !ok {
		t.Fatal("expected body in payload for document with caption")
	}
	if body != "Important document" {
		t.Fatalf("expected body='Important document', got %v", body)
	}
}

func TestBuildEventPayloadQuotedBodyUsesQuotedCaption(t *testing.T) {
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() {
		config.WhatsappAutoDownloadMedia = oldAutoDownload
	})

	tests := []struct {
		name           string
		quotedMessage  func(*string) *waE2E.Message
		wantQuotedBody string
	}{
		{
			name: "uses quoted image caption",
			quotedMessage: func(caption *string) *waE2E.Message {
				return &waE2E.Message{
					ImageMessage: &waE2E.ImageMessage{
						Caption: caption,
					},
				}
			},
			wantQuotedBody: "Launch checklist",
		},
		{
			name: "uses quoted document caption",
			quotedMessage: func(caption *string) *waE2E.Message {
				return &waE2E.Message{
					DocumentMessage: &waE2E.DocumentMessage{
						Caption: caption,
					},
				}
			},
			wantQuotedBody: "Project brief",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replyText := "Thanks for the update"
			quotedCaption := tt.wantQuotedBody
			evt := &events.Message{
				Info: types.MessageInfo{
					MessageSource: types.MessageSource{
						Chat:     types.NewJID("123", types.DefaultUserServer),
						Sender:   types.NewJID("456", types.DefaultUserServer),
						IsFromMe: false,
					},
					ID:        "MSG206",
					Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
				},
				Message: &waE2E.Message{
					ExtendedTextMessage: &waE2E.ExtendedTextMessage{
						Text: &replyText,
						ContextInfo: &waE2E.ContextInfo{
							StanzaID:      protoString("QUOTE206"),
							QuotedMessage: tt.quotedMessage(&quotedCaption),
						},
					},
				},
			}

			eventType, payload := buildEventPayload(context.Background(), nil, evt)
			assert.Equal(t, EventTypeMessage, eventType)
			assert.Contains(t, payload, "quoted_body")
			assert.Equal(t, tt.wantQuotedBody, payload["quoted_body"])
		})
	}
}

func TestBuildEventPayloadContactIncludesPhoneNumber(t *testing.T) {
	name := "Alice"
	vcard := "BEGIN:VCARD\nVERSION:3.0\nN:;Alice;;;\nFN:Alice\nTEL;type=Mobile:+62 812 3456 7890\nEND:VCARD"
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG204",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ContactMessage: &waE2E.ContactMessage{
				DisplayName: &name,
				Vcard:       &vcard,
			},
		},
	}

	_, payload := buildEventPayload(context.Background(), nil, evt)

	contact, ok := payload["contact"].(webhookContactPayload)
	if !ok {
		t.Fatalf("expected contact payload to be webhookContactPayload, got %T", payload["contact"])
	}
	if contact.DisplayName != "Alice" {
		t.Fatalf("expected display name Alice, got %q", contact.DisplayName)
	}
	if contact.PhoneNumber != "+62 812 3456 7890" {
		t.Fatalf("expected phone number from vCard, got %q", contact.PhoneNumber)
	}
}

func TestBuildEventPayloadContactsArrayIncludesPhoneNumbers(t *testing.T) {
	nameOne := "Alice"
	vcardOne := "BEGIN:VCARD\nVERSION:3.0\nN:;Alice;;;\nFN:Alice\nTEL;type=Mobile:+62 812 3456 7890\nEND:VCARD"
	nameTwo := "Bob"
	vcardTwo := "BEGIN:VCARD\nVERSION:3.0\nN:;Bob;;;\nFN:Bob\nTEL;type=Mobile:+62 813 9876 5432\nEND:VCARD"
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:     types.NewJID("123", types.DefaultUserServer),
				Sender:   types.NewJID("456", types.DefaultUserServer),
				IsFromMe: false,
			},
			ID:        "MSG205",
			Timestamp: time.Date(2026, time.February, 8, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ContactsArrayMessage: &waE2E.ContactsArrayMessage{
				Contacts: []*waE2E.ContactMessage{
					{
						DisplayName: &nameOne,
						Vcard:       &vcardOne,
					},
					{
						DisplayName: &nameTwo,
						Vcard:       &vcardTwo,
					},
				},
			},
		},
	}

	_, payload := buildEventPayload(context.Background(), nil, evt)

	contacts, ok := payload["contacts_array"].([]webhookContactPayload)
	if !ok {
		t.Fatalf("expected contacts_array to be []webhookContactPayload, got %T", payload["contacts_array"])
	}
	if len(contacts) != 2 {
		t.Fatalf("expected 2 contacts, got %d", len(contacts))
	}
	if contacts[0].PhoneNumber != "+62 812 3456 7890" {
		t.Fatalf("expected first phone number, got %q", contacts[0].PhoneNumber)
	}
	if contacts[1].PhoneNumber != "+62 813 9876 5432" {
		t.Fatalf("expected second phone number, got %q", contacts[1].PhoneNumber)
	}
}

func TestBuildEventPayloadIncludesSenderDisplayName(t *testing.T) {
	accountJID := types.NewJID("628111111111", types.DefaultUserServer)
	senderJID := types.NewJID("628123456789", types.DefaultUserServer)
	contacts := &senderDisplayNameContactGetter{
		contacts: map[types.JID]types.ContactInfo{
			senderJID: {
				Found:    true,
				FullName: "Saved Contact",
			},
		},
	}
	client := &whatsmeow.Client{
		Store: &store.Device{
			ID:       &accountJID,
			PushName: "Active Account",
			Contacts: contacts,
		},
	}

	tests := []struct {
		name      string
		isFromMe  bool
		sender    types.JID
		message   *waE2E.Message
		wantEvent string
		wantName  string
	}{
		{
			name:      "message",
			sender:    senderJID,
			message:   &waE2E.Message{Conversation: protoString("hello")},
			wantEvent: EventTypeMessage,
			wantName:  "Saved Contact",
		},
		{
			name:   "reaction before early return",
			sender: senderJID,
			message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
				Key: &waCommon.MessageKey{
					RemoteJID: protoString("628100000000@s.whatsapp.net"),
					ID:        protoString("target-message"),
				},
				Text: protoString("👍"),
			}},
			wantEvent: EventTypeMessageReaction,
			wantName:  "Saved Contact",
		},
		{
			name:   "revoke before early return",
			sender: senderJID,
			message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Type: protoProtocolMessageType(waE2E.ProtocolMessage_REVOKE),
				Key:  &waCommon.MessageKey{ID: protoString("revoked-message")},
			}},
			wantEvent: EventTypeMessageRevoked,
			wantName:  "Saved Contact",
		},
		{
			name:   "edit before early return",
			sender: senderJID,
			message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
				Type: protoProtocolMessageType(waE2E.ProtocolMessage_MESSAGE_EDIT),
				Key:  &waCommon.MessageKey{ID: protoString("edited-message")},
				EditedMessage: &waE2E.Message{
					Conversation: protoString("updated"),
				},
			}},
			wantEvent: EventTypeMessageEdited,
			wantName:  "Saved Contact",
		},
		{
			name:      "outgoing active account",
			isFromMe:  true,
			sender:    accountJID,
			message:   &waE2E.Message{Conversation: protoString("hello")},
			wantEvent: EventTypeMessage,
			wantName:  "Active Account",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evt := &events.Message{
				Info: types.MessageInfo{
					MessageSource: types.MessageSource{
						Chat:     types.NewJID("628100000000", types.DefaultUserServer),
						Sender:   tt.sender,
						IsFromMe: tt.isFromMe,
					},
					ID:        "sender-display-name",
					PushName:  "Live Push",
					Timestamp: time.Date(2026, time.July, 28, 10, 0, 0, 0, time.UTC),
				},
				Message: tt.message,
			}

			eventType, payload := buildEventPayload(context.Background(), client, evt)
			assert.Equal(t, tt.wantEvent, eventType)
			assert.Equal(t, tt.sender.String(), payload["from"])
			assert.Equal(t, "Live Push", payload["from_name"])
			assert.Equal(t, tt.wantName, payload["sender_display_name"])
		})
	}
}

func albumEventForTest(id string, message *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("123", types.DefaultUserServer),
				Sender: types.NewJID("456", types.DefaultUserServer),
			},
			ID:        types.MessageID(id),
			Timestamp: time.Date(2026, time.October, 7, 10, 0, 0, 0, time.UTC),
		},
		Message: message,
	}
}

func TestBuildEventPayloadAlbumHeaderIncludesExpectedCounts(t *testing.T) {
	images, videos := uint32(3), uint32(1)
	evt := albumEventForTest("ALBUM1", &waE2E.Message{
		AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: &images, ExpectedVideoCount: &videos},
	})

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	assert.Equal(t, EventTypeMessage, eventType)
	assert.Equal(t, map[string]any{"expected_image_count": images, "expected_video_count": videos}, payload["album"])
	assert.True(t, buildMessageContent(t.Context(), nil, evt, evt.Message, map[string]any{}))
	_, hasAlbumID := payload["album_id"]
	assert.False(t, hasAlbumID)
}

func TestBuildEventPayloadAlbumItemIncludesAlbumID(t *testing.T) {
	previous := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = previous })

	albumType := waE2E.MessageAssociation_MEDIA_ALBUM
	evt := albumEventForTest("ITEM1", &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  &albumType,
				ParentMessageKey: &waCommon.MessageKey{ID: protoString("ALBUM1")},
			},
		},
	})

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	assert.Equal(t, EventTypeMessage, eventType)
	assert.Equal(t, "ALBUM1", payload["album_id"])
	assert.Equal(t, map[string]any{"type": "media_album", "parent_id": "ALBUM1"}, payload["association"])
	assert.Contains(t, payload, "image")
}

func TestBuildEventPayloadNonAlbumAssociationHasNoAlbumID(t *testing.T) {
	previous := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = previous })

	otherType := waE2E.MessageAssociation_MOTION_PHOTO
	evt := albumEventForTest("ITEM2", &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  &otherType,
				ParentMessageKey: &waCommon.MessageKey{ID: protoString("PARENT")},
			},
		},
	})

	_, payload := buildEventPayload(context.Background(), nil, evt)
	_, hasAlbumID := payload["album_id"]
	assert.False(t, hasAlbumID)
	assert.Equal(t, map[string]any{"type": "motion_photo", "parent_id": "PARENT"}, payload["association"])
}

func TestBuildEventPayloadOmitsAssociationWithoutParent(t *testing.T) {
	previous := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = previous })

	hdType := waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD
	evt := albumEventForTest("ITEM3", &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{},
		MessageContextInfo: &waE2E.MessageContextInfo{
			MessageAssociation: &waE2E.MessageAssociation{AssociationType: &hdType},
		},
	})

	_, payload := buildEventPayload(context.Background(), nil, evt)
	assert.NotContains(t, payload, "association")
}

func TestAlbumHeaderIsNotForwardedToChatwootAsUnsupported(t *testing.T) {
	images := uint32(2)
	evt := albumEventForTest("ALBUM2", &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: &images}})

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	assert.True(t, isAlbumHeaderPayload(eventType, payload))
	assert.False(t, isAlbumHeaderPayload(EventTypeMessage, map[string]any{"album_id": "ALBUM2", "image": "x.jpg"}))
	assert.False(t, isAlbumHeaderPayload(EventTypeMessageReaction, payload))
}

func TestIsDualUploadCopy(t *testing.T) {
	associated := func(kind waE2E.MessageAssociation_AssociationType, child *waE2E.Message) *waE2E.Message {
		return &waE2E.Message{
			MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
				AssociationType:  kind.Enum(),
				ParentMessageKey: &waCommon.MessageKey{ID: protoString("PARENT")},
			}},
			AssociatedChildMessage: &waE2E.FutureProofMessage{Message: child},
		}
	}
	image := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}
	video := &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}

	assert.True(t, isDualUploadCopy(associated(waE2E.MessageAssociation_HD_IMAGE_DUAL_UPLOAD, image)))
	assert.True(t, isDualUploadCopy(associated(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, video)))

	// A motion photo's clip is content of its own, so it is still posted.
	assert.False(t, isDualUploadCopy(associated(waE2E.MessageAssociation_MOTION_PHOTO, video)))

	orphan := associated(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, video)
	orphan.MessageContextInfo.MessageAssociation.ParentMessageKey = nil
	assert.False(t, isDualUploadCopy(orphan))

	withKey := associated(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, video)
	withKey.SenderKeyDistributionMessage = &waE2E.SenderKeyDistributionMessage{}
	assert.True(t, isDualUploadCopy(withKey))
	assert.Same(t, video, utils.UnwrapMessage(withKey))

	// An HD video can also arrive without the envelope.
	unwrapped := associated(waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD, nil)
	unwrapped.AssociatedChildMessage = nil
	unwrapped.VideoMessage = &waE2E.VideoMessage{}
	assert.True(t, isDualUploadCopy(unwrapped))

	// Media without an association is an ordinary message.
	assert.False(t, isDualUploadCopy(video))
	assert.False(t, isDualUploadCopy(nil))
}

func TestMixedHDEnvelopeKeepsOuterContent(t *testing.T) {
	download := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = download })

	msg := &waE2E.Message{
		Conversation: protoString("text of its own"),
		MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
			AssociationType:  waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD.Enum(),
			ParentMessageKey: &waCommon.MessageKey{ID: protoString("PARENT")},
		}},
		AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{Caption: protoString("duplicate")},
		}},
	}
	_, payload := buildEventPayload(t.Context(), nil, albumEventForTest("CHILD", msg))
	assert.Equal(t, "text of its own", payload["body"])
	assert.NotContains(t, payload, "video")
	assert.NotContains(t, payload, "association")
	assert.False(t, isDualUploadCopy(msg))
	assert.Equal(t, "text of its own", utils.ExtractMessageTextFromProto(msg))

	msg.Conversation = nil
	msg.ImageMessage = &waE2E.ImageMessage{
		URL: protoString("https://example.invalid/photo"), Caption: protoString("original"),
		ContextInfo: &waE2E.ContextInfo{StanzaID: protoString("REPLY")},
	}
	history := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: msg}}
	assert.Equal(t, "original", utils.ExtractMessageTextFromProto(history))
	kind, _, url, _, _, _, _, _ := utils.ExtractMediaInfo(history)
	assert.Equal(t, "image", kind)
	assert.Equal(t, msg.ImageMessage.GetURL(), url)
	metadata := utils.ExtractContextMetadata(history)
	assert.JSONEq(t, `{"replied_to_id":"REPLY"}`, metadata)
	assert.False(t, utils.IsDualUploadCopyMetadata(metadata))

	// The outer status wrapper disappears when extracting its text.
	msg.ImageMessage = nil
	msg.GroupStatusMessageV2 = &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: protoString("status")}}
	_, payload = buildEventPayload(t.Context(), nil, albumEventForTest("STATUS", msg))
	assert.Equal(t, "status", payload["body"])
	assert.Equal(t, true, payload["is_group_status"])
	assert.NotContains(t, payload, "association")
	assert.False(t, isDualUploadCopy(msg))
	assert.JSONEq(t, `{"is_group_status":true}`, utils.ExtractContextMetadata(history))
}

func TestMixedAlbumItemKeepsGrouping(t *testing.T) {
	download := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = download })
	msg := &waE2E.Message{
		ImageMessage: &waE2E.ImageMessage{Caption: protoString("photo")},
		MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
			AssociationType:  waE2E.MessageAssociation_MEDIA_ALBUM.Enum(),
			ParentMessageKey: &waCommon.MessageKey{ID: protoString("ALBUM")},
		}},
		AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{VideoMessage: &waE2E.VideoMessage{}}},
	}
	_, payload := buildEventPayload(t.Context(), nil, albumEventForTest("ITEM", msg))
	assert.Equal(t, "photo", payload["body"])
	assert.Equal(t, "ALBUM", payload["album_id"])
	assert.Equal(t, map[string]any{"type": "media_album", "parent_id": "ALBUM"}, payload["association"])
	assert.JSONEq(t, `{"association":{"type":"media_album","parent_id":"ALBUM"}}`, utils.ExtractContextMetadata(msg))
}
