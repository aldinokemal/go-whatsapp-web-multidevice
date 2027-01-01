package usecase

import (
	"context"
	"encoding/json"
	"errors"

	"testing"
	"time"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestGetChatMessagesReactionsAcrossVerifiedAliases(t *testing.T) {
	repo := newScopeFixture(t).repo
	service := NewChatService(repo)
	ctx := scopeContext(scopeDeviceA)
	client := whatsapp.ClientFromContext(ctx)
	const lid, phone = "111@lid", "628123@s.whatsapp.net"
	now := time.Unix(1788249600, 0)
	storeCopy := func(jid string) {
		t.Helper()
		require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: scopeDeviceA, JID: jid, LastMessageTime: now}))
		require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{
			DeviceID: scopeDeviceA, ChatJID: jid, ID: "shared", Sender: jid, Content: jid, Timestamp: now,
		}))
	}
	check := func(jid, emoji string) {
		t.Helper()
		got, err := service.GetChatMessages(ctx, domainChat.GetChatMessagesRequest{ChatJID: jid, Limit: 10})
		require.NoError(t, err)
		require.Equal(t, 1, got.Pagination.Total)
		require.Len(t, got.Data, 1)
		require.Equal(t, jid, got.Data[0].Content)
		if emoji == "" {
			require.Empty(t, got.Data[0].Reactions)
			return
		}
		require.Len(t, got.Data[0].Reactions, 1)
		require.Equal(t, emoji, got.Data[0].Reactions[0].Emoji)
	}

	storeCopy(lid)
	reaction := &domainChatStorage.Reaction{
		DeviceID: scopeDeviceA, ChatJID: lid, MessageID: "shared", ReactorJID: scopeDeviceA,
		IsFromMe: true, Emoji: "👍", Timestamp: now,
	}
	require.NoError(t, repo.StoreReaction(reaction))
	storeCopy(phone)
	check(phone, "") // No verified mapping yet.
	client.Store.LIDs = callLogsLIDs{}
	check(phone, "👍") // The reaction still lives on the LID copy.
	reaction.ChatJID, reaction.ChatAlias = phone, lid
	reaction.Emoji, reaction.Timestamp = "older", now.Add(-time.Second)
	require.NoError(t, repo.StoreReaction(reaction))
	require.NoError(t, repo.StoreReaction(&domainChatStorage.Reaction{
		DeviceID: scopeDeviceB, ChatJID: phone, MessageID: "shared", ReactorJID: scopeDeviceB, Emoji: "other", Timestamp: now,
	}))
	check(phone, "👍")
	check(lid, "👍")
	client.Store.LIDs = lidStoreStub{err: errors.New("mapping unavailable")}
	check(lid, "")
	check(phone, "👍")
	client.Store.LIDs = callLogsLIDs{}
	reaction.Emoji, reaction.Timestamp = "", now.Add(time.Second)
	require.NoError(t, repo.StoreReaction(reaction))
	check(lid, "")
	check(phone, "")
}

