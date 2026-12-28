package whatsapp

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func eventTestStore(t *testing.T) domainChatStorage.IChatStorageRepository {
	t.Helper()
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "events.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	return repo
}

func TestLiveNewsletterEditPreservesPostIdentity(t *testing.T) {
	const device = "15550101140@s.whatsapp.net"
	repo := eventTestStore(t).(*chatstorage.SQLRepository)
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(device, nil, repo))
	channel := types.NewJID("120363000000001140", types.NewsletterServer)
	sent := time.Unix(1788249600, 0)
	// whatsmeow sends the new post body directly under the original ID.
	deliver := func(id, body string, editAt time.Time) {
		evt := &events.Message{
			Info:    types.MessageInfo{ID: id, Timestamp: sent, MessageSource: types.MessageSource{Chat: channel, Sender: channel}},
			Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String(body), URL: proto.String(body + ".jpg")}},
		}
		if !editAt.IsZero() {
			evt.Info.Timestamp = editAt.Truncate(time.Second)
			evt.NewsletterMeta = &events.NewsletterMessageMeta{OriginalTS: sent, EditTS: editAt}
		}
		require.NoError(t, StoreMessageEvent(ctx, repo, evt))
	}
	first := sent.Add(10 * time.Second)
	second := first.Add(300 * time.Millisecond)
	deliver("post", "first", first)
	deliver("post", "second", second)
	deliver("post", "first", first)
	deliver("post", "original", time.Time{})
	row, err := repo.GetMessageByIDChatAndDevice(device, channel.String(), "post")
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, "second", row.Content)
	require.Equal(t, "second.jpg", row.URL)
	require.True(t, row.Timestamp.Equal(sent))
	edits, err := repo.GetMessageEdits("post", device)
	require.NoError(t, err)
	require.Len(t, edits, 2)
	require.True(t, edits[1].EditedAt.Equal(second))
	chat, err := repo.GetChatByDevice(device, channel.String())
	require.NoError(t, err)
	require.True(t, chat.LastMessageTime.Equal(sent))

	// A channel sender must not gain ownership of an account-authored post.
	require.NoError(t, StoreSentMessage(ctx, repo, "own", device, channel.String(), "mine", sent, nil))
	deliver("own", "other", second)
	own, err := repo.GetMessageByIDChatAndDevice(device, channel.String(), "own")
	require.NoError(t, err)
	require.Equal(t, "mine", own.Content)
}

func TestCreateMessageGroupAdminRevoke(t *testing.T) {
	const (
		groupJID = "120363000000000001@g.us"
		author   = "628111111111@s.whatsapp.net"
		revoker  = "628222222222@s.whatsapp.net"
	)
	for _, tc := range []struct {
		name        string
		admin       bool
		participant string
		authorized  bool
	}{
		{"admin deletes the author message", true, author, true},
		{"non-admin peer is denied", false, author, false},
		{"admin naming another author is denied", true, revoker, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := eventTestStore(t)
			deviceID := t.Name()
			enabled := config.ChatwootEnabled
			config.ChatwootEnabled = true
			t.Cleanup(func() {
				config.ChatwootEnabled = enabled
				ForgetMessageAuthorizationsForTest(deviceID)
			})
			var asked []string
			original := fetchGroupInfoFn
			fetchGroupInfoFn = func(_ context.Context, _ *whatsmeow.Client, group types.JID) (*types.GroupInfo, error) {
				asked = append(asked, group.String())
				revokerJID, _ := types.ParseJID(revoker)
				return &types.GroupInfo{Participants: []types.GroupParticipant{{JID: revokerJID, IsAdmin: tc.admin}}}, nil
			}
			t.Cleanup(func() { fetchGroupInfoFn = original })
			require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
				ID: "SPAM", ChatJID: groupJID, DeviceID: deviceID, Sender: author, Content: "spam", Timestamp: time.Now(),
			}))

			group, _ := types.ParseJID(groupJID)
			sender, _ := types.ParseJID(revoker)
			ctx := ContextWithDevice(t.Context(), NewDeviceInstance(deviceID, &whatsmeow.Client{Store: &store.Device{}}, repo))
			require.NoError(t, StoreMessageEvent(ctx, repo, &events.Message{
				Info: types.MessageInfo{
					MessageSource: types.MessageSource{Chat: group, Sender: sender, IsGroup: true},
					ID:            "REV-ADMIN",
					Edit:          types.EditAttributeAdminRevoke,
					Timestamp:     time.Now(),
				},
				Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
					Type: waE2E.ProtocolMessage_REVOKE.Enum(),
					Key: &waCommon.MessageKey{
						RemoteJID:   proto.String(groupJID),
						ID:          proto.String("SPAM"),
						FromMe:      proto.Bool(false),
						Participant: proto.String(tc.participant),
					},
				}},
			}))

			kept, err := repo.GetMessageByIDAndDevice(deviceID, "SPAM")
			require.NoError(t, err)
			require.Equal(t, !tc.authorized, kept != nil)
			eventOK, ok := MessageEventAuthorized(deviceID, "REV-ADMIN")
			require.True(t, ok)
			require.Equal(t, tc.authorized, eventOK)
			if tc.authorized {
				require.Equal(t, []string{groupJID}, asked)
			}
		})
	}
}

