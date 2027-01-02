package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const (
	PacingBreakerThreshold = 5
	PacingBreakerCooldown  = 15 * time.Minute
	utcDay                 = 24 * time.Hour
)

// SendPacing shares send limits and the breaker across an account's slots.
type SendPacing struct {
	mu       sync.Mutex
	accounts map[string]*pacedAccount
	now      func() time.Time
}

// Pacing serves both sendAndStore and automatic replies.
var Pacing = NewSendPacing(time.Now)

// ErrSendExpired means the message expired before SendMessage was called.
var ErrSendExpired = errors.New("message expired before dispatch")

func NewSendPacing(now func() time.Time) *SendPacing {
	return &SendPacing{now: now, accounts: make(map[string]*pacedAccount)}
}

type pacedAccount struct {
	mu   sync.Mutex
	gate chan struct{}
	pacedDay
	settled     uint64 // Changes when an in-flight conversation settles.
	refusals    int    // consecutive sends WhatsApp refused
	pausedUntil time.Time
	inFlight    int                  // Includes retries and holds from before UTC midnight.
	recent      []time.Time          // Completed attempts in the last minute.
	phone       map[string]time.Time // Linked sends without a local dispatch.
}

// pacedDay starts empty at every UTC midnight.
type pacedDay struct {
	day      time.Time
	pending  int                 // In flight.
	unknown  int                 // Uncertain delivery without a message ID.
	seen     map[string]struct{} // Distinct outgoing IDs, including rows deleted later.
	revision uint64
	loaded   bool
	starts   map[string]time.Time // Earliest potential start per raw chat key.
	open     map[string]int       // Reservations without an outcome yet.
}

func (d *pacedDay) start(day time.Time) {
	*d = pacedDay{day: day, seen: make(map[string]struct{}), starts: make(map[string]time.Time), open: make(map[string]int)}
}

type PacingHold struct {
	pacing  *SendPacing
	account *pacedAccount
	day     time.Time
	chat    string
	replay  bool
	repo    domainChatStorage.SendPacingStore
	slotID  string
}

func (p *SendPacing) account(jid string) *pacedAccount {
	p.mu.Lock()
	defer p.mu.Unlock()
	account := p.accounts[jid]
	if account == nil {
		account = &pacedAccount{gate: make(chan struct{}, 1)}
		p.accounts[jid] = account
	}
	return account
}

// ContextWithPacingID makes the final message ID available before dispatch,
// so even an interrupted attempt can be matched to its synced copy.
func ContextWithPacingID(ctx context.Context, sender *DeviceInstance, extra ...whatsmeow.SendRequestExtra) context.Context {
	if !config.SendPacingEnabled || config.SendPacingPerMinute == 0 {
		return ctx
	}
	if len(extra) > 0 && extra[0].ID != "" {
		return ContextWithSendMessageID(ctx, extra[0].ID)
	}
	if SendMessageIDFromContext(ctx) == "" {
		return ContextWithSendMessageID(ctx, sender.GenerateMessageID())
	}
	return ctx
}

func (p *SendPacing) Reserve(ctx context.Context, repo domainChatStorage.SendPacingStore, sender *DeviceInstance, recipient types.JID) (*PacingHold, error) {
	return p.check(ctx, repo, sender, &recipient)
}

// Limited checks account limits before a scheduled upload without taking a slot.
func (p *SendPacing) Limited(ctx context.Context, sender *DeviceInstance) error {
	if !config.SendPacingEnabled {
		return nil
	}
	if sender == nil {
		return domainChatStorage.ErrMissingDeviceContext
	}
	if config.SendPacingPerMinute == 0 {
		// Daily-only configurations keep their existing in-memory breaker check.
		a := p.account(sender.JID())
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.breakerError(p.now().UTC())
	}
	_, err := p.check(ctx, sender.GetChatStorage(), sender, nil)
	return err
}

