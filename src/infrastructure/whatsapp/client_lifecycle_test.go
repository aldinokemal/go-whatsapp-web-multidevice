package whatsapp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestDisconnectAllDrainsHandlersAndPreservesSessions(t *testing.T) {
	container := newTestSQLStore(t)
	dm := NewDeviceManager(container, nil, nil)
	ad := types.NewADJID("15550000001", types.WhatsAppDomain, 28)
	active := whatsmeow.NewClient(newTestStoreDevice(container, ad, ""), nil)
	slot := NewDeviceInstance("active", active, nil)
	transient := whatsmeow.NewClient(container.NewDevice(), nil)
	dm.AddDevice(slot)
	dm.AddDevice(NewDeviceInstance("unpaired", nil, nil))
	dm.EnsureDefault(NewDeviceInstance("", transient, nil))

	started := make(chan struct{})
	release, cancel := context.WithCancel(t.Context())
	defer cancel()
	active.AddEventHandler(func(any) {
		close(started)
		<-release.Done()
	})
	go active.DangerousInternals().DispatchEvent(struct{}{})
	<-started

	done := make(chan struct{})
	go func() {
		dm.DisconnectAll()
		close(done)
	}()
	require.Eventually(t, func() bool {
		return active.DangerousInternals().IsExpectedDisconnect() &&
			transient.DangerousInternals().IsExpectedDisconnect()
	}, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("shutdown returned while an event handler was still running")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not drain")
	}
	require.NotNil(t, active.Store.ID)
	require.Same(t, active, ClientFromContext(ContextWithDevice(t.Context(), slot)))
	require.Nil(t, ClientFromContext(t.Context()))
}
