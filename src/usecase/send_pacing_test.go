package usecase

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

const utcDay = 24 * time.Hour

// pacingFixture sends through the real sendAndStore and chat storage. Only
// WhatsApp and the clock are fake.
type pacingFixture struct {
	t       *testing.T
	service *serviceSend
	repo    domainChatStorage.IChatStorageRepository
	client  *whatsmeow.Client
	ctx     context.Context
	now     time.Time // moved only while no send is in flight
	sends   atomic.Int32
	fail    func() error
}

func newPacingFixture(t *testing.T, daily, newChats []int) *pacingFixture {
	t.Helper()
	enabled, oldDaily, oldNewChats := config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits
	t.Cleanup(func() {
		config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = enabled, oldDaily, oldNewChats
	})
	config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = true, daily, newChats

	jid, _ := types.ParseJID(scopeDeviceA)
	f := &pacingFixture{t: t, repo: newScopeFixture(t).repo, client: &whatsmeow.Client{Store: &store.Device{ID: &jid, LIDs: callLogsLIDs{}}}}
	slot := whatsapp.NewDeviceInstance("device-a", f.client, f.repo)
	f.ctx = whatsapp.ContextWithDevice(context.Background(), slot)
	// Noon of the UTC day the slot was created on.
	f.now = slot.CreatedAt().UTC().Truncate(utcDay).Add(12 * time.Hour)
	f.service = NewSendService(f.repo)
	t.Cleanup(f.service.Wait)
	f.restart()
	f.service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		n := f.sends.Add(1)
		if f.fail != nil {
			if err := f.fail(); err != nil {
				return whatsmeow.SendResponse{}, err
			}
		}
		return whatsmeow.SendResponse{ID: fmt.Sprintf("paced-%d", n), Timestamp: f.now}, nil
	}
	return f
}

func (f *pacingFixture) send(to types.JID) error {
	_, err := f.service.wrapSendMessage(f.ctx, f.client, to, &waE2E.Message{Conversation: proto.String("hello")}, "hello")
	return err
}

// stored adds a row the way a message event would, including one sent from the linked phone.
func (f *pacingFixture) stored(id string, chat types.JID, fromMe bool, at time.Time) {
	f.t.Helper()
	require.NoError(f.t, f.repo.StoreChat(&domainChatStorage.Chat{DeviceID: scopeDeviceA, JID: chat.String(), Name: chat.User, LastMessageTime: at}))
	require.NoError(f.t, f.repo.StoreMessage(&domainChatStorage.Message{
		ID: id, ChatJID: chat.String(), DeviceID: scopeDeviceA, Sender: chat.String(), Content: "hi", Timestamp: at, IsFromMe: fromMe,
	}))
}

// restart drops everything a new process would not have. The gate is the
// fixture's own, apart from the one the process shares.
func (f *pacingFixture) restart() {
	f.service.Wait()
	f.service.pacing = whatsapp.NewSendPacing(func() time.Time { return f.now })
}

func pacingContact(n int) types.JID {
	return types.NewJID(fmt.Sprintf("62855500%04d", n), types.DefaultUserServer)
}

func requirePaced(t *testing.T, err error, retry time.Duration, reason string) {
	t.Helper()
	var paced pkgError.SendPacingError
	require.ErrorAs(t, err, &paced)
	require.Equal(t, retry, paced.RetryAfter)
	require.Contains(t, paced.Reason, reason)
	require.Equal(t, "SEND_PACING_LIMITED", paced.ErrCode())
	require.Equal(t, http.StatusTooManyRequests, paced.StatusCode())
}

type noPacingQueries struct {
	domainChatStorage.IChatStorageRepository
	t *testing.T
}

func (r noPacingQueries) SentIDsSince(context.Context, string, time.Time) ([]string, error) {
	r.t.Error("disabled pacing counted sends")
	return nil, nil
}

func (r noPacingQueries) HasChatHistory(context.Context, string, string, string) (bool, error) {
	r.t.Error("disabled pacing looked up a chat")
	return false, nil
}

func (r noPacingQueries) ChatStartsSince(context.Context, string, time.Time) (map[string]time.Time, error) {
	r.t.Error("disabled pacing counted conversations")
	return nil, nil
}

func TestSendPacingDisabledRunsNoQueries(t *testing.T) {
	f := newPacingFixture(t, []int{1}, []int{1})
	config.SendPacingEnabled = false
	f.service.chatStorageRepo = noPacingQueries{f.repo, t}
	for i := range 3 {
		require.NoError(t, f.send(pacingContact(i)))
	}
}

