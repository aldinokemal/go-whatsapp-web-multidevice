package whatsapp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestBuildEventPayloadAddsMetadataFields(t *testing.T) {
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	defer func() { config.WhatsappAutoDownloadMedia = oldAutoDownload }()

	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("5541988887777", types.DefaultUserServer),
				Sender: types.NewJID("5541988887777", types.DefaultUserServer),
			},
			ID:        "MSG900",
			Timestamp: time.Date(2026, time.October, 22, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ImageMessage: &waE2E.ImageMessage{
				URL:        proto.String("https://mmg.whatsapp.net/image"),
				Caption:    proto.String("look"),
				Mimetype:   proto.String("image/jpeg"),
				FileLength: proto.Uint64(2048),
				Width:      proto.Uint32(800),
				Height:     proto.Uint32(600),
				ContextInfo: &waE2E.ContextInfo{
					ForwardingScore:  proto.Uint32(6),
					MentionedJID:     []string{"5541977776666@s.whatsapp.net"},
					Expiration:       proto.Uint32(86400),
					ConversionSource: proto.String("FB_Ads"),
				},
			},
		},
	}

	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	assert.Equal(t, EventTypeMessage, eventType)

	assert.Equal(t, uint32(6), payload["forwarding_score"])
	assert.Equal(t, []string{"5541977776666@s.whatsapp.net"}, payload["mentioned_jids"])
	assert.Equal(t, uint32(86400), payload["expiration"])
	assert.Equal(t, map[string]any{"conversion_source": "FB_Ads"}, payload["conversion"])
	assert.Equal(t, map[string]any{
		"mime_type":   "image/jpeg",
		"file_length": uint64(2048),
		"width":       uint32(800),
		"height":      uint32(600),
	}, payload["media_info"])

	assert.Equal(t, map[string]any{
		"url":     "https://mmg.whatsapp.net/image",
		"caption": "look",
	}, payload["image"])
	assert.Equal(t, "look", payload["body"])
}

func TestBuildEventPayloadUnwrapsAssociatedChildMessage(t *testing.T) {
	oldAutoDownload := config.WhatsappAutoDownloadMedia
	config.WhatsappAutoDownloadMedia = false
	defer func() { config.WhatsappAutoDownloadMedia = oldAutoDownload }()

	// A motion photo's clip arrives as its own message, wrapped in
	// associatedChildMessage and linked to the photo it belongs to.
	msg := &waE2E.Message{
		MessageContextInfo: &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{
			AssociationType:  waE2E.MessageAssociation_MOTION_PHOTO.Enum(),
			ParentMessageKey: &waCommon.MessageKey{ID: proto.String("PHOTO1")},
		}},
		AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{
				URL:      proto.String("https://mmg.whatsapp.net/clip"),
				Mimetype: proto.String("video/mp4"),
			},
		}},
	}

	evt := interactiveTestEvent("CLIP1", msg)
	eventType, payload := buildEventPayload(context.Background(), nil, evt)
	assert.Equal(t, EventTypeMessage, eventType)
	assert.Equal(t, map[string]any{"url": "https://mmg.whatsapp.net/clip", "caption": ""}, payload["video"])
	assert.Equal(t, map[string]any{"type": "motion_photo", "parent_id": "PHOTO1"}, payload["association"])
	assert.True(t, buildMessageContent(t.Context(), nil, evt, utils.UnwrapMessage(msg), map[string]any{}))
}

func TestBuildEventPayloadOmitsAbsentMetadataFields(t *testing.T) {
	evt := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("5541988887777", types.DefaultUserServer),
				Sender: types.NewJID("5541988887777", types.DefaultUserServer),
			},
			ID:        "MSG901",
			Timestamp: time.Date(2026, time.October, 22, 10, 0, 0, 0, time.UTC),
		},
		Message: &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{
				Text: proto.String("reply"),
				ContextInfo: &waE2E.ContextInfo{
					StanzaID:        proto.String("QUOTED1"),
					ForwardingScore: proto.Uint32(0),
					MentionedJID:    []string{},
					QuotedMessage: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
						Text: proto.String("ad"),
						ContextInfo: &waE2E.ContextInfo{
							ConversionSource: proto.String("FB_Ads"),
							ForwardingScore:  proto.Uint32(3),
							Expiration:       proto.Uint32(86400),
						},
					}},
				},
			},
		},
	}

	_, payload := buildEventPayload(context.Background(), nil, evt)

	for _, key := range []string{"conversion", "media_info", "forwarding_score", "mentioned_jids", "expiration"} {
		assert.NotContains(t, payload, key)
	}
}

