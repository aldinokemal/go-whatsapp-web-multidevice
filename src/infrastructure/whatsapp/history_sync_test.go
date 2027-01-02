package whatsapp

import (
	"context"
	"errors"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

func TestHistorySyncImportsWithoutPlaintextDump(t *testing.T) {
	originalLog, originalPath := log, config.PathStorages
	t.Cleanup(func() { log, config.PathStorages = originalLog, originalPath })
	log, config.PathStorages = waLog.Noop, t.TempDir()

	client := clientWithID(types.NewJID("628111111111", types.DefaultUserServer))
	evt := &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType: waHistorySync.HistorySync_PUSH_NAME.Enum(),
		Pushnames: []*waHistorySync.Pushname{{
			ID: proto.String("628222222222@s.whatsapp.net"), Pushname: proto.String("Alice"),
		}},
	}}
	repo := &historyMessageBatchRepoSpy{}
	handleHistorySync(t.Context(), evt, repo, client)
	if repo.lastStoredChat == nil || repo.lastStoredChat.Name != "Alice" {
		t.Fatalf("expected imported chat, got %+v", repo.lastStoredChat)
	}
	files, err := os.ReadDir(config.PathStorages)
	if err != nil || len(files) != 0 {
		t.Fatalf("history sync should leave storage directory empty, got %v (%v)", files, err)
	}
}

// whatsmeow saves a sync's own LID mappings in the background, so on a new
// pairing none of them may be stored yet when the conversations are read.
func TestHistorySyncUsesItsOwnLIDMappings(t *testing.T) {
	originalLog := log
	t.Cleanup(func() { log = originalLog })
	log = waLog.Noop

	device := newTestStoreDevice(newTestSQLStore(t), types.NewJID("628111111111", types.DefaultUserServer), "own")
	require.NoError(t, device.Save(t.Context()))

	const lid, phone = "123456789012345@lid", "628222222222@s.whatsapp.net"
	repo := &historyMessageBatchRepoSpy{}
	handleHistorySync(t.Context(), &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType:                 waHistorySync.HistorySync_INITIAL_BOOTSTRAP.Enum(),
		PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{{PnJID: proto.String(phone), LidJID: proto.String(lid)}},
		Conversations: []*waHistorySync.Conversation{{ID: proto.String(lid), Messages: []*waHistorySync.HistorySyncMsg{{
			Message: &waWeb.WebMessageInfo{
				Key:              &waCommon.MessageKey{ID: proto.String("H1"), RemoteJID: proto.String(lid)},
				MessageTimestamp: proto.Uint64(1700000000),
				Message:          &waE2E.Message{Conversation: proto.String("hi")},
			},
		}}}},
	}}, repo, whatsmeow.NewClient(device, nil))

	require.NotNil(t, repo.lastStoredChat)
	assert.Equal(t, phone, repo.lastStoredChat.JID)
	require.Len(t, repo.lastBatch, 1)
	assert.Equal(t, phone, repo.lastBatch[0].ChatJID)
	assert.Equal(t, phone, repo.lastBatch[0].Sender)
}

// Messages from this contact go to the phone chat once the number is known,
// so a chat created here would stay empty.
func TestPushNameSyncSkipsUnresolvedLIDs(t *testing.T) {
	originalLog := log
	t.Cleanup(func() { log = originalLog })
	log = waLog.Noop

	repo := &historyMessageBatchRepoSpy{}
	handleHistorySync(t.Context(), &events.HistorySync{Data: &waHistorySync.HistorySync{
		SyncType:  waHistorySync.HistorySync_PUSH_NAME.Enum(),
		Pushnames: []*waHistorySync.Pushname{{ID: proto.String("123456789012345@lid"), Pushname: proto.String("Alice")}},
	}}, repo, clientWithID(types.NewJID("628111111111", types.DefaultUserServer)))
	assert.Nil(t, repo.lastStoredChat)
}

func TestHistorySenderUsesParticipantForGroupsAndBareJIDForSelf(t *testing.T) {
	group := types.NewJID("123", types.GroupServer)
	msg := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{}}
	_, sender := historySender(t.Context(), nil, group, msg)
	assert.Empty(t, sender)
	msg.Participant = proto.String("628111111111:4@s.whatsapp.net")
	_, sender = historySender(t.Context(), nil, group, msg)
	assert.Equal(t, "628111111111@s.whatsapp.net", sender)

	msg.Key.FromMe = proto.Bool(true)
	own := types.JID{User: "628222222222", Device: 10, Server: types.DefaultUserServer}
	jid, sender := historySender(t.Context(), clientWithID(own), group, msg)
	assert.Equal(t, own.ToNonAD(), jid)
	assert.Equal(t, jid.String(), sender)
}

func setFullHistorySync(t *testing.T, enabled bool) {
	previous := config.WhatsappFullHistorySync
	t.Cleanup(func() { config.WhatsappFullHistorySync = previous })
	config.WhatsappFullHistorySync = enabled
}

func TestHistorySyncFullRequiresOptIn(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	setFullHistorySync(t, false)
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("device", nil, nil))
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{
		waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_RECENT,
		waHistorySync.HistorySync_ON_DEMAND, waHistorySync.HistorySync_INITIAL_BOOTSTRAP,
	} {
		repo := &historyMessageBatchRepoSpy{}
		data := historySyncWithContextMessage(kind, "42@s.whatsapp.net", &waE2E.Message{Conversation: proto.String("hello")})
		require.NoError(t, processHistorySync(ctx, data, repo, nil))
		if kind == waHistorySync.HistorySync_FULL {
			require.Nil(t, repo.lastStoredChat)
			require.Empty(t, repo.lastBatch)
		} else {
			require.Len(t, repo.lastBatch, 1, kind.String())
		}
	}
}

