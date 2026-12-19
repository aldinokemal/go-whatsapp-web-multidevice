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
	mu sync.Mutex
	pacedDay
	refusals    int // consecutive sends WhatsApp refused
	pausedUntil time.Time
}

// pacedDay starts empty at every UTC midnight.
type pacedDay struct {
	day      time.Time
	sends    int            // open holds
	stored   int            // stored sends at the last count
	newChats map[string]int // today's conversations, including outstanding reservations
}

type PacingHold struct {
	pacing  *SendPacing
	account *pacedAccount
	day     time.Time
	chat    string // set when the send is to a conversation begun today
	closed  bool   // guarded by the account lock
}

func (p *SendPacing) account(jid string) *pacedAccount {
	p.mu.Lock()
	defer p.mu.Unlock()
	account := p.accounts[jid]
	if account == nil {
		account = &pacedAccount{}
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
	deviceID := sender.JID()
	if deviceID == "" {
		return nil, domainChatStorage.ErrMissingDeviceContext
	}
	account := p.account(deviceID)
	account.mu.Lock()
	defer account.mu.Unlock()
	// Read the clock under the lock. A send that waited across midnight with
	// yesterday's date would reopen that day and drop today's holds.
	now := p.now().UTC()
	day := now.Truncate(utcDay)
	refuse := func(until time.Time, reason string, args ...any) (*PacingHold, error) {
		return nil, pkgError.SendPacingError{Reason: fmt.Sprintf(reason, args...), RetryAfter: until.Sub(now)}
	}
	if now.Before(account.pausedUntil) {
		return refuse(account.pausedUntil, "WhatsApp refused %d sends in a row, so this account is paused", PacingBreakerThreshold)
	}
	if !account.day.Equal(day) {
		account.pacedDay = pacedDay{day: day}
	}
	// The slot's creation time survives logout and pairing another account.
	age := int(day.Sub(sender.CreatedAt().UTC().Truncate(utcDay)) / utcDay)
	limit := config.SendPacingLimit(config.SendPacingDailyLimits, age)
	spent := func() (*PacingHold, error) {
		return refuse(day.Add(utcDay), "the daily allowance of %d sends is used up", limit)
	}
	// Include in-flight sends so refusals at the limit do not scan the day's rows.
	if account.stored+account.sends >= limit {
		return spent()
	}
	var chat string
	if len(config.SendPacingNewChatLimits) > 0 && isPrivateChat(recipient) {
		client := sender.GetClient()
		if account.newChats == nil {
			chats, err := restoreStartedChats(ctx, repo, client, deviceID, day)
			if err != nil {
				return nil, err
			}
			account.newChats = chats
		}
		key, alias, err := pacedChat(ctx, client, recipient)
		if err != nil {
			return nil, err
		}
		if account.newChats[key] == 0 {
			known, err := repo.HasChatHistory(ctx, deviceID, key, alias, time.Time{})
			if err != nil {
				return nil, err
			}
			if known {
				key = ""
			} else if chatLimit := config.SendPacingLimit(config.SendPacingNewChatLimits, age); len(account.newChats) >= chatLimit {
				return refuse(day.Add(utcDay), "the daily allowance of %d new conversations is used up", chatLimit)
			}
		}
		chat = key
	}
	sent, err := repo.CountSentSince(ctx, deviceID, day)
	if err != nil {
		return nil, err
	}
	// A revoke or a cleared chat deletes rows, but those messages were sent:
	// the day's count never goes down.
	account.stored = max(account.stored, sent)
	if account.stored+account.sends >= limit {
		return spent()
	}
	if chat != "" {
		account.newChats[chat]++
	}
	account.sends++
	return &PacingHold{pacing: p, account: account, day: day, chat: chat}, nil
}

// A message can be stored under either key. Prefer the phone as the shared key.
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

// SQL knows each chat key separately. Exclude replies to the other key and
// merge the two keys before applying the cap, including after a restart.
func restoreStartedChats(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, deviceID string, day time.Time) (map[string]int, error) {
	starts, err := repo.ChatStartsSince(ctx, deviceID, day)
	if err != nil {
		return nil, err
	}
	chats := make(map[string]int, len(starts))
	for raw, at := range starts {
		jid, err := types.ParseJID(raw)
		if err != nil {
			return nil, err
		}
		key, alias, err := pacedChat(ctx, client, jid)
		if err != nil {
			return nil, err
		}
		if alias != "" {
			known, err := repo.HasChatHistory(ctx, deviceID, key, alias, at)
			if err != nil {
				return nil, err
			}
			if known {
				continue
			}
		}
		chats[key] = 1
	}
	return chats, nil
}

func (h *PacingHold) dropLocked(unsent bool) {
	account := h.account
	if h.closed || !account.day.Equal(h.day) {
		return
	}
	h.closed = true
	account.sends--
	if !unsent {
		// Its row counts from here on, also once the row is deleted.
		account.stored++
		return
	}
	if h.chat == "" {
		return
	}
	if account.newChats[h.chat]--; account.newChats[h.chat] <= 0 {
		delete(account.newChats, h.chat)
	}
}

// Store transfers the hold to its row under the same lock as the count.
// A failed chat refresh leaves the message row intact.
func (h *PacingHold) Store(save func() error) error {
	if h == nil {
		return save()
	}
	h.account.mu.Lock()
	defer h.account.mu.Unlock()
	err := save()
	if !errors.Is(err, ErrStoreSentMessage) {
		h.dropLocked(false)
	}
	return err
}

// Finish records the outcome before GOWA normalizes WhatsApp errors. Only
// server refusals affect the breaker. Uncertain delivery keeps the hold.
func (h *PacingHold) Finish(resp whatsmeow.SendResponse, err error) {
	if h == nil {
		return
	}
	account := h.account
	account.mu.Lock()
	defer account.mu.Unlock()
	switch {
	case err == nil:
		account.refusals, account.pausedUntil = 0, time.Time{}
	case errors.Is(err, whatsmeow.ErrServerReturnedError):
		account.refusals++
		if account.refusals >= PacingBreakerThreshold {
			account.refusals = 0
			account.pausedUntil = h.pacing.now().Add(PacingBreakerCooldown)
		}
	// Pinned SendMessage validates the client and recipient, then sets ID
	// before group/LID lookup. It sets Chat and Sender before writing a frame.
	case err == whatsmeow.ErrNotLoggedIn || err == whatsmeow.ErrClientIsNil || err == whatsmeow.ErrRecipientADJID,
		resp.ID != "" && resp.Chat.IsEmpty() && resp.Sender.IsEmpty():
		h.dropLocked(true)
	}
}