func TestGetChatMessagesMapsReactions(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	deviceID := accountJID.String()
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)
	repo := &chatUsecaseRepoStub{
		chat: &domainChatStorage.Chat{
			DeviceID:        deviceID,
			JID:             chatJID,
			Name:            "Alice",
			LastMessageTime: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		messages: []*domainChatStorage.Message{
			{
				ID:        "msg-1",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    "628123456789@s.whatsapp.net",
				Content:   "hello",
				Timestamp: now,
				CreatedAt: now,
				UpdatedAt: now,
				Reactions: []domainChatStorage.Reaction{
					{
						MessageID:  "msg-1",
						ChatJID:    chatJID,
						DeviceID:   deviceID,
						ReactorJID: "628111111111@s.whatsapp.net",
						Emoji:      "\U0001f44d",
						IsFromMe:   false,
						Timestamp:  now.Add(time.Minute),
					},
				},
			},
			{
				ID:        "msg-2",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    accountJID.String(),
				Content:   "reply",
				IsFromMe:  true,
				Timestamp: now.Add(2 * time.Minute),
				CreatedAt: now.Add(2 * time.Minute),
				UpdatedAt: now.Add(2 * time.Minute),
				Reactions: []domainChatStorage.Reaction{
					{
						MessageID:  "msg-2",
						ChatJID:    chatJID,
						DeviceID:   deviceID,
						ReactorJID: "628111111111@s.whatsapp.net",
						Emoji:      "\U0001f44d",
						IsFromMe:   false,
						Timestamp:  now.Add(3 * time.Minute),
					},
				},
			},
			{
				ID:        "msg-3",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    "628123456789@s.whatsapp.net",
				Content:   "again",
				Timestamp: now.Add(4 * time.Minute),
				CreatedAt: now.Add(4 * time.Minute),
				UpdatedAt: now.Add(4 * time.Minute),
				Reactions: []domainChatStorage.Reaction{
					{
						MessageID:  "msg-3",
						ChatJID:    chatJID,
						DeviceID:   deviceID,
						ReactorJID: accountJID.String(),
						Emoji:      "\U0001f389",
						IsFromMe:   true,
						Timestamp:  now.Add(5 * time.Minute),
					},
				},
			},
		},
	}
	service := NewChatService(repo)
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID, PushName: "Primary Account"}}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))

	response, err := service.GetChatMessages(ctx, domainChat.GetChatMessagesRequest{
		ChatJID: chatJID,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("get chat messages: %v", err)
	}
	if len(response.Data) != 3 {
		t.Fatalf("expected three messages, got %d", len(response.Data))
	}
	firstMessage := response.Data[0]
	if firstMessage.SenderJID != "628123456789@s.whatsapp.net" {
		t.Fatalf("expected inbound sender JID to be mapped, got %q", firstMessage.SenderJID)
	}
	if firstMessage.SenderDisplayName != "628123456789" {
		t.Fatalf("expected inbound sender display name, got %q", firstMessage.SenderDisplayName)
	}
	if firstMessage.IsFromMe {
		t.Fatal("expected inbound message is_from_me to be mapped")
	}
	if firstMessage.Timestamp != now.Format(time.RFC3339) {
		t.Fatalf("expected inbound timestamp to be mapped, got %q", firstMessage.Timestamp)
	}

	reactions := firstMessage.Reactions
	if len(reactions) != 1 {
		t.Fatalf("expected one reaction, got %d", len(reactions))
	}
	if reactions[0].Emoji != "\U0001f44d" {
		t.Fatalf("expected reaction emoji to be mapped, got %q", reactions[0].Emoji)
	}
	if reactions[0].SenderJID != "628111111111@s.whatsapp.net" {
		t.Fatalf("expected reactor JID to be mapped, got %q", reactions[0].SenderJID)
	}
	if reactions[0].SenderDisplayName != "628111111111" {
		t.Fatalf("expected reactor display name, got %q", reactions[0].SenderDisplayName)
	}
	if reactions[0].IsFromMe {
		t.Fatal("expected inbound reaction is_from_me to be mapped")
	}
	if reactions[0].Timestamp != now.Add(time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected reaction timestamp to be mapped, got %q", reactions[0].Timestamp)
	}

	secondMessage := response.Data[1]
	if secondMessage.SenderJID != accountJID.String() {
		t.Fatalf("expected outbound sender JID to be mapped, got %q", secondMessage.SenderJID)
	}
	if secondMessage.SenderDisplayName != "Primary Account" {
		t.Fatalf("expected outbound sender display name, got %q", secondMessage.SenderDisplayName)
	}
	if !secondMessage.IsFromMe {
		t.Fatal("expected outbound message is_from_me to be mapped")
	}
	if secondMessage.Timestamp != now.Add(2*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected outbound timestamp to be mapped, got %q", secondMessage.Timestamp)
	}
	if len(secondMessage.Reactions) != 1 {
		t.Fatalf("expected one repeated reaction, got %d", len(secondMessage.Reactions))
	}
	if secondMessage.Reactions[0].SenderJID != "628111111111@s.whatsapp.net" {
		t.Fatalf("expected repeated reactor JID to be mapped, got %q", secondMessage.Reactions[0].SenderJID)
	}
	if secondMessage.Reactions[0].SenderDisplayName != "628111111111" {
		t.Fatalf("expected repeated reactor display name, got %q", secondMessage.Reactions[0].SenderDisplayName)
	}
	if secondMessage.Reactions[0].Emoji != "\U0001f44d" || secondMessage.Reactions[0].IsFromMe || secondMessage.Reactions[0].Timestamp != now.Add(3*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected repeated reaction fields to be mapped, got %#v", secondMessage.Reactions[0])
	}

	thirdMessage := response.Data[2]
	if thirdMessage.SenderJID != "628123456789@s.whatsapp.net" || thirdMessage.SenderDisplayName != "628123456789" || thirdMessage.IsFromMe || thirdMessage.Timestamp != now.Add(4*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected repeated inbound message fields to be mapped, got %#v", thirdMessage)
	}
	if len(thirdMessage.Reactions) != 1 {
		t.Fatalf("expected one outbound reaction, got %d", len(thirdMessage.Reactions))
	}
	if thirdMessage.Reactions[0].SenderJID != accountJID.String() || thirdMessage.Reactions[0].SenderDisplayName != "Primary Account" || !thirdMessage.Reactions[0].IsFromMe || thirdMessage.Reactions[0].Emoji != "\U0001f389" || thirdMessage.Reactions[0].Timestamp != now.Add(5*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected outbound reaction fields to be mapped, got %#v", thirdMessage.Reactions[0])
	}
}

func TestGetChatMessagesCountsOnlySelectedDevice(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	deviceID := accountJID.String()
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.August, 21, 8, 0, 0, 0, time.UTC)
	repo := &chatUsecaseRepoStub{
		chat: &domainChatStorage.Chat{
			DeviceID:        deviceID,
			JID:             chatJID,
			Name:            "Alice",
			LastMessageTime: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		messages: []*domainChatStorage.Message{{
			ID:        "msg-1",
			ChatJID:   chatJID,
			DeviceID:  deviceID,
			Sender:    chatJID,
			Content:   "hello",
			Timestamp: now,
			CreatedAt: now,
			UpdatedAt: now,
		}},
		deviceMessageCounts: map[string]int64{
			deviceID + "\x00" + chatJID: 1,
		},
	}
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID}}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))

	response, err := NewChatService(repo).GetChatMessages(ctx, domainChat.GetChatMessagesRequest{
		ChatJID: chatJID,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("get chat messages: %v", err)
	}
	if response.Pagination.Total != 1 {
		t.Fatalf("pagination total = %d, want selected device's count 1", response.Pagination.Total)
	}
}