func TestSendPacingRollingMinutePerAccount(t *testing.T) {
	f := newPacingFixture(t, []int{300}, []int{30})
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 15

	contact := pacingContact(1)
	f.stored(idempotentMessageID(scopeDeviceA, t.Name()), contact, true, f.now.Add(-utcDay))
	f.now = f.now.Add(30 * time.Second)
	for range 15 {
		require.NoError(t, f.send(contact))
	}
	requirePaced(t, f.send(contact), time.Minute, "minute")
	f.restart()
	f.now = f.now.Add(59 * time.Second)
	f.ctx = whatsapp.ContextWithIdempotencyKey(f.ctx, t.Name())
	require.NoError(t, f.send(contact), "a replay still returns its stored receipt")
	require.EqualValues(t, 15, f.sends.Load())

	f.ctx = scopeContext(scopeDeviceB)
	f.client = whatsapp.ClientFromContext(f.ctx)
	require.NoError(t, f.send(contact), "a different number has its own allowance")
	f.service.Wait()

	// A second slot for this number shares the remaining wait.
	f.ctx = scopeContext(scopeDeviceA)
	f.client = whatsapp.ClientFromContext(f.ctx)
	requirePaced(t, f.send(pacingContact(2)), time.Second, "minute")
	require.EqualValues(t, 16, f.sends.Load())
	f.now = f.now.Add(time.Second)
	require.NoError(t, f.send(contact))
}

func TestSendPacingDailyAllowanceFollowsUTCDays(t *testing.T) {
	f := newPacingFixture(t, []int{2, 3}, nil)
	contact := pacingContact(1)
	sent := 0
	// The last entry applies after the schedule ends.
	for _, allowance := range []int{2, 3, 3} {
		for range allowance {
			require.NoError(t, f.send(contact))
			sent++
		}
		// The allowance returns at midnight UTC, not 24 hours after the first send.
		f.service.Wait()
		f.now = f.now.Truncate(utcDay).Add(utcDay - time.Second)
		requirePaced(t, f.send(contact), time.Second, "daily allowance")
		// Stored rows are the count, so a restart does not hand it back.
		f.restart()
		requirePaced(t, f.send(contact), time.Second, "daily allowance")
		require.EqualValues(t, sent, f.sends.Load(), "a refused send must not reach WhatsApp")
		f.now = f.now.Add(time.Second)
	}
}

type countedPacingQueries struct {
	domainChatStorage.IChatStorageRepository
	counts *atomic.Int32
}

func (r countedPacingQueries) SentIDsSince(ctx context.Context, deviceID string, since time.Time) ([]string, error) {
	r.counts.Add(1)
	return r.IChatStorageRepository.SentIDsSince(ctx, deviceID, since)
}

func TestSendPacingStopsCountingOnceTheDayIsSpent(t *testing.T) {
	f := newPacingFixture(t, []int{1}, nil)
	var counts atomic.Int32
	f.service.chatStorageRepo = countedPacingQueries{f.repo, &counts}
	contact := pacingContact(1)
	require.NoError(t, f.send(contact))
	f.service.Wait()
	for range 3 {
		requirePaced(t, f.send(contact), 12*time.Hour, "daily allowance")
	}
	// The ACK already counts in memory, so refusals skip storage.
	require.EqualValues(t, 1, counts.Load())
	f.now = f.now.Add(utcDay)
	require.NoError(t, f.send(contact))
}

func TestSendPacingKeepsCountingDeletedMessages(t *testing.T) {
	f := newPacingFixture(t, []int{3}, nil)
	contact := pacingContact(1)
	for range 2 {
		require.NoError(t, f.send(contact))
	}
	f.service.Wait()
	// A revoke or a cleared chat removes the rows, not the sends.
	for _, id := range []string{"paced-1", "paced-2"} {
		require.NoError(t, f.repo.DeleteMessageByDevice(scopeDeviceA, id, contact.String()))
	}
	require.NoError(t, f.send(contact))
	f.service.Wait()
	requirePaced(t, f.send(contact), 12*time.Hour, "daily allowance")
	require.EqualValues(t, 3, f.sends.Load())
	// Only the remaining third row is recoverable after a restart.
	f.restart()
	require.NoError(t, f.send(contact))
	require.NoError(t, f.send(contact))
	requirePaced(t, f.send(contact), 12*time.Hour, "daily allowance")
}

type failingPacingCount struct {
	domainChatStorage.IChatStorageRepository
}

