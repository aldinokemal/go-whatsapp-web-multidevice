package whatsapp_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainDevice "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/device"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func pairingStorage(t *testing.T) (*whatsapp.DeviceManager, domain.IChatStorageRepository) {
	t.Helper()
	ctx := t.Context()
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "chats.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	store, err := sqlstore.New(ctx, sqlite.DriverName, sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "session.db"), true, true), nil)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	return whatsapp.NewDeviceManager(store, nil, repo), repo
}

func TestDeviceChatStorageReusesFiltersAcrossSlots(t *testing.T) {
	manager, repo := pairingStorage(t)
	const peer = "15550100003@s.whatsapp.net"
	chats := &domain.ChatFilter{}
	calls := &domain.CallRecordFilter{}
	for _, id := range []string{"sales", "service"} {
		slot, err := manager.CreateDevice(t.Context(), domainDevice.AddRequest{DeviceID: id})
		require.NoError(t, err)
		store := slot.GetChatStorage()
		require.NoError(t, store.StoreChat(&domain.Chat{JID: peer, Name: id}))
		require.NoError(t, repo.StoreMessage(&domain.Message{ID: "call:1", ChatJID: peer, DeviceID: id, MediaType: "call", Timestamp: time.Now()}))

		count, err := store.GetFilteredChatCount(chats)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
		rows, err := store.GetChats(chats)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, id, rows[0].DeviceID)
		logs, _, err := store.GetCallRecords(calls)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		require.Equal(t, id, logs[0].DeviceID)
	}
	require.Empty(t, chats.DeviceID)
	require.Empty(t, calls.DeviceID)
}

func TestChatStorageFollowsPairedAccount(t *testing.T) {
	ctx := t.Context()
	manager, repo := pairingStorage(t)
	const slot = "sales"
	const peer = "15550100003@s.whatsapp.net"
	instance, err := manager.CreateDevice(ctx, domainDevice.AddRequest{DeviceID: slot})
	require.NoError(t, err)

	require.NoError(t, instance.GetChatStorage().StoreChat(&domain.Chat{JID: peer, Name: "Unpaired"}))
	placeholder, err := repo.GetChatByDevice(slot, peer)
	require.NoError(t, err)
	require.NotNil(t, placeholder)

	for i, number := range []string{"15550100001", "15550100002"} {
		instance, err = manager.EnsureClient(ctx, slot)
		require.NoError(t, err)
		ad := types.NewADJID(number, types.WhatsAppDomain, 11)
		client := instance.GetClient()
		require.Nil(t, client.Store.ID)
		client.Store.ID = &ad
		whatsapp.HandleDeviceEventForTest(ctx, instance, &events.Connected{})
		if i > 0 {
			_, err = manager.EnsureClient(ctx, slot)
			require.NoError(t, err)
		}

		account := ad.ToNonAD().String()
		require.NoError(t, whatsapp.StoreSentMessage(whatsapp.ContextWithDevice(ctx, instance), repo, "outbound", account, peer, number, time.Now(), nil))
		scoped := instance.GetChatStorage()
		outbound, err := scoped.GetMessageByIDAndDevice("", "outbound")
		require.NoError(t, err)
		require.NotNil(t, outbound, "paired slot must see the outgoing message")
		require.Equal(t, number, outbound.Content)
		require.Equal(t, account, outbound.DeviceID)

		require.NoError(t, scoped.StoreChat(&domain.Chat{JID: peer, Name: number}))
		chat, err := repo.GetChatByDevice(account, peer)
		require.NoError(t, err)
		require.NotNil(t, chat)
		require.Equal(t, number, chat.Name)

		instance.TriggerLoggedOut()
		chat, err = instance.GetChatStorage().GetChatByDevice("", peer)
		require.NoError(t, err)
		require.Equal(t, placeholder, chat, "logged-out slot must no longer see the paired account")
		chat, err = scoped.GetChatByDevice("", peer)
		require.NoError(t, err)
		require.NotNil(t, chat)
		require.Equal(t, account, chat.DeviceID, "an in-flight operation must keep its original partition")
	}
}

func TestFirstMessageAfterPairingUsesAccountPartition(t *testing.T) {
	whatsapp.QuietEventLogForTest(t)
	manager, repo := pairingStorage(t)
	_, err := manager.CreateDevice(t.Context(), domainDevice.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	slot, err := manager.EnsureClient(t.Context(), "sales")
	require.NoError(t, err)
	account := types.NewADJID("15550100001", types.WhatsAppDomain, 11)
	slot.GetClient().Store.ID = &account
	// Broadcast messages bypass outbound webhooks.
	event := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: types.StatusBroadcastJID, Sender: account.ToNonAD()},
			ID:            "first", Timestamp: time.Now(),
		},
		Message: &waE2E.Message{Conversation: proto.String("first message")},
	}
	whatsapp.HandleDeviceEventForTest(t.Context(), slot, event)
	message, err := repo.GetMessageByIDAndDevice(account.ToNonAD().String(), "first")
	require.NoError(t, err)
	require.NotNil(t, message)
}

func TestPendingStorageWritesKeepTheirPairedAccount(t *testing.T) {
	manager, repo := pairingStorage(t)
	_, err := manager.CreateDevice(t.Context(), domainDevice.AddRequest{DeviceID: "sales"})
	require.NoError(t, err)
	slot, err := manager.EnsureClient(t.Context(), "sales")
	require.NoError(t, err)
	first := types.NewADJID("15550100001", types.WhatsAppDomain, 11)
	slot.GetClient().Store.ID = &first
	whatsapp.HandleDeviceEventForTest(t.Context(), slot, &events.Connected{})
	pending := slot.GetChatStorage()
	ctx := whatsapp.ContextWithDevice(t.Context(), slot)

	slot.TriggerLoggedOut()
	slot, err = manager.EnsureClient(t.Context(), "sales")
	require.NoError(t, err)
	second := types.NewADJID("15550100002", types.WhatsAppDomain, 12)
	slot.GetClient().Store.ID = &second
	whatsapp.HandleDeviceEventForTest(t.Context(), slot, &events.Connected{})

	peer := types.NewJID("15550100003", types.DefaultUserServer)
	require.NoError(t, whatsapp.StoreSentMessage(ctx, pending, "sent", first.ToNonAD().String(), peer.String(), "sent", time.Now(), nil))
	require.NoError(t, whatsapp.StoreMessageEvent(ctx, pending, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: peer, Sender: peer},
			ID:            "received", Timestamp: time.Now(),
		},
		Message: &waE2E.Message{Conversation: proto.String("received")},
	}))
	for _, id := range []string{"sent", "received"} {
		original, err := repo.GetMessageByIDAndDevice(first.ToNonAD().String(), id)
		require.NoError(t, err)
		require.NotNil(t, original, id)
		other, err := repo.GetMessageByIDAndDevice(second.ToNonAD().String(), id)
		require.NoError(t, err)
		require.Nil(t, other, id)
	}
}