func TestAddMessageMetadataFieldsNormalizesMentionedLIDs(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	pn := types.NewJID("5541977776666", types.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{
		LIDs: &chatDisplayNameLIDStore{lid: lid, pn: pn},
	}}
	msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("@123456789012345 @999 @5541955554444"),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{
			lid.String(),
			"999@lid",
			"5541955554444@s.whatsapp.net",
		}},
	}}

	t.Run("resolves known LIDs", func(t *testing.T) {
		payload := map[string]any{}
		addMessageMetadataFields(context.Background(), client, msg, payload)
		assert.Equal(t, []string{pn.String(), "999@lid", "5541955554444@s.whatsapp.net"}, payload["mentioned_jids"])
	})

	t.Run("keeps JIDs without a client", func(t *testing.T) {
		counter := &warnCountingLogger{Logger: waLog.Noop}
		log = counter
		defer func() { log = waLog.Noop }()

		payload := map[string]any{}
		addMessageMetadataFields(context.Background(), nil, msg, payload)
		assert.Equal(t, []string{lid.String(), "999@lid", "5541955554444@s.whatsapp.net"}, payload["mentioned_jids"])
		assert.Zero(t, counter.warns)
	})
}

func TestAddMessageMetadataFieldsUnwrapsMessage(t *testing.T) {
	msg := &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("disappearing"),
			ContextInfo: &waE2E.ContextInfo{
				Expiration:      proto.Uint32(604800),
				ForwardingScore: proto.Uint32(2),
			},
		},
	}}}

	payload := map[string]any{}
	addMessageMetadataFields(context.Background(), nil, msg, payload)

	assert.Equal(t, uint32(604800), payload["expiration"])
	assert.Equal(t, uint32(2), payload["forwarding_score"])
}

type warnCountingLogger struct {
	waLog.Logger
	warns int
}

func (l *warnCountingLogger) Warnf(string, ...any) {
	l.warns++
}

func interactiveTestEvent(id string, msg *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("5541988887777", types.DefaultUserServer),
				Sender: types.NewJID("5541988887777", types.DefaultUserServer),
			},
			ID:        id,
			Timestamp: time.Date(2026, time.October, 22, 10, 0, 0, 0, time.UTC),
		},
		Message: msg,
	}
}

func TestBuildEventPayloadAddsInteractiveReply(t *testing.T) {
	tests := []struct {
		name      string
		msg       *waE2E.Message
		wantReply map[string]any
		wantBody  string
	}{
		{
			name: "button",
			msg: &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
				SelectedButtonID: proto.String("b1"),
				Response:         &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Sim"},
			}},
			wantReply: map[string]any{"kind": "button", "id": "b1", "title": "Sim"},
			wantBody:  "Sim",
		},
		{
			name: "list",
			msg: &waE2E.Message{ListResponseMessage: &waE2E.ListResponseMessage{
				Title:             proto.String("Plano"),
				SingleSelectReply: &waE2E.ListResponseMessage_SingleSelectReply{SelectedRowID: proto.String("r2")},
			}},
			wantReply: map[string]any{"kind": "list", "id": "r2", "title": "Plano"},
			wantBody:  "Plano",
		},
		{
			name: "template button",
			msg: &waE2E.Message{TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{
				SelectedID:          proto.String("t1"),
				SelectedDisplayText: proto.String("Ok"),
			}},
			wantReply: map[string]any{"kind": "template_button", "id": "t1", "title": "Ok"},
			wantBody:  "Ok",
		},
		{
			name: "native flow",
			msg: &waE2E.Message{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
				InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{
					NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{
						Name:       proto.String("flow"),
						ParamsJSON: proto.String("{}"),
					},
				},
				Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String("Enviado")},
			}},
			wantReply: map[string]any{"kind": "native_flow", "name": "flow", "response_json": "{}", "title": "Enviado"},
			wantBody:  "Enviado",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eventType, payload := buildEventPayload(context.Background(), nil, interactiveTestEvent("MSG910", tt.msg))
			assert.Equal(t, EventTypeMessage, eventType)
			assert.Equal(t, tt.wantReply, payload["interactive_reply"])
			assert.Equal(t, tt.wantBody, payload["body"])
		})
	}
}

