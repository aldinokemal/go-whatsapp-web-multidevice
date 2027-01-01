package whatsapp

import (
	"context"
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
}

func TestSendPacingAdmissionHonorsDeadline(t *testing.T) {
	setSendPacing(t, true, []int{1})
	client, jid := pacingTestClient()
	slot, repo := NewDeviceInstance("sales", client, nil), eventTestStore(t)
	gate := NewSendPacing(time.Now)
	account := gate.account(jid.String())
	account.gate <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := gate.Reserve(ctx, repo, slot, types.JID{})
		done <- err
	}()
	defer func() { <-account.gate }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Zero(t, account.pending)
	case <-time.After(2 * time.Second):
		t.Fatal("canceled send is still waiting for the account")
	}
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
	require.NoError(t, manager.resetDeviceKeepSlot(slot, slot.GetClient(), false))
	manager, slot = reload()
	same := pair(slot, types.NewADJID(first.User, 0, 2))
	require.True(t, slot.PairedSender().pairedAt.Equal(created), "same number after logout and restart")
	require.NoError(t, manager.resetDeviceKeepSlot(slot, same, false))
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

func TestSendPacingCountsACKBeforeStorage(t *testing.T) {
	setSendPacing(t, true, []int{1})
	client, _ := pacingTestClient()
	pacing, repo := NewSendPacing(time.Now), eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	hold, err := pacing.Reserve(t.Context(), repo, slot, types.JID{})
	require.NoError(t, err)
	hold.Finish(whatsmeow.SendResponse{ID: "acked"}, nil)
	_, err = pacing.Reserve(t.Context(), repo, slot, types.JID{})
	require.ErrorContains(t, err, "daily allowance")
}

func TestSendPacingMinuteHoldsAcrossMidnight(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 1
	now := time.Now().UTC().Truncate(utcDay).Add(-time.Second)
	gate := NewSendPacing(func() time.Time { return now })
	client, _ := pacingTestClient()
	repo := eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	reserve := func() (*PacingHold, error) {
		return gate.Reserve(t.Context(), repo, slot, types.JID{})
	}
	hold, err := reserve()
	require.NoError(t, err)
	now = now.Add(time.Second)
	_, err = reserve()
	var limited pkgError.SendPacingError
	require.ErrorAs(t, err, &limited)
	require.Equal(t, time.Second, limited.RetryAfter)
	hold.Finish(whatsmeow.SendResponse{}, whatsmeow.ErrNotLoggedIn)
	hold, err = reserve()
	require.NoError(t, err)
	hold.Finish(whatsmeow.SendResponse{ID: "refused", Chat: types.NewJID("123", types.GroupServer)}, whatsmeow.ErrNoPermissionInGroup)
	hold, err = reserve()
	require.NoError(t, err, "whatsmeow refuses this send before dispatch")
	hold.Finish(whatsmeow.SendResponse{ID: "uncertain", Chat: types.NewJID("123", types.DefaultUserServer)}, whatsmeow.ErrMessageTimedOut)
	// A retry that would actually reach WhatsApp still needs a minute slot.
	_, err = gate.Reserve(ContextWithSendMessageID(t.Context(), "uncertain"), repo, slot, types.JID{})
	require.ErrorAs(t, err, &limited)
	require.Equal(t, time.Minute, limited.RetryAfter)
}

// whatsmeow sends one message at a time, so a reservation can wait before it leaves.
func TestSendPacingMinuteStartsAtTheOutcome(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 1
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	gate := NewSendPacing(func() time.Time { return now })
	client, _ := pacingTestClient()
	repo := eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	requireWait := func(want time.Duration) {
		t.Helper()
		_, err := gate.Reserve(t.Context(), repo, slot, types.JID{})
		var limited pkgError.SendPacingError
		require.ErrorAs(t, err, &limited)
		require.Equal(t, want, limited.RetryAfter)
		require.Equal(t, err, gate.Limited(t.Context(), slot))
	}
	require.NoError(t, gate.Limited(t.Context(), slot))
	queued, err := gate.Reserve(t.Context(), repo, slot, types.JID{})
	require.NoError(t, err)
	now = now.Add(40 * time.Second)
	queued.Finish(whatsmeow.SendResponse{ID: "queued", Timestamp: now}, nil)
	now = now.Add(20 * time.Second)
	requireWait(40 * time.Second)

	// Even another slot must wait for the first send's outcome. The
	// whatsmeow send lock can be held past the end of a minute.
	now = now.Add(40 * time.Second)
	slow, err := gate.Reserve(t.Context(), repo, slot, types.JID{})
	require.NoError(t, err)
	slot = NewDeviceInstance("support", client, repo)
	now = now.Add(75 * time.Second)
	requireWait(time.Second)
	slow.Finish(whatsmeow.SendResponse{ID: "slow", Timestamp: now}, nil)
	requireWait(time.Minute)
}

