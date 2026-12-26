package whatsapp

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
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

	if repo.createReactionCalls != 1 {
		t.Fatalf("expected history reaction event to be persisted once, got %d", repo.createReactionCalls)
	}
	if repo.lastReaction == nil {
		t.Fatal("expected reaction event to be passed to repository")
	}
	if got := repo.lastReaction.Emoji; got != "\U0001f44d" {
		t.Fatalf("expected thumbs-up reaction, got %q", got)
	}
	if got := repo.lastReaction.MessageID; got != "msg-1" {
		t.Fatalf("expected target message id msg-1, got %q", got)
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

// TestProcessConversationMessagesOnDemandPreservesNewerChatMetadata pins the
// on-demand chat-metadata regression: HISTORY_SYNC_ON_DEMAND carries messages
// older than the local anchor, so its batch timestamp must never move an
// already-newer LastMessageTime backward, unarchive an archived chat, nor
// clear the disappearing-messages timer the chunk does not report.
func TestProcessConversationMessagesOnDemandPreservesNewerChatMetadata(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	defer func() { log = originalLog }()

	deviceID := "device-a@s.whatsapp.net"
	chatJID := "628123456789@s.whatsapp.net"
	existingLastMessageTime := time.Date(2026, time.September, 6, 12, 0, 0, 0, time.UTC)
	repo := &historyMessageBatchRepoSpy{
		existingChat: &domainChatStorage.Chat{
			DeviceID:            deviceID,
			JID:                 chatJID,
			LastMessageTime:     existingLastMessageTime,
			Archived:            true,
			EphemeralExpiration: 604800,
		},
	}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance(deviceID, nil, nil))
	syncType := waHistorySync.HistorySync_ON_DEMAND
	olderTimestamp := uint64(time.Date(2026, time.September, 1, 8, 0, 0, 0, time.UTC).Unix())
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{{
			ID: proto.String(chatJID),
			Messages: []*waHistorySync.HistorySyncMsg{{Message: &waWeb.WebMessageInfo{
				Key: &waCommon.MessageKey{
					RemoteJID: proto.String(chatJID),
					FromMe:    proto.Bool(false),
					ID:        proto.String("older-msg-2"),
				},
				Message:          &waE2E.Message{Conversation: proto.String("an even older message")},
				MessageTimestamp: &olderTimestamp,
			}}},
		}},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("processConversationMessages: %v", err)
	}

	if repo.lastStoredChat == nil {
		t.Fatal("expected chat to be stored")
	}
	if !repo.lastStoredChat.LastMessageTime.Equal(existingLastMessageTime) {
		t.Fatalf("expected LastMessageTime to stay at %s, got %s", existingLastMessageTime, repo.lastStoredChat.LastMessageTime)
	}
	if !repo.lastStoredChat.Archived {
		t.Fatal("expected Archived to remain true after on-demand sync")
	}
	if repo.lastStoredChat.EphemeralExpiration != 604800 {
		t.Fatalf("expected EphemeralExpiration to stay at 604800, got %d", repo.lastStoredChat.EphemeralExpiration)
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
	assert.Equal(t, 1, repo.createReactionCalls)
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
	client := clientWithID(own)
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

	require.NoError(t, processConversationMessages(ctx, data, repo, client))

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
	client := clientWithID(own)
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

	require.NoError(t, processConversationMessages(ctx, data, repo, client))

	msgs, err := repo.GetMessages(&domainChatStorage.MessageFilter{DeviceID: deviceID, ChatJID: groupJID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Empty(t, msgs[0].Reactions, "peer1 tombstone, peer2 ms-removal, and peer3/peer4 unset-text removals must all leave no visible reactions")

	// 3. A genuinely newer reaction at 13:00 after the 12:00 tombstone must succeed.
	require.NoError(t, repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
		DeviceID: deviceID, ChatJID: groupJID, MessageID: "msg-tombstone-1",
		ReactorJID: peer1, Emoji: "\U0001f389", Timestamp: evenLaterAddTS,
	}))
	// 4. An older addition using peer2's canonical @s.whatsapp.net JID must be blocked by the
	//    tombstone created via the @lid -> @c.us mapping, proving the tombstone key was canonicalized.
	require.NoError(t, repo.StoreHistoryReaction(ctx, &domainChatStorage.Reaction{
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
	createReactionCalls int
	lastReaction        *domainChatStorage.Reaction
}

func (r *historyReactionRepoSpy) StoreReaction(evt *domainChatStorage.Reaction) error {
	r.createReactionCalls++
	r.lastReaction = evt
	return nil
}

func (r *historyReactionRepoSpy) StoreHistoryReaction(_ context.Context, evt *domainChatStorage.Reaction) error {
	return r.StoreReaction(evt)
}

func (r *historyReactionRepoSpy) GetReaction(context.Context, *domainChatStorage.Reaction) (*domainChatStorage.Reaction, error) {
	return nil, nil
}

func (r *historyReactionRepoSpy) GetChatByDevice(string, string) (*domainChatStorage.Chat, error) {
	return nil, nil
}
