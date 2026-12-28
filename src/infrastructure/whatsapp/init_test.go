package whatsapp

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// A phone that cannot decrypt a message asks for it again, sometimes long after
// the send. The request can name the chat by its LID instead of the number.
func TestSentMessagesCanBeResentAfterARestart(t *testing.T) {
	container := newTestSQLStore(t)
	device := newTestStoreDevice(container, types.NewADJID("628111111111", types.WhatsAppDomain, 9), "own")
	require.NoError(t, device.Save(t.Context()))
	phone := types.NewJID("628222222222", types.DefaultUserServer)
	lid := types.NewJID("123456789012345", types.HiddenUserServer)
	require.NoError(t, device.LIDs.PutLIDMapping(t.Context(), lid, phone))

	sent := &waE2E.Message{Conversation: proto.String("hi")}
	require.NoError(t, newClient(device, "before").DangerousInternals().AddRecentMessage(t.Context(), phone, "SENT1", sent, nil))

	restarted := newClient(device, "after").DangerousInternals()
	for _, chat := range []types.JID{phone, lid} {
		receipt := &events.Receipt{MessageSource: types.MessageSource{Chat: chat, Sender: chat}}
		message, err := restarted.GetMessageForRetry(t.Context(), receipt, "SENT1")
		require.NoError(t, err)
		require.NotNil(t, message)
		require.False(t, message.IsEmpty())
	}
}