func TestGroupMessagePushNameDoesNotReplaceSubject(t *testing.T) {
	repo := eventTestStore(t)
	group := types.NewJID("12345", types.GroupServer)
	sender := types.NewJID("15550102000", types.DefaultUserServer)
	device := "device-a"
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(device, nil, repo))
	if got := chatNameFallback(nil, group, sender.User, "Sender Name"); got != "Group 12345" {
		t.Fatalf("group getter returned participant name: %q", got)
	}
	if err := repo.StoreChat(&domainChatStorage.Chat{DeviceID: device, JID: group.String(), Name: "Team subject"}); err != nil {
		t.Fatal(err)
	}
	evt := &events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: group, Sender: sender},
		ID:            "group-msg", PushName: "Sender Name", Timestamp: time.Now(),
	}, Message: &waE2E.Message{Conversation: proto.String("hello group")}}
	if err := StoreMessageEvent(ctx, repo, evt); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetChatByDevice(device, group.String())
	if err != nil || got == nil || got.Name != "Team subject" {
		t.Fatalf("participant pushname changed group: %+v, %v", got, err)
	}

	other := ContextWithDevice(t.Context(), NewDeviceInstance("device-b", nil, repo))
	require.NoError(t, StoreMessageEvent(other, repo, evt))
	got, err = repo.GetChatByDevice("device-b", group.String())
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "Group 12345", got.Name)
}

func TestGetReactionForEvent(t *testing.T) {
	repo := eventTestStore(t)
	target := func(ctx context.Context, evt *events.Message) *domainChatStorage.Reaction {
		reaction, err := reactionFromEvent(ctx, evt)
		require.NoError(t, err)
		require.NotNil(t, reaction)
		return reaction
	}
	device := "device-a@s.whatsapp.net"
	chat := types.NewJID("628123456789", types.DefaultUserServer)
	sender := types.NewJID("628111111111", types.DefaultUserServer)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(device, nil, repo))
	evt := &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: sender}},
		Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key:  &waCommon.MessageKey{ID: proto.String("msg-1")},
			Text: proto.String(""),
		}},
	}
	if err := repo.StoreReaction(&domainChatStorage.Reaction{
		MessageID: "msg-1", ChatJID: chat.String(), DeviceID: device,
		ReactorJID: sender.String(), Emoji: "👍", Timestamp: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.GetReaction(ctx, target(ctx, evt))
	if err != nil || stored == nil || stored.Emoji != "👍" {
		t.Fatalf("stored reaction = %+v, error = %v", stored, err)
	}
	otherChatEvent := *evt
	otherChatEvent.Info.Chat = types.NewJID("120363000000002", types.GroupServer)
	if stored, err = repo.GetReaction(ctx, target(ctx, &otherChatEvent)); err != nil || stored != nil {
		t.Fatalf("other chat reaction = %+v, error = %v", stored, err)
	}
	require.NoError(t, repo.StoreReaction(target(ctx, &otherChatEvent)))
	stored, err = repo.GetReaction(ctx, target(ctx, evt))
	require.NoError(t, err)
	require.NotNil(t, stored, "a removal in another chat deleted the original reaction")
	otherCtx := ContextWithDevice(context.Background(), NewDeviceInstance("device-b", nil, repo))
	if stored, err = repo.GetReaction(otherCtx, target(otherCtx, evt)); err != nil || stored != nil {
		t.Fatalf("other device reaction = %+v, error = %v", stored, err)
	}
	if err := repo.StoreReaction(target(ctx, evt)); err != nil {
		t.Fatal(err)
	}
	if stored, err = repo.GetReaction(ctx, target(ctx, evt)); err != nil || stored != nil {
		t.Fatalf("removed reaction = %+v, error = %v", stored, err)
	}
}

func TestCallAndLiveMessagesUsePairedAccountBeforeRefresh(t *testing.T) {
	repo := eventTestStore(t)
	client := &whatsmeow.Client{Store: &store.Device{}}
	slot := NewDeviceInstance("sales", client, repo)
	ctx := ContextWithDevice(t.Context(), slot)
	account := types.NewADJID("15551230001", 0, 4)
	peer := types.NewJID("15551230002", types.DefaultUserServer)
	offer := &events.CallOffer{BasicCallMeta: types.BasicCallMeta{
		CallID: "first", CallCreator: peer, From: peer, Timestamp: time.Now(),
	}}
	require.ErrorIs(t, storeIncomingCall(ctx, repo, offer, false), domainChatStorage.ErrMissingDeviceContext)
	client.Store.ID = &account
	require.NoError(t, storeIncomingCall(ctx, repo, offer, true))
	require.NoError(t, StoreMessageEvent(ctx, repo, textEventForTest("second", peer)))
	for _, id := range []string{"call:first", "second"} {
		stored, err := repo.GetMessageByIDChatAndDevice(account.ToNonAD().String(), peer.String(), id)
		require.NoError(t, err)
		require.NotNil(t, stored)
		if id == "call:first" {
			require.JSONEq(t, `{"call_id":"first","auto_rejected":true}`, stored.CallMetadata)
		}
		misplaced, err := repo.GetMessageByIDAndDevice(slot.ID(), id)
		require.NoError(t, err)
		require.Nil(t, misplaced)
	}
}
