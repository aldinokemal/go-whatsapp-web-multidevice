package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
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

// noSentMessages is storage without a row.
type noSentMessages struct{}

func (noSentMessages) CountSentSince(context.Context, string, time.Time) (int, error) {
	return 0, nil
}

func (noSentMessages) HasChatHistory(context.Context, string, ...string) (bool, error) {
	return false, nil
}

func (noSentMessages) CountChatsStartedSince(context.Context, string, time.Time) (int, error) {
	return 0, nil
}

func TestSendPacingDisabledTouchesNothing(t *testing.T) {
	setSendPacing(t, false, []int{1})
	pacing := NewSendPacing(time.Now)
	hold, err := pacing.Reserve(t.Context(), nil, nil, nil, types.JID{})
	require.NoError(t, err)
	require.Nil(t, hold)
	require.Empty(t, pacing.accounts)
	// A send that was never paced settles like any other.
	hold.Sent()
	hold.Failed(errors.New("offline"), true)
	require.NoError(t, hold.Store(func() error { return nil }))
}

func TestSendPacingHoldEndsOnceTheRowIsStored(t *testing.T) {
	setSendPacing(t, true, []int{5})
	client, _ := pacingTestClient()
	hold, err := NewSendPacing(time.Now).Reserve(t.Context(), noSentMessages{}, client,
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
		sendAutoReply(ctx, repo, client, account.String(), contact, "Back on Monday", send)
	}
	require.Equal(t, 1, sent, "the second reply is over the allowance of one")
	stored, err := repo.CountSentSince(ctx, account.String(), now.Truncate(utcDay))
	require.NoError(t, err)
	require.Equal(t, 1, stored)
}
