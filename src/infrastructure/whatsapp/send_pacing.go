package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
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
	recent      []time.Time // Reservations and outcomes in the last minute, even across UTC midnight.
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
	pacing     *SendPacing
	account    *pacedAccount
	day        time.Time
	chat       string
	replay     bool
	reservedAt time.Time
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

// Serialize admissions per account, but never hold the settlement lock during
// storage reads. A sender that already got an ACK can always finish its write.
func (p *SendPacing) Reserve(ctx context.Context, repo domainChatStorage.SendPacingStore, sender *DeviceInstance, recipient types.JID) (*PacingHold, error) {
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
	for ctx.Err() == nil {
		a.mu.Lock()
		now := p.now().UTC()
		// The first admission owns the gate and has no outstanding holds.
		// Restore only once so an outgoing echo never costs a second place.
		if perMinute := config.SendPacingPerMinute; perMinute > 0 && a.day.IsZero() {
			a.mu.Unlock()
			recent, err := repo.RecentSendTimes(ctx, deviceID, now.Add(-time.Minute), perMinute)
			if err != nil {
				return nil, err
			}
			now = p.now().UTC()
			// A clock ahead of ours must not extend the wait past a minute.
			for i, at := range recent {
				if at.After(now) {
					recent[i] = now
				}
			}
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
		changed := a.settled
		a.mu.Unlock()
		if limited != nil && (!refresh || pinned == "") {
			return nil, limited
		}
		if refresh {
			if err := a.restore(ctx, repo, deviceID, day, revision); err != nil {
				return nil, err
			}
			continue
		}
		var chat string
		var used, held, chatLimit int
		if len(config.SendPacingNewChatLimits) > 0 && isPrivateChat(recipient) {
			chatLimit = config.SendPacingLimit(config.SendPacingNewChatLimits, age)
			var err error
			chat, used, held, err = a.checkChat(ctx, repo, client, deviceID, recipient, chatLimit)
			if err != nil {
				return nil, err
			}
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
		// An actual retry uses dispatch capacity even when its ID already
		// counts for the day. Cached receipts return before Reserve.
		if config.SendPacingPerMinute > 0 {
			a.recent = append(a.recent, now)
		}
		return &PacingHold{pacing: p, account: a, day: day, chat: chat, replay: replay, reservedAt: now}, nil
	}
	return nil, ctx.Err()
}

// Limited returns the current minute or breaker wait without reserving a place.
// Workers use it to skip preparing media that Reserve would refuse.
func (p *SendPacing) Limited(account string) error {
	if !config.SendPacingEnabled {
		return nil
	}
	a := p.account(account)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.limitError(p.now().UTC(), math.MaxInt, "")
}

// Read the day's rows once, then only after a linked send or history import.
func (a *pacedAccount) restore(ctx context.Context, repo domainChatStorage.SendPacingStore, deviceID string, day time.Time, revision uint64) error {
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.day.Equal(day) {
		return nil
	}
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

func (a *pacedAccount) limitError(now time.Time, limit int, pinned string) error {
	if now.Before(a.pausedUntil) {
		return pkgError.SendPacingError{Reason: fmt.Sprintf("WhatsApp refused %d sends in a row, so this account is paused", PacingBreakerThreshold), RetryAfter: a.pausedUntil.Sub(now)}
	}
	_, counted := a.seen[pinned]
	charged := len(a.seen) + a.unknown
	if (!counted || pinned == "") && charged+a.pending >= limit {
		return a.quotaError(now, charged < limit, limit, "sends")
	}
	if perMinute := config.SendPacingPerMinute; perMinute > 0 {
		cutoff := now.Add(-time.Minute)
		for len(a.recent) > 0 && !a.recent[0].After(cutoff) {
			a.recent = a.recent[1:]
		}
		if over := len(a.recent) - perMinute; over >= 0 {
			return pkgError.SendPacingError{
				Reason:     fmt.Sprintf("the limit of %d sends per minute is reached", perMinute),
				RetryAfter: a.recent[over].Add(time.Minute).Sub(now),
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

// Finish accounts for the message ID before storage. A repair, linked-device
// echo or retry with the same ID must not cost a second send.
func (h *PacingHold) Finish(resp whatsmeow.SendResponse, err error) {
	if h == nil {
		return
	}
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
		resp.ID != "" && resp.Chat.IsEmpty() && resp.Sender.IsEmpty():
		unsent = true
	}
	if i := slices.Index(account.recent, h.reservedAt); i >= 0 {
		account.recent = slices.Delete(account.recent, i, i+1)
	}
	// whatsmeow sends one message at a time, so a reservation can wait long
	// before it leaves. Count the minute from the outcome.
	if !unsent && config.SendPacingPerMinute > 0 {
		account.recent = append(account.recent, h.pacing.now().UTC())
	}
	// The first ACK after midnight may precede the first reservation.
	// Charge the day of the stored row without releasing a newer hold.
	ackDay := resp.Timestamp.UTC().Truncate(utcDay)
	if err == nil && ackDay.After(account.day) && ackDay.Equal(h.pacing.now().UTC().Truncate(utcDay)) {
		account.start(ackDay)
	}
	if account.day.Equal(h.day) {
		if !h.replay {
			account.pending--
		}
		if h.chat != "" {
			if account.open[h.chat]--; account.open[h.chat] == 0 {
				delete(account.open, h.chat)
			}
		}
	} else if err != nil || !ackDay.Equal(account.day) {
		return
	}
	if h.chat != "" {
		account.settled++
	}
	if unsent {
		return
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
}