func (failingPacingCount) SentIDsSince(context.Context, string, time.Time) ([]string, error) {
	return nil, errors.New("database is locked")
}

type reservedBlast struct {
	domainChatStorage.BlastRepository
}

func (reservedBlast) ReserveBlastRecipient(string, string, string, string) (bool, error) {
	return true, nil
}

func TestSendPacingReadFailureKeepsABlastRecipient(t *testing.T) {
	f := newPacingFixture(t, []int{5}, nil)
	f.service.chatStorageRepo = failingPacingCount{f.repo}
	attempt := &blastAttempt{repo: reservedBlast{}, id: "blast"}
	ctx := f.ctx
	f.ctx = context.WithValue(ctx, blastAttemptKey{}, attempt)
	// deliverBlast releases the claim for this error and fails the row for any other.
	require.ErrorIs(t, f.send(pacingContact(1)), errBlastReservation)
	require.False(t, attempt.dispatched)
	// Outside a Blast the caller sees the failure itself.
	f.ctx = ctx
	require.ErrorContains(t, f.send(pacingContact(1)), "database is locked")
	require.Zero(t, f.sends.Load())
}

func TestSendPacingCountsMessagesFromTheLinkedPhone(t *testing.T) {
	f := newPacingFixture(t, []int{2}, nil)
	contact := pacingContact(1)
	f.stored("from-phone", contact, true, f.now)
	f.stored("received", contact, false, f.now)
	f.stored("yesterday", contact, true, f.now.Add(-utcDay))
	require.NoError(t, f.send(contact))
	requirePaced(t, f.send(contact), 12*time.Hour, "daily allowance")
}

func newMinutePacingFixture(t *testing.T, limit int) *pacingFixture {
	t.Helper()
	f := newPacingFixture(t, []int{300}, nil)
	// Keep simulated phone times before the database's real receipt time.
	f.now = f.now.Add(-utcDay)
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = limit
	return f
}

func TestSendPacingMinuteReconcilesPhoneMessages(t *testing.T) {
	f := newMinutePacingFixture(t, 3)
	to := pacingContact(1)
	require.NoError(t, f.send(to))
	f.service.Wait()
	f.stored("paced-1", to, true, f.now) // Echo of the first dispatch.
	f.stored("phone", to, true, f.now)
	require.NoError(t, f.send(to))
	f.service.Wait()
	requirePaced(t, f.send(to), time.Minute, "minute")
	f.restart()
	requirePaced(t, f.send(to), time.Minute, "minute")
	f.now = f.now.Add(time.Minute)
	require.NoError(t, f.send(to))
}

func TestSendPacingMinuteDoesNotRenewFuturePhoneTimes(t *testing.T) {
	f := newMinutePacingFixture(t, 3)
	to := pacingContact(1)
	f.stored("future", to, true, f.now.Add(time.Hour))
	require.NoError(t, f.send(to))
	f.service.Wait()
	f.now = f.now.Add(30 * time.Second)
	f.stored("phone", to, true, f.now)
	requirePaced(t, f.send(to), 30*time.Second, "minute")
	f.now = f.now.Add(30 * time.Second)
	require.NoError(t, f.send(to))
	require.NoError(t, f.send(to))
}

func TestSendPacingMinuteRecoversInterruptedDispatchWithEcho(t *testing.T) {
	f := newMinutePacingFixture(t, 2)
	to := pacingContact(1)
	ctx := whatsapp.ContextWithSendMessageID(f.ctx, "interrupted")
	_, err := f.service.pacing.Reserve(ctx, f.repo, sentMessageDevice(ctx, f.client), to)
	require.NoError(t, err)
	f.stored("interrupted", to, true, f.now)
	f.restart()
	require.NoError(t, f.repo.RecoverSendSlots(f.ctx, f.now))
	require.NoError(t, f.send(to), "the recovered attempt and its echo count once")
	requirePaced(t, f.send(to), time.Minute, "minute")
}

type delayedSlotWrite struct {
	domainChatStorage.IChatStorageRepository
	after func()
}

func (r delayedSlotWrite) ReserveSendSlot(ctx context.Context, account, id string, now time.Time) (string, error) {
	slot, err := r.IChatStorageRepository.ReserveSendSlot(ctx, account, id, now)
	r.after()
	return slot, err
}

