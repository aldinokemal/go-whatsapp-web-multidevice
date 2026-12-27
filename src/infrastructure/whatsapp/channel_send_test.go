package whatsapp

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var channelTestJID = types.NewJID("120363000000000001", types.NewsletterServer)

// WhatsApp rejects a channel poll without the polltype marker with error 479.
func TestChannelPollNodeNamesThePollType(t *testing.T) {
	poll := (&whatsmeow.Client{}).BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
	node, err := channelPollNode(channelTestJID, "POLL1", poll)
	require.NoError(t, err)
	require.Equal(t, waBinary.Attrs{"to": channelTestJID, "id": "POLL1", "type": "poll"}, node.Attrs)
	require.Equal(t, "creation", node.GetChildByTag("meta").Attrs["polltype"])
	plaintext := node.GetChildByTag("plaintext")
	body, ok := plaintext.Content.([]byte)
	require.True(t, ok)
	var sent waE2E.Message
	require.NoError(t, proto.Unmarshal(body, &sent))
	require.True(t, proto.Equal(poll, &sent))
}

// Voting reads the poll's secret, which client.SendMessage stores before sending.
func TestSendMessageKeepsTheSecretOfAChannelPoll(t *testing.T) {
	me := types.JID{User: "628123456789", Device: 3, Server: types.DefaultUserServer}
	client := newPollCryptoClient(t, "channel-poll", me)
	poll := client.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)

	_, err := SendMessage(client, t.Context(), channelTestJID, poll, whatsmeow.SendRequestExtra{ID: "POLL1"})
	require.ErrorIs(t, err, whatsmeow.ErrNotConnected)

	secret, sender, err := client.Store.MsgSecrets.GetMessageSecret(t.Context(), channelTestJID, me.ToNonAD(), "POLL1")
	require.NoError(t, err)
	require.Equal(t, poll.GetMessageContextInfo().GetMessageSecret(), secret)
	require.Equal(t, me.ToNonAD(), sender.ToNonAD())
}

func TestAwaitChannelAck(t *testing.T) {
	const id = "SEND1"
	client := whatsmeow.NewClient(&store.Device{}, nil)
	reply := func(node waBinary.Node) func() error {
		return func() error {
			client.DangerousInternals().ReceiveResponse(t.Context(), &node)
			return nil
		}
	}

	t.Run("returns WhatsApp's server ID and time", func(t *testing.T) {
		resp, err := awaitChannelAck(t.Context(), client, channelTestJID, id, reply(waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": id, "server_id": "111", "t": "1798367165"}}))
		require.NoError(t, err)
		require.Equal(t, whatsmeow.SendResponse{ID: id, ServerID: 111, Chat: channelTestJID, Timestamp: time.Unix(1798367165, 0)}, resp)
	})

	t.Run("reports a rejection", func(t *testing.T) {
		_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, reply(waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": id, "error": "479", "t": "1798367165"}}))
		require.ErrorIs(t, err, whatsmeow.ErrServerReturnedError)
		require.ErrorContains(t, err, "479")
	})

	t.Run("reports a lost connection", func(t *testing.T) {
		_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, func() error {
			client.DangerousInternals().ClearResponseWaiters(&waBinary.Node{Tag: "xmlstreamend"})
			return nil
		})
		var disconnected *whatsmeow.DisconnectedError
		require.ErrorAs(t, err, &disconnected)
	})

	t.Run("returns a failed send", func(t *testing.T) {
		offline := errors.New("offline")
		_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, func() error { return offline })
		require.ErrorIs(t, err, offline)
	})

	t.Run("does not wait forever", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sent := func() error { return nil }
			_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, sent)
			require.ErrorIs(t, err, whatsmeow.ErrMessageTimedOut)

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err = awaitChannelAck(ctx, client, channelTestJID, id, sent)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}
