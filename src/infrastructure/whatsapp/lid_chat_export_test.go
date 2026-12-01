package whatsapp

import (
	"context"
	"testing"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Import a real history batch through the device wrapper and upstream LID store.
func ImportLIDChatForTest(t *testing.T, repo domain.IChatStorageRepository, alias string, account, lid types.JID) *DeviceInstance {
	t.Helper()
	quietLog(t)
	client := newPollCryptoClient(t, alias, account)
	scoped := newDeviceChatStorage(alias, repo)
	instance := NewDeviceInstance(alias, client, scoped)
	ctx := ContextWithDevice(context.Background(), instance)
	data := historySyncWithContextMessage(waHistorySync.HistorySync_RECENT, lid.String(), &waE2E.Message{Conversation: proto.String("from history")})
	require.NoError(t, processHistorySync(ctx, data, scoped, client))
	return instance
}

var ReconcileLIDChatsForTest = (*DeviceManager).reconcileLIDChats
