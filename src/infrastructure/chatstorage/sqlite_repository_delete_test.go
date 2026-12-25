package chatstorage

import (
	"context"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestCreateMessageRevokeDeletesTargetForActiveDevice(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	otherDeviceID := "device-b@s.whatsapp.net"
	chatJID := "628999999999@s.whatsapp.net"
	timestamp := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "message-1", "remove me", timestamp)
	seedChatMessage(t, repo, otherDeviceID, chatJID, "message-1", "keep me", timestamp)

	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))
	revoke := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("628999999999", types.DefaultUserServer),
				Sender: types.NewJID("628999999999", types.DefaultUserServer),
			},
			ID:        "revoke-event-1",
			Timestamp: timestamp.Add(time.Minute),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key: &waCommon.MessageKey{
				RemoteJID: proto.String(chatJID),
				ID:        proto.String("message-1"),
			},
		}},
	}

	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, revoke))

	deleted, err := repo.GetMessageByIDAndDevice(deviceID, "message-1")
	require.NoError(t, err)
	require.Nil(t, deleted)

	preserved, err := repo.GetMessageByIDAndDevice(otherDeviceID, "message-1")
	require.NoError(t, err)
	require.NotNil(t, preserved)
	require.Equal(t, "keep me", preserved.Content)
}

func TestDeleteMessageByDevicePurgesContentButPreservesChatwootLink(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	timestamp := time.Date(2026, time.August, 22, 10, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "message-1", "latest content", timestamp)
	seedReaction(t, repo, deviceID, chatJID, "message-1", "628111111111@s.whatsapp.net")
	require.NoError(t, repo.storeMessageEditExec(repo.db, &domainChatStorage.MessageEdit{
		OriginalMessageID: "message-1",
		EditEventID:       "edit-1",
		ChatJID:           chatJID,
		DeviceID:          deviceID,
		Editor:            deviceID,
		PreviousContent:   "sensitive original content",
		NewContent:        "latest content",
		EditedAt:          timestamp,
	}))
	require.NoError(t, repo.UpsertChatwootMessageLink(&domainChatStorage.ChatwootMessageLink{
		DeviceID:               deviceID,
		WhatsAppMessageID:      "message-1",
		WhatsAppChatJID:        chatJID,
		ChatwootMessageID:      101,
		ChatwootConversationID: 202,
		ChatwootInboxID:        303,
		ChatwootConfigID:       404,
		ChatwootAccountID:      505,
	}))

	require.NoError(t, repo.DeleteMessageByDevice(deviceID, "message-1", chatJID))

	message, err := repo.GetMessageByIDAndDevice(deviceID, "message-1")
	require.NoError(t, err)
	require.Nil(t, message)

	edits, err := repo.GetMessageEdits("message-1", deviceID)
	require.NoError(t, err)
	require.Empty(t, edits)
	require.Zero(t, countMessageReactions(t, repo))

	link, err := repo.GetChatwootMessageLinkByWhatsAppID(deviceID, "message-1")
	require.NoError(t, err)
	require.NotNil(t, link)
	require.Equal(t, 101, link.ChatwootMessageID)
}

func TestDeleteMessageRollsBackDependentDeletesWhenMessageDeleteFails(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	timestamp := time.Date(2026, time.August, 22, 12, 0, 0, 0, time.UTC)

	seedChatMessage(t, repo, deviceID, chatJID, "message-1", "latest content", timestamp)
	seedReaction(t, repo, deviceID, chatJID, "message-1", "628111111111@s.whatsapp.net")
	require.NoError(t, repo.storeMessageEditExec(repo.db, &domainChatStorage.MessageEdit{
		OriginalMessageID: "message-1",
		EditEventID:       "edit-1",
		ChatJID:           chatJID,
		DeviceID:          deviceID,
		Editor:            deviceID,
		PreviousContent:   "original content",
		NewContent:        "latest content",
		EditedAt:          timestamp,
	}))
	_, err := repo.db.Exec(`
		CREATE TRIGGER fail_target_message_delete
		BEFORE DELETE ON messages
		WHEN OLD.id = 'message-1'
		BEGIN
			SELECT RAISE(ABORT, 'forced message delete failure');
		END
	`)
	require.NoError(t, err)

	err = repo.DeleteMessageByDevice(deviceID, "message-1", chatJID)
	require.ErrorContains(t, err, "forced message delete failure")

	message, lookupErr := repo.GetMessageByIDAndDevice(deviceID, "message-1")
	require.NoError(t, lookupErr)
	require.NotNil(t, message)
	require.Equal(t, 1, countMessageReactions(t, repo))

	edits, editsErr := repo.GetMessageEdits("message-1", deviceID)
	require.NoError(t, editsErr)
	require.Len(t, edits, 1)
}

