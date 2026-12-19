package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domain "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
)

// The gate's own rules are tested through sendAndStore in the usecase
// package. These tests cover what only this package can see.

func setSendPacing(t *testing.T, enabled bool, daily []int) {
	t.Helper()
	wasEnabled, oldDaily, oldNewChats := config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits
	t.Cleanup(func() {
		config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = wasEnabled, oldDaily, oldNewChats
	})
	config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = enabled, daily, nil
}

func pacingTestClient() (*whatsmeow.Client, types.JID) {
	account := types.NewJID("628111000111", types.DefaultUserServer)
	return &whatsmeow.Client{Store: &store.Device{ID: &account}}, account
}

func TestSendPacingDisabledTouchesNothing(t *testing.T) {
	setSendPacing(t, false, []int{1})
	pacing := NewSendPacing(time.Now)
	hold, err := pacing.Reserve(t.Context(), nil, nil, types.JID{})
	require.NoError(t, err)
	require.Nil(t, hold)
	require.Empty(t, pacing.accounts)
	// A send that was never paced settles like any other.
	hold.Finish(whatsmeow.SendResponse{}, nil)
	require.NoError(t, hold.Store(func() error { return nil }))
}

func TestSendPacingAgeFollowsPairedNumber(t *testing.T) {
	setSendPacing(t, true, []int{2, 10})
	config.SendPacingNewChatLimits = []int{1, 5}
	ctx, repo := t.Context(), eventTestStore(t)
	created := time.Now().UTC().Add(-10 * utcDay)
	first := types.NewADJID("12025550101", 0, 1)
	require.NoError(t, repo.SaveDeviceRecord(&domain.DeviceRecord{
		DeviceID: "sales", CreatedAt: created, JID: first.ToNonAD().String(), ADJID: first.String(),
	}))
	reload := func() (*DeviceManager, *DeviceInstance) {
		records, err := repo.ListDeviceRecords()
		require.NoError(t, err)
		manager := NewDeviceManager(nil, nil, repo)
		manager.loadFromRegistry(records)
		slot, ok := manager.GetDevice("sales")
		require.True(t, ok)
		require.True(t, slot.CreatedAt().Equal(created))
		return manager, slot
	}
	pair := func(slot *DeviceInstance, jid types.JID) *whatsmeow.Client {
		client := &whatsmeow.Client{Store: &store.Device{}}
		slot.SetClient(client)
		client.Store.ID = &jid
		slot.snapshotForEvent(client, &events.PairSuccess{ID: jid})
		require.NotNil(t, persistDeviceSession(slot, client))
		return client
	}

	manager, slot := reload()
	slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &first}})
	require.True(t, slot.PairedSender().pairedAt.Equal(created))
	require.NoError(t, manager.resetDeviceKeepSlot(slot, slot.GetClient()))
	manager, slot = reload()
	same := pair(slot, types.NewADJID(first.User, 0, 2))
	require.True(t, slot.PairedSender().pairedAt.Equal(created), "same number after logout and restart")
	require.NoError(t, manager.resetDeviceKeepSlot(slot, same))
	second := types.NewADJID("12025550104", 0, 3)
	before := time.Now()
	client := pair(slot, second)
	paired := slot.PairedSender().pairedAt
	require.False(t, paired.Before(before))
	require.True(t, slot.eventDevice(client).pairedAt.Equal(paired))
	manager, slot = reload()
	manager.applyStoreJID(slot, second)
	slot.SetClient(&whatsmeow.Client{Store: &store.Device{ID: &second}})
	sender := slot.PairedSender()
	require.True(t, sender.pairedAt.Equal(paired), "restart preserves the confirmed pairing")

	gate := NewSendPacing(func() time.Time { return paired })
	reserve := func(phone string) error {
		_, err := gate.Reserve(ctx, repo, sender, types.NewJID(phone, types.DefaultUserServer))
		return err
	}
	var limited pkgError.SendPacingError
	require.NoError(t, reserve("12025550102"))
	require.ErrorAs(t, reserve("12025550103"), &limited)
	require.Contains(t, limited.Reason, "new conversations")
	require.NoError(t, reserve("12025550102"))
	require.ErrorAs(t, reserve("12025550102"), &limited)
	require.Contains(t, limited.Reason, "2 sends")
}

func TestSendPacingHoldEndsOnceTheRowIsStored(t *testing.T) {
	setSendPacing(t, true, []int{5})
	client, _ := pacingTestClient()
	hold, err := NewSendPacing(time.Now).Reserve(t.Context(), eventTestStore(t),
		NewDeviceInstance("", client, nil), types.NewJID("628222000222", types.DefaultUserServer))
	require.NoError(t, err)
	save := func(err error) error { return hold.Store(func() error { return err }) }
	require.Error(t, save(fmt.Errorf("%w: disk full", ErrStoreSentMessage)))
	require.Equal(t, 1, hold.account.sends, "a send without a row keeps its hold")
	// The row is saved before the chat is refreshed, so it already counts.
	require.Error(t, save(errors.New("chat refresh failed")))
	require.Zero(t, hold.account.sends)
	// A second attempt must not hand the same send over twice.
	require.NoError(t, save(nil))
	require.Zero(t, hold.account.sends)
}

// A hold ends on any store result but ErrStoreSentMessage, so a store that
// never wrote the row has to say so.
func TestStoreSentMessageReportsARowItNeverWrote(t *testing.T) {
	_, account := pacingTestClient()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := StoreSentMessage(ctx, eventTestStore(t), "late", account.String(), "628222000222@s.whatsapp.net", "hello", time.Now(), nil)
	require.ErrorIs(t, err, ErrStoreSentMessage)
	require.ErrorIs(t, err, context.Canceled)
}

func TestAutoReplyUsesTheSendAllowance(t *testing.T) {
	setSendPacing(t, true, []int{1})
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	// The refused reply is logged. Only the running app sets the logger.
	shared, logger := Pacing, log
	Pacing, log = NewSendPacing(func() time.Time { return now }), waLog.Noop
	t.Cleanup(func() { Pacing, log = shared, logger })

	repo := eventTestStore(t)
	client, account := pacingTestClient()
	ctx := ContextWithDevice(t.Context(), NewDeviceInstance("auto-reply", client, repo))
	contact := types.NewJID("628222000222", types.DefaultUserServer)
	sent := 0
	send := func(context.Context, *waE2E.Message) (whatsmeow.SendResponse, error) {
		sent++
		return whatsmeow.SendResponse{ID: fmt.Sprintf("auto-reply-%d", sent), Timestamp: now}, nil
	}
	for range 2 {
		sendAutoReply(ctx, repo, account.String(), contact, "Back on Monday", send)
	}
	require.Equal(t, 1, sent, "the second reply is over the allowance of one")
	stored, err := repo.CountSentSince(ctx, account.String(), now.Truncate(utcDay))
	require.NoError(t, err)
	require.Equal(t, 1, stored)
}
