package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// chatDisplayName keeps the existing table-driven fallback coverage focused on
// the production resolver after the local helper moved to infrastructure.
func chatDisplayName(jid, name string) string {
	ctx := context.Background()
	return whatsapp.NewChatDisplayNameResolver(ctx, nil).Resolve(ctx, jid, name)
}

// chatContactStoreStub serves the synced address book that the chat usecases
// read through the active device's whatsmeow client. Only the two read paths
// used by the resolver carry behaviour; the writes are unused here.
type chatContactStoreStub struct {
	contacts map[types.JID]types.ContactInfo
}

func (s *chatContactStoreStub) GetContact(_ context.Context, user types.JID) (types.ContactInfo, error) {
	return s.contacts[user.ToNonAD()], nil
}

func (s *chatContactStoreStub) GetAllContacts(context.Context) (map[types.JID]types.ContactInfo, error) {
	return s.contacts, nil
}

func (s *chatContactStoreStub) PutPushName(context.Context, types.JID, string) (bool, string, error) {
	return false, "", nil
}

func (s *chatContactStoreStub) PutBusinessName(context.Context, types.JID, string) (bool, string, error) {
	return false, "", nil
}

func (s *chatContactStoreStub) PutContactName(context.Context, types.JID, string, string) error {
	return nil
}

func (s *chatContactStoreStub) PutAllContactNames(context.Context, []store.ContactEntry) error {
	return nil
}

func (s *chatContactStoreStub) PutManyRedactedPhones(context.Context, []store.RedactedPhoneEntry) error {
	return nil
}

// chatDisplayNameContext mirrors how the REST/MCP layers hand the active device
// to the usecases, so these tests exercise the real ClientFromContext path.
func chatDisplayNameContext(accountJID types.JID, contacts map[types.JID]types.ContactInfo) context.Context {
	client := &whatsmeow.Client{Store: &store.Device{
		ID:       &accountJID,
		Contacts: &chatContactStoreStub{contacts: contacts},
	}}
	return whatsapp.ContextWithDevice(context.Background(), whatsapp.NewDeviceInstance(accountJID.String(), client, nil))
}

// Both number placeholders and stored push names yield to the saved contact name.
func TestListChatsResolvesSyncedContactNames(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	alice := types.NewJID("628123456789", types.DefaultUserServer)
	bob := types.NewJID("628111111111", types.DefaultUserServer)
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)

	repo := &chatUsecaseRepoStub{chats: []*domainChatStorage.Chat{
		{DeviceID: accountJID.String(), JID: alice.String(), Name: alice.User, LastMessageTime: now, CreatedAt: now, UpdatedAt: now},
		{DeviceID: accountJID.String(), JID: bob.String(), Name: "Support Queue", LastMessageTime: now, CreatedAt: now, UpdatedAt: now},
	}}
	ctx := chatDisplayNameContext(accountJID, map[types.JID]types.ContactInfo{
		alice: {Found: true, FullName: "Saved Alice"},
		bob:   {Found: true, FullName: "Saved Bob"},
	})

	response, err := NewChatService(repo).ListChats(ctx, domainChat.ListChatsRequest{})
	if err != nil {
		t.Fatalf("list chats: %v", err)
	}
	if len(response.Data) != 2 {
		t.Fatalf("expected two chats, got %d", len(response.Data))
	}
	if response.Data[0].Name != "Saved Alice" {
		t.Fatalf("placeholder chat name = %q, want synced contact name", response.Data[0].Name)
	}
	if response.Data[1].Name != "Saved Bob" {
		t.Fatalf("chat with stored push name = %q, want saved name", response.Data[1].Name)
	}
}

// TestGetChatMessagesResolvesSyncedContactNameForEmptyChat covers the
// not-yet-persisted chat response, where chat_info has no stored name at all.
func TestGetChatMessagesResolvesSyncedContactNameForEmptyChat(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	alice := types.NewJID("628123456789", types.DefaultUserServer)

	ctx := chatDisplayNameContext(accountJID, map[types.JID]types.ContactInfo{
		alice: {Found: true, FullName: "Saved Alice"},
	})

	response, err := NewChatService(&chatUsecaseRepoStub{}).GetChatMessages(ctx, domainChat.GetChatMessagesRequest{
		ChatJID: alice.String(),
	})
	if err != nil {
		t.Fatalf("get chat messages: %v", err)
	}
	if len(response.Data) != 0 {
		t.Fatalf("expected empty message list, got %d", len(response.Data))
	}
	if response.ChatInfo.Name != "Saved Alice" {
		t.Fatalf("empty chat_info name = %q, want synced contact name", response.ChatInfo.Name)
	}
}

