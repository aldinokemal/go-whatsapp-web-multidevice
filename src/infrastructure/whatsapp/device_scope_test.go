package whatsapp

import (
	"context"
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

type scopeRepo struct {
	domainChatStorage.IChatStorageRepository
	rows          []*domainChatStorage.Message
	pausedAccount string
}

func (r *scopeRepo) PauseBlastsByAccount(account, _ string) error {
	r.pausedAccount = account
	return nil
}

func (r *scopeRepo) GetMessageByIDAndDevice(deviceID, id string) (*domainChatStorage.Message, error) {
	for _, row := range r.rows {
		if row.ID == id && row.DeviceID == deviceID {
			return row, nil
		}
	}
	return nil, nil
}

func (r *scopeRepo) DeleteMessageByDevice(deviceID, id, chatJID string) error {
	kept := r.rows[:0]
	for _, row := range r.rows {
		if row.ID != id || row.ChatJID != chatJID || row.DeviceID != deviceID {
			kept = append(kept, row)
		}
	}
	r.rows = kept
	return nil
}

func newScopeRepo(t *testing.T) *scopeRepo {
	t.Helper()
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })
	const group = "120363000000000042@g.us"
	return &scopeRepo{rows: []*domainChatStorage.Message{
		{ID: "msg-1", ChatJID: group, DeviceID: "device-a@s.whatsapp.net", IsFromMe: true},
		{ID: "msg-1", ChatJID: group, DeviceID: "device-b@s.whatsapp.net"},
	}}
}

// "Delete for me" on one account must remove that account's stored copy only.
func TestDeleteForMeRemovesOnlyTheReceivingDevicesCopy(t *testing.T) {
	repo := newScopeRepo(t)

	removed := deleteStoredMessageForMe(repo, "device-b@s.whatsapp.net", "msg-1")

	if removed == nil || removed.DeviceID != "device-b@s.whatsapp.net" {
		t.Fatalf("removed = %+v, want device B's copy", removed)
	}
	if len(repo.rows) != 1 || repo.rows[0].DeviceID != "device-a@s.whatsapp.net" {
		t.Fatalf("remaining rows = %+v, want only device A's copy", repo.rows)
	}
}

func TestDeleteForMeWithoutADeviceDeletesNothing(t *testing.T) {
	repo := newScopeRepo(t)

	if removed := deleteStoredMessageForMe(repo, "", "msg-1"); removed != nil {
		t.Fatalf("removed = %+v, want nil", removed)
	}
	if len(repo.rows) != 2 {
		t.Fatalf("remaining rows = %d, want 2", len(repo.rows))
	}
}

// The per-device wrapper must not hand out another device's row.
func TestDeviceChatStorageUsesAccountForEmptyDevice(t *testing.T) {
	repo := newScopeRepo(t)

	message, err := newDeviceChatStorage("device-b@s.whatsapp.net", repo).GetMessageByIDAndDevice("", "msg-1")
	if err != nil {
		t.Fatalf("GetMessageByIDAndDevice: %v", err)
	}
	if message == nil || message.DeviceID != "device-b@s.whatsapp.net" {
		t.Fatalf("message = %+v, want device B's copy", message)
	}

	message, err = newDeviceChatStorage("device-c@s.whatsapp.net", repo).GetMessageByIDAndDevice("", "msg-1")
	if err != nil {
		t.Fatalf("GetMessageByIDAndDevice: %v", err)
	}
	if message != nil {
		t.Fatalf("message = %+v, want nil for a device with no copy", message)
	}
}

type historyNameRepoSpy struct {
	domainChatStorage.IChatStorageRepository
	scopedDeviceIDs []string
}

func (r *historyNameRepoSpy) GetChatByDevice(deviceID, _ string) (*domainChatStorage.Chat, error) {
	r.scopedDeviceIDs = append(r.scopedDeviceIDs, deviceID)
	return nil, nil
}

// History sync names a chat from this device's own stored chat, never from
// another device's row for the same JID.
func TestHistorySyncChatNameLookupIsDeviceScoped(t *testing.T) {
	originalLog := log
	log = waLog.Noop
	t.Cleanup(func() { log = originalLog })

	repo := &historyNameRepoSpy{}
	ctx := ContextWithDevice(context.Background(), NewDeviceInstance("device-b@s.whatsapp.net", nil, nil))
	syncType := waHistorySync.HistorySync_RECENT
	data := &waHistorySync.HistorySync{
		SyncType: &syncType,
		Conversations: []*waHistorySync.Conversation{
			{ID: proto.String("628123456789@s.whatsapp.net")},
		},
	}

	if err := processConversationMessages(ctx, data, repo, nil); err != nil {
		t.Fatalf("process conversation messages: %v", err)
	}

	if len(repo.scopedDeviceIDs) != 1 || repo.scopedDeviceIDs[0] != "device-b@s.whatsapp.net" {
		t.Fatalf("scoped lookups = %v, want one for device B", repo.scopedDeviceIDs)
	}
}

// GetDeviceProxyURL reports no device proxy, as for an unregistered slot.
func (*scopeRepo) GetDeviceProxyURL(string) (string, error) { return "", nil }