func TestCreateMessageRevokeIgnoresNonAuthor(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := authzDevice(t)
	chat := types.NewJID("120363000000001", types.GroupServer)
	chatJID := chat.String()
	timestamp := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)
	seedChatMessage(t, repo, deviceID, chatJID, "message-foreign", "original", timestamp)

	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))
	revoke := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   chat,
				Sender: types.NewJID("628000000001", types.DefaultUserServer),
			},
			ID:        "revoke-event-foreign",
			Timestamp: timestamp.Add(time.Minute),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key: &waCommon.MessageKey{
				RemoteJID: proto.String(chatJID),
				ID:        proto.String("message-foreign"),
			},
		}},
	}
	// Only the original author can refresh the stored message on redelivery.
	redelivery := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: types.NewJID("628999999999", types.DefaultUserServer)},
			ID:            "message-foreign", Timestamp: timestamp,
		},
		Message: &waE2E.Message{Conversation: proto.String("keep me")},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, redelivery))
	redelivery.Info.Sender = revoke.Info.Sender
	redelivery.Message.Conversation = proto.String("replacement")
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, redelivery))
	edit := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: revoke.Info.Sender},
			ID:            "edit-event-foreign", Timestamp: timestamp.Add(time.Minute),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			Key:           &waCommon.MessageKey{ID: proto.String("message-foreign"), RemoteJID: proto.String(chatJID)},
			EditedMessage: &waE2E.Message{Conversation: proto.String("edited by attacker")},
		}},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, edit))
	editAuthorized, ok := whatsapp.MessageEventAuthorized(deviceID, "edit-event-foreign")
	require.True(t, ok)
	require.False(t, editAuthorized)
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, revoke))

	kept, err := repo.GetMessageByIDAndDevice(deviceID, "message-foreign")
	require.NoError(t, err)
	require.NotNil(t, kept)
	require.Equal(t, "628999999999@s.whatsapp.net", kept.Sender)
	require.Equal(t, "keep me", kept.Content)

	authorized, ok := whatsapp.MessageRevokeAuthorized(deviceID, chatJID, "message-foreign")
	require.True(t, ok)
	require.False(t, authorized)
}

func TestRevokeAuthorizationSurvivesLaterMissingRow(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := authzDevice(t)
	chatJID := "628123456789@s.whatsapp.net"
	timestamp := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)
	require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
		ID: "message-1", ChatJID: chatJID, DeviceID: deviceID,
		Sender: "628123456789@s.whatsapp.net", Content: "hello", Timestamp: timestamp,
	}))
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))

	author := revokeEvent(chatJID, "revoke-ok", "628123456789", timestamp.Add(time.Minute))
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, author))
	authorized, ok := whatsapp.MessageRevokeAuthorized(deviceID, chatJID, "message-1")
	require.True(t, ok)
	require.True(t, authorized)
	eventOK, ok := whatsapp.MessageEventAuthorized(deviceID, "revoke-ok")
	require.True(t, ok)
	require.True(t, eventOK)

	// The row is gone. A peer revoke of the same id must not flip the note.
	peer := revokeEvent(chatJID, "revoke-peer", "628000000001", timestamp.Add(2*time.Minute))
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, peer))
	authorized, ok = whatsapp.MessageRevokeAuthorized(deviceID, chatJID, "message-1")
	require.True(t, ok)
	require.True(t, authorized, "missing-row revoke cleared an authorized decision")
	peerOK, ok := whatsapp.MessageEventAuthorized(deviceID, "revoke-peer")
	require.True(t, ok)
	require.False(t, peerOK)
}

