package whatsapp_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	storage "github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/chatstorage"
	wa "github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestLIDChatReconciliationAfterHistoryImport(t *testing.T) {
	t.Run("loaded clients", func(t *testing.T) { testLIDHistoryImport(t, false) })
	t.Run("restored registry", func(t *testing.T) { testLIDHistoryImport(t, true) })
}

func testLIDHistoryImport(t *testing.T, restore bool) {
	db, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "chat.db"))
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	repo := storage.NewStorageRepository(db)
	require.NoError(t, repo.InitializeSchema())
	manager := wa.NewDeviceManager(nil, nil, repo)
	lid := types.NewJID("410000000001", types.HiddenUserServer)
	phone := types.NewJID("15550000001", types.DefaultUserServer)
	a := wa.ImportLIDChatForTest(t, repo, "lid-test-a", types.NewADJID("15550000002", 0, 3), lid)
	b := wa.ImportLIDChatForTest(t, repo, "lid-test-b", types.NewADJID("15550000003", 0, 4), lid)
	manager.AddDevice(a)
	manager.AddDevice(b)
	ctx := wa.ContextWithDevice(context.Background(), a)

	require.NoError(t, repo.CreateMessage(ctx, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: phone, Sender: phone},
			ID:            "live-message", Timestamp: time.Unix(1788249601, 0), PushName: "Peer",
		},
		Message: &waE2E.Message{Conversation: proto.String("live")},
	}))

	messageIDs := func(account string, chat types.JID) []string {
		t.Helper()
		messages, err := repo.GetMessages(&domain.MessageFilter{DeviceID: account, ChatJID: chat.String()})
		require.NoError(t, err)
		var ids []string
		for _, msg := range messages {
			ids = append(ids, msg.ID)
		}
		return ids
	}
	require.Equal(t, []string{"historical-message"}, messageIDs(a.JID(), lid))
	require.Equal(t, []string{"live-message"}, messageIDs(a.JID(), phone))

	// Only A learns the mapping. Neither contact sends another message.
	require.NoError(t, a.GetClient().Store.LIDs.PutLIDMapping(ctx, lid, phone))
	if restore {
		// Both chat partitions are restored, but only account A's WhatsApp
		// session is present. Its mappings must never be applied to slot B.
		manager = wa.NewDeviceManager(a.GetClient().Store.Container.(*sqlstore.Container), nil, repo)
		require.NoError(t, manager.LoadExistingDevices(ctx))
		wa.ReconcileLIDChatsForTest(manager, ctx)
	} else {
		workerCtx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			manager.RunLIDChatReconciliation(workerCtx)
		}()
		t.Cleanup(func() {
			stop()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("reconciliation worker did not stop")
			}
		})
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			messages, err := repo.GetMessages(&domain.MessageFilter{DeviceID: a.JID(), ChatJID: phone.String()})
			require.NoError(c, err)
			require.Len(c, messages, 2)
		}, 2*time.Second, 10*time.Millisecond, "imported and live messages must become visible together")
		stop()
		<-done
		require.Equal(t, []string{"historical-message"}, messageIDs(b.JID(), lid))

		// Delete clears the session JID but retains the container's shared LID map.
		require.NoError(t, b.GetClient().Store.Delete(ctx))
		require.NoError(t, b.GetClient().Store.LIDs.PutLIDMapping(ctx, lid, phone))
		wa.ReconcileLIDChatsForTest(manager, ctx)
	}
	require.Equal(t, []string{"live-message", "historical-message"}, messageIDs(a.JID(), phone))
	require.Empty(t, messageIDs(a.JID(), lid))
	require.Equal(t, []string{"historical-message"}, messageIDs(b.JID(), lid))
	require.Empty(t, messageIDs(b.JID(), phone))
}
