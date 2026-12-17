package helpers

import (
	"context"
	"testing"
	"testing/synctest"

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