func TestSendPacingRechecksPhoneSendsAfterReservation(t *testing.T) {
	f := newMinutePacingFixture(t, 2)
	to := pacingContact(1)
	f.stored("first", to, true, f.now)
	f.service.chatStorageRepo = delayedSlotWrite{f.repo, sync.OnceFunc(func() {
		f.stored("second", to, true, f.now)
	})}
	requirePaced(t, f.send(to), time.Minute, "minute")
	require.Zero(t, f.sends.Load())
	require.NoError(t, f.repo.RecoverSendSlots(f.ctx, f.now))
	recent, err := f.repo.RecentSendTimes(f.ctx, scopeDeviceA, f.now, 2)
	require.NoError(t, err)
	require.Empty(t, recent, "a rejected reservation must not survive a restart")
}

func TestSendPacingRechecksTheDayAfterReservation(t *testing.T) {
	f := newPacingFixture(t, []int{1}, nil)
	old := config.SendPacingPerMinute
	t.Cleanup(func() { config.SendPacingPerMinute = old })
	config.SendPacingPerMinute = 5
	midnight := f.now.Truncate(utcDay).Add(utcDay)
	f.now = midnight.Add(-time.Second)
	sender := sentMessageDevice(f.ctx, f.client)
	repo := delayedSlotWrite{f.repo, func() { f.now = midnight }}
	_, err := f.service.pacing.Reserve(f.ctx, repo, sender, pacingContact(1))
	require.NoError(t, err)
	_, err = f.service.pacing.Reserve(f.ctx, f.repo, sender, pacingContact(2))
	requirePaced(t, err, time.Second, "daily allowance")
}

func TestSendPacingKeepsDeletedPhoneSendsUntilExpiry(t *testing.T) {
	f := newMinutePacingFixture(t, 3)
	to := pacingContact(1)
	f.stored("first", to, true, f.now)
	require.NoError(t, f.send(to))
	f.service.Wait()
	require.NoError(t, f.repo.DeleteMessageByDevice(scopeDeviceA, "first", to.String()))
	f.stored("second", to, true, f.now)
	requirePaced(t, f.send(to), time.Minute, "minute")
	f.now = f.now.Add(time.Minute)
	require.NoError(t, f.send(to))
}

func TestSendPacingNewConversationCap(t *testing.T) {
	f := newPacingFixture(t, []int{100}, []int{1, 2})
	// callLogsLIDs knows this one contact under both forms.
	phone, lid := types.NewJID("628123", types.DefaultUserServer), types.NewJID("111", types.HiddenUserServer)
	replied, first, second := pacingContact(1), pacingContact(2), pacingContact(3)
	f.stored("incoming", replied, false, f.now.Add(-utcDay))
	f.stored("incoming-lid", lid, false, f.now.Add(-utcDay))

	// A reply never counts, whichever form the history or the request uses.
	for _, to := range []types.JID{replied, phone, lid} {
		require.NoError(t, f.send(to))
	}
	// Neither does a second message to the conversation just begun.
	require.NoError(t, f.send(first))
	require.NoError(t, f.send(first))
	f.service.Wait()
	require.NoError(t, f.send(first))
	requirePaced(t, f.send(second), 12*time.Hour, "new conversations")
	require.NoError(t, f.send(replied))
	// The cap is about direct chats. A group only uses the daily allowance.
	hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sentMessageDevice(f.ctx, f.client), scopeGroup)
	require.NoError(t, err)
	hold.Finish(whatsmeow.SendResponse{}, whatsmeow.ErrNotLoggedIn)

	// The conversations begun today are read back from storage.
	f.restart()
	requirePaced(t, f.send(second), 12*time.Hour, "new conversations")

	// The next UTC day allows two.
	f.now = f.now.Add(utcDay)
	require.NoError(t, f.send(second))
	require.NoError(t, f.send(pacingContact(4)))
	requirePaced(t, f.send(pacingContact(5)), 12*time.Hour, "new conversations")

	// 0 turns the cap off and leaves the daily allowance in place.
	config.SendPacingNewChatLimits = nil
	require.NoError(t, f.send(pacingContact(5)))
}

func TestSendPacingKnowsAPhoneChatByItsLID(t *testing.T) {
	f := newPacingFixture(t, []int{100}, []int{1})
	f.stored("incoming", types.NewJID("628123", types.DefaultUserServer), false, f.now.Add(-utcDay))
	require.NoError(t, f.send(types.NewJID("111", types.HiddenUserServer)))
	require.NoError(t, f.send(pacingContact(1)), "the reply must not use up the cap")
}