func TestHistorySyncEditedMessages(t *testing.T) {
	setFullHistorySync(t, true)
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })

	group := types.NewJID("120363000000001140", types.GroupServer)
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
	device := StorageDeviceID(ctx, client)
	const sent = 1788249600
	const edited = sent*1000 + 15234
	item := func(id string, ts uint64, body *waE2E.Message) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{ID: proto.String(id), Participant: proto.String(peer.String())},
			MessageTimestamp: proto.Uint64(ts), Message: body,
		}}
	}
	wrapped := client.BuildEdit(group, "original", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("after"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("parent")},
	}})
	protocol := wrapped.GetEditedMessage().GetMessage()
	protocol.ProtocolMessage.TimestampMS = proto.Int64(edited)
	original := item("original", sent, &waE2E.Message{Conversation: proto.String("before")})
	for _, tc := range []struct {
		name     string
		kind     waHistorySync.HistorySync_HistorySyncType
		messages []*waHistorySync.HistorySyncMsg
		previous string
	}{
		{"snapshot", waHistorySync.HistorySync_RECENT, []*waHistorySync.HistorySyncMsg{item("original", sent, wrapped)}, ""},
		{"edit before original", waHistorySync.HistorySync_FULL, []*waHistorySync.HistorySyncMsg{item("event", sent+15, protocol), original}, "before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := eventTestStore(t).(*chatstorage.SQLRepository)
			if tc.kind == waHistorySync.HistorySync_FULL {
				require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{
					JID: group.String(), DeviceID: device, Name: "Test group", Archived: true,
					LastMessageTime: time.Unix(sent+120, 0),
				}))
			}
			conv := &waHistorySync.Conversation{ID: proto.String(group.String()), Name: proto.String("Test group"), Messages: tc.messages}
			conv.EphemeralExpiration = proto.Uint32(86400)
			data := &waHistorySync.HistorySync{SyncType: tc.kind.Enum(), Conversations: []*waHistorySync.Conversation{conv}}
			for range 2 {
				require.NoError(t, processHistorySync(ctx, data, repo, client))
			}
			row, err := repo.GetMessageByIDChatAndDevice(device, group.String(), "original")
			require.NoError(t, err)
			require.NotNil(t, row)
			require.Equal(t, "after", row.Content)
			require.JSONEq(t, `{"replied_to_id":"parent"}`, row.ContextMetadata)
			require.EqualValues(t, sent, row.Timestamp.Unix())
			require.Equal(t, peer.String(), row.Sender)
			require.False(t, row.IsFromMe)
			require.NoError(t, StoreMessageEvent(ctx, repo, &events.Message{
				Info: types.MessageInfo{ID: "original", Timestamp: time.Unix(sent, 0),
					MessageSource: types.MessageSource{Chat: group, Sender: peer, IsGroup: true}},
				Message: original.GetMessage().GetMessage(),
			}))
			row, err = repo.GetMessageByIDChatAndDevice(device, group.String(), "original")
			require.NoError(t, err)
			require.Equal(t, "after", row.Content, "late live original must not erase the imported edit")
			edits, err := repo.GetMessageEdits("original", device)
			require.NoError(t, err)
			require.Len(t, edits, 1)
			require.Equal(t, tc.previous, edits[0].PreviousContent)
			require.Equal(t, "after", edits[0].NewContent)
			require.EqualValues(t, edited, edits[0].EditedAt.UnixMilli())
			if tc.kind == waHistorySync.HistorySync_FULL {
				require.Equal(t, "event", edits[0].EditEventID)
				chat, err := repo.GetChatByDevice(device, group.String())
				require.NoError(t, err)
				require.True(t, chat.Archived)
				require.EqualValues(t, sent+120, chat.LastMessageTime.Unix())
				require.Zero(t, chat.EphemeralExpiration, "old history must not re-enable a disabled timer")
			}

			// Replaying the original and an older edit must not undo a live edit.
			row.Content, row.Timestamp = "latest", time.Unix(sent+60, 0)
			applied, err := repo.ApplyMessageEdit(ctx, row, "live", "")
			require.NoError(t, err)
			require.True(t, applied)
			require.NoError(t, processHistorySync(ctx, data, repo, client))
			row, err = repo.GetMessageByIDChatAndDevice(device, group.String(), "original")
			require.NoError(t, err)
			require.Equal(t, "latest", row.Content)
		})
	}
}

func TestHistorySyncOrdersEditsWithinOneSecond(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	repo := eventTestStore(t)
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
	const id = "historical-message"
	const second = 1788249615
	edit := func(text string, ms int64) *waE2E.Message {
		raw := client.BuildEdit(peer, id, &waE2E.Message{Conversation: proto.String(text)})
		raw.GetEditedMessage().GetMessage().ProtocolMessage.TimestampMS = proto.Int64(second*1000 + ms)
		return raw
	}
	syncEdit := func(text string, ms int64) {
		data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, peer.String(), edit(text, ms))
		require.NoError(t, processHistorySync(ctx, data, repo, client))
	}
	syncEdit("initial", 100)
	live := (&events.Message{Info: types.MessageInfo{
		ID: "live", Timestamp: time.Unix(second, 0), MessageSource: types.MessageSource{Chat: peer, Sender: peer},
	}, RawMessage: edit("live", 900)}).UnwrapRaw()
	require.NoError(t, StoreMessageEvent(ctx, repo, live))
	for _, tc := range []struct {
		ms   int64
		want string
	}{{234, "live"}, {950, "history"}} {
		syncEdit("history", tc.ms)
		row, err := repo.GetMessageByIDChatAndDevice(StorageDeviceID(ctx, client), peer.String(), id)
		require.NoError(t, err)
		require.NotNil(t, row)
		require.Equal(t, tc.want, row.Content)
	}
	live.Info.ID = "late"
	require.NoError(t, StoreMessageEvent(ctx, repo, live))
	row, err := repo.GetMessageByIDChatAndDevice(StorageDeviceID(ctx, client), peer.String(), id)
	require.NoError(t, err)
	require.Equal(t, "history", row.Content)
}

func TestHistorySyncBackfillInitializesPushNameSettingsOnce(t *testing.T) {
	setFullHistorySync(t, true)
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	const device, jid = "device", "42@s.whatsapp.net"
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(device, nil, nil))
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_ON_DEMAND} {
		t.Run(kind.String(), func(t *testing.T) {
			repo := eventTestStore(t)
			// Push names can arrive before the first conversation batch.
			names := &waHistorySync.HistorySync{SyncType: waHistorySync.HistorySync_PUSH_NAME.Enum(),
				Pushnames: []*waHistorySync.Pushname{{ID: proto.String(jid), Pushname: proto.String("Alice")}}}
			require.NoError(t, processHistorySync(ctx, names, repo, nil))
			names.Pushnames[0].Pushname = proto.String("Bob")
			require.NoError(t, processHistorySync(ctx, names, repo, nil))
			placeholder, err := repo.GetChatByDevice(device, jid)
			require.NoError(t, err)
			require.NotNil(t, placeholder)
			require.Equal(t, "Bob", placeholder.Name)
			require.True(t, placeholder.LastMessageTime.IsZero())
			data := historySyncWithContextMessage(kind, jid, &waE2E.Message{Conversation: proto.String("message")})
			data.Conversations[0].Archived = proto.Bool(true)
			data.Conversations[0].EphemeralExpiration = proto.Uint32(86400)
			require.NoError(t, processHistorySync(ctx, data, repo, nil))
			chat, err := repo.GetChatByDevice(device, jid)
			require.NoError(t, err)
			require.NotNil(t, chat)
			assert.True(t, chat.Archived)
			assert.EqualValues(t, 86400, chat.EphemeralExpiration)

			// Disabling the timer doesn't advance LastMessageTime.
			chat.EphemeralExpiration = 0
			chat.Archived = false
			require.NoError(t, repo.StoreChat(chat))
			names.Pushnames[0].Pushname = proto.String("Carol")
			require.NoError(t, processHistorySync(ctx, names, repo, nil))
			require.NoError(t, processHistorySync(ctx, data, repo, nil))
			chat, err = repo.GetChatByDevice(device, jid)
			require.NoError(t, err)
			require.Zero(t, chat.EphemeralExpiration)
			require.False(t, chat.Archived)
		})
	}
}

func TestHistorySyncFillsOnlyUnknownSettings(t *testing.T) {
	setFullHistorySync(t, true)
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
	device := StorageDeviceID(ctx, client)
	chat := peer.String()
	for _, tc := range []struct {
		name string
		kind waHistorySync.HistorySync_HistorySyncType
	}{
		{"API send", waHistorySync.HistorySync_ON_DEMAND},
		{"live message", waHistorySync.HistorySync_FULL},
		{"archive action", waHistorySync.HistorySync_FULL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := eventTestStore(t)
			if tc.kind == waHistorySync.HistorySync_FULL {
				names := &waHistorySync.HistorySync{Pushnames: []*waHistorySync.Pushname{{ID: &chat, Pushname: proto.String("Alice")}}}
				require.NoError(t, processPushNames(ctx, names, repo, client))
			}
			switch tc.name {
			case "API send":
				require.NoError(t, StoreSentMessage(ctx, repo, "sent", device, chat, "outgoing", time.Unix(1788249700, 0), nil))
			case "live message":
				require.NoError(t, StoreMessageEvent(ctx, repo, textEventForTest("live", peer)))
			case "archive action":
				handleArchive(ctx, &events.Archive{JID: peer, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}}, repo, client)
			}
			data := historySyncWithContextMessage(tc.kind, chat, &waE2E.Message{Conversation: proto.String("older")})
			data.Conversations[0].EphemeralExpiration = proto.Uint32(86400)
			data.Conversations[0].Archived = proto.Bool(tc.name != "archive action")
			require.NoError(t, processHistorySync(ctx, data, repo, client))
			got, err := repo.GetChatByDevice(device, chat)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.EqualValues(t, 86400, got.EphemeralExpiration)
			assert.True(t, got.Archived)
		})
	}
}

