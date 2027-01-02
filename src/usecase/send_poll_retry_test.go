package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type heldPollDefinition struct {
	db.IChatStorageRepository
	entered, resume chan struct{}
}

func (r *heldPollDefinition) StoreSentMessage(ctx context.Context, message *db.Message) error {
	close(r.entered)
	<-r.resume
	return r.IChatStorageRepository.StoreSentMessage(ctx, message)
}

func TestPurgeWaitsForSentPollDefinition(t *testing.T) {
	repo := newScopeFixture(t).repo
	manager := whatsapp.NewDeviceManager(nil, nil, repo)
	jid := types.NewADJID("12025550101", 0, 7)
	client := scheduledPollClient(t, jid)
	slot := whatsapp.NewDeviceInstance("sales", client, repo)
	manager.AddDevice(slot)
	ctx := whatsapp.ContextWithDevice(t.Context(), slot)
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, client.GenerateMessageID())
	r := &heldPollDefinition{repo, make(chan struct{}), make(chan struct{})}
	base := NewSendService(r)
	base.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
	base.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: "poll", Timestamp: time.Now()}, nil
	}
	req := domainSend.PollRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeMember.User},
		Question: "Lunch?", Options: []string{"Pizza", "Sushi"}, MaxAnswer: 1}
	done := make(chan error, 1)
	go func() {
		_, err := base.SendPoll(ctx, req)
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
	replay, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	_, replayErr := base.SendPoll(replay, req)
	stop()
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err := manager.PurgeDevice(wait, slot.ID())
	close(r.resume)
	require.NoError(t, <-done)
	require.ErrorIs(t, replayErr, context.DeadlineExceeded, "a replay must wait for poll storage")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	base.Wait()
	require.NoError(t, manager.PurgeDevice(ctx, slot.ID()))
	poll, err := repo.GetPollDefinitionByIDAndDevice(jid.ToNonAD().String(), "poll")
	require.NoError(t, err)
	require.Nil(t, poll)
}

type failFirstPollWrite struct {
	db.IChatStorageRepository
	writes int
}

func (r *failFirstPollWrite) StoreSentMessage(ctx context.Context, message *db.Message) error {
	r.writes++
	if r.writes == 1 {
		return errors.New("poll transaction rejected")
	}
	return r.IChatStorageRepository.StoreSentMessage(ctx, message)
}

func TestPollReplayRepairsOnlyTheOriginalWrite(t *testing.T) {
	repo := &failFirstPollWrite{IChatStorageRepository: newScopeFixture(t).repo}
	account, _ := types.ParseJID(scopeDeviceA)
	client := scheduledPollClient(t, account)
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("desk", client, nil))
	ctx = whatsapp.ContextWithIdempotencyKey(ctx, client.GenerateMessageID())
	svc := NewSendService(repo)
	t.Cleanup(svc.Wait)
	svc.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
	sends := 0
	svc.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends++
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}, nil
	}
	req := domainSend.PollRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeMember.User}, Question: "Lunch?", Options: []string{"Pizza", "Sushi"}, MaxAnswer: 1}
	first, err := svc.SendPoll(ctx, req)
	require.NoError(t, err, "an acknowledged poll must not be dispatched again by the scheduler")
	require.NotEmpty(t, first.MessageID)
	require.Contains(t, first.Status, "local storage")
	req.Question = "Different question"
	req.Options[0] = "Other"
	for range 2 {
		reply, err := svc.SendPoll(ctx, req)
		require.NoError(t, err)
		require.Equal(t, first.MessageID, reply.MessageID)
		require.NotContains(t, reply.Status, "local storage")
	}
	require.Equal(t, 1, sends)
	require.Equal(t, 2, repo.writes)
	got, err := repo.GetPollDefinition(scopeDeviceA, scopeMember.String(), first.MessageID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "Lunch?", got.Question)
	require.Equal(t, "Pizza", got.Options[0].Name)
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