func TestBuildEventPayloadAddsOrderFields(t *testing.T) {
	order := &waE2E.OrderMessage{
		OrderID:           proto.String("o1"),
		OrderTitle:        proto.String("Loja"),
		Message:           proto.String("Quero estes"),
		ItemCount:         proto.Int32(2),
		TotalAmount1000:   proto.Int64(150000),
		TotalCurrencyCode: proto.String("BRL"),
		Thumbnail:         []byte{1, 2},
		Status:            waE2E.OrderMessage_INQUIRY.Enum(),
	}

	_, payload := buildEventPayload(context.Background(), nil, interactiveTestEvent("MSG911", &waE2E.Message{OrderMessage: order}))
	assert.Equal(t, "Order: Loja\nQuero estes", payload["body"])

	got, err := json.Marshal(payload["order"])
	require.NoError(t, err)
	assert.JSONEq(t, `{"order_id":"o1","title":"Loja","message":"Quero estes","item_count":2,"total_amount_1000":150000,"currency":"BRL","status":1}`, string(got))
}

func TestStructuredWebhookFields(t *testing.T) {
	// Nested ContextInfo may contain unrelated quoted media and its key.
	ci := &waE2E.ContextInfo{QuotedMessage: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{MediaKey: []byte("private")}}}
	tests := []struct {
		field    string
		msg      *waE2E.Message
		want     string
		chatwoot string
	}{
		{"contact", &waE2E.Message{ContactMessage: &waE2E.ContactMessage{
			DisplayName: proto.String("Ada"), ContextInfo: ci,
		}}, `{"display_name":"Ada","vcard":""}`, "Contact: Ada"},
		{"location", &waE2E.Message{LocationMessage: &waE2E.LocationMessage{
			DegreesLatitude: proto.Float64(0), DegreesLongitude: proto.Float64(2),
			Name: proto.String("HQ"), JPEGThumbnail: []byte("excluded"), ContextInfo: ci,
		}}, `{"latitude":0,"longitude":2,"name":"HQ"}`, "Location: HQ (0.000000, 2.000000)"},
		{"live_location", &waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{
			DegreesLatitude: proto.Float64(-1), DegreesLongitude: proto.Float64(0),
			AccuracyInMeters: proto.Uint32(0), SequenceNumber: proto.Int64(8), ContextInfo: ci,
		}}, `{"latitude":-1,"longitude":0,"accuracy_in_meters":0,"sequence_number":8}`, "Live Location: -1.000000, 0.000000"},
		{"list", &waE2E.Message{ListMessage: &waE2E.ListMessage{
			Title: proto.String("Menu"), ButtonText: proto.String("Choose"), ListType: waE2E.ListMessage_SINGLE_SELECT.Enum(), ContextInfo: ci,
			Sections: []*waE2E.ListMessage_Section{{
				Title: proto.String("Drinks"),
				Rows:  []*waE2E.ListMessage_Row{{RowID: proto.String("t"), Title: proto.String("Tea")}},
			}},
		}}, `{"title":"Menu","list_type":1,"button_text":"Choose","sections":[{"title":"Drinks","rows":[{"id":"t","title":"Tea"}]}]}`, "List: Menu"},
		{"list", &waE2E.Message{ListMessage: &waE2E.ListMessage{
			ListType: waE2E.ListMessage_PRODUCT_LIST.Enum(),
			ProductListInfo: &waE2E.ListMessage_ProductListInfo{
				HeaderImage: &waE2E.ListMessage_ProductListHeaderImage{ProductID: proto.String("tea"), JPEGThumbnail: []byte("excluded")},
				ProductSections: []*waE2E.ListMessage_ProductSection{{
					Title:    proto.String("Drinks"),
					Products: []*waE2E.ListMessage_Product{{ProductID: proto.String("tea")}},
				}},
			},
		}}, `{"list_type":2,"product_list_info":{"header_product_id":"tea","product_sections":[{"title":"Drinks","product_ids":["tea"]}]}}`, "List message"},
		{"order", &waE2E.Message{OrderMessage: &waE2E.OrderMessage{
			OrderTitle: proto.String("Store"), TotalAmount1000: proto.Int64(0), ContextInfo: ci,
		}}, `{"title":"Store","total_amount_1000":0}`, "Order: Store"},
	}
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			_, payload := buildEventPayload(context.Background(), nil, interactiveTestEvent("MSG", tt.msg))
			raw, err := json.Marshal(payload[tt.field])
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(raw))
			assert.Equal(t, tt.chatwoot, extractStructuredMessageContent(payload))
			var queued any
			require.NoError(t, json.Unmarshal(raw, &queued))
			assert.Equal(t, tt.chatwoot, extractStructuredMessageContent(map[string]any{tt.field: queued}))
		})
	}
}