func TestSendPacingRestoresConversationsAcrossAliases(t *testing.T) {
	f := newPacingFixture(t, []int{100}, []int{1})
	phone := types.NewJID("628123", types.DefaultUserServer)
	lid := types.NewJID("111", types.HiddenUserServer)
	f.stored("incoming", lid, false, f.now.Add(-utcDay))
	require.NoError(t, f.send(phone))
	f.restart()
	require.NoError(t, f.send(pacingContact(1)), "a reply stored under the other key is still a reply after restart")
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")
}

func TestSendPacingRestoresOneConversationForBothKeys(t *testing.T) {
	f := newPacingFixture(t, []int{100}, []int{2})
	f.stored("first", types.NewJID("111", types.HiddenUserServer), true, f.now)
	f.stored("second", types.NewJID("628123", types.DefaultUserServer), true, f.now)
	require.NoError(t, f.send(pacingContact(1)))
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")
}

func TestSendPacingConcurrentSendsStayWithinBothCaps(t *testing.T) {
	const allowance, newChats, senders = 5, 2, 20
	f := newPacingFixture(t, []int{allowance}, []int{newChats})
	known := pacingContact(0)
	f.stored("incoming", known, false, f.now.Add(-utcDay))
	release := make(chan struct{})
	f.fail = func() error {
		<-release
		return nil
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(release)
	run := func(to func(int) types.JID) (refused int) {
		var paced atomic.Int32
		before := f.sends.Load()
		for i := range senders {
			wg.Go(func() {
				var limited pkgError.SendPacingError
				if err := f.send(to(i)); errors.As(err, &limited) {
					paced.Add(1)
				} else if err != nil {
					t.Error(err)
				}
			})
		}
		// Every send is either refused or waiting inside the fake WhatsApp.
		require.Eventually(t, func() bool { return int(paced.Load()+f.sends.Load()-before) == senders }, 5*time.Second, time.Millisecond)
		return int(paced.Load())
	}

	// Each recipient is a different new conversation: only two may start.
	require.Equal(t, senders-newChats, run(func(i int) types.JID { return pacingContact(i + 1) }))
	require.EqualValues(t, newChats, f.sends.Load())
	// Replies may use what is left of the daily allowance, and no more.
	require.Equal(t, senders-(allowance-newChats), run(func(int) types.JID { return known }))
	require.EqualValues(t, allowance, f.sends.Load())
}

func TestSendPacingReleasesOnlyASendThatNeverLeft(t *testing.T) {
	f := newPacingFixture(t, []int{1}, []int{1})
	contact := pacingContact(1)
	hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sentMessageDevice(f.ctx, f.client), pacingContact(2))
	require.NoError(t, err)
	hold.Finish(whatsmeow.SendResponse{}, whatsapp.ErrSendExpired)
	// whatsmeow checks its login before it prepares or writes a frame.
	f.fail = func() error { return whatsmeow.ErrNotLoggedIn }
	require.ErrorIs(t, f.send(contact), whatsmeow.ErrNotLoggedIn)
	// SendMessage assigns the ID before group and LID lookup, and the chat before dispatch.
	send := f.service.sendMessage
	f.service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		return whatsmeow.SendResponse{ID: "lookup"}, fmt.Errorf("lookup: %w", whatsmeow.ErrNotConnected)
	}
	require.ErrorIs(t, f.send(scopeGroup), whatsmeow.ErrNotConnected)
	require.ErrorIs(t, f.send(pacingContact(2)), whatsmeow.ErrNotConnected)
	f.service.sendMessage = send
	// An unanswered send may have been delivered, so it keeps both places.
	f.fail = func() error { return whatsmeow.ErrMessageTimedOut }
	require.ErrorIs(t, f.send(contact), whatsmeow.ErrMessageTimedOut)
	f.fail = nil
	requirePaced(t, f.send(contact), 12*time.Hour, "daily allowance")
	require.EqualValues(t, 2, f.sends.Load())

	config.SendPacingDailyLimits = []int{100}
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")
	require.NoError(t, f.send(contact))
}