func TestPollVoteUsesOriginalSenderAndScopedOptions(t *testing.T) {
	f := newScopeFixture(t)
	creator, voter := types.NewJID("7111", types.HiddenUserServer), types.NewJID("7222", types.HiddenUserServer)
	client := scheduledPollClient(t, types.NewJID("628222222222", types.DefaultUserServer))
	client.Store.LID = voter
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("sales", client, nil))
	require.NoError(t, client.Store.LIDs.PutLIDMapping(ctx, creator, scopeMember))
	// A stored message without a local catalogue must not borrow another device's options.
	require.NoError(t, f.repo.StoreMessage(&db.Message{
		DeviceID: scopeDeviceB, ChatJID: scopeGroup.String(), Sender: scopeMember.String(),
		ID: "poll", Timestamp: time.Now(), Content: "Lunch?",
	}))
	req := domainMessage.PollVoteRequest{Phone: scopeGroup.String(), MessageID: "poll", Options: []string{"Sushi"}}
	require.NoError(t, f.repo.UpsertPollDefinition(&db.PollDefinition{
		DeviceID: scopeDeviceA, ChatJID: req.Phone, PollMessageID: req.MessageID, Options: []db.PollOption{{Name: "Sushi"}},
	}))
	_, err := f.service.PollVote(ctx, req)
	require.ErrorContains(t, err, "poll not found")
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, f.repo, &events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: scopeGroup, Sender: creator, IsGroup: true}, ID: "poll", Timestamp: time.Now()},
		Message: client.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1),
	}))
	_, err = f.service.PollVote(ctx, req)
	require.ErrorContains(t, err, "poll secret unavailable")

	secret := client.BuildPollCreation("Lunch?", req.Options, 1).GetMessageContextInfo().GetMessageSecret()
	require.NoError(t, client.Store.MsgSecrets.PutMessageSecret(ctx, scopeGroup, creator, "poll", secret))
	for _, options := range [][]string{nil, {""}, {"sushi"}, {"Pizza", "Sushi"}} {
		req.Options = options
		_, err = f.service.PollVote(ctx, req)
		require.Error(t, err)
	}
	var sent *waE2E.Message
	f.service.sendMessageFn = func(_ context.Context, _ *whatsmeow.Client, chat types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		require.Equal(t, scopeGroup, chat)
		sent = msg
		return whatsmeow.SendResponse{ID: "vote"}, nil
	}
	for _, options := range [][]string{{"Sushi"}, {}} {
		req.Options = options
		response, err := f.service.PollVote(ctx, req)
		require.NoError(t, err)
		require.Equal(t, "vote", response.MessageID)
		require.Equal(t, creator.String(), sent.GetPollUpdateMessage().GetPollCreationMessageKey().GetParticipant())
		vote, err := client.DecryptPollVote(ctx, &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: scopeGroup, Sender: voter, IsGroup: true}, ID: "vote"}, Message: sent})
		require.NoError(t, err)
		require.ElementsMatch(t, whatsmeow.HashPollOptions(options), vote.SelectedOptions)
	}
}

func TestDirectPollVote(t *testing.T) {
	for _, original := range []types.JID{types.NewJID("7111", types.HiddenUserServer), scopeMember} {
		t.Run(original.Server, func(t *testing.T) {
			f := newScopeFixture(t)
			creator := scheduledPollClient(t, scopeMember)
			voter := scheduledPollClient(t, types.NewJID("628222222222", types.DefaultUserServer))
			creator.Store.LID = types.NewJID("7111", types.HiddenUserServer)
			voter.Store.LID = types.NewJID("7222", types.HiddenUserServer)
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("desk", voter, nil))
			require.NoError(t, voter.Store.LIDs.PutLIDMapping(ctx, creator.Store.LID, scopeMember))
			poll := creator.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
			secret := poll.GetMessageContextInfo().GetMessageSecret()
			// Only the voter knows the mapping. The creator must decrypt votes for either original address.
			require.NoError(t, creator.Store.MsgSecrets.PutMessageSecret(ctx, voter.Store.LID, original, "p1", secret))
			require.NoError(t, voter.Store.MsgSecrets.PutMessageSecret(ctx, original, original, "p1", secret))
			require.NoError(t, whatsapp.StoreMessageEvent(ctx, f.repo, &events.Message{
				Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: original, Sender: original}, ID: "p1", Timestamp: time.Now()}, Message: poll,
			}))
			require.NoError(t, f.repo.UpsertPollDefinition(&db.PollDefinition{
				DeviceID: scopeDeviceB, ChatJID: scopeMember.String(), PollMessageID: "p1", Options: []db.PollOption{{Name: "Pizza"}, {Name: "Sushi"}},
			}))
			f.service.validateJIDFn = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
			f.service.sendMessageFn = func(ctx context.Context, _ *whatsmeow.Client, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
				decoded, err := creator.DecryptPollVote(ctx, &events.Message{
					Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: voter.Store.LID, Sender: voter.Store.LID}, ID: "vote"}, Message: msg,
				})
				require.NoError(t, err)
				require.Equal(t, whatsmeow.HashPollOptions([]string{"Pizza"}), decoded.SelectedOptions)
				return whatsmeow.SendResponse{ID: "vote"}, nil
			}
			result, err := f.service.PollVote(ctx, domainMessage.PollVoteRequest{MessageID: "p1", Phone: scopeMember.String(), Options: []string{"Pizza"}})
			require.NoError(t, err)
			require.Equal(t, "vote", result.MessageID)
		})
	}
}