func TestBuildEventPayloadUsesGroupInviteCaption(t *testing.T) {
	invite := &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{
		GroupJID: proto.String("120363@g.us"), InviteCode: proto.String("code"), Caption: proto.String("Join us"),
	}}
	_, payload := buildEventPayload(context.Background(), nil, interactiveTestEvent("MSG913", invite))
	assert.Equal(t, "Join us", payload["body"])
}

func TestBuildEventPayloadKeepsOrderBody(t *testing.T) {
	tests := []struct {
		name     string
		order    *waE2E.OrderMessage
		wantBody string
	}{
		{name: "title only", order: &waE2E.OrderMessage{OrderTitle: proto.String("Loja")}, wantBody: "Order: Loja"},
		{name: "message only", order: &waE2E.OrderMessage{Message: proto.String("Quero estes")}, wantBody: "Quero estes"},
		{name: "title and message", order: &waE2E.OrderMessage{OrderTitle: proto.String("Loja"), Message: proto.String("Quero estes")}, wantBody: "Order: Loja\nQuero estes"},
		{name: "neither", order: &waE2E.OrderMessage{OrderID: proto.String("o1")}, wantBody: "Order message"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, payload := buildEventPayload(context.Background(), nil, interactiveTestEvent("MSG912", &waE2E.Message{OrderMessage: tt.order}))
			assert.Equal(t, tt.wantBody, payload["body"])
			assert.Contains(t, payload, "order")
		})
	}
}

func TestAddMessageMetadataFieldsKeepsExistingBody(t *testing.T) {
	msg := &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
		Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Sim"},
	}}

	payload := map[string]any{"body": "typed"}
	addMessageMetadataFields(context.Background(), nil, msg, payload)

	assert.Equal(t, "typed", payload["body"])
	assert.Equal(t, map[string]any{"kind": "button", "title": "Sim"}, payload["interactive_reply"])
}

func TestInteractiveRepliesAreRecognized(t *testing.T) {
	for _, msg := range []*waE2E.Message{
		{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{}},
		{ListResponseMessage: &waE2E.ListResponseMessage{}},
		{TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{}},
		{InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{
			InteractiveResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage_{
				NativeFlowResponseMessage: &waE2E.InteractiveResponseMessage_NativeFlowResponseMessage{},
			},
		}},
	} {
		payload := map[string]any{}
		assert.True(t, buildMessageContent(t.Context(), nil, interactiveTestEvent("reply", msg), msg, payload), populatedMessageFields(msg))
		assert.Contains(t, payload, "interactive_reply")
	}
}
