package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

func TestAppRequiresConfirmedSession(t *testing.T) {
	ctx := t.Context()
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	svc := NewAppService(manager, nil)
	jid := types.NewADJID("12025550101", 0, 8)
	// An invalid scheme makes attempts to reconnect fail before any network I/O.
	disconnected := func(device *store.Device) *whatsmeow.Client {
		client := whatsmeow.NewClient(device, nil)
		client.MessengerConfig = &whatsmeow.MessengerConfig{WebsocketURL: "invalid://fixture"}
		return client
	}
	client := disconnected(&store.Device{})
	slot := whatsapp.NewDeviceInstance("sales", client, nil)
	require.NoError(t, manager.AddDevice(slot))

	// A status poll can overlap the first write of the provisional pairing ID.
	done := make(chan struct{})
	go func() {
		client.Store.ID = &jid
		client.Store.Platform = "smba"
		client.Store.BusinessName = "Test Shop"
		close(done)
	}()
	status, err := svc.Status(ctx, slot.ID())
	<-done
	require.NoError(t, err)
	require.False(t, status.IsConnected)
	require.False(t, status.IsLoggedIn)
	require.False(t, status.IsBusiness)
	require.Empty(t, status.JID)
	require.Empty(t, convertInstance(slot).SenderRef)
	require.ErrorIs(t, svc.Reconnect(ctx, slot.ID()), pkgError.ErrNotLoggedIn)
	_, err = svc.Login(ctx, slot.ID())
	require.Error(t, err) // No store container for a replacement QR client.
	require.Nil(t, slot.GetClient(), "login must replace the unconfirmed client")

	// A persisted, disconnected session must still be recognized and retained.
	saved := disconnected(&store.Device{ID: &jid})
	slot.SetClient(saved)
	require.NotEmpty(t, convertInstance(slot).SenderRef)
	require.ErrorIs(t, svc.Reconnect(ctx, slot.ID()), socket.ErrDialFailed)
	_, err = svc.Login(ctx, slot.ID())
	require.ErrorIs(t, err, pkgError.ErrSessionSaved)
	require.Same(t, saved, slot.GetClient())
}

func TestLifecycleRejectsReusedSlot(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	old := whatsapp.NewDeviceInstance("sales", nil, nil)
	require.NoError(t, manager.AddDevice(old))
	ctx := whatsapp.ContextWithDevice(t.Context(), old)
	service := NewAppService(manager, nil)
	devices := NewDeviceService(manager, service, nil)
	_, err := service.Status(ctx, old.ID())
	require.NoError(t, err)

	// Purge and recreate after authorization but before the handler runs.
	socket := old.WatchSockets()
	require.NoError(t, manager.PurgeDevice(t.Context(), old.ID()))
	select {
	case <-socket:
	default:
		t.Fatal("purge returned before invalidating existing sockets")
	}
	next := whatsapp.NewDeviceInstance(old.ID(), nil, nil)
	next.SetPasskeyConfirmation("replacement", false)
	require.NoError(t, manager.AddDevice(next))

	_, err = devices.GetDevice(ctx, old.ID())
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	_, err = service.Status(ctx, old.ID())
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	_, err = service.PasskeyChallenge(ctx, old.ID())
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	assertion := &types.WebAuthnResponse{
		ID: "fixture", RawID: []byte{1}, Type: "public-key",
		Response: types.WebAuthnResponseData{ClientDataJSON: []byte("{}"), AuthenticatorData: []byte{1}, Signature: []byte{1}},
	}
	require.ErrorIs(t, service.PasskeyResponse(ctx, old.ID(), assertion), pkgError.ErrDeviceNotFound)
	require.ErrorIs(t, service.PasskeyConfirm(ctx, old.ID()), pkgError.ErrDeviceNotFound)
	_, err = service.Login(ctx, old.ID())
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	_, err = service.LoginWithCode(ctx, old.ID(), "12025550101")
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	require.ErrorIs(t, service.Reconnect(ctx, old.ID()), pkgError.ErrDeviceNotFound)
	require.ErrorIs(t, service.Logout(ctx, old.ID()), pkgError.ErrDeviceNotFound)
	// EnsureClient must also recheck after login waited for the purge lock.
	_, err = manager.EnsureClient(ctx, old.ID())
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	current, err := service.PasskeyChallenge(t.Context(), next.ID())
	require.NoError(t, err)
	require.Equal(t, "replacement", current.Code)
}