func TestGetChatMessagesScopesSenderDisplayNameCacheToOneResponse(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	senderJID := types.NewJID("628123456789", types.DefaultUserServer)
	deviceID := accountJID.String()
	chatJID := "120363999000111@g.us"
	now := time.Date(2026, time.July, 28, 10, 0, 0, 0, time.UTC)
	contacts := &countingContactStore{
		contacts: map[types.JID]types.ContactInfo{
			senderJID: {
				Found:    true,
				FullName: "Saved Participant",
			},
		},
	}
	repo := &chatUsecaseRepoStub{
		chat: &domainChatStorage.Chat{
			DeviceID:        deviceID,
			JID:             chatJID,
			Name:            "Study Group",
			LastMessageTime: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		messages: []*domainChatStorage.Message{
			{
				ID:        "msg-1",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    senderJID.String(),
				Content:   "hello",
				Timestamp: now,
				CreatedAt: now,
				UpdatedAt: now,
				Reactions: []domainChatStorage.Reaction{
					{
						MessageID:  "msg-1",
						ChatJID:    chatJID,
						DeviceID:   deviceID,
						ReactorJID: senderJID.String(),
						Emoji:      "\U0001f44d",
						Timestamp:  now.Add(time.Minute),
					},
				},
			},
			{
				ID:        "msg-2",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    senderJID.String(),
				Content:   "again",
				Timestamp: now.Add(2 * time.Minute),
				CreatedAt: now.Add(2 * time.Minute),
				UpdatedAt: now.Add(2 * time.Minute),
			},
		},
	}
	client := &whatsmeow.Client{
		Store: &store.Device{
			ID:       &accountJID,
			PushName: "Primary Account",
			Contacts: contacts,
		},
	}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))
	service := NewChatService(repo)
	request := domainChat.GetChatMessagesRequest{
		ChatJID: chatJID,
		Limit:   50,
	}

	firstResponse, err := service.GetChatMessages(ctx, request)
	if err != nil {
		t.Fatalf("first GetChatMessages: %v", err)
	}
	if len(firstResponse.Data) != 2 || len(firstResponse.Data[0].Reactions) != 1 {
		t.Fatalf("first response messages/reactions = %#v", firstResponse.Data)
	}
	if firstResponse.Data[0].SenderDisplayName != "Saved Participant" ||
		firstResponse.Data[0].Reactions[0].SenderDisplayName != "Saved Participant" ||
		firstResponse.Data[1].SenderDisplayName != "Saved Participant" {
		t.Fatalf("first response sender display names = %#v", firstResponse.Data)
	}
	if contacts.reads != 1 {
		t.Fatalf("contact reads after first response = %d, want 1", contacts.reads)
	}

	secondResponse, err := service.GetChatMessages(ctx, request)
	if err != nil {
		t.Fatalf("second GetChatMessages: %v", err)
	}
	if len(secondResponse.Data) != 2 || len(secondResponse.Data[0].Reactions) != 1 {
		t.Fatalf("second response messages/reactions = %#v", secondResponse.Data)
	}
	if secondResponse.Data[0].SenderDisplayName != "Saved Participant" ||
		secondResponse.Data[0].Reactions[0].SenderDisplayName != "Saved Participant" ||
		secondResponse.Data[1].SenderDisplayName != "Saved Participant" {
		t.Fatalf("second response sender display names = %#v", secondResponse.Data)
	}
	if contacts.reads != 2 {
		t.Fatalf("contact reads after second response = %d, want 2", contacts.reads)
	}
}

func TestChatSenderDisplayNameJSONContract(t *testing.T) {
	payload, err := json.Marshal(domainChat.MessageInfo{
		SenderJID:         "628123456789@s.whatsapp.net",
		SenderDisplayName: "Alice",
		Reactions: []domainChat.ReactionInfo{{
			Emoji:             "\U0001f44d",
			SenderJID:         "628111111111@s.whatsapp.net",
			SenderDisplayName: "Bob",
		}},
	})
	if err != nil {
		t.Fatalf("marshal message payload: %v", err)
	}

	var message map[string]any
	if err := json.Unmarshal(payload, &message); err != nil {
		t.Fatalf("unmarshal message payload: %v", err)
	}
	if message["sender_jid"] != "628123456789@s.whatsapp.net" {
		t.Fatalf("message sender_jid = %#v", message["sender_jid"])
	}
	if message["sender_display_name"] != "Alice" {
		t.Fatalf("message sender_display_name = %#v", message["sender_display_name"])
	}
	reactions, ok := message["reactions"].([]any)
	if !ok || len(reactions) != 1 {
		t.Fatalf("message reactions = %#v", message["reactions"])
	}
	reaction, ok := reactions[0].(map[string]any)
	if !ok {
		t.Fatalf("reaction payload = %#v", reactions[0])
	}
	if reaction["sender_jid"] != "628111111111@s.whatsapp.net" {
		t.Fatalf("reaction sender_jid = %#v", reaction["sender_jid"])
	}
	if reaction["sender_display_name"] != "Bob" {
		t.Fatalf("reaction sender_display_name = %#v", reaction["sender_display_name"])
	}
}