func TestVoteOnOwnKeyedDirectPoll(t *testing.T) {
	f := newScopeFixture(t)
	creator := scheduledPollClient(t, types.NewJID("628222222222", types.DefaultUserServer))
	peer := scheduledPollClient(t, scopeMember)
	creator.Store.LID = types.NewJID("7111", types.HiddenUserServer)
	peer.Store.LID = types.NewJID("7222", types.HiddenUserServer)
	slot := whatsapp.NewDeviceInstance("desk", creator, nil)
	ctx := whatsapp.ContextWithDevice(t.Context(), slot)
	ctx = whatsapp.ContextWithSendMessageID(ctx, "poll")
	require.NoError(t, creator.Store.LIDs.PutLIDMapping(ctx, peer.Store.LID, scopeMember))
	require.NoError(t, creator.Store.LIDs.PutLIDMapping(ctx, creator.Store.LID, creator.Store.GetJID()))
	poll := creator.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
	require.NoError(t, pinPollSecret(ctx, slot.PairedSender(), scopeMember, poll))
	retry := creator.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 1)
	require.NoError(t, pinPollSecret(ctx, slot.PairedSender(), scopeMember, retry))
	require.Equal(t, poll.GetMessageContextInfo().GetMessageSecret(), retry.GetMessageContextInfo().GetMessageSecret())
	secret := poll.GetMessageContextInfo().GetMessageSecret()
	// SendMessage rewrites direct messages to LIDs before recording the secret.
	require.NoError(t, creator.Store.MsgSecrets.PutMessageSecret(ctx, peer.Store.LID, creator.Store.LID, "poll", secret))
	require.NoError(t, peer.Store.MsgSecrets.PutMessageSecret(ctx, creator.Store.LID, creator.Store.LID, "poll", secret))
	require.NoError(t, whatsapp.StoreSentMessage(ctx, f.repo, "poll", scopeDeviceB, scopeMember.String(), "Lunch?", time.Now(), poll))
	require.NoError(t, f.repo.UpsertPollDefinition(&db.PollDefinition{
		DeviceID: scopeDeviceB, ChatJID: scopeMember.String(), PollMessageID: "poll", Options: []db.PollOption{{Name: "Pizza"}, {Name: "Sushi"}},
	}))
	f.service.validateJIDFn = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
	f.service.sendMessageFn = func(ctx context.Context, _ *whatsmeow.Client, _ types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		require.True(t, msg.GetPollUpdateMessage().GetPollCreationMessageKey().GetFromMe())
		decoded, err := peer.DecryptPollVote(ctx, &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: creator.Store.LID, Sender: creator.Store.LID}, ID: "vote"}, Message: msg,
		})
		require.NoError(t, err)
		require.Equal(t, whatsmeow.HashPollOptions([]string{"Pizza"}), decoded.SelectedOptions)
		return whatsmeow.SendResponse{ID: "vote"}, nil
	}
	req := domainMessage.PollVoteRequest{MessageID: "poll", Phone: scopeMember.String(), Options: []string{"Pizza"}}
	_, err := f.service.PollVote(ctx, req)
	require.NoError(t, err)

	// Older installations also reserved this same ID under both phone JIDs.
	require.NoError(t, creator.Store.MsgSecrets.PutMessageSecret(ctx, scopeMember, creator.Store.GetJID(), "poll", secret))
	_, err = f.service.PollVote(ctx, req)
	require.NoError(t, err)
}

