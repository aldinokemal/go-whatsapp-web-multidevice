package usecase

import (
	"context"
	"testing"
	"time"

	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var testChannel = types.NewJID("120363000000000001", types.NewsletterServer)

// channelEditTestService edits on a channel whose latest messages are channel.
// edited returns the edit's content and sent the whole message handed to
// WhatsApp; both are nil when nothing is sent.
func channelEditTestService(t *testing.T, channel ...*types.NewsletterMessage) (service serviceMessage, ctx context.Context, edited, sent func() *waE2E.Message) {
	t.Helper()
	service, _, ctx = newMessageActionTestService(t, nil)
	service.validateJIDFn = func(_ *whatsmeow.Client, _ string) (types.JID, error) { return testChannel, nil }
	service.newsletterMessagesFn = func(_ context.Context, _ *whatsmeow.Client, jid types.JID) ([]*types.NewsletterMessage, error) {
		require.Equal(t, testChannel, jid)
		return channel, nil
	}
	var message *waE2E.Message
	// Newsletter edits reuse the post ID. The server acknowledges whole
	// seconds even when the client sends two revisions within a second.
	ack := time.Unix(1788249600, 0)
	ms := ack.UnixMilli()
	service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, _ types.JID, m *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		message = m
		edit := m.GetEditedMessage().GetMessage().GetProtocolMessage()
		ms += 100
		edit.TimestampMS = proto.Int64(ms)
		return whatsmeow.SendResponse{ID: edit.GetKey().GetID(), Timestamp: ack}, nil
	}
	sent = func() *waE2E.Message { return message }
	edited = func() *waE2E.Message {
		return message.GetEditedMessage().GetMessage().GetProtocolMessage().GetEditedMessage()
	}
	return service, ctx, edited, sent
}

func channelMessage(id string, msg *waE2E.Message) *types.NewsletterMessage {
	return &types.NewsletterMessage{MessageServerID: 7, MessageID: types.MessageID(id), Message: msg}
}

func editChannelMessage(service serviceMessage, ctx context.Context, request domainMessage.UpdateMessageRequest) error {
	request.Phone = testChannel.String()
	_, err := service.UpdateMessage(ctx, request)
	return err
}

func TestUpdateMessageOnChannelKeepsTheOriginalMedia(t *testing.T) {
	image := &waE2E.ImageMessage{
		URL:        proto.String("https://mmg.whatsapp.net/channel-image"),
		DirectPath: proto.String("/o1/v/t24/channel-image"),
		Mimetype:   proto.String("image/jpeg"),
		FileSHA256: []byte("sha256"),
		FileLength: proto.Uint64(2048),
		Caption:    proto.String("stream started"),
	}
	original := channelMessage("image-1", &waE2E.Message{ImageMessage: image})

	// media_type is optional on a channel: the original decides what is kept.
	for _, mediaType := range []string{"image", ""} {
		t.Run("media_type="+mediaType, func(t *testing.T) {
			service, ctx, edited, sent := channelEditTestService(t, channelMessage("other", &waE2E.Message{Conversation: proto.String("x")}), original)

			require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{
				MessageID: "image-1", Message: "stream ended", MediaType: mediaType,
			}))

			got := edited().GetImageMessage()
			require.NotNil(t, got, "a channel caption edit must resend the image")
			assert.True(t, proto.Equal(got, sent().GetEditedMessage().GetMessage().GetImageMessage()),
				"whatsmeow takes the stanza type from the unwrapped edit, so the image must sit beside its ProtocolMessage")
			assert.Equal(t, "stream ended", got.GetCaption())
			assert.Equal(t, image.GetURL(), got.GetURL())
			assert.Equal(t, image.GetDirectPath(), got.GetDirectPath())
			assert.Equal(t, image.GetMimetype(), got.GetMimetype())
			assert.Equal(t, image.GetFileSHA256(), got.GetFileSHA256())
			assert.Equal(t, image.GetFileLength(), got.GetFileLength())
			assert.Equal(t, "stream started", image.GetCaption(), "the fetched original must not be modified")
		})
	}
}