// TestGetChatMessagesResolvesSyncedContactNameForLoadedChat covers the stored
// chat response, where chat_info carries a phone-number placeholder.
func TestGetChatMessagesResolvesSyncedContactNameForLoadedChat(t *testing.T) {
	accountJID := types.NewJID("628999999999", types.DefaultUserServer)
	alice := types.NewJID("628123456789", types.DefaultUserServer)
	now := time.Date(2026, time.May, 16, 8, 0, 0, 0, time.UTC)

	repo := &chatUsecaseRepoStub{
		chat: &domainChatStorage.Chat{
			DeviceID:        accountJID.String(),
			JID:             alice.String(),
			Name:            alice.User,
			LastMessageTime: now,
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		messages: []*domainChatStorage.Message{
			{
				ID:        "msg-1",
				ChatJID:   alice.String(),
				DeviceID:  accountJID.String(),
				Sender:    alice.String(),
				Content:   "hi",
				Timestamp: now,
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	}
	ctx := chatDisplayNameContext(accountJID, map[types.JID]types.ContactInfo{
		alice: {Found: true, FullName: "Saved Alice"},
	})

	response, err := NewChatService(repo).GetChatMessages(ctx, domainChat.GetChatMessagesRequest{
		ChatJID: alice.String(),
	})
	if err != nil {
		t.Fatalf("get chat messages: %v", err)
	}
	if len(response.Data) != 1 {
		t.Fatalf("expected one message, got %d", len(response.Data))
	}
	if response.ChatInfo.Name != "Saved Alice" {
		t.Fatalf("loaded chat_info name = %q, want synced contact name", response.ChatInfo.Name)
	}
}

func TestSavedContactNamesForLiveAndExistingChats(t *testing.T) {
	repo := newScopeFixture(t).repo
	service := NewChatService(repo)
	account, _ := types.ParseJID(scopeDeviceA)
	jane := types.NewJID("15551230001", types.DefaultUserServer)
	john := types.NewJID("15551230002", types.DefaultUserServer)
	contacts := map[types.JID]types.ContactInfo{jane: {Found: true, FullName: "Jane Doe", PushName: "janed"}}
	ctx := chatDisplayNameContext(account, contacts)
	now := time.Now()
	receive := func(peer types.JID, push string, at time.Time) {
		t.Helper()
		require.NoError(t, whatsapp.StoreMessageEvent(ctx, repo, &events.Message{
			Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: peer, Sender: peer}, ID: peer.User, PushName: push, Timestamp: at},
			Message: &waE2E.Message{Conversation: proto.String("hello")},
		}))
	}
	receive(jane, "janed", now)
	row, err := repo.GetChatByDevice(scopeDeviceA, jane.String())
	require.NoError(t, err)
	require.NotNil(t, row)
	require.Equal(t, "Jane Doe", row.Name)

	receive(john, "johnny", now.Add(-time.Hour))
	contacts[john] = types.ContactInfo{Found: true, FullName: "John Doe", PushName: "johnny"}
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: scopeDeviceB, JID: john.String(), Name: "Other Doe", LastMessageTime: now}))
	result, err := service.ListChats(ctx, domainChat.ListChatsRequest{Search: "doE", Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Equal(t, 2, result.Pagination.Total)
	require.Len(t, result.Data, 1)
	require.Equal(t, "John Doe", result.Data[0].Name)
	require.Equal(t, john.String(), result.Data[0].JID)
	result, err = service.ListChats(ctx, domainChat.ListChatsRequest{Search: "johnny"})
	require.NoError(t, err)
	require.Zero(t, result.Pagination.Total)
}

type chatSearchLIDs struct {
	callLogsLIDs
	batches    int
	pointReads int
	batchErr   error
}

func (m *chatSearchLIDs) GetLIDForPN(ctx context.Context, pn types.JID) (types.JID, error) {
	m.pointReads++
	return m.callLogsLIDs.GetLIDForPN(ctx, pn)
}

func (m *chatSearchLIDs) GetPNForLID(ctx context.Context, lid types.JID) (types.JID, error) {
	m.pointReads++
	return m.callLogsLIDs.GetPNForLID(ctx, lid)
}

func (m *chatSearchLIDs) GetManyLIDsForPNs(ctx context.Context, pns []types.JID) (map[types.JID]types.JID, error) {
	m.batches++
	if m.batchErr != nil {
		return nil, m.batchErr
	}
	pairs := make(map[types.JID]types.JID)
	for _, pn := range pns {
		if lid, _ := m.callLogsLIDs.GetLIDForPN(ctx, pn); !lid.IsEmpty() {
			pairs[pn] = lid
		}
	}
	return pairs, nil
}

func TestChatSearchUsesSavedLIDContactForBothStoredJIDs(t *testing.T) {
	repo := newScopeFixture(t).repo
	service := NewChatService(repo)
	account, _ := types.ParseJID(scopeDeviceA)
	lid := types.NewJID("111", types.HiddenUserServer)
	phone := types.NewJID("628123", types.DefaultUserServer)
	contacts := map[types.JID]types.ContactInfo{lid: {FullName: "Jane Doe"}, phone: {PushName: "janed"}}
	ctx := chatDisplayNameContext(account, contacts)
	mapping := &chatSearchLIDs{}
	whatsapp.ClientFromContext(ctx).Store.LIDs = mapping
	for _, jid := range []types.JID{lid, phone} {
		require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: scopeDeviceA, JID: jid.String(), Name: "janed"}))
	}
	check := func(search string) {
		t.Helper()
		mapping.pointReads = 0
		result, err := service.ListChats(ctx, domainChat.ListChatsRequest{Search: search})
		require.NoError(t, err)
		require.Equal(t, 2, result.Pagination.Total)
		require.Len(t, result.Data, 2)
		for _, chat := range result.Data {
			require.Equal(t, "Jane Doe", chat.Name)
		}
		if search != "" && mapping.batchErr == nil {
			require.Zero(t, mapping.pointReads)
		}
	}
	check("")
	check("Doe")
	delete(contacts, phone)
	check("Doe")
	require.Equal(t, 2, mapping.batches)
	mapping.batchErr = errors.New("batch mapping unavailable")
	check("Doe")
	require.Positive(t, mapping.pointReads)
}