// The same stored poll is voted on before and after the group's migration.
func TestPollVoteGroupAddressingMigration(t *testing.T) {
	for _, role := range []string{"member", "creator"} {
		t.Run(role, func(t *testing.T) {
			f := newScopeFixture(t)
			voter := scheduledPollClient(t, types.NewADJID("628222222222", types.WhatsAppDomain, 3))
			voter.Store.LID = types.NewADJID("7222", types.LIDDomain, 3)
			voter.UseRetryMessageStore = true
			peer := scheduledPollClient(t, scopeMember)
			peer.Store.LID = types.NewJID("7111", types.HiddenUserServer)
			author := peer
			own := role == "creator"
			if own {
				author = voter
			}
			ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("sales", voter, nil))
			group := &types.GroupInfo{JID: scopeGroup, AddressingMode: types.AddressingModePN}
			voter.DangerousInternals().CacheGroupInfo(group, true)
			f.service.pollGroupInfoFn = func(_ context.Context, jid types.JID) (*types.GroupInfo, error) {
				require.Equal(t, scopeGroup, jid)
				// Only refresh the initially stale cache when GetGroupInfo is called.
				voter.DangerousInternals().CacheGroupInfo(group, true)
				return group, nil
			}
			creatorPN := author.Store.GetJID().ToNonAD()
			poll := author.BuildPollCreation("Lunch?", []string{"Pizza", "Sushi"}, 2)
			for _, cli := range []*whatsmeow.Client{voter, peer} {
				require.NoError(t, cli.Store.MsgSecrets.PutMessageSecret(ctx, scopeGroup, creatorPN, "legacy", poll.GetMessageContextInfo().GetMessageSecret()))
			}
			require.NoError(t, whatsapp.StoreMessageEvent(ctx, f.repo, &events.Message{
				Info: types.MessageInfo{ID: "legacy", Timestamp: time.Now(), MessageSource: types.MessageSource{
					Chat: scopeGroup, Sender: creatorPN, IsFromMe: own, IsGroup: true, AddressingMode: types.AddressingModePN,
				}}, Message: poll,
			}))
			require.NoError(t, f.repo.UpsertPollDefinition(&db.PollDefinition{
				DeviceID: scopeDeviceB, ChatJID: scopeGroup.String(), PollMessageID: "legacy",
				Options: []db.PollOption{{Name: "Pizza"}, {Name: "Sushi"}}, SelectableOptionCount: 2,
			}))

			for _, mode := range []types.AddressingMode{types.AddressingModePN, types.AddressingModeLID} {
				group.AddressingMode = mode
				for _, choice := range []struct {
					name    string
					options []string
				}{{"vote", []string{"Pizza", "Sushi"}}, {"withdraw", []string{}}} {
					t.Run(string(mode)+"/"+choice.name, func(t *testing.T) {
						var received *events.Message
						f.service.sendMessageFn = func(ctx context.Context, cli *whatsmeow.Client, chat types.JID, msg *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
							require.Same(t, voter, cli)
							require.Equal(t, scopeGroup, chat)
							received = simulateGroupPollDelivery(t, ctx, cli, peer, msg, mode)
							return whatsmeow.SendResponse{ID: received.Info.ID}, nil
						}
						out, err := f.service.PollVote(ctx, domainMessage.PollVoteRequest{Phone: scopeGroup.String(), MessageID: "legacy", Options: choice.options})
						require.NoError(t, err)
						require.NotNil(t, received)
						require.Equal(t, received.Info.ID, out.MessageID)
						key := received.Message.GetPollUpdateMessage().GetPollCreationMessageKey()
						require.Equal(t, "legacy", key.GetID())
						require.Equal(t, creatorPN.String(), key.GetParticipant())
						require.Equal(t, own, key.GetFromMe())
						require.Equal(t, scopeGroup.String(), key.GetRemoteJID())
						decoded, err := peer.DecryptPollVote(ctx, received)
						require.NoError(t, err)
						require.ElementsMatch(t, whatsmeow.HashPollOptions(choice.options), decoded.SelectedOptions)
					})
				}
			}
		})
	}
}