func TestHistorySyncKeepsEditWithoutOriginal(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	repo := eventTestStore(t).(*chatstorage.SQLRepository)
	peer := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, peer, types.ContactInfo{})
	device := StorageDeviceID(ctx, client)
	raw := client.BuildEdit(peer, "original", &waE2E.Message{Conversation: proto.String("after")})
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, peer.String(), raw)
	data.Conversations[0].Messages[0].Message.Key.FromMe = proto.Bool(true)
	revision := repo.OutgoingRevision(device)
	require.NoError(t, processHistorySync(ctx, data, repo, client))
	row, err := repo.GetMessageByIDChatAndDevice(device, peer.String(), "original")
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, "after", row.Content)
	chat, err := repo.GetChatByDevice(device, peer.String())
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.Equal(t, row.Timestamp.Unix(), chat.LastMessageTime.Unix())
	require.Greater(t, repo.OutgoingRevision(device), revision)

	data.Conversations[0].Archived = proto.Bool(true)
	data.Conversations[0].Messages[0].Message.MessageTimestamp = proto.Uint64(uint64(row.Timestamp.Unix()) + 60)
	require.NoError(t, processHistorySync(ctx, data, repo, client))
	after, err := repo.GetChatByDevice(device, peer.String())
	require.NoError(t, err)
	require.Equal(t, chat, after, "an edit must not change an existing chat")

	newer := proto.Clone(data.Conversations[0].Messages[0]).(*waHistorySync.HistorySyncMsg)
	newer.Message.Key.ID = proto.String("newer-edit")
	newer.Message.MessageTimestamp = proto.Uint64(uint64(row.Timestamp.Unix()) + 120)
	older := data.Conversations[0].Messages[0]
	for user, messages := range map[string][]*waHistorySync.HistorySyncMsg{
		"15550101141": {older, newer},
		"15550101142": {newer, older},
	} {
		named := types.NewJID(user, types.DefaultUserServer)
		require.NoError(t, processHistorySync(ctx, &waHistorySync.HistorySync{
			SyncType:  waHistorySync.HistorySync_PUSH_NAME.Enum(),
			Pushnames: []*waHistorySync.Pushname{{ID: proto.String(named.String()), Pushname: proto.String("Name")}},
		}, repo, client))
		data.Conversations[0].ID = proto.String(named.String())
		data.Conversations[0].Messages = messages
		require.NoError(t, processHistorySync(ctx, data, repo, client))
		chat, err = repo.GetChatByDevice(device, named.String())
		require.NoError(t, err)
		require.Equal(t, row.Timestamp.Unix()+120, chat.LastMessageTime.Unix(), "a chat with only a name takes the newest edit's time")
	}
}

func TestHistoryEditMatchesOriginalLIDAfterPhoneMapping(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	repo := eventTestStore(t)
	group := types.NewJID("120363000000001140", types.GroupServer)
	lid := types.NewJID("99881140", types.HiddenUserServer)
	phone := types.NewJID("15550101140", types.DefaultUserServer)
	client, ctx := historyNameTestDevice(t, phone, types.ContactInfo{})
	device := StorageDeviceID(ctx, client)
	require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
		ID: "original", ChatJID: group.String(), DeviceID: device, Sender: lid.String(), Timestamp: time.Unix(1788249590, 0), Content: "before",
	}))
	client.Store.LIDs = &chatDisplayNameLIDStore{lid: lid, pn: phone}
	raw := client.BuildEdit(group, "original", &waE2E.Message{Conversation: proto.String("after")})
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, group.String(), raw)
	data.Conversations[0].Name = proto.String("Group subject")
	data.Conversations[0].Messages[0].Message.Participant = proto.String(lid.String())
	require.NoError(t, processHistorySync(ctx, data, repo, client))
	stored, err := repo.GetMessageByIDChatAndDevice(device, group.String(), "original")
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, "after", stored.Content)
}

func TestHistorySyncWarnsOnEncryptedEdit(t *testing.T) {
	old := log
	capture := &captureLogger{}
	log = capture
	t.Cleanup(func() { log = old })
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("device", nil, nil))
	repo := &historyMessageBatchRepoSpy{}
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, "42@s.whatsapp.net", &waE2E.Message{
		SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{
			SecretEncType: waE2E.SecretEncryptedMessage_MESSAGE_EDIT.Enum(), EncPayload: []byte("sensitive content"),
		},
	})
	require.NoError(t, processHistorySync(ctx, data, repo, nil))
	require.Empty(t, repo.lastBatch)
	require.Contains(t, capture.lines, "Skipping encrypted history edit historical-message: replacement content unavailable")
	for _, line := range capture.lines {
		require.NotContains(t, line, "sensitive content")
	}
}

func TestProcessConversationMessagesPersistsReactionEvents(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	repo := &historyReactionRepoSpy{}

	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_RECENT
	reactionTimestamp := uint64(time.Date(2026, time.May, 16, 8, 2, 0, 0, time.UTC).Unix())
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{
			{
				ID: proto.String(chatJID),
				Messages: []*waHistorySync.HistorySyncMsg{
					{
						Message: &waWeb.WebMessageInfo{
							Key: &waCommon.MessageKey{
								RemoteJID: proto.String(chatJID),
								FromMe:    proto.Bool(false),
								ID:        proto.String("reaction-event-1"),
							},
							Message: &waE2E.Message{
								ReactionMessage: &waE2E.ReactionMessage{
									Key: &waCommon.MessageKey{
										RemoteJID: proto.String(chatJID),
										FromMe:    proto.Bool(false),
										ID:        proto.String("msg-1"),
									},
									Text: proto.String("\U0001f44d"),
								},
							},
							MessageTimestamp: &reactionTimestamp,
						},
					},
				},
			},
		},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("process conversation messages: %v", err)
	}

	require.Equal(t, []string{"reaction"}, repo.writes)
	if repo.lastReaction == nil {
		t.Fatal("expected reaction event to be passed to repository")
	}
	if got := repo.lastReaction.Emoji; got != "\U0001f44d" {
		t.Fatalf("expected thumbs-up reaction, got %q", got)
	}
	if got := repo.lastReaction.MessageID; got != "msg-1" {
		t.Fatalf("expected target message id msg-1, got %q", got)
	}

	// A newest-first batch must not re-add a reaction after its removal.
	conv := data.Conversations[0]
	remove := proto.Clone(conv.Messages[0]).(*waHistorySync.HistorySyncMsg)
	remove.Message.Key.ID = proto.String("removal")
	remove.Message.MessageTimestamp = proto.Uint64(reactionTimestamp + 1)
	remove.Message.Message.ReactionMessage.Text = proto.String("")
	conv.Messages = []*waHistorySync.HistorySyncMsg{remove, conv.Messages[0]}
	require.NoError(t, processConversationMessages(ctx, data, repo, nil))
	require.Empty(t, repo.lastReaction.Emoji)
	require.EqualValues(t, reactionTimestamp+1, repo.lastReaction.Timestamp.Unix())

	// The envelope only records seconds. Both orders must keep the removal.
	add := conv.Messages[1]
	remove.Message.MessageTimestamp = &reactionTimestamp
	ms := int64(reactionTimestamp) * 1000
	add.Message.Message.ReactionMessage.SenderTimestampMS = proto.Int64(ms + 100)
	remove.Message.Message.ReactionMessage.SenderTimestampMS = proto.Int64(ms + 900)
	for _, batch := range [][]*waHistorySync.HistorySyncMsg{{add, remove}, {remove, add}} {
		conv.Messages = batch
		require.NoError(t, processConversationMessages(ctx, data, repo, nil))
		require.Empty(t, repo.lastReaction.Emoji)
		require.Equal(t, ms+900, repo.lastReaction.Timestamp.UnixMilli())
	}

	live := reactionEventForTest("removal", "msg-1", "")
	live.Info.Timestamp = time.UnixMilli(ms)
	live.Message.ReactionMessage.SenderTimestampMS = proto.Int64(ms + 900)
	mapped, err := reactionFromEvent(ctx, live)
	require.NoError(t, err)
	require.Equal(t, ms+900, mapped.Timestamp.UnixMilli())
}