func TestSendPacingMinuteRestoresEachAttempt(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 2
	now := time.Date(2026, 12, 28, 12, 0, 0, 900000000, time.UTC)
	clock := func() time.Time { return now }
	gate := NewSendPacing(clock)
	client, _ := pacingTestClient()
	repo := eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	to := types.NewJID("123", types.DefaultUserServer)
	ctx := ContextWithSendMessageID(t.Context(), "same-id")
	first, err := gate.Reserve(ctx, repo, slot, to)
	require.NoError(t, err)
	first.Finish(whatsmeow.SendResponse{ID: "same-id", Chat: to}, whatsmeow.ErrMessageTimedOut)
	retry, err := gate.Reserve(ctx, repo, slot, to)
	require.NoError(t, err)
	retry.Finish(whatsmeow.SendResponse{ID: "same-id", Timestamp: now.Truncate(time.Second)}, nil)
	now = now.Add(59200 * time.Millisecond)
	for _, g := range []*SendPacing{gate, NewSendPacing(clock)} {
		_, err = g.Reserve(t.Context(), repo, slot, to)
		var limited pkgError.SendPacingError
		require.ErrorAs(t, err, &limited)
		require.Equal(t, 800*time.Millisecond, limited.RetryAfter)
	}
}

func TestSendPacingMinuteClockMovesBack(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 2
	now := time.Now().UTC()
	account := pacedAccount{recent: []time.Time{now, now.Add(-30 * time.Second)}}
	var limited pkgError.SendPacingError
	require.ErrorAs(t, account.limitError(now, 300, ""), &limited)
	require.Equal(t, 30*time.Second, limited.RetryAfter)
	require.NoError(t, account.limitError(now.Add(30*time.Second), 300, ""))
	account.phone = map[string]time.Time{"phone": now}
	now = now.Add(-5 * time.Minute)
	require.ErrorAs(t, account.limitError(now, 300, ""), &limited)
	require.Equal(t, time.Minute, limited.RetryAfter)
	require.NoError(t, account.limitError(now.Add(time.Minute), 300, ""))
	account.recent = []time.Time{now}
	require.NoError(t, account.limitError(now, 300, ""), "a backward step cannot revive an expired phone charge")
}

func TestSendPacingPhoneClockLeadAfterRestart(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 1
	client, jid := pacingTestClient()
	repo := eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	msg := domain.Message{ID: "phone", DeviceID: jid.String(), ChatJID: "123@s.whatsapp.net",
		Sender: jid.String(), IsFromMe: true, Content: "test", Timestamp: time.Now().Add(5 * time.Second)}
	require.NoError(t, repo.StoreMessage(&msg))
	now := msg.CreatedAt.Add(30 * time.Second)
	gate := NewSendPacing(func() time.Time { return now })
	var limited pkgError.SendPacingError
	require.ErrorAs(t, gate.Limited(t.Context(), slot), &limited)
	require.InDelta(t, 30, limited.RetryAfter.Seconds(), 0.001)
	now = now.Add(31 * time.Second)
	require.NoError(t, gate.Limited(t.Context(), slot))
}

func TestSendPacingPhoneTimeCorrections(t *testing.T) {
	setSendPacing(t, true, []int{300})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 1
	midnight := time.Now().UTC().Truncate(utcDay)
	now := midnight.Add(-10 * time.Minute)
	gate := NewSendPacing(func() time.Time { return now })
	client, jid := pacingTestClient()
	repo := eventTestStore(t)
	slot := NewDeviceInstance("sales", client, repo)
	msg := domain.Message{ID: "phone", DeviceID: jid.String(), ChatJID: "123@s.whatsapp.net",
		Sender: jid.String(), IsFromMe: true, Content: "test", Timestamp: midnight.Add(-time.Second)}
	require.NoError(t, repo.StoreMessage(&msg))
	require.ErrorContains(t, gate.Limited(t.Context(), slot), "minute")
	now = midnight.Add(5 * time.Second)
	require.NoError(t, gate.Limited(t.Context(), slot), "midnight must not renew a previously clamped timestamp")

	msg.ID, msg.Timestamp = "edited", now
	require.NoError(t, repo.StoreMessage(&msg))
	require.ErrorContains(t, gate.Limited(t.Context(), slot), "minute")
	msg.Timestamp = now.Add(-50 * time.Second)
	require.NoError(t, repo.StoreMessage(&msg))
	var limited pkgError.SendPacingError
	require.ErrorAs(t, gate.Limited(t.Context(), slot), &limited)
	require.Equal(t, 10*time.Second, limited.RetryAfter)
	msg.Timestamp = now.Add(-2 * time.Minute)
	require.NoError(t, repo.StoreMessage(&msg))
	require.NoError(t, gate.Limited(t.Context(), slot))
}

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
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 1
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
	send := func(ctx context.Context, _ *waE2E.Message) (whatsmeow.SendResponse, error) {
		sent++
		id := SendMessageIDFromContext(ctx)
		require.NotEmpty(t, id)
		return whatsmeow.SendResponse{ID: id, Timestamp: now}, nil
	}
	for range 2 {
		sendAutoReply(ctx, repo, contact, "Back on Monday", send)
	}
	require.Equal(t, 1, sent, "the second reply is over the allowance of one")
	stored, err := repo.SentIDsSince(ctx, account.String(), now.Truncate(utcDay))
	require.NoError(t, err)
	require.Len(t, stored, 1)
}
