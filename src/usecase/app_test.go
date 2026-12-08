package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func TestLockLogin_SerializesPerDevice(t *testing.T) {
	svc := &serviceApp{}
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
	service := NewAppService(nil, manager)
	full, err := service.FetchDevices(t.Context())
	require.NoError(t, err)
	require.Len(t, full, 26)

	page, err := service.ListSessionDevices(t.Context(), pagination.Request{Offset: 25})
	require.NoError(t, err)
	require.Equal(t, pagination.Metadata{Limit: 25, Offset: 25, Total: 26}, page.Pagination)
	require.Equal(t, full[25:], page.Data)
}
