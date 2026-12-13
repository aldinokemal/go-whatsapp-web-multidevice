package whatsapp

import (
	"context"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/assert"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

type mentionLIDStore struct {
	store.NoopStore
	phoneNumbers map[types.JID]types.JID
}

func (s *mentionLIDStore) GetPNForLID(_ context.Context, lid types.JID) (types.JID, error) {
	return s.phoneNumbers[lid], nil
}

var (
	mentionAccount = types.NewJID("628111111111", types.DefaultUserServer)
	mentionPhone   = types.NewJID("628123456789", types.DefaultUserServer)
	mentionLID     = types.NewJID("123456789012345", types.HiddenUserServer)
	unknownLID     = types.NewJID("999999999999999", types.HiddenUserServer)
)

// quietLog sets the package logger NormalizeJIDFromLID writes to, which is
// only initialised at startup, and restores it after the test.
func quietLog(t *testing.T) {
	t.Helper()
	original := log
	log = waLog.Noop
	t.Cleanup(func() { log = original })
}

func mentionClient() *whatsmeow.Client {
	lids := &mentionLIDStore{phoneNumbers: map[types.JID]types.JID{mentionLID: mentionPhone}}
	return &whatsmeow.Client{Store: &store.Device{ID: &mentionAccount, LIDs: lids, Contacts: lids}}
}

func groupMessage(msg *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:    types.NewJID("120363000000000001", types.GroupServer),
				Sender:  types.NewJID("628222222222", types.DefaultUserServer),
				IsGroup: true,
			},
			ID:        "MSG-MENTION",
			Timestamp: time.Date(2026, time.October, 17, 10, 0, 0, 0, time.UTC),
		},
		Message: msg,
	}
}

func textWithContext(text string, ci *waE2E.ContextInfo) *waE2E.Message {
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: protoString(text), ContextInfo: ci}}
}

func TestBuildEventPayloadMentions(t *testing.T) {
	quietLog(t)
	tests := []struct {
		name         string
		client       *whatsmeow.Client
		mentioned    []string
		wantMentions any
		wantLIDs     any
	}{
		{
			name:         "phone JIDs are passed through",
			client:       mentionClient(),
			mentioned:    []string{mentionPhone.String()},
			wantMentions: []string{mentionPhone.String()},
		},
		{
			name:         "a LID is resolved to its phone JID and kept as mentions_lid",
			client:       mentionClient(),
			mentioned:    []string{mentionLID.String()},
			wantMentions: []string{mentionPhone.String()},
			wantLIDs:     []string{mentionLID.String()},
		},
		{
			name:         "an unresolvable LID stays a LID",
			client:       mentionClient(),
			mentioned:    []string{unknownLID.String()},
			wantMentions: []string{unknownLID.String()},
			wantLIDs:     []string{unknownLID.String()},
		},
		{
			name:         "without a client the JIDs are passed as sent",
			client:       nil,
			mentioned:    []string{mentionLID.String(), mentionPhone.String()},
			wantMentions: []string{mentionLID.String(), mentionPhone.String()},
			wantLIDs:     []string{mentionLID.String()},
		},
		{
			name:         "duplicates are dropped and order is kept",
			client:       mentionClient(),
			mentioned:    []string{mentionPhone.String(), mentionLID.String(), mentionPhone.String()},
			wantMentions: []string{mentionPhone.String()},
			wantLIDs:     []string{mentionLID.String()},
		},
		{
			name:      "empty and unparseable entries are skipped",
			client:    mentionClient(),
			mentioned: []string{"", "not a jid@@"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evt := groupMessage(textWithContext("hello", &waE2E.ContextInfo{MentionedJID: tt.mentioned}))
			eventType, payload := buildEventPayload(context.Background(), tt.client, evt)
			assert.Equal(t, EventTypeMessage, eventType)
			if tt.wantMentions == nil {
				assert.NotContains(t, payload, "mentions")
			} else {
				assert.Equal(t, tt.wantMentions, payload["mentions"])
			}
			if tt.wantLIDs == nil {
				assert.NotContains(t, payload, "mentions_lid")
			} else {
				assert.Equal(t, tt.wantLIDs, payload["mentions_lid"])
			}
		})
	}
}

func TestBuildEventPayloadMentionsInMediaCaption(t *testing.T) {
	quietLog(t)
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = oldAutoDownload })

	caption := "@" + mentionLID.User + " please check"
	evt := groupMessage(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption:     protoString(caption),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{mentionLID.String()}},
	}})

	_, payload := buildEventPayload(context.Background(), mentionClient(), evt)
	assert.Equal(t, "@"+mentionPhone.User+" please check", payload["body"],
		"a caption's LID mention is rewritten like a text body's")
	assert.Equal(t, []string{mentionPhone.String()}, payload["mentions"])

	_, payload = buildEventPayload(context.Background(), nil, evt)
	assert.Equal(t, caption, payload["body"], "without a LID store the caption is left as sent")
}

// A resolved tag that is a prefix of a longer, unresolved one must leave the
// longer tag alone, so the body never contradicts the mentions metadata.
func TestBuildEventPayloadCaptionKeepsLongerUnresolvedTag(t *testing.T) {
	quietLog(t)
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = oldAutoDownload })

	longer := "@" + mentionLID.User + "6"
	evt := groupMessage(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption:     protoString("@" + mentionLID.User + " please ask " + longer + " and @" + mentionLID.User),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{mentionLID.String(), mentionLID.User + "6@lid"}},
	}})

	_, payload := buildEventPayload(context.Background(), mentionClient(), evt)
	assert.Equal(t, "@"+mentionPhone.User+" please ask "+longer+" and @"+mentionPhone.User, payload["body"])
}

