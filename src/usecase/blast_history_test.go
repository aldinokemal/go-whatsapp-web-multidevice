package usecase

import (
	"context"
	"testing"

	db "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestBlastPostAckRemoteUnlink(t *testing.T) {
	s, ctx, req := blastFixture(t, nil, 1)
	slot, _ := whatsapp.DeviceFromContext(ctx)
	account := slot.JID()
	peer := types.NewJID("15550000001", types.DefaultUserServer)
	device := &store.Device{
		ID: slot.GetClient().Store.ID, Container: &store.NoopStore{},
		Contacts: &chatContactStoreStub{contacts: map[types.JID]types.ContactInfo{
			peer: {Found: true, FullName: "Saved name"},
		}},
	}
	slot.SetClient(&whatsmeow.Client{Store: device})
	repo := s.repo.(db.IChatStorageRepository)
	ready := make(chan struct{})
	base := NewSendService(&gatedRESTMirrorStore{IChatStorageRepository: repo, ready: ready})
	base.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return peer, nil }
	base.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: s.now()}, nil
	}
	s.base = base
	s.online = func(*whatsmeow.Client) bool { return true }
	job, err := s.Create(ctx, req)
	require.NoError(t, err)
	s.runDue(t.Context())
	s.writes.Wait()

	// The worker has recorded the ACK. Remote logout bypasses the slot's
	// drain and replaces Contacts while the history writer is running.
	close(ready)
	err = device.Delete(ctx)
	base.Wait()
	require.NoError(t, err)
	result, err := s.Get(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, 1, result.Sent)
	chat, err := repo.GetChatByDevice(account, peer.String())
	require.NoError(t, err)
	require.NotNil(t, chat)
	require.Equal(t, "Saved name", chat.Name)
}