func TestGetChatMessagesExposesReferralMetadata(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	deviceID := accountJID.String()
	chatJID := "628123456789@s.whatsapp.net"
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)
	referralMetadata := `{"ctwa_clid":"clid_123","source_app":"whatsapp"}`
	repo := &chatUsecaseRepoStub{
		chat: &domainChatStorage.Chat{
			DeviceID:        deviceID,
			JID:             chatJID,
			Name:            "Alice",
			LastMessageTime: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		messages: []*domainChatStorage.Message{
			{
				ID:               "msg-ad",
				ChatJID:          chatJID,
				DeviceID:         deviceID,
				Sender:           chatJID,
				Content:          "hello from the ad",
				Timestamp:        now,
				CreatedAt:        now,
				UpdatedAt:        now,
				ReferralMetadata: referralMetadata,
			},
			{
				ID:        "msg-plain",
				ChatJID:   chatJID,
				DeviceID:  deviceID,
				Sender:    chatJID,
				Content:   "hello again",
				Timestamp: now.Add(time.Minute),
				CreatedAt: now.Add(time.Minute),
				UpdatedAt: now.Add(time.Minute),
			},
		},
	}
	service := NewChatService(repo)
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID, PushName: "Primary Account"}}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))

	response, err := service.GetChatMessages(ctx, domainChat.GetChatMessagesRequest{
		ChatJID: chatJID,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("get chat messages: %v", err)
	}
	if len(response.Data) != 2 {
		t.Fatalf("expected two messages, got %d", len(response.Data))
	}
	if response.Data[0].ReferralMetadata != referralMetadata {
		t.Fatalf("referral metadata = %q, want %q", response.Data[0].ReferralMetadata, referralMetadata)
	}
	if response.Data[1].ReferralMetadata != "" {
		t.Fatalf("expected empty referral metadata, got %q", response.Data[1].ReferralMetadata)
	}

	payload, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatalf("marshal messages payload: %v", err)
	}
	var messages []map[string]any
	if err := json.Unmarshal(payload, &messages); err != nil {
		t.Fatalf("unmarshal messages payload: %v", err)
	}
	if messages[0]["referral_metadata"] != referralMetadata {
		t.Fatalf("message referral_metadata = %#v", messages[0]["referral_metadata"])
	}
	if _, ok := messages[1]["referral_metadata"]; ok {
		t.Fatalf("referral_metadata must be omitted when empty, got %#v", messages[1])
	}
}

type chatUsecaseRepoStub struct {
	domainChatStorage.LabelStore // label tests use a real repository
	chat                         *domainChatStorage.Chat
	chats                        []*domainChatStorage.Chat
	messages                     []*domainChatStorage.Message
	deviceMessageCounts          map[string]int64
	oldestMessage                *domainChatStorage.Message
	oldestMessageErr             error
	oldestMessageCalled          bool
	oldestMessageDeviceID        string
	oldestMessageChatJID         string
}

func (r *chatUsecaseRepoStub) GetOldestMessageByDevice(deviceID, chatJID string) (*domainChatStorage.Message, error) {
	r.oldestMessageCalled = true
	r.oldestMessageDeviceID = deviceID
	r.oldestMessageChatJID = chatJID
	return r.oldestMessage, r.oldestMessageErr
}

func (r *chatUsecaseRepoStub) GetChatByDevice(_, _ string) (*domainChatStorage.Chat, error) {
	return r.chat, nil
}

func (r *chatUsecaseRepoStub) GetChats(*domainChatStorage.ChatFilter) ([]*domainChatStorage.Chat, error) {
	return r.chats, nil
}

func (r *chatUsecaseRepoStub) GetFilteredChatCount(*domainChatStorage.ChatFilter) (int64, error) {
	return int64(len(r.chats)), nil
}

func (r *chatUsecaseRepoStub) GetMessages(*domainChatStorage.MessageFilter) ([]*domainChatStorage.Message, error) {
	return r.messages, nil
}

func (r *chatUsecaseRepoStub) GetFilteredMessageCount(filter *domainChatStorage.MessageFilter) (int64, error) {
	if r.deviceMessageCounts == nil {
		return int64(len(r.messages)), nil
	}
	return r.deviceMessageCounts[filter.DeviceID+"\x00"+filter.ChatJID], nil
}

func (r *chatUsecaseRepoStub) StoreChat(chat *domainChatStorage.Chat) error {
	r.chat = chat
	return nil
}

func (r *chatUsecaseRepoStub) GetPrivateChatNames(string) (map[string]string, error) {
	names := make(map[string]string, len(r.chats))
	for _, chat := range r.chats {
		names[chat.JID] = chat.Name
	}
	return names, nil
}

func (r *chatUsecaseRepoStub) ListChatLabels(string, []string) (map[string][]string, error) {
	return nil, nil
}

func (r *chatUsecaseRepoStub) UpdateChatTimer(string, string, string, uint32) error {
	panic("unexpected timer change")
}

func (r *chatUsecaseRepoStub) DeleteChatByDevice(string, time.Time, time.Time, ...string) error {
	panic("unexpected chat deletion")
}

func (r *chatUsecaseRepoStub) GetNewestMessageAnchor(context.Context, string, ...string) (*domainChatStorage.Message, error) {
	if len(r.messages) == 0 {
		return nil, nil
	}
	return r.messages[0], nil
}