func TestBuildEventPayloadNoMentionFields(t *testing.T) {
	quietLog(t)
	_, payload := buildEventPayload(context.Background(), mentionClient(),
		groupMessage(&waE2E.Message{Conversation: protoString("no mentions here")}))
	assert.NotContains(t, payload, "mentions")
	assert.NotContains(t, payload, "mentions_lid")
	assert.NotContains(t, payload, "replied_to_sender")
	assert.NotContains(t, payload, "replied_to_sender_lid")
}

func TestBuildEventPayloadRepliedToSender(t *testing.T) {
	quietLog(t)
	tests := []struct {
		name        string
		participant string
		wantSender  any
		wantLID     any
	}{
		{name: "a phone author is passed through", participant: mentionPhone.String(),
			wantSender: mentionPhone.String()},
		{name: "a LID author is resolved and kept as replied_to_sender_lid", participant: mentionLID.String(),
			wantSender: mentionPhone.String(), wantLID: mentionLID.String()},
		{name: "an unresolvable LID author stays a LID", participant: unknownLID.String(),
			wantSender: unknownLID.String(), wantLID: unknownLID.String()},
		{name: "a reply without an author has neither field", participant: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ci := &waE2E.ContextInfo{StanzaID: protoString("QUOTED-1"), QuotedMessage: &waE2E.Message{
				Conversation: protoString("the original"),
			}}
			if tt.participant != "" {
				ci.Participant = protoString(tt.participant)
			}
			_, payload := buildEventPayload(context.Background(), mentionClient(),
				groupMessage(textWithContext("and Delhi?", ci)))
			assert.Equal(t, "QUOTED-1", payload["replied_to_id"])
			assert.Equal(t, "the original", payload["quoted_body"])
			if tt.wantSender == nil {
				assert.NotContains(t, payload, "replied_to_sender")
			} else {
				assert.Equal(t, tt.wantSender, payload["replied_to_sender"])
			}
			if tt.wantLID == nil {
				assert.NotContains(t, payload, "replied_to_sender_lid")
			} else {
				assert.Equal(t, tt.wantLID, payload["replied_to_sender_lid"])
			}
		})
	}
}

// Anyone can type "@all" without mentioning anyone, so the field must come from
// nonJIDMentions and never from the body.
func TestBuildEventPayloadMentionsEveryone(t *testing.T) {
	quietLog(t)
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia = oldAutoDownload })

	everyone := func() *waE2E.ContextInfo { return &waE2E.ContextInfo{NonJIDMentions: proto.Uint32(1)} }
	build := func(msg *waE2E.Message) map[string]any {
		t.Helper()
		_, payload := buildEventPayload(context.Background(), mentionClient(), groupMessage(msg))
		return payload
	}

	for name, msg := range map[string]*waE2E.Message{
		"text":          textWithContext("@all dinner?", everyone()),
		"no label":      textWithContext("dinner?", everyone()),
		"media caption": {ImageMessage: &waE2E.ImageMessage{Caption: protoString("@all look"), ContextInfo: everyone()}},
		"ephemeral":     {EphemeralMessage: &waE2E.FutureProofMessage{Message: textWithContext("@all dinner?", everyone())}},
	} {
		payload := build(msg)
		assert.Equal(t, true, payload["mentions_everyone"], name)
		assert.NotContains(t, payload, "mentions", name)
	}

	for name, msg := range map[string]*waE2E.Message{
		"no context":       {Conversation: protoString("@all typed by hand")},
		"zero":             textWithContext("@all", &waE2E.ContextInfo{NonJIDMentions: proto.Uint32(0)}),
		"only one mention": textWithContext("hi", &waE2E.ContextInfo{MentionedJID: []string{mentionPhone.String()}}),
	} {
		assert.NotContains(t, build(msg), "mentions_everyone", name)
	}
}

// Community group mentions are separate from individual mentions.
func TestBuildEventPayloadGroupMentions(t *testing.T) {
	quietLog(t)
	community := "120363000000000009@g.us"
	mention := func() *waE2E.Message {
		return textWithContext("@Travelers see you there", &waE2E.ContextInfo{GroupMentions: []*waE2E.GroupMention{
			{GroupJID: protoString(mentionPhone.String())}, {GroupJID: protoString("@g.us")},
			{GroupJID: protoString("123@g.us@invalid")},
			{GroupJID: protoString(community), GroupSubject: protoString("Travelers")}, {GroupJID: protoString(community)},
		}})
	}
	for name, msg := range map[string]*waE2E.Message{
		"text":      mention(),
		"ephemeral": {EphemeralMessage: &waE2E.FutureProofMessage{Message: mention()}},
	} {
		_, payload := buildEventPayload(context.Background(), mentionClient(), groupMessage(msg))
		assert.Equal(t, []string{community}, payload["group_mentions"], name)
		assert.NotContains(t, payload, "mentions", name)
	}
	_, payload := buildEventPayload(context.Background(), mentionClient(), groupMessage(textWithContext("hi", &waE2E.ContextInfo{})))
	assert.NotContains(t, payload, "group_mentions")
}
