package whatsapp

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type failingDialer struct{ dials int }

func (f *failingDialer) RoundTrip(*http.Request) (*http.Response, error) {
	f.dials++
	return nil, errors.New("network is down")
}

func TestReconnectWatchdog(t *testing.T) {
	tests := []struct {
		name   string
		paired bool
		setup  func(t *testing.T, inst *DeviceInstance)
		dials  int
	}{
		{name: "retries a failed connection on every pass", paired: true, dials: 2},
		{name: "skips an unpaired slot"},
		{name: "skips an intentional disconnect", paired: true, setup: func(_ *testing.T, inst *DeviceInstance) {
			inst.GetClient().Disconnect()
		}},
		{name: "skips a session taken over by another process", paired: true, setup: func(t *testing.T, inst *DeviceInstance) {
			eventTestBroadcast(t)
			handleStreamReplaced(t.Context(), inst)
		}},
		{name: "skips a slot busy with a login", paired: true, setup: func(t *testing.T, inst *DeviceInstance) {
			unlock, ok := inst.TryLockLogin()
			require.True(t, ok)
			t.Cleanup(unlock)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			container := newTestSQLStore(t)
			device := container.NewDevice()
			if tt.paired {
				device = newTestStoreDevice(container, types.NewADJID("12025550101", 0, 7), "sales")
			}
			dialer := &failingDialer{}
			client := whatsmeow.NewClient(device, nil)
			client.SetWebsocketHTTPClient(&http.Client{Transport: dialer})
			client.SetPreLoginHTTPClient(&http.Client{Transport: dialer})
			inst := NewDeviceInstance("sales", client, nil)
			manager := NewDeviceManager(nil, nil, nil)
			require.NoError(t, manager.AddDevice(inst))
			if tt.setup != nil {
				tt.setup(t, inst)
			}

			manager.reconnectDropped(t.Context())
			manager.reconnectDropped(t.Context())

			require.Equal(t, tt.dials, dialer.dials)
		})
	}
}

type hangingDialer struct{ started chan struct{} }

func (h hangingDialer) RoundTrip(r *http.Request) (*http.Response, error) {
	close(h.started)
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestReconnectWatchdogStopsDialingOnShutdown(t *testing.T) {
	device := newTestStoreDevice(newTestSQLStore(t), types.NewADJID("12025550101", 0, 7), "sales")
	dialer := hangingDialer{started: make(chan struct{})}
	client := whatsmeow.NewClient(device, nil)
	client.SetWebsocketHTTPClient(&http.Client{Transport: dialer})
	manager := NewDeviceManager(nil, nil, nil)
	require.NoError(t, manager.AddDevice(NewDeviceInstance("sales", client, nil)))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		manager.reconnectDropped(ctx)
	}()
	<-dialer.started
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not interrupt the dial")
	}
}