func simulateGroupPollDelivery(t *testing.T, ctx context.Context, voter, peer *whatsmeow.Client, msg *waE2E.Message, mode types.AddressingMode) *events.Message {
	t.Helper()
	// SendMessage picks resp.Sender from its group cache before the retry-store
	// write. Cancel that write to stop before network I/O.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	resp, err := voter.SendMessage(stopped, scopeGroup, msg)
	require.ErrorIs(t, err, context.Canceled)
	attrs := waBinary.Attrs{"from": scopeGroup, "participant": resp.Sender, "addressing_mode": string(mode)}
	if mode == types.AddressingModeLID {
		require.Equal(t, voter.Store.LID, resp.Sender)
		attrs["participant_pn"] = voter.Store.GetJID().ToNonAD()
	} else {
		require.Equal(t, voter.Store.GetJID(), resp.Sender)
	}
	source, err := peer.DangerousInternals().ParseMessageSource(&waBinary.Node{Tag: "message", Attrs: attrs}, true)
	require.NoError(t, err)
	// Match whatsmeow.handleEncryptedMessage before dispatching to the receiver.
	if !source.SenderAlt.IsEmpty() {
		peer.StoreLIDPNMapping(ctx, source.SenderAlt, source.Sender)
	}
	wire, err := proto.Marshal(msg)
	require.NoError(t, err)
	var received waE2E.Message
	require.NoError(t, proto.Unmarshal(wire, &received))
	return &events.Message{Info: types.MessageInfo{MessageSource: source, ID: resp.ID}, Message: &received}
}

func TestPollVoteStopsWhenGroupIdentityUnavailable(t *testing.T) {
	f := newScopeFixture(t)
	voter := scheduledPollClient(t, types.NewJID("628222222222", types.DefaultUserServer))
	ctx := whatsapp.ContextWithDevice(t.Context(), whatsapp.NewDeviceInstance("sales", voter, nil))
	f.storeMessage(t, db.Message{ID: "legacy", DeviceID: scopeDeviceB, Sender: scopeMember.String(), Content: "Lunch?"})
	require.NoError(t, f.repo.UpsertPollDefinition(&db.PollDefinition{
		DeviceID: scopeDeviceB, ChatJID: scopeGroup.String(), PollMessageID: "legacy", Options: []db.PollOption{{Name: "Pizza"}},
	}))
	require.NoError(t, voter.Store.MsgSecrets.PutMessageSecret(ctx, scopeGroup, scopeMember, "legacy", make([]byte, 32)))
	f.service.sendMessageFn = func(context.Context, *whatsmeow.Client, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		t.Fatal("unexpected vote dispatch")
		return whatsmeow.SendResponse{}, nil
	}
	req := domainMessage.PollVoteRequest{Phone: scopeGroup.String(), MessageID: "legacy", Options: []string{"Pizza"}}
	f.service.pollGroupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) { return nil, whatsmeow.ErrNotInGroup }
	_, err := f.service.PollVote(ctx, req)
	require.ErrorIs(t, err, whatsmeow.ErrNotInGroup)
	f.service.pollGroupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
		return &types.GroupInfo{JID: types.NewJID("42", types.GroupServer)}, nil
	}
	_, err = f.service.PollVote(ctx, req)
	require.ErrorContains(t, err, "could not confirm poll group identity")
	f.service.pollGroupInfoFn = func(context.Context, types.JID) (*types.GroupInfo, error) {
		return &types.GroupInfo{JID: scopeGroup, AddressingMode: types.AddressingModeLID}, nil
	}
	_, err = f.service.PollVote(ctx, req)
	require.ErrorContains(t, err, "poll voter identity unavailable")
}