func TestSendPacingBreaker(t *testing.T) {
	refused := fmt.Errorf("%w 463", whatsmeow.ErrServerReturnedError)
	f := newPacingFixture(t, []int{1000}, nil)
	contact := pacingContact(1)
	fail := func(err error, times int) {
		t.Helper()
		f.fail = func() error { return err }
		for range times {
			require.Error(t, f.send(contact))
		}
		f.fail = nil
	}

	// Validation, client and connection errors say nothing about the account.
	for _, err := range []error{
		pkgError.ValidationError("message is required"), errors.New("failed to get device list"),
		whatsmeow.ErrNotConnected, whatsmeow.ErrMessageTimedOut, pkgError.ErrNotConnected,
	} {
		fail(err, whatsapp.PacingBreakerThreshold)
	}
	// A success between refusals starts the count again.
	fail(refused, whatsapp.PacingBreakerThreshold-1)
	require.NoError(t, f.send(contact))
	fail(fmt.Errorf("%w 479", whatsmeow.ErrServerReturnedError), whatsapp.PacingBreakerThreshold-1)
	require.NoError(t, f.send(contact))

	// 463 reaches the caller as before, and the last one opens the breaker.
	f.fail = func() error { return refused }
	for range whatsapp.PacingBreakerThreshold {
		require.ErrorIs(t, f.send(contact), pkgError.ErrWaReachoutTimelock)
	}
	f.fail = nil
	before := f.sends.Load()
	requirePaced(t, f.send(contact), whatsapp.PacingBreakerCooldown, "paused")
	f.now = f.now.Add(whatsapp.PacingBreakerCooldown - time.Second)
	requirePaced(t, f.send(contact), time.Second, "paused")
	require.Equal(t, before, f.sends.Load(), "a paused account must not reach WhatsApp")
	f.now = f.now.Add(time.Second)
	require.NoError(t, f.send(contact))
}

func TestSendPacingSuccessClosesAnOpenBreaker(t *testing.T) {
	f := newPacingFixture(t, []int{1000}, nil)
	contact := pacingContact(1)
	// One send is still waiting for WhatsApp while the others are refused.
	waiting, answer, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	f.fail = func() error {
		close(waiting)
		<-answer
		return nil
	}
	unblock := sync.OnceFunc(func() { close(answer) })
	var wg sync.WaitGroup
	defer wg.Wait()
	defer unblock()
	wg.Go(func() { done <- f.send(contact) })
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("first send did not reach dispatch")
	}
	f.fail = func() error { return fmt.Errorf("%w 463", whatsmeow.ErrServerReturnedError) }
	for range whatsapp.PacingBreakerThreshold {
		require.Error(t, f.send(contact))
	}
	f.fail = nil
	requirePaced(t, f.send(contact), whatsapp.PacingBreakerCooldown, "paused")
	unblock()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("first send did not finish")
	}
	require.NoError(t, f.send(contact))
}

func TestSendPacingCountsPhoneChatStartedAfterFirstReply(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{1})
	f.stored("incoming", pacingContact(1), false, f.now.Add(-utcDay))
	require.NoError(t, f.send(pacingContact(1)))
	f.service.Wait()
	f.stored("phone", pacingContact(2), true, f.now)
	requirePaced(t, f.send(pacingContact(3)), 12*time.Hour, "new conversations")
	require.NoError(t, f.send(pacingContact(2)))
}

func TestSendPacingCountsPhoneSendReplacingDeletedRow(t *testing.T) {
	f := newPacingFixture(t, []int{3}, nil)
	chat := pacingContact(1)
	f.stored("old", chat, true, f.now)
	require.NoError(t, f.send(chat))
	f.service.Wait()
	require.NoError(t, f.repo.DeleteMessageByDevice(scopeDeviceA, "old", chat.String()))
	f.stored("new", chat, true, f.now)
	requirePaced(t, f.send(chat), 12*time.Hour, "daily allowance")
}

func TestSendPacingSharesHoldsWhenMappingAppears(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{2})
	sender := sentMessageDevice(f.ctx, f.client)
	reserve := func(to types.JID) *whatsapp.PacingHold {
		t.Helper()
		hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sender, to)
		require.NoError(t, err)
		return hold
	}
	f.client.Store.LIDs = nil
	first := reserve(types.NewJID("111", types.HiddenUserServer))
	f.client.Store.LIDs = callLogsLIDs{}
	second := reserve(types.NewJID("628123", types.DefaultUserServer))
	require.NoError(t, f.send(pacingContact(1)), "both holds use one conversation")
	first.Finish(whatsmeow.SendResponse{}, whatsmeow.ErrNotLoggedIn)
	requirePaced(t, f.send(pacingContact(2)), time.Second, "new conversations")
	second.Finish(whatsmeow.SendResponse{}, whatsmeow.ErrNotLoggedIn)
	require.NoError(t, f.send(pacingContact(2)), "the last unsent hold frees the conversation")
}