func TestHistorySyncKeepsIndependentReactionsOnWriteFailure(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("device", nil, nil))
	const chat = "42@s.whatsapp.net"
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, chat, &waE2E.Message{Conversation: proto.String("unrelated")})
	remove := reactionEventForTest("removal", "existing", "")
	conv := data.Conversations[0]
	conv.Messages = append(conv.Messages, &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key: &waCommon.MessageKey{ID: &remove.Info.ID}, Message: remove.Message,
		MessageTimestamp: proto.Uint64(uint64(remove.Info.Timestamp.Unix())),
	}})

	for _, tc := range []struct {
		name              string
		chatErr, batchErr error
		wantWrites        []string
	}{
		{"chat", errors.New("chat write failed"), nil, []string{"chat", "reaction"}},
		{"batch", nil, errors.New("batch write failed"), []string{"chat", "batch", "reaction"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &historyReactionRepoSpy{chatErr: tc.chatErr, batchErr: tc.batchErr}
			require.NoError(t, processHistorySync(ctx, data, repo, nil))
			require.Equal(t, tc.wantWrites, repo.writes)
			require.Equal(t, "existing", repo.lastReaction.MessageID)
			require.Empty(t, repo.lastReaction.Emoji)
		})
	}
}

// Interleave cleanup after decoding the poll and before storing its message.
type deleteBeforePollWrite struct {
	domainChatStorage.IChatStorageRepository
}

func (r deleteBeforePollWrite) StoreChatContext(ctx context.Context, chat *domainChatStorage.Chat) error {
	if err := r.DeleteChatByDevice(chat.DeviceID, chat.LastMessageTime, time.Now(), chat.JID); err != nil {
		return err
	}
	return r.IChatStorageRepository.StoreChatContext(ctx, chat)
}

func TestProcessConversationMessagesPersistsPollDefinitionWithoutText(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	repo := deleteBeforePollWrite{eventTestStore(t)}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_RECENT
	timestamp := uint64(time.Date(2026, time.August, 26, 8, 2, 0, 0, time.UTC).Unix())
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{RemoteJID: proto.String(chatJID), ID: proto.String("POLL-HISTORY-1")},
				Message: &waE2E.Message{PollCreationMessageV3: &waE2E.PollCreationMessage{
					Name: proto.String("History poll"),
					Options: []*waE2E.PollCreationMessage_Option{
						{OptionName: proto.String("One")},
						{OptionName: proto.String("Two")},
					},
				}},
				MessageTimestamp: &timestamp,
			}}},
		}},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("processConversationMessages: %v", err)
	}
	definition, err := repo.GetPollDefinition(deviceID, chatJID, "POLL-HISTORY-1")
	require.NoError(t, err)
	require.NotNil(t, definition)
	assert.Equal(t, "History poll", definition.Question)
	assert.Len(t, definition.Options, 2)
	assert.Equal(t, "v3", definition.Version)
	assert.True(t, definition.UpdatedAt.Equal(time.Unix(int64(timestamp), 0)))
	target, err := repo.GetMessageByIDChatAndDevice(deviceID, chatJID, "POLL-HISTORY-1")
	require.NoError(t, err)
	require.NotNil(t, target)
	assert.Equal(t, chatJID, target.Sender)
	assert.Equal(t, "📊 History poll", target.Content)
}

// TestProcessHistorySyncRoutesOnDemandToConversationMessages pins the
// on-demand history sync routing fix: HISTORY_SYNC_ON_DEMAND (the phone's
// reply to Client.BuildHistorySyncRequest, used for "load older messages")
// must be persisted the same way as INITIAL_BOOTSTRAP/RECENT, not silently
// dropped by the sync-type switch in processHistorySync.
func TestProcessHistorySyncRoutesOnDemandToConversationMessages(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	repo := &historyMessageBatchRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_ON_DEMAND
	timestamp := uint64(time.Date(2026, time.September, 6, 8, 0, 0, 0, time.UTC).Unix())
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{
					RemoteJID: proto.String(chatJID),
					FromMe:    proto.Bool(false),
					ID:        proto.String("older-msg-1"),
				},
				Message:          &waE2E.Message{Conversation: proto.String("an older message")},
				MessageTimestamp: &timestamp,
			}}},
		}},
	}

	if err := processHistorySync(ctx, data, repo, nil); err != nil {
		t.Fatalf("processHistorySync: %v", err)
	}

	if repo.storeMessagesBatchCalls != 1 {
		t.Fatalf("expected on-demand conversations to be persisted once, got %d calls", repo.storeMessagesBatchCalls)
	}
	if len(repo.lastBatch) != 1 || repo.lastBatch[0].ID != "older-msg-1" {
		t.Fatalf("unexpected persisted batch: %+v", repo.lastBatch)
	}
}

// Complete an archive action after history reads the chat, just before its write.
type archiveBeforeBackfill struct {
	domainChatStorage.IChatStorageRepository
}

func (r archiveBeforeBackfill) StoreChatContext(ctx context.Context, chat *domainChatStorage.Chat) error {
	current, err := r.GetChatByDevice(chat.DeviceID, chat.JID)
	if err != nil {
		return err
	}
	current.Archived = true
	if err := r.StoreChat(current); err != nil {
		return err
	}
	return r.IChatStorageRepository.StoreChatContext(ctx, chat)
}

func TestHistorySyncBackfillKeepsNewerChatMetadata(t *testing.T) {
	setFullHistorySync(t, true)
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	const device, jid = "device-a@s.whatsapp.net", "628123456789@s.whatsapp.net"
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance(device, nil, nil))
	latest := time.Unix(1788249600+60, 0)
	for _, kind := range []waHistorySync.HistorySync_HistorySyncType{waHistorySync.HistorySync_FULL, waHistorySync.HistorySync_ON_DEMAND} {
		t.Run(kind.String(), func(t *testing.T) {
			repo := archiveBeforeBackfill{eventTestStore(t)}
			require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{
				DeviceID: device, JID: jid, LastMessageTime: latest, EphemeralExpiration: 604800,
			}))
			data := historySyncWithContextMessage(kind, jid, &waE2E.Message{Conversation: proto.String("older")})
			require.NoError(t, processHistorySync(ctx, data, repo, nil))
			got, err := repo.GetChatByDevice(device, jid)
			require.NoError(t, err)
			require.NotNil(t, got)
			require.True(t, got.Archived)
			require.True(t, got.LastMessageTime.Equal(latest))
			require.EqualValues(t, 604800, got.EphemeralExpiration)
		})
	}
}

