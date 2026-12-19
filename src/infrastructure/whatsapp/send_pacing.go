package whatsapp

import (
	"context"
	"errors"
	"fmt"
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
	gate chan struct{}
	pacedDay
	refusals    int // consecutive sends WhatsApp refused
	pausedUntil time.Time
}

// pacedDay starts empty at every UTC midnight.
type pacedDay struct {
	day      time.Time
	pending  int                 // In flight or uncertain without an ID.
	seen     map[string]struct{} // Distinct outgoing IDs, including rows deleted later.
	revision uint64
	newChats map[string]int // Positive for open holds, zero once the chat counts for the day.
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

// Reserve admits one send or refuses it with a SendPacingError. The account
// lock spans the storage reads, so concurrent sends cannot pass a cap together.
// A failed read stops the send, as an unknown count must not admit it.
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
	account := p.account(deviceID)
	select {
	case account.gate <- struct{}{}:
		defer func() { <-account.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for ctx.Err() == nil {
		now := p.now().UTC()
		if now.Before(account.pausedUntil) {
			return nil, pkgError.SendPacingError{
				Reason:     fmt.Sprintf("WhatsApp refused %d sends in a row, so this account is paused", PacingBreakerThreshold),
				RetryAfter: account.pausedUntil.Sub(now),
			}
		}
		day := now.Truncate(utcDay)
		if !account.day.Equal(day) {
			account.pacedDay = pacedDay{day: day}
		}
		age := int(day.Sub(pairedAt.UTC().Truncate(utcDay)) / utcDay)
		limit := config.SendPacingLimit(config.SendPacingDailyLimits, age)
		if len(account.seen)+account.pending < limit {
			if err := account.refresh(ctx, repo, client, deviceID); err != nil {
				return nil, err
			}
		}
		var chat string
		spent := len(account.seen)+account.pending >= limit
		if !spent && len(config.SendPacingNewChatLimits) > 0 && isPrivateChat(recipient) {
			var err error
			chat, err = account.newChat(ctx, repo, client, deviceID, recipient)
			if err != nil {
				return nil, err
			}
		}

		// Storage may have taken us into a different UTC day. Recheck before
		// charging a reservation or computing a retry interval for the worker.
		now = p.now().UTC()
		if !now.Truncate(utcDay).Equal(day) || (!spent && account.revision != repo.OutgoingRevision(deviceID)) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		retry := day.Add(utcDay).Sub(now)
		if spent {
			return nil, pkgError.SendPacingError{Reason: fmt.Sprintf("the daily allowance of %d sends is used up", limit), RetryAfter: retry}
		}
		if chat != "" {
			chatLimit := config.SendPacingLimit(config.SendPacingNewChatLimits, age)
			if _, held := account.newChats[chat]; !held && len(account.newChats) >= chatLimit {
				return nil, pkgError.SendPacingError{Reason: fmt.Sprintf("the daily allowance of %d new conversations is used up", chatLimit), RetryAfter: retry}
			}
			account.newChats[chat]++
		}
		account.pending++
		return &PacingHold{pacing: p, account: account, day: day, chat: chat}, nil
	}
	return nil, ctx.Err()
}

// Reconcile phone sends on the first read and after live or imported outgoing
// messages. Read the revision first so a concurrent write triggers another pass.
func (d *pacedDay) refresh(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string) error {
	revision := repo.OutgoingRevision(deviceID)
	if d.seen != nil && d.revision == revision {
		return nil
	}
	ids, err := repo.SentIDsSince(ctx, deviceID, d.day)
	if err != nil {
		return err
	}
	if len(config.SendPacingNewChatLimits) > 0 {
		if d.newChats == nil {
			d.newChats = make(map[string]int)
		}
		if slices.ContainsFunc(ids, func(id string) bool { _, seen := d.seen[id]; return !seen }) {
			if err := d.restoreStartedChats(ctx, repo, client, deviceID); err != nil {
				return err
			}
		}
	}
	if d.seen == nil {
		d.seen = make(map[string]struct{}, len(ids))
	}
	for _, id := range ids {
		d.seen[id] = struct{}{}
	}
	d.revision = revision
	return nil
}

// Return a key only if this send may start a chat. Concurrent first sends
// share a reservation until one is acknowledged or they all fail locally.
func (d *pacedDay) newChat(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string, recipient types.JID) (string, error) {
	key, alias, err := d.pacedChat(ctx, client, recipient)
	if err != nil {
		return "", err
	}
	if holds, found := d.newChats[key]; found {
		if holds == 0 {
			return "", nil
		}
		return key, nil
	}
	known, err := repo.HasChatHistory(ctx, deviceID, key, alias, time.Time{})
	if err != nil || known {
		return "", err
	}
	return key, nil
}

// A message can be stored under either key. Prefer the phone as the shared key.
func (d *pacedDay) pacedChat(ctx context.Context, client *whatsmeow.Client, jid types.JID) (string, string, error) {
	jid = jid.ToNonAD()
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		return jid.String(), "", nil
	}
	other, err := client.Store.GetAltJID(ctx, jid)
	if other.Server == types.DefaultUserServer {
		jid, other = other.ToNonAD(), jid
	}
	key, alias := jid.String(), other.ToNonAD().String()
	// The LID may have been reserved before its phone mapping was known.
	if _, found := d.newChats[alias]; found {
		return alias, key, err
	}
	return key, alias, err
}

// SQL knows each chat key separately. Exclude replies to the other key and
// merge the two keys before applying the cap, including after a restart.
func (d *pacedDay) restoreStartedChats(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string) error {
	starts, err := repo.ChatStartsSince(ctx, deviceID, d.day)
	if err != nil {
		return err
	}
	for raw, at := range starts {
		jid, err := types.ParseJID(raw)
		if err != nil {
			return err
		}
		key, alias, err := d.pacedChat(ctx, client, jid)
		if err != nil {
			return err
		}
		if alias != "" {
			known, err := repo.HasChatHistory(ctx, deviceID, key, alias, at)
			if err != nil {
				return err
			}
			if known {
				continue
			}
		}
		d.newChats[key] = 0
	}
	return nil
}

// Finish accounts for the message ID before storage. A repair, linked-device
// echo or retry with the same ID must not cost a second send.
func (h *PacingHold) Finish(resp whatsmeow.SendResponse, err error) {
	if h == nil {
		return
	}
	account := h.account
	account.gate <- struct{}{}
	defer func() { <-account.gate }()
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
	if !account.day.Equal(h.day) {
		return
	}
	if unsent || resp.ID != "" {
		account.pending--
	}
	if !unsent && resp.ID != "" {
		account.seen[resp.ID] = struct{}{}
	}
	if h.chat != "" && account.newChats[h.chat] > 0 {
		if !unsent {
			account.newChats[h.chat] = 0
		} else if account.newChats[h.chat]--; account.newChats[h.chat] == 0 {
			delete(account.newChats, h.chat)
		}
	}
}