func TestUpdateMessageOnChannelStoresAnUncachedPostAsItsOwnType(t *testing.T) {
	original := channelMessage("image-1", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		URL: proto.String("https://mmg.whatsapp.net/channel-image"), Mimetype: proto.String("image/jpeg"), Caption: proto.String("old"),
	}})
	service, ctx, edited, _ := channelEditTestService(t, original)

	// The post is not in chat storage, so the first edit creates its row.
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{MessageID: "image-1", Message: "first"}))
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{
		MessageID: "image-1", Message: "second", MediaType: "image",
	}), "the stored row must be an image, not a text guess")
	assert.Equal(t, "second", edited().GetImageMessage().GetCaption())
}

func TestUpdateMessageOnChannelStoresTheReplacementMedia(t *testing.T) {
	link := newLinkPreviewPage(t)
	original := channelMessage("image-1", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		URL: proto.String("https://mmg.whatsapp.net/channel-image"), DirectPath: proto.String("/o1/v/t24/channel-image"), Caption: proto.String("old"),
	}})
	service, ctx, _, _ := channelEditTestService(t, original)
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{MessageID: "image-1", Message: "first"}))

	// A link edit replaces the image post with a preview, so the stored image must go too.
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{MessageID: "image-1", Message: "VOD", Link: link}))
	stored, err := service.storedMessageForAction(ctx, testChannel, "image-1")
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Empty(t, stored.MediaType)
	assert.Empty(t, stored.DirectPath)
	assert.Empty(t, stored.URL)
}

func TestUpdateMessageOnChannelKeepsALinkPreviewOnlyWhileItsURLRemains(t *testing.T) {
	preview := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String("live now https://twitch.tv/example"),
		MatchedText: proto.String("https://twitch.tv/example"),
		Title:       proto.String("Example - Twitch"),
	}}

	service, ctx, edited, _ := channelEditTestService(t, channelMessage("link-1", preview))
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{
		MessageID: "link-1", Message: "ended, VOD: https://twitch.tv/example",
	}))
	assert.Equal(t, "ended, VOD: https://twitch.tv/example", edited().GetExtendedTextMessage().GetText())
	assert.Equal(t, "Example - Twitch", edited().GetExtendedTextMessage().GetTitle(), "the preview card must survive the edit")

	service, ctx, edited, _ = channelEditTestService(t, channelMessage("link-1", preview))
	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{
		MessageID: "link-1", Message: "stream ended",
	}))
	assert.Nil(t, edited().GetExtendedTextMessage(), "a preview whose URL was removed must not stay")
	assert.Equal(t, "stream ended", edited().GetConversation())
}

func TestUpdateMessageOnChannelEditsText(t *testing.T) {
	service, ctx, edited, _ := channelEditTestService(t, channelMessage("text-1", &waE2E.Message{Conversation: proto.String("old")}))

	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{MessageID: "text-1", Message: "new"}))
	assert.Equal(t, "new", edited().GetConversation())
}

func TestUpdateMessageOnChannelSendsANewLinkPreviewAsMedia(t *testing.T) {
	link := newLinkPreviewPage(t)
	service, ctx, edited, sent := channelEditTestService(t)

	require.NoError(t, editChannelMessage(service, ctx, domainMessage.UpdateMessageRequest{MessageID: "text-1", Message: "VOD", Link: link}))
	assert.Equal(t, "Countdown", edited().GetExtendedTextMessage().GetTitle())
	assert.True(t, proto.Equal(edited().GetExtendedTextMessage(), sent().GetEditedMessage().GetMessage().GetExtendedTextMessage()),
		"a preview edit must reach whatsmeow with the url media type")
}

func TestUpdateMessageOnChannelRefusesEditsItCannotApply(t *testing.T) {
	sticker := channelMessage("sticker-1", &waE2E.Message{StickerMessage: &waE2E.StickerMessage{URL: proto.String("https://mmg.whatsapp.net/s")}})
	tests := []struct {
		name    string
		request domainMessage.UpdateMessageRequest
		want    string
	}{
		{"missing from the latest messages", domainMessage.UpdateMessageRequest{MessageID: "gone", Message: "x"}, "not among the channel's latest 100 messages"},
		{"no text or caption", domainMessage.UpdateMessageRequest{MessageID: "sticker-1", Message: "x"}, "has no text or caption"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, ctx, _, sent := channelEditTestService(t, sticker)

			err := editChannelMessage(service, ctx, tt.request)
			require.ErrorContains(t, err, tt.want)
			assert.Nil(t, sent(), "nothing may be sent")
		})
	}
}
