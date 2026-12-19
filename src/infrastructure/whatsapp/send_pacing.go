package whatsapp

import (
	"context"
	"errors"
	"fmt"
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

// SendPacing shares one daily allowance and breaker across an account's slots.
type SendPacing struct {
	mu       sync.Mutex
	accounts map[string]*pacedAccount
	now      func() time.Time
}

// Pacing serves both sendAndStore and automatic replies.
var Pacing = NewSendPacing(time.Now)

func NewSendPacing(now func() time.Time) *SendPacing {
	return &SendPacing{now: now, accounts: make(map[string]*pacedAccount)}
}

type pacedAccount struct {
	mu   sync.Mutex
	gate chan struct{}
	pacedDay
	refusals    int // consecutive sends WhatsApp refused
	pausedUntil time.Time
}

// pacedDay starts empty at every UTC midnight.
type pacedDay struct {
	day      time.Time
	pending  int                 // In flight.
	unknown  int                 // Uncertain delivery without a message ID.
	seen     map[string]struct{} // Distinct outgoing IDs, including rows deleted later.
	revision uint64
	loaded   bool
	newChats map[string]int // Positive for open holds, zero once the chat counts for the day.
}

func (d *pacedDay) start(day time.Time) {
	*d = pacedDay{day: day, seen: make(map[string]struct{}), newChats: make(map[string]int)}
}

type PacingHold struct {
	pacing  *SendPacing
	account *pacedAccount
	day     time.Time
	chat    string // set when the send is to a conversation begun today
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
	for ctx.Err() == nil {
		a.mu.Lock()
		now := p.now().UTC()
		day := now.Truncate(utcDay)
		age := int(day.Sub(pairedAt.UTC().Truncate(utcDay)) / utcDay)
		limit := config.SendPacingLimit(config.SendPacingDailyLimits, age)
		revision := repo.OutgoingRevision(deviceID)

		if !a.day.Equal(day) {
			a.start(day)
		}
		limited := a.limitError(now, limit)
		refresh := !a.loaded || a.revision != revision
		a.mu.Unlock()
		if limited != nil {
			return nil, limited
		}

		var ids []string
		var err error
		if refresh {
			ids, err = repo.SentIDsSince(ctx, deviceID, day)
			if err != nil {
				return nil, err
			}
		}
		var chat, alias string
		var starts map[string]string
		if len(config.SendPacingNewChatLimits) > 0 && isPrivateChat(recipient) {
			chat, alias, starts, err = readChatStarts(ctx, repo, client, deviceID, recipient, day)
			if err != nil {
				return nil, err
			}
		}
		a.mu.Lock()
		now = p.now().UTC()
		// Do not admit against a stale day or a concurrent linked-phone write.
		if !now.Truncate(utcDay).Equal(day) || revision != repo.OutgoingRevision(deviceID) {
			a.mu.Unlock()
			continue
		}
		defer a.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, id := range ids {
			a.seen[id] = struct{}{}
		}
		a.loaded, a.revision = true, revision
		if err := a.limitError(now, limit); err != nil {
			return nil, err
		}
		if chat != "" {
			chatLimit := config.SendPacingLimit(config.SendPacingNewChatLimits, age)
			chat, err = a.reserveChat(chat, alias, starts, chatLimit, now)
			if err != nil {
				return nil, err
			}
		}
		a.pending++
		return &PacingHold{pacing: p, account: a, day: day, chat: chat}, nil
	}
	return nil, ctx.Err()
}

func (a *pacedAccount) limitError(now time.Time, limit int) error {
	if now.Before(a.pausedUntil) {
		return pkgError.SendPacingError{Reason: fmt.Sprintf("WhatsApp refused %d sends in a row, so this account is paused", PacingBreakerThreshold), RetryAfter: a.pausedUntil.Sub(now)}
	}
	charged := len(a.seen) + a.unknown
	if charged+a.pending >= limit {
		return a.quotaError(now, charged < limit, limit, "sends")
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

func (d *pacedDay) reserveChat(key, alias string, starts map[string]string, limit int, now time.Time) (string, error) {
	if _, found := d.newChats[alias]; found {
		key = alias
	}
	if holds, found := d.newChats[key]; found {
		if holds == 0 {
			return "", nil
		}
	} else {
		// Union stored starts with local reservations and ACKs not yet stored.
		for phone, lid := range starts {
			if _, found := d.newChats[lid]; found {
				delete(starts, phone)
				starts[lid] = ""
			}
		}
		charged := len(starts)
		pending := 0
		for local, holds := range d.newChats {
			if _, stored := starts[local]; stored {
				continue
			}
			if holds > 0 {
				pending++
			} else {
				charged++
			}
		}
		if charged+pending >= limit {
			return "", d.quotaError(now, charged < limit, limit, "new conversations")
		}
	}
	d.newChats[key]++
	return key, nil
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

// Only a new recipient needs a count. Rebuild the stored starts from current
// history because an earlier incoming message or a LID mapping can arrive late.
func readChatStarts(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string, recipient types.JID, day time.Time) (string, string, map[string]string, error) {
	key, alias, err := pacedChat(ctx, client, recipient)
	if err != nil {
		return "", "", nil, err
	}
	known, err := repo.HasChatHistory(ctx, deviceID, key, alias, time.Time{})
	if err != nil || known {
		return "", "", nil, err
	}
	rows, err := repo.ChatStartsSince(ctx, deviceID, day)
	if err != nil {
		return "", "", nil, err
	}
	starts := make(map[string]string, len(rows))
	for raw, at := range rows {
		jid, err := types.ParseJID(raw)
		if err != nil {
			return "", "", nil, err
		}
		phone, lid, err := pacedChat(ctx, client, jid)
		if err != nil {
			return "", "", nil, err
		}
		if lid != "" {
			known, err := repo.HasChatHistory(ctx, deviceID, phone, lid, at)
			if err != nil {
				return "", "", nil, err
			}
			if known {
				continue
			}
		}
		starts[phone] = lid
	}
	return key, alias, starts, nil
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
	case err == whatsmeow.ErrNotLoggedIn || err == whatsmeow.ErrClientIsNil || err == whatsmeow.ErrRecipientADJID,
		resp.ID != "" && resp.Chat.IsEmpty() && resp.Sender.IsEmpty():
		unsent = true
	}
	// The first ACK after midnight may precede the first reservation.
	// Charge the day of the stored row without releasing a newer hold.
	ackDay := resp.Timestamp.UTC().Truncate(utcDay)
	if err == nil && ackDay.After(account.day) && ackDay.Equal(h.pacing.now().UTC().Truncate(utcDay)) {
		account.start(ackDay)
	}
	if !account.day.Equal(h.day) {
		if err != nil || !ackDay.Equal(account.day) {
			return
		}
	} else {
		account.pending--
	}
	if !unsent {
		if resp.ID == "" {
			account.unknown++
		} else {
			account.seen[resp.ID] = struct{}{}
		}
		if h.chat != "" {
			account.newChats[h.chat] = 0
		}
	} else if account.newChats[h.chat] > 0 {
		if account.newChats[h.chat]--; account.newChats[h.chat] == 0 {
			delete(account.newChats, h.chat)
		}
	}
}