func TestUnauthorizedRevokeDoesNotClearAuthorization(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := authzDevice(t)
	chatJID := "628123456789@s.whatsapp.net"
	timestamp := time.Date(2026, time.August, 22, 9, 0, 0, 0, time.UTC)
	require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
		ID: "message-1", ChatJID: chatJID, DeviceID: deviceID,
		Sender: "628123456789@s.whatsapp.net", Content: "hello", Timestamp: timestamp,
	}))
	whatsapp.NoteMessageRevokeAuthorization(deviceID, chatJID, "message-1", true)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))

	peer := revokeEvent(chatJID, "revoke-late", "628000000001", timestamp.Add(time.Minute))
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, peer))

	kept, err := repo.GetMessageByIDAndDevice(deviceID, "message-1")
	require.NoError(t, err)
	require.NotNil(t, kept)
	authorized, ok := whatsapp.MessageRevokeAuthorized(deviceID, chatJID, "message-1")
	require.True(t, ok)
	require.True(t, authorized)
	eventOK, ok := whatsapp.MessageEventAuthorized(deviceID, "revoke-late")
	require.True(t, ok)
	require.False(t, eventOK)
}

func revokeEvent(chatJID, eventID, senderUser string, at time.Time) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat:   types.NewJID("628123456789", types.DefaultUserServer),
				Sender: types.NewJID(senderUser, types.DefaultUserServer),
			},
			ID:        eventID,
			Timestamp: at,
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
			Key: &waCommon.MessageKey{
				RemoteJID: proto.String(chatJID),
				ID:        proto.String("message-1"),
			},
		}},
	}
}

// authzDevice returns a device id unique to the running test, with Chatwoot
// enabled so StoreMessageEvent records edit/revoke decisions. Both are undone at
// cleanup, so a -count or -shuffle run never reads another test's decision.
func authzDevice(t *testing.T) string {
	t.Helper()
	enabled := config.ChatwootEnabled
	config.ChatwootEnabled = true
	deviceID := t.Name()
	t.Cleanup(func() {
		config.ChatwootEnabled = enabled
		whatsapp.ForgetMessageAuthorizationsForTest(deviceID)
	})
	return deviceID
}

func TestCreateMessageOwnRevokePurgesUnstoredPoll(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := authzDevice(t)
	chatJID := "628123456789@s.whatsapp.net"
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: deviceID, ChatJID: chatJID, PollMessageID: "POLL-OWN", Question: "lunch?",
		Options: []domainChatStorage.PollOption{{Name: "yes"}}, Version: "v3",
	}))
	seedReaction(t, repo, deviceID, chatJID, "POLL-OWN", "628111111111@s.whatsapp.net")

	// Polls never get a messages row. The account's own revoke still counts.
	revoke := revokeEvent(chatJID, "REV-OWN-POLL", "628000000000", time.Now())
	revoke.Info.IsFromMe = true
	revoke.Message.ProtocolMessage.Key.ID = proto.String("POLL-OWN")
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, revoke))

	poll, err := repo.GetPollDefinition(deviceID, chatJID, "POLL-OWN")
	require.NoError(t, err)
	require.Nil(t, poll)
	require.Zero(t, countMessageReactions(t, repo))
	eventOK, ok := whatsapp.MessageEventAuthorized(deviceID, "REV-OWN-POLL")
	require.True(t, ok)
	require.True(t, eventOK)
	authorized, ok := whatsapp.MessageRevokeAuthorized(deviceID, chatJID, "POLL-OWN")
	require.True(t, ok)
	require.True(t, authorized)
}

func TestCreateMessagePeerEditOfUnstoredMessageGrantsNoRevoke(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	deviceID := authzDevice(t)
	chatJID := "628123456789@s.whatsapp.net"
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: deviceID, ChatJID: chatJID, PollMessageID: "POLL-A", Question: "lunch?",
		Options: []domainChatStorage.PollOption{{Name: "yes"}}, Version: "v3",
	}))
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, repo))

	edit := revokeEvent(chatJID, "EDIT-STUB", "628123456789", time.Now())
	edit.Message.ProtocolMessage = &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{RemoteJID: proto.String(chatJID), ID: proto.String("POLL-A")},
		EditedMessage: &waE2E.Message{Conversation: proto.String("stub")},
	}
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, edit))
	stub, err := repo.GetMessageByIDAndDevice(deviceID, "POLL-A")
	require.NoError(t, err)
	require.Nil(t, stub, "a peer edit of an unstored message created a row")
	editOK, ok := whatsapp.MessageEventAuthorized(deviceID, "EDIT-STUB")
	require.True(t, ok)
	require.False(t, editOK)

	revoke := revokeEvent(chatJID, "REV-STUB", "628123456789", time.Now())
	revoke.Message.ProtocolMessage.Key.ID = proto.String("POLL-A")
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, revoke))
	poll, err := repo.GetPollDefinition(deviceID, chatJID, "POLL-A")
	require.NoError(t, err)
	require.NotNil(t, poll)
	revokeOK, ok := whatsapp.MessageEventAuthorized(deviceID, "REV-STUB")
	require.True(t, ok)
	require.False(t, revokeOK)
}

