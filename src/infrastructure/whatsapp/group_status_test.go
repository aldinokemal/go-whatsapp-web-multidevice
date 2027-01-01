package whatsapp

import (
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var statusGroup = types.NewJID("120363000000001158", types.GroupServer)

// groupStatusEvent goes through UnwrapRaw like a live event, so a whatsmeow
// update that opens the wrapper itself fails here instead of losing the flag.
func groupStatusEvent(id string, inner *waE2E.Message) *events.Message {
	author := types.NewJID("15550101158", types.DefaultUserServer)
	return (&events.Message{
		Info: types.MessageInfo{
			ID: id, Timestamp: time.Unix(1798761600, 0), StanzaTag: "status",
			MessageSource: types.MessageSource{Chat: statusGroup, Sender: author, IsGroup: true},
		},
		RawMessage: &waE2E.Message{GroupStatusMessageV2: &waE2E.FutureProofMessage{Message: inner}},
	}).UnwrapRaw()
}

func TestIncomingGroupStatusReachesWebhookAndStorage(t *testing.T) {
	disableAutoDownloadMedia(t)
	repo := eventTestStore(t).(*chatstorage.SQLRepository)
	const device = "15550101159@s.whatsapp.net"
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(device, nil, repo))

	for id, tt := range map[string]struct {
		inner     *waE2E.Message
		body      string
		mediaType string
	}{
		"text":  {&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("daily highlight")}}, "daily highlight", ""},
		"image": {&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("front page"), URL: proto.String("https://mmg.example/i")}}, "front page", "image"},
	} {
		t.Run(id, func(t *testing.T) {
			evt := groupStatusEvent(id, tt.inner)
			name, payload := buildEventPayload(ctx, nil, evt)
			require.Equal(t, EventTypeMessage, name)
			require.Equal(t, tt.body, payload["body"])
			require.Equal(t, true, payload["is_group_status"])
			if tt.mediaType != "" {
				require.Equal(t, map[string]any{"url": "https://mmg.example/i", "caption": tt.body}, payload[tt.mediaType])
			}

			require.NoError(t, StoreMessageEvent(ctx, repo, evt))
			stored, err := repo.GetMessageByIDChatAndDevice(device, statusGroup.String(), id)
			require.NoError(t, err)
			require.NotNil(t, stored)
			require.Equal(t, tt.body, stored.Content)
			require.Equal(t, tt.mediaType, stored.MediaType)
			require.JSONEq(t, `{"is_group_status":true}`, stored.ContextMetadata)
		})
	}

	_, payload := buildEventPayload(ctx, nil, textEventForTest("chat", statusGroup))
	require.NotContains(t, payload, "is_group_status", "an ordinary group message is not a status")
}

func TestDeletedGroupStatusIsRemoved(t *testing.T) {
	repo := eventTestStore(t).(*chatstorage.SQLRepository)
	const device = "15550101159@s.whatsapp.net"
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(device, nil, repo))
	require.NoError(t, StoreMessageEvent(ctx, repo, groupStatusEvent("status", &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("old")},
	})))

	revoke := groupStatusEvent("revoke", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		Key:  &waCommon.MessageKey{RemoteJID: proto.String(statusGroup.String()), ID: proto.String("status")},
	}})
	name, payload := buildEventPayload(ctx, nil, revoke)
	require.Equal(t, EventTypeMessageRevoked, name)
	require.Equal(t, "status", payload["revoked_message_id"])
	require.NoError(t, StoreMessageEvent(ctx, repo, revoke))
	stored, err := repo.GetMessageByIDChatAndDevice(device, statusGroup.String(), "status")
	require.NoError(t, err)
	require.Nil(t, stored)
}

// A read receipt tells the poster who viewed the status, in a group as well.
func TestAutoMarkReadSkipsGroupStatus(t *testing.T) {
	text := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hi")}}
	require.False(t, shouldAutoMarkRead(true, groupStatusEvent("status", text)))
}

func TestIgnoreStatusMediaCoversGroupStatus(t *testing.T) {
	download, ignore := config.WhatsappAutoDownloadMedia, config.WhatsappIgnoreStatusMedia
	t.Cleanup(func() { config.WhatsappAutoDownloadMedia, config.WhatsappIgnoreStatusMedia = download, ignore })
	config.WhatsappAutoDownloadMedia, config.WhatsappIgnoreStatusMedia = true, true

	const url = "https://mmg.example/i"
	image := &waE2E.Message{ImageMessage: &waE2E.ImageMessage{URL: proto.String(url)}}
	_, payload := buildEventPayload(t.Context(), nil, groupStatusEvent("status", image))
	require.Equal(t, map[string]any{"url": url, "caption": ""}, payload["image"], "the payload keeps the reference without downloading")

	// Without a client the download of an ordinary group photo fails.
	chat := textEventForTest("chat", statusGroup)
	chat.Message = image
	_, payload = buildEventPayload(t.Context(), nil, chat)
	require.NotContains(t, payload, "image", "the option only covers statuses")
}
