package whatsapp

import (
	"context"
	"errors"
	"sync"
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

// client.SendMessage would send the poll without its marker. It also stores the
// poll's secret before sending it.
func TestSendMessageSendsChannelPollsItself(t *testing.T) {
	me := types.JID{User: "628123456789", Device: 3, Server: types.DefaultUserServer}
	client := newPollCryptoClient(t, "channel-poll", me)
	poll := client.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
	original := sendChannelNode
	t.Cleanup(func() { sendChannelNode = original })
	var sent []waBinary.Node
	sendChannelNode = func(ctx context.Context, _ *whatsmeow.Client, node waBinary.Node) ([]byte, error) {
		sent = append(sent, node)
		client.DangerousInternals().ReceiveResponse(ctx, &waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": "POLL1", "server_id": "111", "t": "1798367165"}})
		return nil, nil
	}

	resp, err := SendMessage(client, t.Context(), channelTestJID, poll, whatsmeow.SendRequestExtra{ID: "POLL1"})
	require.NoError(t, err)
	require.EqualValues(t, 111, resp.ServerID)
	require.Len(t, sent, 1)
	require.Equal(t, "creation", sent[0].GetChildByTag("meta").Attrs["polltype"])

	secret, sender, err := client.Store.MsgSecrets.GetMessageSecret(t.Context(), channelTestJID, me.ToNonAD(), "POLL1")
	require.NoError(t, err)
	require.Equal(t, poll.GetMessageContextInfo().GetMessageSecret(), secret)
	require.Equal(t, me.ToNonAD(), sender.ToNonAD())
}

func TestAwaitChannelAck(t *testing.T) {
	const id = "SEND1"
	client := whatsmeow.NewClient(&store.Device{}, nil)
	reply := func(node waBinary.Node) func() ([]byte, error) {
		return func() ([]byte, error) {
			client.DangerousInternals().ReceiveResponse(t.Context(), &node)
			return nil, nil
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

	// whatsmeow waits 5 seconds for a reconnect before it gives up on a resend.
	for name, tc := range map[string]struct {
		data []byte
		wait time.Duration
	}{
		"waits for a reconnect to resend after a lost connection": {[]byte("frame"), 5 * time.Second},
		"reports a lost connection when nothing can be resent":    {nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := whatsmeow.NewClient(&store.Device{}, nil)
				start := time.Now()
				_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, func() ([]byte, error) {
					client.DangerousInternals().ClearResponseWaiters(&waBinary.Node{Tag: "xmlstreamend"})
					return tc.data, nil
				})
				var disconnected *whatsmeow.DisconnectedError
				require.ErrorAs(t, err, &disconnected)
				require.Equal(t, tc.wait, time.Since(start))
			})
		})
	}

	// A resend that times out leaves its own waiter behind in whatsmeow.
	t.Run("leaves no waiter after a failed resend", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := whatsmeow.NewClient(&store.Device{}, nil)
			internals := client.DangerousInternals()
			_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, func() ([]byte, error) {
				internals.ClearResponseWaiters(&waBinary.Node{Tag: "xmlstreamend"})
				internals.WaitResponse(id)
				return []byte("frame"), nil
			})
			require.Error(t, err)
			late := waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": id}}
			require.False(t, internals.ReceiveResponse(t.Context(), &late))
		})
	})

	// whatsmeow hands an answer to its waiter without a lock, so closing the
	// waiter's channel meanwhile panics.
	t.Run("survives an answer that arrives while it gives up", func(t *testing.T) {
		answer := waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"id": id, "t": "1798367165"}}
		for range 20000 {
			ctx, cancel := context.WithCancel(t.Context())
			var late sync.WaitGroup
			_, _ = awaitChannelAck(ctx, client, channelTestJID, id, func() ([]byte, error) {
				late.Go(func() { client.DangerousInternals().ReceiveResponse(t.Context(), &answer) })
				late.Go(cancel)
				return nil, nil
			})
			late.Wait()
		}
	})

	t.Run("returns a failed send", func(t *testing.T) {
		offline := errors.New("offline")
		_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, func() ([]byte, error) { return nil, offline })
		require.ErrorIs(t, err, offline)
	})

	t.Run("does not wait forever", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sent := func() ([]byte, error) { return []byte("frame"), nil }
			_, err := awaitChannelAck(t.Context(), client, channelTestJID, id, sent)
			require.ErrorIs(t, err, whatsmeow.ErrMessageTimedOut)

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err = awaitChannelAck(ctx, client, channelTestJID, id, sent)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
	})
}