func TestSendPacingCountsRepeatedMessageIDOnce(t *testing.T) {
	f := newPacingFixture(t, []int{2}, nil)
	chat := pacingContact(1)
	// The first fake ACK reuses the ID of an already stored message.
	f.stored("paced-1", chat, true, f.now)
	require.NoError(t, f.send(chat))
	f.service.Wait()
	require.NoError(t, f.send(chat))
	requirePaced(t, f.send(chat), 12*time.Hour, "daily allowance")
}

type delayedPacingRead struct {
	domainChatStorage.IChatStorageRepository
	after func()
}

func (r delayedPacingRead) SentIDsSince(ctx context.Context, id string, since time.Time) ([]string, error) {
	n, err := r.IChatStorageRepository.SentIDsSince(ctx, id, since)
	r.after()
	return n, err
}

func TestSendPacingChecksTimeAfterStorage(t *testing.T) {
	f := newPacingFixture(t, []int{1}, nil)
	midnight := f.now.Truncate(utcDay).Add(utcDay)
	f.now = midnight.Add(-10 * time.Second)
	f.stored("phone", pacingContact(1), true, f.now)
	f.service.chatStorageRepo = delayedPacingRead{f.repo, func() { f.now = midnight.Add(-time.Second) }}
	requirePaced(t, f.send(pacingContact(1)), time.Second, "daily allowance")
	f.restart()
	f.service.chatStorageRepo = delayedPacingRead{f.repo, func() { f.now = midnight }}
	require.NoError(t, f.send(pacingContact(1)), "a query crossing midnight must use the new day")
}

func TestSendPacingRechecksConcurrentPhoneWrite(t *testing.T) {
	f := newPacingFixture(t, []int{1}, nil)
	f.service.chatStorageRepo = delayedPacingRead{f.repo, sync.OnceFunc(func() {
		f.stored("phone", pacingContact(1), true, f.now)
	})}
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "daily allowance")
	require.Zero(t, f.sends.Load())
}

func TestSendPacingACKAcrossMidnight(t *testing.T) {
	for _, first := range []bool{false, true} {
		t.Run(fmt.Sprintf("ack_first_%t", first), func(t *testing.T) {
			f := newPacingFixture(t, []int{2}, []int{1})
			known := pacingContact(1)
			f.stored("incoming", known, false, f.now.Add(-utcDay))
			hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sentMessageDevice(f.ctx, f.client), pacingContact(2))
			require.NoError(t, err)
			f.now = f.now.Truncate(utcDay).Add(utcDay)
			if !first {
				require.NoError(t, f.send(known))
				f.service.Wait()
			}
			hold.Finish(whatsmeow.SendResponse{ID: "late-ack", Timestamp: f.now}, nil)
			if first {
				requirePaced(t, f.send(pacingContact(3)), utcDay, "new conversations")
				require.NoError(t, f.send(known))
			}
			requirePaced(t, f.send(known), utcDay, "daily allowance")
		})
	}
}

func TestSendPacingMergesRestoredChatsWhenMappingAppears(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{2})
	f.client.Store.LIDs = nil
	f.stored("lid", types.NewJID("111", types.HiddenUserServer), true, f.now)
	f.stored("phone", types.NewJID("628123", types.DefaultUserServer), true, f.now)
	requirePaced(t, f.send(pacingContact(1)), 12*time.Hour, "new conversations")

	f.client.Store.LIDs = callLogsLIDs{}
	require.NoError(t, f.send(pacingContact(1)), "the restored aliases now identify one contact")
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")
}

func TestSendPacingCorrectsPhoneStartAfterEarlierHistoryArrives(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{1})
	f.stored("phone", pacingContact(1), true, f.now)
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")

	f.stored("incoming", pacingContact(1), false, f.now.Add(-time.Hour))
	require.NoError(t, f.send(pacingContact(2)), "the phone message was a reply")
	requirePaced(t, f.send(pacingContact(3)), 12*time.Hour, "new conversations")
}

func TestSendPacingRechecksInFlightQuotaSoon(t *testing.T) {
	for _, limits := range []struct {
		daily  int
		chats  []int
		reason string
	}{{1, nil, "daily allowance"}, {5, []int{1}, "new conversations"}} {
		f := newPacingFixture(t, []int{limits.daily}, limits.chats)
		hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sentMessageDevice(f.ctx, f.client), pacingContact(1))
		require.NoError(t, err)
		requirePaced(t, f.send(pacingContact(2)), time.Second, limits.reason)
		hold.Finish(whatsmeow.SendResponse{}, whatsmeow.ErrNotLoggedIn)
		require.NoError(t, f.send(pacingContact(2)))
		f.service.Wait()
		requirePaced(t, f.send(pacingContact(3)), 12*time.Hour, limits.reason)
	}
}