// History sync delivers messages still wrapped (e.g. in disappearing-message
// chats). A wrapped captioned image must keep its media columns, or re-syncing
// a row the live path stored would wipe them, and a wrapped business template
// must not be skipped.
func TestProcessConversationMessagesUnwrapsHistoryMessages(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	repo := &historyMessageBatchRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_ON_DEMAND
	timestamp := uint64(time.Date(2026, time.September, 1, 8, 0, 0, 0, time.UTC).Unix())
	ephemeral := func(id string, inner *waE2E.Message) *waHistorySync.HistorySyncMsg {
		return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
			Key:              &waCommon.MessageKey{RemoteJID: proto.String(chatJID), FromMe: proto.Bool(false), ID: proto.String(id)},
			Message:          &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: inner}},
			MessageTimestamp: &timestamp,
		}}
	}
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{
				ephemeral("img-1", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
					Caption:    proto.String("look at this"),
					DirectPath: proto.String("/v/t62/abc"),
					MediaKey:   []byte{1, 2, 3},
				}}),
				ephemeral("tpl-1", &waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{
					HydratedTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
						Title:               &waE2E.TemplateMessage_HydratedFourRowTemplate_HydratedTitleText{HydratedTitleText: "Order confirmed"},
						HydratedContentText: proto.String("Your order #42 has shipped"),
					},
				}}),
			},
		}},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("processConversationMessages: %v", err)
	}

	if len(repo.lastBatch) != 2 {
		t.Fatalf("expected both wrapped messages to be stored, got %d", len(repo.lastBatch))
	}
	image, template := repo.lastBatch[0], repo.lastBatch[1]
	if image.MediaType != "image" || image.DirectPath != "/v/t62/abc" || len(image.MediaKey) == 0 || image.Content != "look at this" {
		t.Fatalf("wrapped image lost its media: %+v", image)
	}
	if template.Content != "Order confirmed\nYour order #42 has shipped" {
		t.Fatalf("unexpected template content %q", template.Content)
	}
	// On main this chat had no storable message, so it was never created.
	if repo.lastStoredChat == nil || repo.lastStoredChat.JID != chatJID {
		t.Fatalf("expected the chat to be stored, got %+v", repo.lastStoredChat)
	}
}

func TestProcessConversationMessagesPersistsEmbeddedGroupReactions(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	own := types.JID{User: "628111111111", Device: 4, Server: types.DefaultUserServer}
	client := clientWithID(own)
	deviceID := own.ToNonAD().String()
	groupJID := "120363000000000001@g.us"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, client, nil))

	msgTS := time.Date(2026, time.December, 22, 9, 51, 0, 0, time.UTC)
	reactTS1 := time.Date(2026, time.December, 22, 10, 15, 30, 500_000_000, time.UTC)
	syncType := waHistorySync.HistorySync_INITIAL_BOOTSTRAP
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID:   proto.String(groupJID),
			Name: proto.String("Party Group"),
			Messages: []*waHistorySync.HistorySyncMsg{{
				Message: &waWeb.WebMessageInfo{
					Key: &waCommon.MessageKey{
						RemoteJID: proto.String(groupJID),
						FromMe:    proto.Bool(true),
						ID:        proto.String("invite-msg-1"),
					},
					Message:          &waE2E.Message{Conversation: proto.String("Who is coming?")},
					MessageTimestamp: proto.Uint64(uint64(msgTS.Unix())),
					Reactions: []*waWeb.Reaction{
						{
							Key: &waCommon.MessageKey{
								RemoteJID:   proto.String(groupJID),
								FromMe:      proto.Bool(false),
								ID:          proto.String("rx-1"),
								Participant: proto.String("628222222222:7@s.whatsapp.net"),
							},
							Text:              proto.String("\U0001f44d"),
							SenderTimestampMS: proto.Int64(reactTS1.UnixMilli()),
						},
						{
							// Own reaction without SenderTimestampMS falls back to message timestamp
							Key: &waCommon.MessageKey{
								RemoteJID: proto.String(groupJID),
								FromMe:    proto.Bool(true),
								ID:        proto.String("rx-2"),
							},
							Text: proto.String("\U0001f389"),
						},
						{
							// Missing participant in a group chat must be skipped without aborting valid entries
							Key: &waCommon.MessageKey{
								RemoteJID: proto.String(groupJID),
								FromMe:    proto.Bool(false),
								ID:        proto.String("rx-invalid"),
							},
							Text: proto.String("\u2764\ufe0f"),
						},
						nil,
					},
				},
			}},
		}},
	}

	require.NoError(t, processConversationMessages(ctx, data, repo, client))

	msgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: deviceID,
		ChatJID:  groupJID,
		Limit:    10,
	})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0].Reactions, 2)

	byReactor := make(map[string]domainChatStorage.Reaction, len(msgs[0].Reactions))
	for _, r := range msgs[0].Reactions {
		byReactor[r.ReactorJID] = r
	}

	peerRx, ok := byReactor["628222222222@s.whatsapp.net"]
	require.True(t, ok, "expected peer reaction normalized to bare JID")
	assert.Equal(t, "\U0001f44d", peerRx.Emoji)
	assert.False(t, peerRx.IsFromMe)
	assert.True(t, peerRx.Timestamp.Equal(reactTS1))

	ownRx, ok := byReactor[own.ToNonAD().String()]
	require.True(t, ok, "expected own reaction resolved to bare own JID")
	assert.Equal(t, "\U0001f389", ownRx.Emoji)
	assert.True(t, ownRx.IsFromMe)
	assert.True(t, ownRx.Timestamp.Equal(msgTS))
}

func TestProcessConversationMessagesPersistsEmbeddedDirectChatReactionsAndRemovals(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	own := types.JID{User: "628111111111", Device: 2, Server: types.DefaultUserServer}
	client := clientWithID(own)
	deviceID := own.ToNonAD().String()
	peerJID := "628333333333@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, client, nil))

	// Pre-store an older own reaction that should be deleted when synced with empty emoji text.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID:   deviceID,
		ChatJID:    peerJID,
		MessageID:  "dm-msg-1",
		ReactorJID: own.ToNonAD().String(),
		Emoji:      "\U0001f44d",
		IsFromMe:   true,
		Timestamp:  time.Date(2026, time.December, 22, 8, 0, 0, 0, time.UTC),
	}))

	msgTS := time.Date(2026, time.December, 22, 8, 0, 0, 0, time.UTC)
	reactTS := time.Date(2026, time.December, 22, 8, 5, 0, 0, time.UTC)
	syncType := waHistorySync.HistorySync_RECENT
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(peerJID),
			Messages: []*waHistorySync.HistorySyncMsg{{
				Message: &waWeb.WebMessageInfo{
					Key: &waCommon.MessageKey{
						RemoteJID: proto.String(peerJID),
						FromMe:    proto.Bool(true),
						ID:        proto.String("dm-msg-1"),
					},
					Message: &waE2E.Message{
						EphemeralMessage: &waE2E.FutureProofMessage{
							Message: &waE2E.Message{Conversation: proto.String("See you at 8!")},
						},
					},
					MessageTimestamp: proto.Uint64(uint64(msgTS.Unix())),
					Reactions: []*waWeb.Reaction{
						{
							// 1:1 peer reaction omits Participant -> resolves to chat JID
							Key: &waCommon.MessageKey{
								RemoteJID: proto.String(peerJID),
								FromMe:    proto.Bool(false),
								ID:        proto.String("dm-rx-1"),
							},
							Text:              proto.String("\u2764\ufe0f"),
							SenderTimestampMS: proto.Int64(reactTS.UnixMilli()),
						},
						{
							// Empty emoji removes previously stored reaction
							Key: &waCommon.MessageKey{
								RemoteJID: proto.String(peerJID),
								FromMe:    proto.Bool(true),
								ID:        proto.String("dm-rx-2"),
							},
							Text:              proto.String(""),
							SenderTimestampMS: proto.Int64(reactTS.UnixMilli()),
						},
					},
				},
			}},
		}},
	}

	require.NoError(t, processConversationMessages(ctx, data, repo, client))

	msgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{
		DeviceID: deviceID,
		ChatJID:  peerJID,
		Limit:    10,
	})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0].Reactions, 1)
	assert.Equal(t, peerJID, msgs[0].Reactions[0].ReactorJID)
	assert.Equal(t, "\u2764\ufe0f", msgs[0].Reactions[0].Emoji)
	assert.False(t, msgs[0].Reactions[0].IsFromMe)
	assert.True(t, msgs[0].Reactions[0].Timestamp.Equal(reactTS))
}

