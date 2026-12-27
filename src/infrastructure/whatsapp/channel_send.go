package whatsapp

import (
	"context"
	"fmt"
	"time"

	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// channelAckTimeout matches the default of whatsmeow's SendMessage.
const channelAckTimeout = 75 * time.Second

// SendMessage is client.SendMessage with support for polls in channels.
//
// shortcut: whatsmeow sends a channel poll without the polltype marker, which
// WhatsApp rejects with error 479. Call client.SendMessage directly once the
// pinned whatsmeow includes tulir/whatsmeow#908.
func SendMessage(client *whatsmeow.Client, ctx context.Context, to types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if to.Server != types.NewsletterServer || msg.GetPollCreationMessage() == nil {
		return client.SendMessage(ctx, to, msg, extra...)
	}
	var id types.MessageID
	if len(extra) > 0 {
		id = extra[0].ID
	}
	if id == "" {
		id = client.GenerateMessageID()
	}
	node, err := channelPollNode(to, id, msg)
	if err != nil {
		return whatsmeow.SendResponse{}, err
	}
	// Voting needs the secret. client.SendMessage stores it before sending too.
	if err := client.Store.MsgSecrets.PutMessageSecret(ctx, to, client.Store.GetJID(), id, msg.GetMessageContextInfo().GetMessageSecret()); err != nil {
		logrus.WithError(err).Warnf("Failed to store the secret of channel poll %s", id)
	}
	return awaitChannelAck(ctx, client, to, id, func() error {
		return client.DangerousInternals().SendNode(ctx, node)
	})
}

// SendChannelReaction reacts to a channel post, or removes the reaction when
// emoji is empty. whatsmeow does not wait for WhatsApp to accept it.
func SendChannelReaction(ctx context.Context, client *whatsmeow.Client, channel types.JID, serverID types.MessageServerID, emoji string) (whatsmeow.SendResponse, error) {
	id := client.GenerateMessageID()
	return awaitChannelAck(ctx, client, channel, id, func() error {
		return client.NewsletterSendReaction(ctx, channel, serverID, emoji, id)
	})
}

func channelPollNode(channel types.JID, id types.MessageID, poll *waE2E.Message) (waBinary.Node, error) {
	plaintext, err := proto.Marshal(poll)
	if err != nil {
		return waBinary.Node{}, fmt.Errorf("failed to marshal channel poll: %w", err)
	}
	return waBinary.Node{
		Tag:   "message",
		Attrs: waBinary.Attrs{"to": channel, "id": id, "type": "poll"},
		Content: []waBinary.Node{
			{Tag: "meta", Attrs: waBinary.Attrs{"polltype": "creation"}},
			{Tag: "plaintext", Content: plaintext},
		},
	}, nil
}

// awaitChannelAck runs send and waits until WhatsApp accepts or rejects the
// channel message with that ID.
func awaitChannelAck(ctx context.Context, client *whatsmeow.Client, channel types.JID, id types.MessageID, send func() error) (whatsmeow.SendResponse, error) {
	resp := whatsmeow.SendResponse{ID: id, Chat: channel}
	internals := client.DangerousInternals()
	acks := internals.WaitResponse(id)
	if err := send(); err != nil {
		internals.CancelResponse(id, acks)
		return resp, err
	}
	timeout := time.NewTimer(channelAckTimeout)
	defer timeout.Stop()
	select {
	case ack := <-acks:
		if ack.Tag != "ack" {
			return resp, &whatsmeow.DisconnectedError{Action: "channel send", Node: ack}
		}
		attrs := ack.AttrGetter()
		resp.ServerID = types.MessageServerID(attrs.OptionalInt("server_id"))
		resp.Timestamp = attrs.UnixTime("t")
		if code := attrs.OptionalInt("error"); code != 0 {
			return resp, fmt.Errorf("%w %d", whatsmeow.ErrServerReturnedError, code)
		}
		return resp, nil
	case <-timeout.C:
		internals.CancelResponse(id, acks)
		return resp, whatsmeow.ErrMessageTimedOut
	case <-ctx.Done():
		internals.CancelResponse(id, acks)
		return resp, ctx.Err()
	}
}
