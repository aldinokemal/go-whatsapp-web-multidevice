package chatstorage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
)

func TestChatwootQueueRemovesOnlyCommittedRESTMedia(t *testing.T) {
	original := config.PathStorages
	config.PathStorages = t.TempDir()
	t.Cleanup(func() { config.PathStorages = original })
	private := filepath.Join(config.PathStorages, "chatwoot")
	require.NoError(t, os.Mkdir(private, 0700))
	repo := newTestSQLiteRepository(t)
	now := time.Now()
	attachment := func(dir, id string) string {
		t.Helper()
		path := filepath.Join(dir, "1720000000-17871ffd-674b-476f-8843-faa87eb29f31-"+id+".txt")
		require.NoError(t, os.WriteFile(path, []byte("fixture"), 0600))
		return path
	}
	enqueue := func(device, id, slot string, paths ...string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"rest_send_slot": slot,
			"payload":        map[string]any{"interactive_media": paths},
		})
		require.NoError(t, err)
		require.NoError(t, repo.EnqueueChatwootForwardEvent(&domainChatStorage.ChatwootForwardEvent{
			DeviceID: device, EventName: "message", WhatsAppMessageID: id, PayloadJSON: string(body), NextAttemptAt: now,
		}))
	}

	delivered := attachment(private, "delivered")
	enqueue("a", "delivered", "slot-a", delivered)
	lease := now.Add(time.Minute)
	job, err := repo.ClaimNextChatwootForwardEvent(now, lease)
	require.NoError(t, err)
	require.NotNil(t, job)
	newLease := lease.Add(time.Minute)
	reclaimed, err := repo.ClaimNextChatwootForwardEvent(lease, newLease)
	require.NoError(t, err)
	require.NotNil(t, reclaimed)
	require.Equal(t, job.ID, reclaimed.ID)
	require.Error(t, repo.MarkChatwootForwardEventDone(job.ID, lease))
	require.FileExists(t, delivered)
	require.NoError(t, repo.MarkChatwootForwardEventDone(job.ID, newLease))
	require.NoFileExists(t, delivered)

	a, b := attachment(private, "a"), attachment(private, "b")
	public := attachment(t.TempDir(), "webhook")
	phone := attachment(private, "phone")
	enqueue("a", "queued-a", "slot-a", a, public)
	enqueue("b", "queued-b", "slot-b", b)
	enqueue("a", "phone", "", phone)
	require.NoError(t, repo.EnqueueChatwootForwardEvent(&domainChatStorage.ChatwootForwardEvent{
		DeviceID: "b", EventName: "message", WhatsAppMessageID: "malformed", PayloadJSON: "{invalid",
	}))
	// Abort after the purge has deleted the queue rows and before commit.
	_, err = repo.db.Exec("CREATE TRIGGER stop_purge BEFORE DELETE ON chats BEGIN SELECT RAISE(ABORT, 'rollback fixture'); END")
	require.NoError(t, err)
	require.NoError(t, repo.StoreChat(&domainChatStorage.Chat{DeviceID: "a", JID: "chat", LastMessageTime: now}))
	require.Error(t, repo.DeleteDeviceData("a"))
	require.FileExists(t, a)
	_, err = repo.db.Exec("DROP TRIGGER stop_purge")
	require.NoError(t, err)
	require.NoError(t, repo.DeleteDeviceData("a"))
	require.NoFileExists(t, a)
	require.FileExists(t, b)
	require.NoError(t, repo.TruncateAllChats())
	require.NoFileExists(t, b)
	require.FileExists(t, public)
	require.FileExists(t, phone)
}