// TestChatDisplayName pins the chat-list name fallback (issue #675): a stored
// name is returned verbatim, but an empty name must never leak to the API as a
// blank string — it falls back to a JID-derived label so the sender stays
// identifiable.
func TestChatDisplayName(t *testing.T) {
	cases := []struct {
		name string
		jid  string
		in   string
		want string
	}{
		{"keeps non-empty 1:1 name", "628123456789@s.whatsapp.net", "Alice", "Alice"},
		{"empty 1:1 falls back to phone", "628123456789@s.whatsapp.net", "", "628123456789"},
		{"empty group falls back to Group id", "120363999000111@g.us", "", "Group 120363999000111"},
		{"keeps non-empty group name", "120363999000111@g.us", "Family", "Family"},
		{"empty newsletter falls back to Newsletter id", "120363111@newsletter", "", "Newsletter 120363111"},
		{"empty lid falls back to lid local part", "1234567890abcd@lid", "", "1234567890abcd"},
		{"empty status broadcast titled Status not local part", "status@broadcast", "", "Status"},
		{"keeps non-empty status broadcast name", "status@broadcast", "Status", "Status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatDisplayName(tc.jid, tc.in); got != tc.want {
				t.Fatalf("chatDisplayName(%q, %q) = %q, want %q", tc.jid, tc.in, got, tc.want)
			}
		})
	}
}

// TestRequestChatHistoryValidation pins the request-body validation (bad
// chat_jid, out-of-range count) that RequestChatHistory delegates to
// validations.ValidateRequestChatHistory before touching storage or the
// network.
func TestRequestChatHistoryValidation(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	deviceID := accountJID.String()
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID}}
	repo := &chatUsecaseRepoStub{}
	service := NewChatService(repo)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))

	_, err := service.RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{
		ChatJID: "",
		Count:   50,
	})
	if err == nil {
		t.Fatal("expected validation error for empty chat_jid, got nil")
	}
	if repo.oldestMessageCalled {
		t.Fatal("expected anchor lookup to be skipped when validation fails")
	}

	_, err = service.RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{
		ChatJID: "628123456789@s.whatsapp.net",
		Count:   501,
	})
	if err == nil {
		t.Fatal("expected validation error for count above cap, got nil")
	}
}

// TestRequestChatHistoryRequiresClient mirrors the other chat mutation
// usecases (PinChat/ArchiveChat): without a WhatsApp client in context, the
// call must fail with ErrWaCLI instead of attempting anything else.
func TestRequestChatHistoryRequiresClient(t *testing.T) {
	deviceID := "628999999999@s.whatsapp.net"
	repo := &chatUsecaseRepoStub{}
	service := NewChatService(repo)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))

	_, err := service.RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{
		ChatJID: "628123456789@s.whatsapp.net",
		Count:   50,
	})
	if err != pkgError.ErrWaCLI {
		t.Fatalf("expected ErrWaCLI, got %v", err)
	}
	if repo.oldestMessageCalled {
		t.Fatal("expected anchor lookup to be skipped without a client")
	}
}

// TestRequestChatHistoryNormalizesLookupJID pins that a bare or +-prefixed
// number is looked up under the full JID that stored rows use.
func TestRequestChatHistoryNormalizesLookupJID(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID}}
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(accountJID.String(), client, nil))

	for _, chatJID := range []string{"628123456789", "+628123456789", "628123456789@s.whatsapp.net"} {
		repo := &chatUsecaseRepoStub{}
		_, _ = NewChatService(repo).RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{ChatJID: chatJID, Count: 50})
		if repo.oldestMessageChatJID != "628123456789@s.whatsapp.net" {
			t.Fatalf("chat_jid %q looked up as %q, want 628123456789@s.whatsapp.net", chatJID, repo.oldestMessageChatJID)
		}
	}
}

// TestRequestChatHistoryNoStoredMessages pins the anchor-resolution rule: the
// phone needs an oldest known message ID/timestamp to know where to start
// looking for older history, so a chat with nothing stored yet must fail
// validation instead of sending an unanchored request.
func TestRequestChatHistoryNoStoredMessages(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	deviceID := accountJID.String()
	client := &whatsmeow.Client{Store: &store.Device{ID: &accountJID}}
	chatJID := "628123456789@s.whatsapp.net"
	repo := &chatUsecaseRepoStub{oldestMessage: nil}
	service := NewChatService(repo)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, client, nil))

	_, err := service.RequestChatHistory(ctx, domainChat.RequestChatHistoryRequest{
		ChatJID: chatJID,
		Count:   50,
	})
	if err == nil {
		t.Fatal("expected error when chat has no stored messages, got nil")
	}
	if _, ok := err.(pkgError.ValidationError); !ok {
		t.Fatalf("expected a ValidationError, got %T: %v", err, err)
	}
	if !repo.oldestMessageCalled {
		t.Fatal("expected anchor lookup to be attempted")
	}
	if repo.oldestMessageDeviceID != deviceID || repo.oldestMessageChatJID != chatJID {
		t.Fatalf("anchor lookup used device=%q chat=%q, want device=%q chat=%q",
			repo.oldestMessageDeviceID, repo.oldestMessageChatJID, deviceID, chatJID)
	}
}