func TestSendPacingFinishDuringRead(t *testing.T) {
	f := newPacingFixture(t, []int{5}, nil)
	hold, err := f.service.pacing.Reserve(f.ctx, f.repo, sentMessageDevice(f.ctx, f.client), pacingContact(1))
	require.NoError(t, err)
	f.stored("from-phone", pacingContact(2), true, f.now)
	done := make(chan struct{})
	f.service.chatStorageRepo = delayedPacingRead{f.repo, sync.OnceFunc(func() {
		go func() { hold.Finish(whatsmeow.SendResponse{ID: "ack", Timestamp: f.now}, nil); close(done) }()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("ACK blocked behind storage")
		}
	})}
	require.NoError(t, f.send(pacingContact(3)))
	<-done
}

func TestSendPacingReclassifiesLocalStartAfterHistory(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{1})
	require.NoError(t, f.send(pacingContact(1)))
	f.service.Wait()
	f.stored("old-incoming", pacingContact(1), false, f.now.Add(-utcDay))
	require.NoError(t, f.send(pacingContact(2)))
	requirePaced(t, f.send(pacingContact(3)), 12*time.Hour, "new conversations")
}

func TestSendPacingMergesBothLocalKeysWhenMappingAppears(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{2})
	sender := sentMessageDevice(f.ctx, f.client)
	f.client.Store.LIDs = nil
	lid, err := f.service.pacing.Reserve(f.ctx, f.repo, sender, types.NewJID("111", types.HiddenUserServer))
	require.NoError(t, err)
	pn, err := f.service.pacing.Reserve(f.ctx, f.repo, sender, types.NewJID("628123", types.DefaultUserServer))
	require.NoError(t, err)
	f.client.Store.LIDs = callLogsLIDs{}
	require.NoError(t, f.send(pacingContact(1)))
	f.service.Wait()
	lid.Finish(whatsmeow.SendResponse{ID: "lid", Timestamp: f.now}, nil)
	pn.Finish(whatsmeow.SendResponse{ID: "pn", Timestamp: f.now}, nil)
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour, "new conversations")
}

type countChatStartReads struct {
	domainChatStorage.IChatStorageRepository
	reads int
}

func (r *countChatStartReads) ChatStartsSince(ctx context.Context, id string, day time.Time) (map[string]time.Time, error) {
	r.reads++
	return r.IChatStorageRepository.ChatStartsSince(ctx, id, day)
}
func TestSendPacingDoesNotRescanOnEveryRefusal(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{1})
	r := &countChatStartReads{IChatStorageRepository: f.repo}
	f.service.chatStorageRepo = r
	f.stored("phone", pacingContact(0), true, f.now)
	for i := 1; i <= 3; i++ {
		requirePaced(t, f.send(pacingContact(i)), 12*time.Hour, "new conversations")
	}
	require.Equal(t, 1, r.reads)
}

func TestSendPacingRecoversChargedIDWhenFull(t *testing.T) {
	f := newPacingFixture(t, []int{1}, nil)
	to := pacingContact(1)
	f.stored("occurrence", to, true, f.now)
	send := func(id string) error {
		ctx := whatsapp.ContextWithSendMessageID(f.ctx, id)
		hold, err := f.service.pacing.Reserve(ctx, f.repo, sentMessageDevice(ctx, f.client), to)
		if err == nil {
			hold.Finish(whatsmeow.SendResponse{ID: id, Timestamp: f.now}, nil)
		}
		return err
	}
	require.NoError(t, send("occurrence"))
	requirePaced(t, send("fresh"), 12*time.Hour, "daily allowance")
	require.NoError(t, send("occurrence"))
}

func TestSendPacingRetryUsesEarlierACKTime(t *testing.T) {
	f := newPacingFixture(t, []int{10}, []int{1})
	to := pacingContact(1)
	// WhatsApp timestamps ACKs in seconds. The local clock has finer precision.
	f.service.pacing = whatsapp.NewSendPacing(func() time.Time { return f.now.Add(100 * time.Millisecond) })
	f.fail = func() error { return whatsmeow.ErrMessageTimedOut }
	require.ErrorIs(t, f.send(to), whatsmeow.ErrMessageTimedOut)
	f.fail = nil
	require.NoError(t, f.send(to))
	f.service.Wait()
	requirePaced(t, f.send(pacingContact(2)), 12*time.Hour-100*time.Millisecond, "new conversations")
}
