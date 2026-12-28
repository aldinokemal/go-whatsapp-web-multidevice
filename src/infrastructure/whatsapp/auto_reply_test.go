package whatsapp

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type autoReplyPurgeStore struct {
	domain.IChatStorageRepository
	beforePurge func()
}

func (r autoReplyPurgeStore) PurgeDeviceData(id string, partitions ...string) error {
	r.beforePurge()
	return r.IChatStorageRepository.PurgeDeviceData(id, partitions...)
}

func TestAutoReplyDrainsBeforePurge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := eventTestStore(t)
		slot := companionInstance("sales", "12025550101", 7)
		manager := NewDeviceManager(nil, nil, autoReplyPurgeStore{repo, func() {
			row, err := repo.GetMessageByIDAndDevice(slot.JID(), "reply")
			if err != nil || row == nil {
				t.Errorf("missing acknowledged reply before purge: %v", err)
			}
		}})
		require.NoError(t, manager.AddDevice(slot))
		event := slot.PairedSender()
		ctx, cancel := context.WithCancel(ContextWithDevice(t.Context(), event))
		defer cancel()
		peer := types.NewJID("12025550102", types.DefaultUserServer)
		done := make(chan error, 1)
		stale := func(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error) {
			t.Error("a queued reply must not start during or after purge")
			return whatsmeow.SendResponse{ID: "stale", Timestamp: time.Now()}, nil
		}
		sendAutoReply(ctx, repo, peer, "hello", func(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error) {
			// The ACK arrives just as the task expires and the slot disconnects.
			cancel()
			go func() { done <- manager.PurgeDevice(t.Context(), slot.ID()) }()
			synctest.Wait()
			sendAutoReply(context.WithoutCancel(ctx), repo, peer, "during purge", stale)
			slot.SetClient(nil)
			return whatsmeow.SendResponse{ID: "reply", Timestamp: time.Now()}, nil
		})
		synctest.Wait()
		require.Len(t, done, 1)
		require.NoError(t, <-done)
		sendAutoReply(context.WithoutCancel(ctx), repo, peer, "after purge", stale)
		row, err := repo.GetMessageByIDAndDevice(event.JID(), "reply")
		require.NoError(t, err)
		require.Nil(t, row, "a late reply must not recreate the purged history")
	})
}