func TestPurgeDeviceDataSeeksMessagesByDevice(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	var id, parent, unused int
	var plan string
	err := repo.bind("EXPLAIN QUERY PLAN DELETE FROM messages WHERE device_id = ?").
		row(repo.db, "account").Scan(&id, &parent, &unused, &plan)
	require.NoError(t, err)
	require.Contains(t, plan, "SEARCH messages")
}

func TestPurgeDeviceDataRollsBackAllLocalChanges(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const slot, account, peer = "sales", "628111@s.whatsapp.net", "628222@s.whatsapp.net"
	require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: slot, JID: account}))
	cfg := &domainChatStorage.ChatwootDeviceConfig{DeviceID: slot}
	require.NoError(t, repo.SaveChatwootDeviceConfig(cfg))
	require.NoError(t, repo.UpsertChatwootMessageLink(&domainChatStorage.ChatwootMessageLink{
		DeviceID: account, WhatsAppMessageID: "msg", ChatwootConfigID: cfg.ID,
	}))
	now := time.Now()
	require.NoError(t, repo.CreateScheduledSend(newScheduledSendFixture("job", slot, "active", now)))
	var removed []string
	repo.removeBlastAsset = func(id, asset string) { removed = append(removed, id, asset) }
	blast := domainChatStorage.Blast{ID: "blast", DeviceID: slot, Account: account, IntervalSeconds: 2, AssetJSON: "upload"}
	require.NoError(t, repo.CreateBlast(&blast, []domainChatStorage.BlastRecipient{{Row: 2}}))
	for _, partition := range []string{slot, account} {
		seedChatMessage(t, repo, partition, peer, "msg", "hello", now)
	}
	_, err := repo.db.Exec(`CREATE TRIGGER fail_purge BEFORE DELETE ON devices
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, repo.PurgeDeviceData(slot, slot, account), "injected failure")
	require.Empty(t, removed)
	checkRows := func(want int) {
		t.Helper()
		for query, n := range map[string]int{
			"SELECT count(*) FROM devices":                 1,
			"SELECT count(*) FROM chatwoot_device_configs": 1,
			"SELECT count(*) FROM chatwoot_message_links":  1,
			"SELECT count(*) FROM scheduled_sends":         1,
			"SELECT count(*) FROM blasts":                  1,
			"SELECT count(*) FROM blast_recipients":        1,
			"SELECT count(*) FROM messages":                2,
			"SELECT count(*) FROM chats":                   2,
		} {
			var count int
			require.NoError(t, repo.db.QueryRow(query).Scan(&count))
			require.Equal(t, n*want, count, query)
		}
	}
	checkRows(1)
	_, err = repo.db.Exec("DROP TRIGGER fail_purge")
	require.NoError(t, err)
	require.NoError(t, repo.PurgeDeviceData(slot, slot, account))
	require.Equal(t, []string{"blast", "upload"}, removed)
	checkRows(0)
}

func TestPurgeDeviceDataKeepsSharedHistoryAndSiblingSchedule(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const slot, account, peer = "sales", "628111@s.whatsapp.net", "628222@s.whatsapp.net"
	now := time.Now()
	for _, id := range []string{slot, account} {
		require.NoError(t, repo.SaveDeviceRecord(&domainChatStorage.DeviceRecord{DeviceID: id, JID: account}))
		require.NoError(t, repo.CreateScheduledSend(newScheduledSendFixture(id, id, "active", now)))
	}
	seedChatMessage(t, repo, account, peer, "msg", "hello", now)
	require.NoError(t, repo.PurgeDeviceData(slot, slot, account))
	got, err := repo.GetMessageByIDAndDevice(account, "msg")
	require.NoError(t, err)
	require.NotNil(t, got)
	ids, err := repo.ListScheduledSendIDs()
	require.NoError(t, err)
	require.Equal(t, []string{account}, ids)

	require.NoError(t, repo.PurgeDeviceData(account, account))
	got, err = repo.GetMessageByIDAndDevice(account, "msg")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestDeleteChatByDevice(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { checkDeleteChat(t, newTestSQLiteRepository(t)) })
	t.Run("Postgres", func(t *testing.T) { checkDeleteChat(t, newPostgresTestRepository(t)) })
}

func TestDeleteChatAcrossSQLiteTimeZones(t *testing.T) {
	repo := newTestSQLiteRepository(t)
	const chat = "123@g.us"
	cutoff := time.Date(2026, 12, 16, 10, 5, 0, 123456789, time.UTC)
	for id, created := range map[string]string{
		"old":   "2026-12-16 17:00:00+07:00",
		"same":  "2026-12-16 17:05:00.123456789 +0700 WIB",
		"later": "2026-12-16 05:05:00.123456790-05:00",
	} {
		seedChatMessage(t, repo, "a", chat, id, "message", cutoff)
		_, err := repo.db.Exec("UPDATE messages SET created_at = ? WHERE id = ?", created, id)
		require.NoError(t, err)
	}
	_, err := repo.db.Exec("UPDATE chats SET updated_at = '2026-12-16 17:00:00 +0700 WIB'")
	require.NoError(t, err)
	require.NoError(t, repo.DeleteChatByDevice("a", cutoff, cutoff, chat))
	remaining := getMessagesForTest(t, repo, "a", chat)
	require.Equal(t, "later", remaining[0].ID)
	require.NoError(t, repo.DeleteChatByDevice("a", cutoff, cutoff.Add(time.Second), chat))
	gone, err := repo.GetChatByDevice("a", chat)
	require.NoError(t, err)
	require.Nil(t, gone)
}

func checkDeleteChat(t *testing.T, repo *SQLRepository) {
	at := time.Now().UTC()
	const chat = "123@g.us"
	for _, device := range []string{"a", "b"} {
		seedChatMessage(t, repo, device, chat, "poll", "Lunch?", at)
		seedReaction(t, repo, device, chat, "poll", "123@s.whatsapp.net")
		require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{DeviceID: device, ChatJID: chat, PollMessageID: "poll", Options: []domainChatStorage.PollOption{{Name: "Pizza"}}}))
	}
	storedBefore := time.Now()
	seedChatMessage(t, repo, "a", chat, "concurrent", "same WhatsApp timestamp", at)
	seedChatMessage(t, repo, "a", chat, "new", "after acknowledgement", at.Add(time.Second))
	seedChatMessage(t, repo, "a", "456@g.us", "poll", "other chat", at)
	require.Error(t, repo.DeleteChatByDevice("a", at, storedBefore, chat, ""))
	require.Equal(t, 2, countMessageReactions(t, repo))
	require.NoError(t, repo.DeleteChatByDevice("a", at, storedBefore, chat))
	require.Equal(t, 1, countMessageReactions(t, repo))
	old, err := repo.GetMessageByIDChatAndDevice("a", chat, "poll")
	require.NoError(t, err)
	require.Nil(t, old)
	def, err := repo.GetPollDefinition("a", chat, "poll")
	require.NoError(t, err)
	require.Nil(t, def)
	for _, row := range [][3]string{{"a", chat, "new"}, {"a", chat, "concurrent"}, {"a", "456@g.us", "poll"}, {"b", chat, "poll"}} {
		msg, err := repo.GetMessageByIDChatAndDevice(row[0], row[1], row[2])
		require.NoError(t, err)
		require.NotNil(t, msg)
	}
	kept, err := repo.GetChatByDevice("a", chat)
	require.NoError(t, err)
	require.NotNil(t, kept)
	require.NoError(t, repo.DeleteChatByDevice("a", at.Add(time.Second), time.Now(), chat))
	gone, err := repo.GetChatByDevice("a", chat)
	require.NoError(t, err)
	require.Nil(t, gone)

	// A failed import must not expose a partial catalogue to cleanup.
	history := []*domainChatStorage.Message{{DeviceID: "a", ChatJID: chat, ID: "history", Content: "Lunch?", Timestamp: at}}
	poll := &domainChatStorage.PollDefinition{DeviceID: "a", ChatJID: chat, PollMessageID: "history", Question: "Lunch?", UpdatedAt: at}
	history[0].Poll = poll
	invalid := &domainChatStorage.Message{ID: "invalid", Content: "Invalid", Poll: &domainChatStorage.PollDefinition{}}
	require.Error(t, repo.StoreMessagesBatch(append(history, invalid)))
	partial, err := repo.GetPollDefinition("a", chat, "history")
	require.NoError(t, err)
	require.Nil(t, partial)
	require.NoError(t, repo.StoreMessagesBatch(history))
	stored, err := repo.GetMessageByIDChatAndDevice("a", chat, "history")
	require.NoError(t, err)
	require.NotNil(t, stored)
	catalogue, err := repo.GetPollDefinition("a", chat, "history")
	require.NoError(t, err)
	require.NotNil(t, catalogue)
	require.True(t, stored.CreatedAt.Equal(catalogue.CreatedAt), "message and poll must share the deletion cutoff")
	require.NoError(t, repo.DeleteChatByDevice("a", at.Add(-time.Second), time.Now(), chat))
	keptPoll, err := repo.GetPollDefinition("a", chat, "history")
	require.NoError(t, err)
	require.NotNil(t, keptPoll)
	require.NoError(t, repo.DeleteChatByDevice("a", at, time.Now(), chat))

	// Before v10.5 an incoming poll could have metadata but no message row.
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: "a", ChatJID: chat, PollMessageID: "legacy", Question: "Old poll", UpdatedAt: at,
	}))
	seedReaction(t, repo, "a", chat, "legacy", "123@s.whatsapp.net")
	require.NoError(t, repo.DeleteChatByDevice("a", at, time.Now(), chat))
	legacy, err := repo.GetPollDefinition("a", chat, "legacy")
	require.NoError(t, err)
	require.Nil(t, legacy)
	require.Equal(t, 1, countMessageReactions(t, repo))

	// A poll newer than the acknowledged range can arrive before the delete
	// starts, with its message still waiting to be stored.
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: "a", ChatJID: chat, PollMessageID: "incoming", Question: "Dinner?", UpdatedAt: at.Add(time.Second),
	}))
	require.NoError(t, repo.DeleteChatByDevice("a", at, time.Now(), chat))
	seedChatMessage(t, repo, "a", chat, "incoming", "Dinner?", at.Add(time.Second))
	incoming, err := repo.GetPollDefinition("a", chat, "incoming")
	require.NoError(t, err)
	require.NotNil(t, incoming)
	require.NoError(t, repo.DeleteChatByDevice("a", at.Add(time.Second), time.Now(), chat))

	// Live events save the poll catalogue and chat before their message row.
	// An acknowledgement can arrive in between the three writes.
	seedChatMessage(t, repo, "a", chat, "old", "old message", at)
	before := time.Now()
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: "a", ChatJID: chat, PollMessageID: "pending", Question: "New poll",
		UpdatedAt: at, // Same WhatsApp timestamp, stored after the request began.
	}))
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: "a", JID: chat, Name: "New activity", LastMessageTime: at.Add(time.Second)}))
	seedReaction(t, repo, "a", chat, "pending", "123@s.whatsapp.net")
	require.NoError(t, repo.DeleteChatByDevice("a", at, before, chat))
	pending, err := repo.GetPollDefinition("a", chat, "pending")
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, 2, countMessageReactions(t, repo))
	kept, err = repo.GetChatByDevice("a", chat)
	require.NoError(t, err)
	require.NotNil(t, kept)

	// The message can be normalized to a phone while its poll catalogue
	// was recorded under the LID. They describe the same conversation.
	const phone, lid = "628123@s.whatsapp.net", "123@lid"
	seedChatMessage(t, repo, "a", phone, "private", "Dinner?", at)
	require.NoError(t, repo.UpsertPollDefinition(&domainChatStorage.PollDefinition{
		DeviceID: "a", ChatJID: lid, PollMessageID: "private", Question: "Dinner?",
	}))
	require.NoError(t, repo.DeleteChatByDevice("a", at, time.Now(), phone, lid))
	removed, err := repo.GetPollDefinition("a", lid, "private")
	require.NoError(t, err)
	require.Nil(t, removed)
}