func TestHistoryEmbeddedReactionReplayAfterClockCatchesUp(t *testing.T) {
	var first, replay, later *domainChatStorage.Reaction
	synctest.Test(t, func(t *testing.T) {
		chat := types.NewJID("628222222222", types.DefaultUserServer)
		sentAt := time.Now().Add(-time.Hour)
		snapshot := func(id string, at time.Time) *domainChatStorage.Reaction {
			got := historyEmbeddedReactions(t.Context(), nil, "device", chat, "m1", sentAt, []*waWeb.Reaction{{
				Key:               &waCommon.MessageKey{ID: proto.String(id)},
				Text:              proto.String("👍"),
				SenderTimestampMS: proto.Int64(at.UnixMilli()),
			}})
			require.Len(t, got, 1)
			return got[0]
		}
		fast := time.Now().Add(2 * time.Minute)
		first = snapshot("r1", fast)
		require.Equal(t, sentAt, first.Timestamp)
		time.Sleep(3 * time.Minute)
		replay = snapshot("r1", fast)
		later = snapshot("r2", time.Now())
	})

	repo := eventTestStore(t)
	require.NoError(t, repo.StoreReaction(first))
	removed, err := repo.RemoveReaction(t.Context(), &domainChatStorage.Reaction{
		DeviceID: first.DeviceID, ChatJID: first.ChatJID, MessageID: first.MessageID,
		ReactorJID: first.ReactorJID, Timestamp: first.Timestamp.Add(61 * time.Minute),
	})
	require.NoError(t, err)
	require.Equal(t, "👍", removed)
	require.NoError(t, repo.StoreReaction(replay))
	got, err := repo.GetReaction(t.Context(), first)
	require.NoError(t, err)
	require.Nil(t, got, "the same snapshot must not undo a live removal")
	require.NoError(t, repo.StoreReaction(later))
	got, err = repo.GetReaction(t.Context(), first)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.Timestamp.Equal(later.Timestamp))
}

func TestHistoryReactionReplayAfterPhoneMapping(t *testing.T) {
	old := log
	log = waLog.Noop
	t.Cleanup(func() { log = old })
	phone := types.NewJID("15551230001", types.DefaultUserServer)
	lid := types.NewJID("123456", types.HiddenUserServer)
	for _, chat := range []types.JID{lid, types.NewJID("120363000000000001", types.GroupServer)} {
		t.Run(chat.Server, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, ctx := historyNameTestDevice(t, phone, types.ContactInfo{})
				client.Store.LIDs = &chatDisplayNameLIDStore{}
				repo := eventTestStore(t)
				data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, chat.String(),
					&waE2E.Message{Conversation: proto.String("hello")})
				data.Conversations[0].Name = proto.String("Test chat")
				msg := data.Conversations[0].Messages[0].Message
				msg.Key.FromMe = proto.Bool(true)
				msg.MessageTimestamp = proto.Uint64(uint64(time.Now().Add(-time.Hour).Unix()))
				key := &waCommon.MessageKey{ID: proto.String("r1")}
				if chat.Server == types.GroupServer {
					key.Participant = proto.String("123456:2@lid")
				}
				msg.Reactions = []*waWeb.Reaction{{
					Key: key, Text: proto.String("👍"),
					SenderTimestampMS: proto.Int64(time.Now().Add(2 * time.Minute).UnixMilli()),
				}}
				require.NoError(t, processHistorySync(ctx, data, repo, client))
				filter := &domainChatStorage.MessageFilter{DeviceID: StorageDeviceID(ctx, client), ChatJID: chat.String(), Limit: 10}
				rows, err := repo.GetMessages(filter)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Len(t, rows[0].Reactions, 1)
				require.Equal(t, lid.String(), rows[0].Reactions[0].ReactorJID)

				time.Sleep(time.Minute)
				client.Store.LIDs = &chatDisplayNameLIDStore{lid: lid, pn: phone}
				remove := reactionEventForTest("remove", msg.Key.GetID(), "")
				remove.Info.Chat, remove.Info.Sender, remove.Info.Timestamp = chat, phone, time.Now()
				removal, err := reactionFromEvent(ctx, remove)
				require.NoError(t, err)
				require.Equal(t, phone.String(), removal.ReactorJID)
				_, err = repo.RemoveReaction(ctx, removal)
				require.NoError(t, err)

				// The identical snapshot now resolves to the phone, and its
				// sender time looks newer than the live removal.
				time.Sleep(2 * time.Minute)
				require.NoError(t, processHistorySync(ctx, data, repo, client))
				got, err := repo.GetReaction(ctx, removal)
				require.NoError(t, err)
				require.Nil(t, got)
				if chat == lid {
					filter.ReactionChatAlias = phone.String()
					rows, err = repo.GetMessages(filter)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					require.Empty(t, rows[0].Reactions)
				}
			})
		})
	}
}

func TestProcessConversationMessagesPersistsWrappedReactionEvent(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	repo := &historyReactionRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_RECENT
	reactionTimestamp := uint64(time.Date(2026, time.May, 16, 8, 2, 0, 0, time.UTC).Unix())
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{{
				Message: &waWeb.WebMessageInfo{
					Key: &waCommon.MessageKey{
						RemoteJID: proto.String(chatJID),
						FromMe:    proto.Bool(false),
						ID:        proto.String("wrapped-reaction-1"),
					},
					Message: &waE2E.Message{
						EphemeralMessage: &waE2E.FutureProofMessage{
							Message: &waE2E.Message{
								ReactionMessage: &waE2E.ReactionMessage{
									Key: &waCommon.MessageKey{
										RemoteJID: proto.String(chatJID),
										FromMe:    proto.Bool(false),
										ID:        proto.String("msg-ephemeral-1"),
									},
									Text: proto.String("\U0001f525"),
								},
							},
						},
					},
					MessageTimestamp: &reactionTimestamp,
				},
			}},
		}},
	}

	require.NoError(t, processConversationMessages(ctx, data, repo, nil))
	assert.Equal(t, []string{"reaction"}, repo.writes)
	require.NotNil(t, repo.lastReaction)
	assert.Equal(t, "msg-ephemeral-1", repo.lastReaction.MessageID)
	assert.Equal(t, "\U0001f525", repo.lastReaction.Emoji)
}

