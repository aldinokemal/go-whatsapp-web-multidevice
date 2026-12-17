package usecase

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestPurgeLastCompanionWaitsForLoggedOutBlastWriter(t *testing.T) {
	s, _, req := blastFixture(t, nil, 1)
	repo := s.repo.(chatstorage.IChatStorageRepository)
	s.manager = whatsapp.NewDeviceManager(nil, nil, repo)
	add := func(id string, device uint8) *whatsapp.DeviceInstance {
		jid := types.NewADJID("12025550101", 0, device)
		slot := whatsapp.NewDeviceInstance(id, whatsmeow.NewClient(&store.Device{ID: &jid}, nil), repo)
		s.manager.AddDevice(slot)
		return slot
	}
	first, last := add("sales", 7), add("support", 8)
	account := first.JID()
	require.Equal(t, account, last.JID())
	ctx := whatsapp.ContextWithDevice(t.Context(), first)
	ready := make(chan struct{})
	sender := NewSendService(&gatedRESTMirrorStore{IChatStorageRepository: repo, ready: ready})
	release := sync.OnceFunc(func() { close(ready) })
	t.Cleanup(sender.Wait)
	t.Cleanup(release)
	sender.validateRecipient = func(_ *whatsmeow.Client, phone string) (types.JID, error) { return utils.ParseJID(phone) }
	var sentID string
	sender.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sentID = extra[0].ID
		return whatsmeow.SendResponse{ID: sentID, Timestamp: s.now()}, nil
	}
	s.base = sender
	s.online = func(*whatsmeow.Client) bool { return true }
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(ctx)
	s.writes.Wait()
	result, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Sent)

	first.TriggerLoggedOut()
	require.Empty(t, first.JID())
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, s.manager.PurgeDevice(wait, last.ID()), context.DeadlineExceeded)
	require.NotNil(t, last.GetClient(), "the timeout must not unlink the remaining companion")

	release()
	sender.Wait()
	message, err := repo.GetMessageByIDAndDevice(account, sentID)
	require.NoError(t, err)
	require.NotNil(t, message)
	require.NoError(t, s.manager.PurgeDevice(ctx, last.ID()))
	message, err = repo.GetMessageByIDAndDevice(account, sentID)
	require.NoError(t, err)
	require.Nil(t, message)
}
