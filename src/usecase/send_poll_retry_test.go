package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type heldPollDefinition struct {
	db.IChatStorageRepository
	entered, resume chan struct{}
}

func (r *heldPollDefinition) UpsertPollDefinition(p *db.PollDefinition) error {
	close(r.entered)
	<-r.resume
	return r.IChatStorageRepository.UpsertPollDefinition(p)
}

func TestPurgeWaitsForSentPollDefinition(t *testing.T) {
	repo := newScopeFixture(t).repo
	manager := whatsapp.NewDeviceManager(nil, nil, repo)
	jid := types.NewADJID("12025550101", 0, 7)
	slot := whatsapp.NewDeviceInstance("sales", whatsmeow.NewClient(&store.Device{ID: &jid}, nil), repo)
	manager.AddDevice(slot)
	ctx := whatsapp.ContextWithDevice(t.Context(), slot)
	r := &heldPollDefinition{repo, make(chan struct{}), make(chan struct{})}
	base := NewSendService(r)
	base.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
	base.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: "poll", Timestamp: time.Now()}, nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := base.SendPoll(ctx, domainSend.PollRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeMember.User},
			Question: "Lunch?", Options: []string{"Pizza", "Sushi"}, MaxAnswer: 1})
		done <- err
	}()
	select {
	case <-r.entered:
	case err := <-done:
		t.Fatalf("poll returned early: %v", err)
	case <-time.After(3 * time.Second):
		close(r.resume)
		t.Fatal("poll did not reach storage")
	}
	base.Wait()
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err := manager.PurgeDevice(wait, slot.ID())
	close(r.resume)
	require.NoError(t, <-done)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, manager.PurgeDevice(ctx, slot.ID()))
	poll, err := repo.GetPollDefinitionByIDAndDevice(jid.ToNonAD().String(), "poll")
	require.NoError(t, err)
	require.Nil(t, poll)
}

func TestImmediatePollRetryDecryptsVotesWithDeliveredSecret(t *testing.T) {
	creator := types.NewJID("628111", types.DefaultUserServer)
	voter := types.NewJID("628222", types.DefaultUserServer)
	sender, recipient := scheduledPollClient(t, creator), scheduledPollClient(t, voter)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("slot", sender, nil))
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, sender.GenerateMessageID())
	service := NewSendService(newScopeFixture(t).repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeGroup, nil }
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
	readErr := errors.New("secret store unavailable")
	unavailable := whatsmeow.NewClient(&store.Device{ID: &creator, MsgSecrets: &store.NoopStore{Error: readErr}}, nil)
	_, err = service.SendPoll(whatsapp.ContextWithDevice(ctx, whatsapp.NewDeviceInstance("slot", unavailable, nil)), request)
	require.ErrorIs(t, err, readErr)
	require.Len(t, ids, 1)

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

func TestPollSecretUsesAdmittedSessionDuringLogout(t *testing.T) {
	jid := types.NewADJID("12025550101", 0, 7)
	readErr := errors.New("original store")
	device := &store.Device{ID: &jid, Container: &store.NoopStore{}, MsgSecrets: &store.NoopStore{Error: readErr}}
	sender := whatsapp.NewDeviceInstance("sales", whatsmeow.NewClient(device, nil), nil).PairedSender()
	ctx := whatsapp.ContextWithSendMessageID(t.Context(), "poll")
	done := make(chan error, 1)
	go func() { done <- device.Delete(ctx) }()
	err := pinPollSecret(ctx, sender, scopeGroup, &waE2E.Message{})
	require.NoError(t, <-done)
	require.ErrorIs(t, err, readErr)
	_, got := sender.PollSecretStore()
	require.Equal(t, jid, got)
}