func TestProcessConversationMessagesDoesNotOverwriteNewerReactions(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	own := types.JID{User: "628111111111", Device: 1, Server: types.DefaultUserServer}
	client := clientWithID(own)
	deviceID := own.ToNonAD().String()
	groupJID := "120363000000000002@g.us"
	peer1 := "628222222222@s.whatsapp.net"
	peer2 := "628333333333@s.whatsapp.net"
	peer3 := "628444444444@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, client, nil))

	olderTS := time.Date(2026, time.December, 22, 10, 0, 0, 0, time.UTC)
	newerTS := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)

	// Pre-populate newer live reactions for peer1 and peer2.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-conflict-1",
		ReactorJID: peer1, Emoji: "\u2764\ufe0f", Timestamp: newerTS,
	}))
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-conflict-1",
		ReactorJID: peer2, Emoji: "\U0001f525", Timestamp: newerTS,
	}))

	syncType := waHistorySync.HistorySync_ON_DEMAND
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID:   proto.String(groupJID),
			Name: proto.String("Conflict Group"),
			Messages: []*waHistorySync.HistorySyncMsg{
				{
					Message: &waWeb.WebMessageInfo{
						Key:              &waCommon.MessageKey{RemoteJID: proto.String(groupJID), FromMe: proto.Bool(true), ID: proto.String("msg-conflict-1")},
						Message:          &waE2E.Message{Conversation: proto.String("Original message")},
						MessageTimestamp: proto.Uint64(uint64(olderTS.Unix())),
						Reactions: []*waWeb.Reaction{
							{
								// Older embedded upsert must NOT overwrite peer1's newer live ❤️
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-old-1"), Participant: proto.String(peer1)},
								Text:              proto.String("\U0001f44d"),
								SenderTimestampMS: proto.Int64(olderTS.UnixMilli()),
							},
							{
								// Older embedded removal must NOT delete peer2's newer live 🔥
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-old-2"), Participant: proto.String(peer2)},
								Text:              proto.String(""),
								SenderTimestampMS: proto.Int64(olderTS.UnixMilli()),
							},
							{
								// Older embedded 👍 for peer3 is superseded by a newer standalone removal in the same sync
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-old-3"), Participant: proto.String(peer3)},
								Text:              proto.String("\U0001f44d"),
								SenderTimestampMS: proto.Int64(olderTS.UnixMilli()),
							},
						},
					},
				},
				{
					// Standalone removal at newerTS for peer3 in the same sync
					Message: &waWeb.WebMessageInfo{
						Key: &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-standalone-remove"), Participant: proto.String(peer3)},
						Message: &waE2E.Message{
							ReactionMessage: &waE2E.ReactionMessage{
								Key:  &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("msg-conflict-1")},
								Text: proto.String(""),
							},
						},
						MessageTimestamp: proto.Uint64(uint64(newerTS.Unix())),
					},
				},
			},
		}},
	}

	require.NoError(t, processConversationMessages(ctx, data, repo, client))

	msgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: groupJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)

	byReactor := make(map[string]domainChatStorage.Reaction, len(msgs[0].Reactions))
	for _, r := range msgs[0].Reactions {
		byReactor[r.ReactorJID] = r
	}

	assert.Equal(t, "\u2764\ufe0f", byReactor[peer1].Emoji, "newer live reaction must not be overwritten by older embedded reaction")
	assert.Equal(t, "\U0001f525", byReactor[peer2].Emoji, "newer live reaction must not be deleted by older embedded removal")
	_, hasPeer3 := byReactor[peer3]
	assert.False(t, hasPeer3, "newer standalone removal in same sync must suppress older embedded reaction")
}

func TestProcessConversationMessagesResolvesHistorySyncLIDAndRejectsInvalidReactors(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	own := types.JID{User: "628111111111", Device: 1, Server: types.DefaultUserServer}
	device := newTestStoreDevice(newTestSQLStore(t), own, "own")
	require.NoError(t, device.Save(t.Context()))
	client := whatsmeow.NewClient(device, nil)
	deviceID := own.ToNonAD().String()
	groupJID := "120363000000000003@g.us"
	dmJID := "628555555555@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, client, nil))

	msgTS := time.Date(2026, time.December, 22, 11, 0, 0, 0, time.UTC)

	// Existing reaction on dm-1 that must NOT be wiped by an incomplete protobuf entry.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: dmJID, MessageID: "dm-incomplete-1",
		ReactorJID: dmJID, Emoji: "\u2764\ufe0f", Timestamp: msgTS,
	}))

	syncType := waHistorySync.HistorySync_INITIAL_BOOTSTRAP
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{
			{
				LidJID: proto.String("9988776655@lid"),
				PnJID:  proto.String("628666666666@s.whatsapp.net"),
			},
		},
		Conversations: []*waHistorySync.Conversation{
			{
				ID:   proto.String(groupJID),
				Name: proto.String("LID Group"),
				Messages: []*waHistorySync.HistorySyncMsg{{
					Message: &waWeb.WebMessageInfo{
						Key:              &waCommon.MessageKey{RemoteJID: proto.String(groupJID), FromMe: proto.Bool(true), ID: proto.String("lid-msg-1")},
						Message:          &waE2E.Message{Conversation: proto.String("Hello group")},
						MessageTimestamp: proto.Uint64(uint64(msgTS.Unix())),
						Reactions: []*waWeb.Reaction{
							{
								// @lid participant resolved via HistorySync.PhoneNumberToLidMappings
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-lid"), Participant: proto.String("9988776655:2@lid")},
								Text:              proto.String("\U0001f44d"),
								SenderTimestampMS: proto.Int64(msgTS.Add(time.Minute).UnixMilli()),
							},
							{
								// Unparseable / userless "garbage" JID must be rejected
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-garbage"), Participant: proto.String("garbage")},
								Text:              proto.String("\U0001f600"),
								SenderTimestampMS: proto.Int64(msgTS.Add(time.Minute).UnixMilli()),
							},
							{
								// Group JID as explicit participant must be rejected
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-group-sender"), Participant: proto.String(groupJID)},
								Text:              proto.String("\U0001f600"),
								SenderTimestampMS: proto.Int64(msgTS.Add(time.Minute).UnixMilli()),
							},
						},
					},
				}},
			},
			{
				ID: proto.String(dmJID),
				Messages: []*waHistorySync.HistorySyncMsg{{
					Message: &waWeb.WebMessageInfo{
						Key:              &waCommon.MessageKey{RemoteJID: proto.String(dmJID), FromMe: proto.Bool(true), ID: proto.String("dm-incomplete-1")},
						Message:          &waE2E.Message{Conversation: proto.String("Hi")},
						MessageTimestamp: proto.Uint64(uint64(msgTS.Unix())),
						Reactions: []*waWeb.Reaction{
							{
								// Empty key must NOT delete the peer's existing ❤️
								Key: &waCommon.MessageKey{},
							},
						},
					},
				}},
			},
			{
				// Non-private chat (newsletter) without participant must not store newsletter JID as reactor
				ID: proto.String("120363000000000099@newsletter"),
				Messages: []*waHistorySync.HistorySyncMsg{{
					Message: &waWeb.WebMessageInfo{
						Key:              &waCommon.MessageKey{RemoteJID: proto.String("120363000000000099@newsletter"), FromMe: proto.Bool(false), ID: proto.String("nl-msg-1")},
						Message:          &waE2E.Message{Conversation: proto.String("Newsletter post")},
						MessageTimestamp: proto.Uint64(uint64(msgTS.Unix())),
						Reactions: []*waWeb.Reaction{
							{
								Key:               &waCommon.MessageKey{RemoteJID: proto.String("120363000000000099@newsletter"), ID: proto.String("rx-nl")},
								Text:              proto.String("\U0001f44d"),
								SenderTimestampMS: proto.Int64(msgTS.Add(time.Minute).UnixMilli()),
							},
						},
					},
				}},
			},
		},
	}

	require.NoError(t, processHistorySync(ctx, data, repo, client))

	groupMsgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: groupJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, groupMsgs, 1)
	require.Len(t, groupMsgs[0].Reactions, 1)
	assert.Equal(t, "628666666666@s.whatsapp.net", groupMsgs[0].Reactions[0].ReactorJID)
	assert.Equal(t, "\U0001f44d", groupMsgs[0].Reactions[0].Emoji)

	dmMsgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: dmJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, dmMsgs, 1)
	require.Len(t, dmMsgs[0].Reactions, 1)
	assert.Equal(t, "\u2764\ufe0f", dmMsgs[0].Reactions[0].Emoji, "incomplete protobuf entry must not delete existing reaction")

	nlMsgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: "120363000000000099@newsletter", Limit: 10})
	require.NoError(t, err)
	require.Len(t, nlMsgs, 1)
	assert.Empty(t, nlMsgs[0].Reactions, "newsletter JID must not be stored as a reactor")
}