func TestLockLogin_SerializesPerDevice(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	manager.AddDevice(whatsapp.NewDeviceInstance("dev1", nil, nil))
	manager.AddDevice(whatsapp.NewDeviceInstance("dev2", nil, nil))
	svc := &serviceApp{deviceManager: manager}
	_, err := svc.Login(t.Context(), "missing")
	require.ErrorIs(t, err, pkgError.ErrDeviceNotFound)
	unlock, err := svc.lockLogin(context.Background(), "dev1")
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}

	// Another device is independent.
	unlockOther, err := svc.lockLogin(context.Background(), "dev2")
	if err != nil {
		t.Fatalf("other device lock: %v", err)
	}
	unlockOther()

	// A second login on the same device waits and gives up with its context.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := svc.lockLogin(ctx, "dev1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded while locked, got %v", err)
	}

	unlock()

	// A cancelled request is rejected even when the lock is free, and leaves it free.
	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	for range 100 {
		if _, err := svc.lockLogin(cancelled, "dev1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled for a cancelled request, got %v", err)
		}
	}

	unlockAgain, err := svc.lockLogin(context.Background(), "dev1")
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlockAgain()
}

func TestLoginWithCodeKeepsThePhoneNumberOutOfTheLogs(t *testing.T) {
	var logs bytes.Buffer
	previous := logrus.StandardLogger().Out
	logrus.SetOutput(&logs)
	t.Cleanup(func() { logrus.SetOutput(previous) })

	// A device keyed by its phone JID, asked to pair a malformed number.
	deviceID := "6281234567890@s.whatsapp.net"
	if _, err := (&serviceApp{}).LoginWithCode(context.Background(), deviceID, "6281234567890x"); err == nil {
		t.Fatal("expected a validation error")
	}

	if !strings.Contains(logs.String(), "Invalid phone number for pairing") {
		t.Fatalf("expected the validation log, got %q", logs.String())
	}
	if strings.Contains(logs.String(), "6281234567890") {
		t.Fatalf("the phone number leaked into the logs: %q", logs.String())
	}
}

func TestFetchDevicesStillReturnsEverySessionSlot(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	for i := range 26 {
		manager.AddDevice(whatsapp.NewDeviceInstance(fmt.Sprintf("device-%02d", i), nil, nil))
	}
	service := NewAppService(manager, nil)
	full, err := service.FetchDevices(t.Context())
	require.NoError(t, err)
	require.Len(t, full, 26)
}

func TestDeviceSessionEventsExcludeSiblingDevices(t *testing.T) {
	manager := whatsapp.NewDeviceManager(nil, nil, nil)
	manager.AddDevice(whatsapp.NewDeviceInstance("slot-a", nil, nil))
	manager.AddDevice(whatsapp.NewDeviceInstance("slot-b", nil, nil))
	var events []string
	notify := func(code, message, deviceID string) { events = append(events, code+" "+deviceID) }
	app := NewAppService(manager, notify)
	devices := NewDeviceService(manager, app, notify)

	require.NoError(t, devices.LogoutDevice(t.Context(), "slot-a"))
	require.NoError(t, app.Logout(t.Context(), "slot-b"))
	require.Equal(t, []string{"DEVICE_LOGGED_OUT slot-a", "DEVICE_LOGGED_OUT slot-b"}, events)
	for _, slot := range []string{"slot-a", "slot-b"} {
		_, err := devices.GetStatus(t.Context(), slot)
		require.NoError(t, err, "logout must keep the slot")
	}
	require.ErrorIs(t, devices.ReconnectDevice(t.Context(), "unknown"), pkgError.ErrDeviceNotFound)
}

func TestLoginQRReturnsTheFirstCodeAndReportsEveryState(t *testing.T) {
	events := make(chan whatsmeow.QRChannelItem, 8)
	first := make(chan whatsmeow.QRChannelItem, 1)
	var reported []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		drainLoginQR(t.Context(), events, first, func(item whatsmeow.QRChannelItem) {
			reported = append(reported, item.Event+" "+item.Code)
		})
	}()
	events <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventPasskeyRequest}
	qr := whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "first", Timeout: time.Minute}
	events <- qr
	events <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventCode, Code: "second", Timeout: 20 * time.Second}
	events <- whatsmeow.QRChannelItem{Event: whatsmeow.QRChannelEventPasskeyResponse}
	events <- whatsmeow.QRChannelScannedWithoutMultidevice
	events <- whatsmeow.QRChannelTimeout
	events <- whatsmeow.QRChannelSuccess
	close(events)
	require.Equal(t, qr, <-first)
	_, ok := <-first
	require.False(t, ok)
	<-done
	require.Equal(t, []string{"code first", "code second", "err-scanned-without-multidevice ", "timeout "}, reported)
}