func TestMarkChatAsReadRequiresClient(t *testing.T) {
	service := NewChatService(&chatUsecaseRepoStub{})
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("628999999999@s.whatsapp.net", nil, nil))

	read := false
	_, err := service.MarkChatAsRead(ctx, domainChat.MarkChatAsReadRequest{ChatJID: "628123456789@s.whatsapp.net", Read: &read})
	if err != pkgError.ErrWaCLI {
		t.Fatalf("expected ErrWaCLI, got %v", err)
	}
}

type lastMessageRepoStub struct {
	chatUsecaseRepoStub
	byChat  map[string][]*domainChatStorage.Message
	devices []string
	err     error
}

func (r *lastMessageRepoStub) GetNewestMessageAnchor(ctx context.Context, deviceID string, keys ...string) (*domainChatStorage.Message, error) {
	r.devices = append(r.devices, deviceID)
	if r.err != nil {
		return nil, r.err
	}
	var newest *domainChatStorage.Message
	for _, key := range keys {
		for _, m := range r.byChat[key] {
			if newest == nil || m.Timestamp.After(newest.Timestamp) {
				newest = m
			}
		}
	}
	return newest, nil
}

func TestLastMessageKey(t *testing.T) {
	deviceID := "628999999999@s.whatsapp.net"
	sentAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	chat := types.NewJID("628123456789", types.DefaultUserServer)

	t.Run("outgoing message keeps device scope", func(t *testing.T) {
		repo := &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			chat.String(): {

				{ID: "MSG1", IsFromMe: true, Sender: deviceID, Timestamp: sentAt},
			},
		}}
		ts, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, chat, chat.String())
		require.NoError(t, err)
		require.NotNil(t, key)
		assert.Equal(t, "MSG1", key.GetID())
		assert.True(t, key.GetFromMe())
		assert.Equal(t, chat.String(), key.GetRemoteJID())
		assert.Nil(t, key.Participant)
		assert.True(t, ts.Equal(sentAt))
		require.NotEmpty(t, repo.devices)
		assert.Equal(t, deviceID, repo.devices[0])
	})

	t.Run("group status only sets the time", func(t *testing.T) {
		group := types.NewJID("120363025982934543", types.GroupServer)
		repo := &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			group.String(): {{ID: "STATUS", Sender: "628111111111", Timestamp: sentAt, ContextMetadata: `{"is_group_status":true}`}},
		}}
		ts, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, group, group.String())
		require.NoError(t, err)
		assert.Nil(t, key, "the status is not part of the conversation")
		assert.True(t, ts.Equal(sentAt))
	})

	t.Run("group message carries the participant", func(t *testing.T) {
		group := types.NewJID("120363025982934543", types.GroupServer)
		repo := &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			group.String(): {{ID: "MSG3", Sender: "628111111111", Timestamp: sentAt}},
		}}
		_, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, group, group.String())
		require.NoError(t, err)
		require.NotNil(t, key)
		assert.Equal(t, "628111111111@s.whatsapp.net", key.GetParticipant())
		assert.False(t, key.GetFromMe())
	})

	for _, tc := range []struct{ name, chat, sender, want string }{
		{"broadcast publisher", "status@broadcast", "123:4@lid", "123@lid"},
		{"device-qualified group member", "123@g.us", "6281:4@s.whatsapp.net", "6281@s.whatsapp.net"},
		{"legacy group as sender", "123@g.us", "123@g.us", ""},
		{"missing participant", "123@g.us", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jid, err := types.ParseJID(tc.chat)
			require.NoError(t, err)
			repo := &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{tc.chat: {{ID: "MSG", Sender: tc.sender, Timestamp: sentAt}}}}
			ts, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, jid, tc.chat)
			require.NoError(t, err)
			assert.True(t, ts.Equal(sentAt))
			if tc.want == "" {
				require.Nil(t, key)
			} else {
				require.NotNil(t, key)
				assert.Equal(t, tc.want, key.GetParticipant())
			}
		})
	}
	t.Run("newest message across keys", func(t *testing.T) {
		repo := &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			chat.String(): {{ID: "OLDER", Timestamp: sentAt}},
			"123@lid":     {{ID: "NEWER", Timestamp: sentAt.Add(time.Minute)}},
		}}
		ts, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, chat, chat.String(), "123@lid")
		require.NoError(t, err)
		require.NotNil(t, key)
		assert.Equal(t, "NEWER", key.GetID())
		assert.Equal(t, chat.String(), key.GetRemoteJID())
		assert.True(t, ts.Equal(sentAt.Add(time.Minute)))
	})

	t.Run("no stored message", func(t *testing.T) {
		ts, key, err := serviceChat{chatStorageRepo: &lastMessageRepoStub{}}.lastMessageKey(context.Background(), deviceID, chat, chat.String())
		require.NoError(t, err)
		assert.Nil(t, key)
		assert.True(t, ts.IsZero())
	})

	t.Run("lookup error", func(t *testing.T) {
		repo := &lastMessageRepoStub{err: errors.New("database is locked")}
		_, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), deviceID, chat, chat.String())
		require.EqualError(t, err, "database is locked")
		assert.Nil(t, key)
	})

	t.Run("no device", func(t *testing.T) {
		repo := &lastMessageRepoStub{}
		_, key, err := serviceChat{chatStorageRepo: repo}.lastMessageKey(context.Background(), "", chat, chat.String())
		require.NoError(t, err)
		assert.Nil(t, key)
		assert.Empty(t, repo.devices)
	})
}

