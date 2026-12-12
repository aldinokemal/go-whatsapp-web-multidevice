package helpers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/stretchr/testify/require"
)

type bootService struct {
	domainApp.IAppUsecase
	connected []string
	cancel    context.CancelFunc
}

func (s *bootService) FetchDevices(context.Context) ([]domainApp.DevicesResponse, error) {
	return []domainApp.DevicesResponse{
		{Device: "unpaired"},
		{Device: "first", JID: "123@s.whatsapp.net"},
		{Device: "second", JID: "456@s.whatsapp.net"},
	}, nil
}

func (s *bootService) Reconnect(_ context.Context, id string) error {
	s.connected = append(s.connected, id)
	s.cancel()
	return nil
}

func TestBootOnlyReconnectsPairedSessionsUntilShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		service := &bootService{cancel: cancel}
		SetAutoConnectAfterBooting(ctx, service)
		require.Equal(t, []string{"first"}, service.connected)
	})
}

type retryService struct {
	domainApp.IAppUsecase
	mu         sync.Mutex
	devices    []string
	failures   map[string]int // reconnect attempts that fail before one succeeds
	connected  map[string]bool
	reconnects map[string]int
}

func newRetryService(devices ...string) *retryService {
	return &retryService{devices: devices, failures: map[string]int{}, connected: map[string]bool{}, reconnects: map[string]int{}}
}

func (s *retryService) FetchDevices(context.Context) ([]domainApp.DevicesResponse, error) {
	var out []domainApp.DevicesResponse
	for _, id := range s.devices {
		out = append(out, domainApp.DevicesResponse{Device: id, JID: id + "@s.whatsapp.net"})
	}
	return out, nil
}

func (s *retryService) Reconnect(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconnects[id]++
	if s.failures[id] > 0 {
		s.failures[id]--
		s.connected[id] = false
		return errors.New("lookup web.whatsapp.com: server misbehaving")
	}
	s.connected[id] = true
	return nil
}

func (s *retryService) Status(_ context.Context, id string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connected[id], s.connected[id], nil
}

func TestBootRetriesDevicesThatFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := newRetryService("first", "second")
		service.failures["first"] = 3
		SetAutoConnectAfterBooting(t.Context(), service)
		require.Equal(t, map[string]bool{"first": true, "second": true}, service.connected)
		require.Equal(t, map[string]int{"first": 4, "second": 1}, service.reconnects)
	})
}

func TestBootRetryLeavesDevicesThatCameUpOnTheirOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := newRetryService("first")
		service.failures["first"] = 1
		go func() {
			time.Sleep(5 * time.Second)
			service.mu.Lock()
			defer service.mu.Unlock()
			service.connected["first"] = true
		}()
		SetAutoConnectAfterBooting(t.Context(), service)
		require.Equal(t, 1, service.reconnects["first"])
	})
}

func TestBootRetryStops(t *testing.T) {
	t.Run("after the retry period", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			service := newRetryService("first")
			service.failures["first"] = 1000
			start := time.Now()
			SetAutoConnectAfterBooting(t.Context(), service)
			require.False(t, service.connected["first"])
			require.GreaterOrEqual(t, time.Since(start), autoConnectRetryFor)
			require.Less(t, time.Since(start), autoConnectRetryFor+6*time.Minute)
		})
	})
	t.Run("at shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			service := newRetryService("first")
			service.failures["first"] = 1000
			SetAutoConnectAfterBooting(ctx, service)
			require.Equal(t, 2, service.reconnects["first"])
		})
	})
}
