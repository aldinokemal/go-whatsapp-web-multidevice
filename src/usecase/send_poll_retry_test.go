package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestImmediatePollRetryDecryptsVotesWithDeliveredSecret(t *testing.T) {
	creator := types.NewJID("628111", types.DefaultUserServer)
	voter := types.NewJID("628222", types.DefaultUserServer)
	sender, recipient := scheduledPollClient(t, creator), scheduledPollClient(t, voter)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot", sender, nil))
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, sender.GenerateMessageID())
	service := NewSendService(newScopeFixture(t).repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(context.Context, *whatsmeow.Client, string) (types.JID, error) { return scopeGroup, nil }
	request := domainSend.PollRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeGroup.String()}, Question: "Lunch?", Options: []string{"Pizza", "Sushi"}, MaxAnswer: 1}

	var ids []string
	var delivered []byte
	networkErr := errors.New("network failed after storing poll secret")
	service.sendMessage = func(client *whatsmeow.Client, ctx context.Context, chat types.JID, msg *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		id := extra[0].ID
		ids = append(ids, id)
		secret := msg.GetMessageContextInfo().GetMessageSecret()
		// Like whatsmeow, store the secret before attempting network delivery.
		require.NoError(t, client.Store.MsgSecrets.PutMessageSecret(ctx, chat, creator, id, secret))
		if len(ids) == 1 {
			return whatsmeow.SendResponse{}, networkErr
		}
		delivered = secret
		return whatsmeow.SendResponse{ID: id, Timestamp: time.Now()}, nil
	}

	_, err := service.SendPoll(ctx, request)
	require.ErrorIs(t, err, networkErr)
	// An unreadable secret must stop the send and release the key for a retry.
	secrets := sender.Store.MsgSecrets
	readErr := errors.New("secret store unavailable")
	sender.Store.MsgSecrets = &store.NoopStore{Error: readErr}
	_, err = service.SendPoll(ctx, request)
	require.ErrorIs(t, err, readErr)
	require.Len(t, ids, 1)
	sender.Store.MsgSecrets = secrets

	response, err := service.SendPoll(ctx, request)
	require.NoError(t, err)
	require.Equal(t, []string{response.MessageID, response.MessageID}, ids)
	require.NoError(t, recipient.Store.MsgSecrets.PutMessageSecret(ctx, scopeGroup, creator, response.MessageID, delivered))
	vote, err := recipient.BuildPollVote(ctx, &types.MessageInfo{MessageSource: types.MessageSource{Chat: scopeGroup, Sender: creator, IsGroup: true}, ID: response.MessageID}, []string{"Sushi"})
	require.NoError(t, err)
	decrypted, err := sender.DecryptPollVote(ctx, &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: scopeGroup, Sender: voter, IsGroup: true}, ID: "VOTE"}, Message: vote})
	require.NoError(t, err)
	require.Equal(t, whatsmeow.HashPollOptions([]string{"Sushi"}), decrypted.SelectedOptions)
}