// lidStoreStub answers LID lookups from a fixed mapping or fails with err.
type lidStoreStub struct {
	store.LIDStore
	lid   types.JID
	phone types.JID
	err   error
}

func (s lidStoreStub) GetLIDForPN(context.Context, types.JID) (types.JID, error) {
	return s.lid, s.err
}

func (s lidStoreStub) GetPNForLID(context.Context, types.JID) (types.JID, error) {
	return s.phone, s.err
}

func TestSendMarkChatAsRead(t *testing.T) {
	deviceID := "628999999999@s.whatsapp.net"
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(deviceID, nil, nil))
	sentAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	chat := types.NewJID("628123456789", types.DefaultUserServer)
	lid := types.NewJID("123456789", types.HiddenUserServer)

	// An older message is stored under the phone JID and a newer one under
	// the same contact's LID.
	newRepo := func() *lastMessageRepoStub {
		return &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			chat.String(): {{ID: "OLDER", Timestamp: sentAt}},
			lid.String():  {{ID: "NEWER", Timestamp: sentAt.Add(time.Minute)}},
		}}
	}
	rangeEnd := func(t *testing.T, patch appstate.PatchInfo) string {
		t.Helper()
		require.Len(t, patch.Mutations, 1)
		messages := patch.Mutations[0].Value.GetMarkChatAsReadAction().GetMessageRange().GetMessages()
		require.Len(t, messages, 1)
		return messages[0].GetKey().GetID()
	}

	t.Run("LID lookup error sends nothing", func(t *testing.T) {
		var sent []appstate.PatchInfo
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			sent = append(sent, patch)
			return nil
		}
		repo := newRepo()
		err := serviceChat{chatStorageRepo: repo}.sendMarkChatAsRead(ctx, lidStoreStub{err: errors.New("database is locked")}, send, chat.String(), chat, true)
		require.Error(t, err)
		assert.ErrorContains(t, err, "database is locked")
		assert.Empty(t, sent)
		assert.Empty(t, repo.devices)
	})

	t.Run("no LID mapping uses the phone JID", func(t *testing.T) {
		var sent []appstate.PatchInfo
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			sent = append(sent, patch)
			return nil
		}
		err := serviceChat{chatStorageRepo: newRepo()}.sendMarkChatAsRead(ctx, lidStoreStub{}, send, chat.String(), chat, true)
		require.NoError(t, err)
		require.Len(t, sent, 1)
		assert.Equal(t, "OLDER", rangeEnd(t, sent[0]))
	})

	t.Run("mapped LID picks the newest message", func(t *testing.T) {
		var sent []appstate.PatchInfo
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			sent = append(sent, patch)
			return nil
		}
		err := serviceChat{chatStorageRepo: newRepo()}.sendMarkChatAsRead(ctx, lidStoreStub{lid: lid}, send, chat.String(), chat, false)
		require.NoError(t, err)
		require.Len(t, sent, 1)
		assert.Equal(t, "NEWER", rangeEnd(t, sent[0]))
		assert.False(t, sent[0].Mutations[0].Value.GetMarkChatAsReadAction().GetRead())
	})

	// For a LID request whose phone number did not resolve, the newer message
	// sits under the phone JID.
	newLIDRepo := func() *lastMessageRepoStub {
		return &lastMessageRepoStub{byChat: map[string][]*domainChatStorage.Message{
			lid.String():  {{ID: "OLDER", Timestamp: sentAt}},
			chat.String(): {{ID: "NEWER", Timestamp: sentAt.Add(time.Minute)}},
		}}
	}

	t.Run("reverse lookup error on a LID request sends nothing", func(t *testing.T) {
		var sent []appstate.PatchInfo
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			sent = append(sent, patch)
			return nil
		}
		repo := newLIDRepo()
		err := serviceChat{chatStorageRepo: repo}.sendMarkChatAsRead(ctx, lidStoreStub{err: errors.New("database is locked")}, send, lid.String(), lid, true)
		require.ErrorContains(t, err, "database is locked")
		assert.Empty(t, sent)
		assert.Empty(t, repo.devices)
	})

	t.Run("LID request reads the mapped phone JID", func(t *testing.T) {
		var sent []appstate.PatchInfo
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			sent = append(sent, patch)
			return nil
		}
		err := serviceChat{chatStorageRepo: newLIDRepo()}.sendMarkChatAsRead(ctx, lidStoreStub{phone: chat}, send, lid.String(), lid, true)
		require.NoError(t, err)
		require.Len(t, sent, 1)
		assert.Equal(t, "NEWER", rangeEnd(t, sent[0]))
	})

	t.Run("device-qualified LID uses the account chat and its stored aliases", func(t *testing.T) {
		adLID := lid
		adLID.Device = 4
		adPhone := chat
		adPhone.Device = 4
		send := func(_ context.Context, patch appstate.PatchInfo) error {
			require.Equal(t, chat.String(), patch.Mutations[0].Index[1])
			assert.Equal(t, "NEWER", rangeEnd(t, patch))
			return nil
		}
		err := serviceChat{chatStorageRepo: newRepo()}.sendMarkChatAsRead(ctx, lidStoreStub{}, send, adLID.String(), adPhone, true)
		require.NoError(t, err)
	})
	t.Run("send error is returned", func(t *testing.T) {
		send := func(context.Context, appstate.PatchInfo) error { return errors.New("not connected") }
		err := serviceChat{chatStorageRepo: newRepo()}.sendMarkChatAsRead(ctx, lidStoreStub{}, send, chat.String(), chat, true)
		require.EqualError(t, err, "not connected")
	})
}