// Serialize admissions per account, but never hold the settlement lock during
// storage reads. A sender that already got an ACK can always finish its write.
func (p *SendPacing) check(ctx context.Context, repo domainChatStorage.SendPacingStore, sender *DeviceInstance, recipient *types.JID) (*PacingHold, error) {
	if !config.SendPacingEnabled {
		return nil, nil
	}
	if sender == nil || repo == nil {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}
	sender.mu.RLock()
	deviceID, pairedAt, client := sender.jid, sender.pairedAt, sender.client
	sender.mu.RUnlock()
	if deviceID == "" {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}
	a := p.account(deviceID)
	select {
	case a.gate <- struct{}{}:
		defer func() { <-a.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	pinned := SendMessageIDFromContext(ctx)
	var slotID string
	for ctx.Err() == nil {
		a.mu.Lock()
		now := p.now().UTC()
		// The first admission owns the gate and has no outstanding holds.
		// Restore only once so an outgoing echo never costs a second place.
		if perMinute := config.SendPacingPerMinute; perMinute > 0 && a.day.IsZero() {
			a.mu.Unlock()
			recent, err := repo.RecentSendTimes(ctx, deviceID, now, perMinute)
			if err != nil {
				return nil, err
			}
			now = p.now().UTC()
			a.mu.Lock()
			a.recent = recent
		}
		day := now.Truncate(utcDay)
		age := int(day.Sub(pairedAt.UTC().Truncate(utcDay)) / utcDay)
		limit := config.SendPacingLimit(config.SendPacingDailyLimits, age)
		if !a.day.Equal(day) {
			a.start(day)
		}
		revision := repo.OutgoingRevision(deviceID)
		refresh := !a.loaded || a.revision != revision
		limited := a.limitError(now, limit, pinned)
		checkPhone := len(a.phone) != 0
		changed := a.settled
		a.mu.Unlock()
		if limited != nil && (!refresh || pinned == "" && !checkPhone) {
			return nil, limited
		}
		if refresh {
			if err := a.restore(ctx, repo, deviceID, now, revision); err != nil {
				return nil, err
			}
			continue
		}
		if recipient == nil {
			return nil, nil
		}
		var chat string
		var used, held, chatLimit int
		if len(config.SendPacingNewChatLimits) > 0 && isPrivateChat(*recipient) {
			chatLimit = config.SendPacingLimit(config.SendPacingNewChatLimits, age)
			var err error
			chat, used, held, err = a.checkChat(ctx, repo, client, deviceID, *recipient, chatLimit)
			if err != nil {
				return nil, err
			}
		}
		// Finish disk I/O before checking the day, phone writes and ACKs
		// one last time. Reuse the same slot if the snapshot changed.
		if config.SendPacingPerMinute > 0 && slotID == "" && (chat == "" || used+held < chatLimit) {
			id, err := repo.ReserveSendSlot(ctx, deviceID, pinned, now)
			if err != nil {
				return nil, err
			}
			slotID = id
			defer func() {
				if slotID != "" {
					finishSendSlot(repo, slotID, "", time.Time{})
				}
			}()
		}
		a.mu.Lock()
		now = p.now().UTC()
		if !now.Truncate(utcDay).Equal(day) || a.settled != changed || revision != repo.OutgoingRevision(deviceID) {
			a.mu.Unlock()
			continue
		}
		defer a.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := a.limitError(now, limit, pinned); err != nil {
			return nil, err
		}
		if chat != "" {
			if used+held >= chatLimit {
				return nil, a.quotaError(now, used < chatLimit, chatLimit, "new conversations")
			}
			a.open[chat]++
		}
		_, replay := a.seen[pinned]
		replay = replay && pinned != ""
		if !replay {
			a.pending++
		}
		hold := &PacingHold{pacing: p, account: a, day: day, chat: chat, replay: replay}
		if slotID != "" {
			a.inFlight++
			hold.repo, hold.slotID = repo, slotID
			slotID = ""
		}
		return hold, nil
	}
	return nil, ctx.Err()
}

// Read the day's rows once, then only after a linked send or history import.
func (a *pacedAccount) restore(ctx context.Context, repo domainChatStorage.SendPacingStore, deviceID string, now time.Time, revision uint64) error {
	day := now.Truncate(utcDay)
	ids, err := repo.SentIDsSince(ctx, deviceID, day)
	if err != nil {
		return err
	}
	var starts map[string]time.Time
	if len(config.SendPacingNewChatLimits) > 0 && len(ids) > 0 {
		starts, err = repo.ChatStartsSince(ctx, deviceID, day)
		if err != nil {
			return err
		}
	}
	var phone map[string]time.Time
	if config.SendPacingPerMinute > 0 {
		a.mu.Lock()
		tracked := slices.Collect(maps.Keys(a.phone))
		a.mu.Unlock()
		phone, err = repo.RecentPhoneSends(ctx, deviceID, now.Add(-time.Minute), tracked)
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.day.Equal(day) {
		return nil
	}
	// Accept earlier corrections but never renew a clamped charge. Missing
	// history rows keep their original charge until the window expires.
	cutoff := now.Add(-time.Minute)
	for id, prior := range a.phone {
		if _, exists := phone[id]; !exists && prior.After(cutoff) {
			phone[id] = prior
		}
	}
	for id, at := range phone {
		prior, linked := a.phone[id]
		if _, seen := a.seen[id]; (seen && !linked) || !at.After(cutoff) {
			delete(phone, id)
		} else if linked && prior.Before(at) {
			phone[id] = prior
		}
	}
	a.phone = phone
	for _, id := range ids {
		a.seen[id] = struct{}{}
	}
	for key, at := range starts {
		a.noteStart(key, at)
	}
	a.revision, a.loaded = revision, true
	return nil
}

func (d *pacedDay) noteStart(key string, at time.Time) {
	if prior, ok := d.starts[key]; !ok || at.Before(prior) {
		d.starts[key] = at
	}
}

func (a *pacedAccount) breakerError(now time.Time) error {
	if now.Before(a.pausedUntil) {
		return pkgError.SendPacingError{Reason: fmt.Sprintf("WhatsApp refused %d sends in a row, so this account is paused", PacingBreakerThreshold), RetryAfter: a.pausedUntil.Sub(now)}
	}
	return nil
}

func (a *pacedAccount) limitError(now time.Time, limit int, pinned string) error {
	if err := a.breakerError(now); err != nil {
		return err
	}
	_, counted := a.seen[pinned]
	charged := len(a.seen) + a.unknown
	if (!counted || pinned == "") && charged+a.pending >= limit {
		return a.quotaError(now, charged < limit, limit, "sends")
	}
	if perMinute := config.SendPacingPerMinute; perMinute > 0 {
		cutoff := now.Add(-time.Minute)
		// A clock correction must never extend the wait beyond a minute.
		kept := a.recent[:0]
		for _, at := range a.recent {
			if at.After(now) {
				at = now
			}
			if at.After(cutoff) {
				kept = append(kept, at)
			}
		}
		a.recent = kept
		used := len(a.recent)
		for id, at := range a.phone {
			if at.After(now) {
				a.phone[id] = now
			}
			if at.After(cutoff) {
				used++
			} else {
				// Keep the ID until refresh, never reactivate it on clock rollback.
				a.phone[id] = time.Time{}
			}
		}
		if used+a.inFlight >= perMinute {
			// An outstanding hold may still be released without dispatch.
			retry := time.Second
			if used == perMinute && len(a.phone) == 0 {
				retry = slices.MinFunc(a.recent, time.Time.Compare).Add(time.Minute).Sub(now)
			} else if used >= perMinute {
				// An import can add more than one window's worth of messages.
				times := slices.AppendSeq(slices.Clone(a.recent), maps.Values(a.phone))
				slices.SortFunc(times, time.Time.Compare)
				retry = times[len(times)-perMinute].Add(time.Minute).Sub(now)
			}
			return pkgError.SendPacingError{
				Reason:     fmt.Sprintf("the limit of %d sends per minute is reached", perMinute),
				RetryAfter: retry,
			}
		}
	}
	return nil
}

// A reservation can be released before dispatch. Don't defer a job for the
// whole day when it is only waiting on other senders.
func (d *pacedDay) quotaError(now time.Time, pending bool, limit int, unit string) error {
	retry := d.day.Add(utcDay).Sub(now)
	if pending {
		retry = min(retry, time.Second)
	}
	return pkgError.SendPacingError{Reason: fmt.Sprintf("the daily allowance of %d %s is used up", limit, unit), RetryAfter: retry}
}

func pacedChat(ctx context.Context, client *whatsmeow.Client, jid types.JID) (string, string, error) {
	jid = jid.ToNonAD()
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		return jid.String(), "", nil
	}
	other, err := client.Store.GetAltJID(ctx, jid)
	if other.Server == types.DefaultUserServer {
		jid, other = other.ToNonAD(), jid
	}
	return jid.String(), other.ToNonAD().String(), err
}

// Only inspect prior starts if this new recipient could exceed the limit.
// Snapshot the raw keys so an ACK can finish while we read history.
func (a *pacedAccount) checkChat(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string, recipient types.JID, limit int) (string, int, int, error) {
	key, alias, err := pacedChat(ctx, client, recipient)
	if err != nil {
		return "", 0, 0, err
	}
	known, err := repo.HasChatHistory(ctx, deviceID, key, alias)
	if err != nil || known {
		return "", 0, 0, err
	}
	a.mu.Lock()
	for _, id := range []string{key, alias} {
		// Keep the key so a retry's ACK can correct an uncertain local time.
		if _, started := a.starts[id]; started || a.open[id] > 0 {
			a.mu.Unlock()
			return id, 0, 0, nil
		}
	}
	if len(a.starts)+len(a.open) < limit {
		a.mu.Unlock()
		return key, 0, 0, nil
	}
	candidates := maps.Clone(a.starts)
	for raw := range a.open {
		if _, ok := candidates[raw]; !ok {
			candidates[raw] = time.Time{}
		}
	}
	a.mu.Unlock()

	// Re-resolve aliases and earlier history. Both can arrive after a send.
	unique := make(map[string]domainChatStorage.PacingChatStart, len(candidates))
	for raw, at := range candidates {
		jid, err := types.ParseJID(raw)
		if err != nil {
			return "", 0, 0, err
		}
		phone, lid, err := pacedChat(ctx, client, jid)
		if err != nil {
			return "", 0, 0, err
		}
		prior := unique[phone]
		if prior.At.IsZero() || (!at.IsZero() && at.Before(prior.At)) {
			unique[phone] = domainChatStorage.PacingChatStart{Chat: phone, Alias: lid, At: at}
		}
	}
	if len(unique) < limit {
		return key, 0, 0, nil
	}
	confirmed := make([]domainChatStorage.PacingChatStart, 0, len(unique))
	for _, candidate := range unique {
		if !candidate.At.IsZero() {
			confirmed = append(confirmed, candidate)
		}
	}
	used, err := repo.CountChatStarts(ctx, deviceID, confirmed)
	return key, used, len(unique) - len(confirmed), err
}

// Called with the account lock held. A late result cannot release a newer day's hold.
func (h *PacingHold) releaseDaily() {
	a := h.account
	if !a.day.Equal(h.day) {
		return
	}
	if !h.replay {
		a.pending--
	}
	if h.chat != "" {
		if a.open[h.chat]--; a.open[h.chat] == 0 {
			delete(a.open, h.chat)
		}
	}
}

// Finish charges each dispatch for a minute but counts a repeated message ID
// only once toward the daily allowance.
func (h *PacingHold) Finish(resp whatsmeow.SendResponse, err error) {
	if h == nil {
		return
	}
	at := h.settle(resp, err)
	if h.slotID != "" {
		finishSendSlot(h.repo, h.slotID, resp.ID, at)
	}
}

// A timed-out send still needs a durable outcome. An interrupted write
// leaves a pending slot for recovery, never a reason to resend.
func finishSendSlot(repo domainChatStorage.SendPacingStore, slotID, messageID string, at time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := repo.FinishSendSlot(ctx, slotID, messageID, at); err != nil {
		logrus.WithError(err).Warn("failed to settle send pacing slot")
	}
}

func (h *PacingHold) settle(resp whatsmeow.SendResponse, err error) (at time.Time) {
	account := h.account
	account.mu.Lock()
	defer account.mu.Unlock()
	unsent := false
	switch {
	case err == nil:
		account.refusals, account.pausedUntil = 0, time.Time{}
	case errors.Is(err, whatsmeow.ErrServerReturnedError):
		account.refusals++
		if account.refusals >= PacingBreakerThreshold {
			account.refusals = 0
			account.pausedUntil = h.pacing.now().Add(PacingBreakerCooldown)
		}
	// SendMessage sets ID before group/LID lookup, then Chat and Sender before dispatch.
	case err == ErrSendExpired, err == whatsmeow.ErrNotLoggedIn, err == whatsmeow.ErrClientIsNil, err == whatsmeow.ErrRecipientADJID,
		err == whatsmeow.ErrNoPermissionInGroup,
		resp.ID != "" && resp.Chat.IsEmpty() && resp.Sender.IsEmpty():
		unsent = true
	}
	if h.slotID != "" {
		account.inFlight--
		if !unsent {
			delete(account.phone, resp.ID)
			at = h.pacing.now().UTC()
			account.recent = append(account.recent, at)
		}
	}
	// The first ACK after midnight may precede the first reservation.
	// Charge the day of the stored row without releasing a newer hold.
	ackDay := resp.Timestamp.UTC().Truncate(utcDay)
	if err == nil && ackDay.After(account.day) && ackDay.Equal(h.pacing.now().UTC().Truncate(utcDay)) {
		account.start(ackDay)
	}
	h.releaseDaily()
	if !account.day.Equal(h.day) && (err != nil || !ackDay.Equal(account.day)) {
		return at
	}
	if h.chat != "" {
		account.settled++
	}
	if unsent {
		return at
	}
	if resp.ID != "" {
		account.seen[resp.ID] = struct{}{}
	} else if !h.replay {
		account.unknown++
	}
	if h.chat != "" {
		at := resp.Timestamp
		if at.IsZero() {
			at = h.pacing.now()
		}
		account.noteStart(h.chat, at)
	}
	return at
}
