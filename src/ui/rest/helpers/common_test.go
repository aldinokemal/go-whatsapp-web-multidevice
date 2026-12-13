package helpers

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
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
	devices    []string
	failures   map[string]int // attempts that fail before one succeeds
	err        error
	online     map[string]bool
	reconnects map[string]int // forced, dropping the current socket
	attempts   []time.Duration
	start      time.Time
}

func newRetryService(failures map[string]int) *retryService {
	return &retryService{
		devices: []string{"first", "second"}, failures: failures, err: errors.New("lookup web.whatsapp.com: server misbehaving"),
		online: map[string]bool{}, reconnects: map[string]int{}, start: time.Now(),
	}
}

func (s *retryService) FetchDevices(context.Context) ([]domainApp.DevicesResponse, error) {
	var out []domainApp.DevicesResponse
	for _, id := range s.devices {
		out = append(out, domainApp.DevicesResponse{Device: id, JID: id + "@s.whatsapp.net"})
	}
	return out, nil
}

func (s *retryService) connect(id string) error {
	if s.failures[id] > 0 {
		s.failures[id]--
		return s.err
	}
	s.online[id] = true
	return nil
}

func (s *retryService) Reconnect(_ context.Context, id string) error {
	s.reconnects[id]++
	return s.connect(id)
}

func (s *retryService) ConnectIfOffline(_ context.Context, id string) error {
	s.attempts = append(s.attempts, time.Since(s.start))
	return s.connect(id)
}

func TestBootRetriesDevicesThatFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := newRetryService(map[string]int{"first": 3})
		SetAutoConnectAfterBooting(t.Context(), service)
		require.Equal(t, map[string]bool{"first": true, "second": true}, service.online)
		// Only the first attempt may drop a socket.
		require.Equal(t, map[string]int{"first": 1, "second": 1}, service.reconnects)
		require.Len(t, service.attempts, 3)
	})
}

func TestBootRetryDropsDevicesThatCannotConnect(t *testing.T) {
	for _, err := range []error{pkgError.ErrNotLoggedIn, pkgError.ErrDeviceNotFound} {
		synctest.Test(t, func(t *testing.T) {
			service := newRetryService(map[string]int{"first": 1000})
			service.err = err
			SetAutoConnectAfterBooting(t.Context(), service)
			require.Len(t, service.attempts, 1)
		})
	}
}

func TestBootRetryStops(t *testing.T) {
	t.Run("after the retry period", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			service := newRetryService(map[string]int{"first": 1000, "second": 1000})
			SetAutoConnectAfterBooting(t.Context(), service)
			deadline := 2*time.Second + autoConnectRetryFor
			require.Equal(t, deadline, time.Since(service.start))
			require.Less(t, service.attempts[len(service.attempts)-1], deadline)
		})
	})
	t.Run("between devices", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			service := &slowRetryService{newRetryService(map[string]int{"first": 1000, "second": 1000})}
			SetAutoConnectAfterBooting(t.Context(), service)
			require.Len(t, service.attempts, 1)
		})
	})
	t.Run("at shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			service := newRetryService(map[string]int{"first": 1000})
			SetAutoConnectAfterBooting(ctx, service)
			require.Equal(t, 15*time.Second, time.Since(service.start))
			require.Len(t, service.attempts, 1)
		})
	})
}

// slowRetryService spends the whole retry period on one device.
type slowRetryService struct{ *retryService }

func (s *slowRetryService) ConnectIfOffline(ctx context.Context, id string) error {
	err := s.retryService.ConnectIfOffline(ctx, id)
	<-ctx.Done()
	return err
}
