package whatsapp_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestChatStorageFollowsPairedAccount(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "chats.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	repo := chatstorage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	store, err := sqlstore.New(ctx, sqlite.DriverName, sqlite.FormatChatStorageURI("file:"+filepath.Join(t.TempDir(), "session.db"), true, true), nil)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	manager := whatsapp.NewDeviceManager(store, nil, repo)
	const slot = "sales"
	const peer = "15550100003@s.whatsapp.net"
	instance, err := manager.CreateDevice(ctx, slot)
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
		if i == 0 {
			whatsapp.HandleDeviceEventForTest(ctx, instance, &events.Connected{})
		} else {
			_, err = manager.EnsureClient(ctx, slot)
			require.NoError(t, err)
		}

		account := ad.ToNonAD().String()
		require.NoError(t, repo.StoreSentMessageWithContext(whatsapp.ContextWithDevice(ctx, instance), "outbound", account, peer, number, time.Now(), nil))
		scoped := instance.GetChatStorage()
		outbound, err := scoped.GetMessageByID("outbound")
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
		chat, err = instance.GetChatStorage().GetChat(peer)
		require.NoError(t, err)
		require.Equal(t, placeholder, chat, "logged-out slot must no longer see the paired account")
		chat, err = scoped.GetChat(peer)
		require.NoError(t, err)
		require.NotNil(t, chat)
		require.Equal(t, account, chat.DeviceID, "an in-flight operation must keep its original partition")
	}
}