func TestCounterpartJID(t *testing.T) {
	ctx := context.Background()
	phone := types.NewJID("628123456789", types.DefaultUserServer)
	lid := types.NewJID("123456789", types.HiddenUserServer)
	boom := lidStoreStub{err: errors.New("boom")}

	got, err := counterpartJID(ctx, lidStoreStub{lid: lid}, phone)
	require.NoError(t, err)
	assert.Equal(t, lid, got)

	got, err = counterpartJID(ctx, lidStoreStub{phone: phone}, lid)
	require.NoError(t, err)
	assert.Equal(t, phone, got)

	got, err = counterpartJID(ctx, lidStoreStub{}, phone)
	require.NoError(t, err)
	assert.True(t, got.IsEmpty())

	got, err = counterpartJID(ctx, lidStoreStub{}, lid)
	require.NoError(t, err)
	assert.True(t, got.IsEmpty())

	got, err = counterpartJID(ctx, boom, types.NewJID("120363025982934543", types.GroupServer))
	require.NoError(t, err, "group chats are not looked up")
	assert.True(t, got.IsEmpty())

	got, err = counterpartJID(ctx, nil, phone)
	require.NoError(t, err)
	assert.True(t, got.IsEmpty())

	_, err = counterpartJID(ctx, boom, phone)
	require.ErrorContains(t, err, "boom")

	_, err = counterpartJID(ctx, boom, lid)
	require.ErrorContains(t, err, "boom")
}

func TestDeleteChatWaitsForWhatsAppAndUsesBothAliases(t *testing.T) {
	repo := newScopeFixture(t).repo
	chat, lid := scopeMember, types.NewJID("451", types.HiddenUserServer)
	at := time.Now().UTC().Truncate(time.Second)
	for i, jid := range []types.JID{chat, lid} {
		require.NoError(t, repo.StoreMessage(&domainChatStorage.Message{ID: jid.User, Content: "hello", DeviceID: scopeDeviceA, ChatJID: jid.String(), Sender: chat.String(), Timestamp: at.Add(time.Duration(i) * time.Second)}))
	}
	service := serviceChat{chatStorageRepo: repo}
	ctx := scopeContext(scopeDeviceA)
	rejected := errors.New("patch rejected")
	result := rejected
	send := func(_ context.Context, patch appstate.PatchInfo) error {
		m := patch.Mutations[0]
		require.Equal(t, []string{appstate.IndexDeleteChat, chat.String(), "0"}, m.Index)
		messages := m.Value.GetDeleteChatAction().GetMessageRange().GetMessages()
		require.Len(t, messages, 1)
		require.Equal(t, lid.User, messages[0].GetKey().GetID())
		return result
	}
	require.ErrorIs(t, service.sendDeleteChat(ctx, lidStoreStub{lid: lid}, send, chat), rejected)
	latest, err := repo.GetNewestMessageAnchor(ctx, scopeDeviceA, chat.String(), lid.String())
	require.NoError(t, err)
	require.NotNil(t, latest)
	result = nil
	require.NoError(t, service.sendDeleteChat(ctx, lidStoreStub{lid: lid}, send, chat))
	latest, err = repo.GetNewestMessageAnchor(ctx, scopeDeviceA, chat.String(), lid.String())
	require.NoError(t, err)
	require.Nil(t, latest)
}

func TestMuteChatValidatesBeforeClient(t *testing.T) {
	service := NewChatService(nil)
	ctx := whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance("628999999999@s.whatsapp.net", nil, nil))
	req := domainChat.MuteChatRequest{ChatJID: "628123456789@s.whatsapp.net", Muted: new(true)}
	_, err := service.MuteChat(ctx, req)
	require.ErrorIs(t, err, pkgError.ErrWaCLI)

	req.DurationSeconds = 60
	_, err = service.MuteChat(ctx, req)
	require.ErrorAs(t, err, new(pkgError.ValidationError))
}

func TestBuildMuteChatPatch(t *testing.T) {
	device := types.JID{User: "12345", Device: 7, Server: types.DefaultUserServer}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	deadline := now.Add(8 * time.Hour)
	for _, tc := range []struct {
		name      string
		muted     bool
		duration  time.Duration
		endMillis *int64
		until     *time.Time
	}{
		{"timed mute", true, 8 * time.Hour, new(deadline.UnixMilli()), &deadline},
		{"always", true, 0, new(int64(-1)), nil},
		{"unmute ignores duration", false, 8 * time.Hour, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch, until := buildMuteChatPatch(device, tc.muted, tc.duration, now)
			require.Equal(t, appstate.WAPatchRegularHigh, patch.Type)
			require.Len(t, patch.Mutations, 1)
			mutation := patch.Mutations[0]
			require.Equal(t, []string{appstate.IndexMute, "12345@s.whatsapp.net"}, mutation.Index)
			action := mutation.Value.GetMuteAction()
			require.Equal(t, new(tc.muted), action.Muted)
			require.Equal(t, tc.endMillis, action.MuteEndTimestamp)
			require.Equal(t, tc.until, until)
		})
	}
}