func TestProcessConversationMessagesPreservesRemovalTombstoneAcrossSyncsAndMilliseconds(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	own := types.JID{User: "628111111111", Device: 1, Server: types.DefaultUserServer}
	device := newTestStoreDevice(newTestSQLStore(t), own, "own")
	require.NoError(t, device.Save(t.Context()))
	client := whatsmeow.NewClient(device, nil)
	deviceID := own.ToNonAD().String()
	groupJID := "120363000000000004@g.us"
	peer1 := "628777777777@s.whatsapp.net"
	peer2 := "628888888888@s.whatsapp.net"
	peer3 := "628999999999@s.whatsapp.net"
	peer4 := "628999999998@s.whatsapp.net"
	repo := eventTestStore(t)
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, client, nil))

	baseTS := time.Date(2026, time.December, 22, 10, 0, 0, 0, time.UTC)
	laterRemovalTS := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	evenLaterAddTS := time.Date(2026, time.December, 22, 13, 0, 0, 0, time.UTC)

	// 1. Live reaction added then removed at 12:00 -> retains removal tombstone.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer1, Emoji: "\U0001f44d", Timestamp: baseTS,
	}))
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer1, Emoji: "", Timestamp: laterRemovalTS,
	}))
	// Existing reactions for peer3 and peer4 that must be removed by later unset-Text reactions.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer3, Emoji: "\u2764\ufe0f", Timestamp: baseTS,
	}))
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer4, Emoji: "\U0001f525", Timestamp: baseTS,
	}))

	// 2. Subsequent ON_DEMAND sync brings:
	//    - stale embedded 👍 for peer1 from 10:00 (must stay removed due to 12:00 tombstone)
	//    - same-second conflict for peer2: embedded 🔥 at 10:00:00.500 vs standalone removal at 10:00:00.900 (removal must win)
	//    - legacy @c.us mapping in PhoneNumberToLidMappings for peer2's LID
	//    - standalone ReactionMessage with unset (nil) Text at 12:00 for peer3 (must remove ❤️)
	//    - embedded Reaction with unset (nil) Text at 12:00 for peer4 (must remove 🔥)
	syncType := waHistorySync.HistorySync_ON_DEMAND
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		PhoneNumberToLidMappings: []*waHistorySync.PhoneNumberToLIDMapping{
			{
				LidJID: proto.String("4455667788@lid"),
				PnJID:  proto.String("628888888888@c.us"),
			},
		},
		Conversations: []*waHistorySync.Conversation{{
			ID:   proto.String(groupJID),
			Name: proto.String("Tombstone Group"),
			Messages: []*waHistorySync.HistorySyncMsg{
				{
					Message: &waWeb.WebMessageInfo{
						Key:              &waCommon.MessageKey{RemoteJID: proto.String(groupJID), FromMe: proto.Bool(true), ID: proto.String("msg-tombstone-1")},
						Message:          &waE2E.Message{Conversation: proto.String("Event")},
						MessageTimestamp: proto.Uint64(uint64(baseTS.Unix())),
						Reactions: []*waWeb.Reaction{
							{
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-stale-1"), Participant: proto.String(peer1)},
								Text:              proto.String("\U0001f44d"),
								SenderTimestampMS: proto.Int64(baseTS.UnixMilli()),
							},
							{
								// Embedded addition at 10:00:00.500 using @lid mapped to @c.us
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-ms-add"), Participant: proto.String("4455667788@lid")},
								Text:              proto.String("\U0001f525"),
								SenderTimestampMS: proto.Int64(baseTS.Add(500 * time.Millisecond).UnixMilli()),
							},
							{
								// Embedded removal with unset (nil) Text at 12:00 must remove peer4's 🔥
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-nil-embedded"), Participant: proto.String(peer4)},
								SenderTimestampMS: proto.Int64(laterRemovalTS.UnixMilli()),
							},
						},
					},
				},
				{
					// Standalone removal at 10:00:00.900 (same second, later ms via SenderTimestampMS)
					Message: &waWeb.WebMessageInfo{
						Key: &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-ms-remove"), Participant: proto.String("4455667788@lid")},
						Message: &waE2E.Message{
							ReactionMessage: &waE2E.ReactionMessage{
								Key:               &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("msg-tombstone-1")},
								Text:              proto.String(""),
								SenderTimestampMS: proto.Int64(baseTS.Add(900 * time.Millisecond).UnixMilli()),
							},
						},
						MessageTimestamp: proto.Uint64(uint64(baseTS.Unix())),
					},
				},
				{
					// Standalone ReactionMessage with unset (nil) Text at 12:00 must remove peer3's ❤️
					Message: &waWeb.WebMessageInfo{
						Key: &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("rx-nil-standalone"), Participant: proto.String(peer3)},
						Message: &waE2E.Message{
							ReactionMessage: &waE2E.ReactionMessage{
								Key: &waCommon.MessageKey{RemoteJID: proto.String(groupJID), ID: proto.String("msg-tombstone-1")},
							},
						},
						MessageTimestamp: proto.Uint64(uint64(laterRemovalTS.Unix())),
					},
				},
			},
		}},
	}

	require.NoError(t, processHistorySync(ctx, data, repo, client))

	msgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: groupJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Empty(t, msgs[0].Reactions, "peer1 tombstone, peer2 ms-removal, and peer3/peer4 unset-text removals must all leave no visible reactions")

	// 3. A genuinely newer reaction at 13:00 after the 12:00 tombstone must succeed.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer1, Emoji: "\U0001f389", Timestamp: evenLaterAddTS,
	}))
	// 4. An older addition using peer2's canonical @s.whatsapp.net JID must be blocked by the
	//    tombstone created via the @lid -> @c.us mapping, proving the tombstone key was canonicalized.
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer2, Emoji: "\U0001f44d", Timestamp: baseTS.Add(400 * time.Millisecond),
	}))
	msgs, err = repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: groupJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs[0].Reactions, 1)
	assert.Equal(t, peer1, msgs[0].Reactions[0].ReactorJID)
	assert.Equal(t, "\U0001f389", msgs[0].Reactions[0].Emoji)
}

type historyMessageBatchRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	storeMessagesBatchCalls int
	lastBatch               []*domainChatStorage.Message
	existingChat            *domainChatStorage.Chat
	lastStoredChat          *domainChatStorage.Chat
}

func (r *historyMessageBatchRepoSpy) StoreChatContext(_ context.Context, chat *domainChatStorage.Chat) error {
	r.lastStoredChat = chat
	return nil
}

func (r *historyMessageBatchRepoSpy) GetChatByDevice(_, _ string) (*domainChatStorage.Chat, error) {
	return r.existingChat, nil
}

func (r *historyMessageBatchRepoSpy) StoreMessagesBatch(messages []*domainChatStorage.Message) error {
	r.storeMessagesBatchCalls++
	r.lastBatch = messages
	return nil
}

type historyReactionRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	chatErr, batchErr error
	writes            []string
	lastReaction      *domainChatStorage.Reaction
}

func (r *historyReactionRepoSpy) StoreChatContext(context.Context, *domainChatStorage.Chat) error {
	r.writes = append(r.writes, "chat")
	return r.chatErr
}

func (r *historyReactionRepoSpy) StoreMessagesBatch([]*domainChatStorage.Message) error {
	r.writes = append(r.writes, "batch")
	return r.batchErr
}

func (r *historyReactionRepoSpy) StoreReaction(evt *domainChatStorage.Reaction) error {
	r.writes = append(r.writes, "reaction")
	r.lastReaction = evt
	return nil
}

func (r *historyReactionRepoSpy) GetReaction(context.Context, *domainChatStorage.Reaction) (*domainChatStorage.Reaction, error) {
	return nil, nil
}

func (r *historyReactionRepoSpy) GetChatByDevice(string, string) (*domainChatStorage.Chat, error) {
	return nil, nil
}
