package helpers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	domainApp "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/app"
	"github.com/sirupsen/logrus"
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

type fetchBootService struct {
	domainApp.IAppUsecase
	devices []domainApp.DevicesResponse
	err     error
}

func (s *fetchBootService) FetchDevices(context.Context) ([]domainApp.DevicesResponse, error) {
	return s.devices, s.err
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	previousOutput := logrus.StandardLogger().Out
	previousFormatter := logrus.StandardLogger().Formatter
	previousLevel := logrus.GetLevel()
	var output bytes.Buffer
	logrus.SetOutput(&output)
	logrus.SetFormatter(&logrus.JSONFormatter{})
	logrus.SetLevel(logrus.InfoLevel)
	t.Cleanup(func() {
		logrus.SetOutput(previousOutput)
		logrus.SetFormatter(previousFormatter)
		logrus.SetLevel(previousLevel)
	})
	return &output
}

func decodeLogEntry(t *testing.T, output *bytes.Buffer) map[string]any {
	t.Helper()
	var entry map[string]any
	require.NoError(t, json.Unmarshal(output.Bytes(), &entry))
	return entry
}

func TestAutoConnectWithEmptyDeviceRegistryLogsAtInfo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := captureLog(t)
		SetAutoConnectAfterBooting(t.Context(), &fetchBootService{})
		entry := decodeLogEntry(t, output)
		require.Equal(t, "info", entry["level"])
	})
}

func TestAutoConnectFetchDevicesErrorLogsWarningWithError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := captureLog(t)
		service := &fetchBootService{err: errors.New("registry unavailable")}
		SetAutoConnectAfterBooting(t.Context(), service)
		entry := decodeLogEntry(t, output)
		require.Equal(t, "warning", entry["level"])
		require.Contains(t, entry["msg"], "registry unavailable")
	})
}
