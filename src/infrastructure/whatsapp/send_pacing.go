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
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Fixed until someone needs them changed.
const (
	PacingBreakerThreshold = 5
	PacingBreakerCooldown  = 15 * time.Minute
)

const utcDay = 24 * time.Hour

// SendPacing is the opt-in gate in front of every sendAndStore dispatch and
// every auto-reply. It caps what one paired account sends per UTC day and how
// many of those sends start a direct conversation, and pauses an account
// WhatsApp keeps refusing. Stored messages are the count, so a restart loses
// nothing but open holds.
type SendPacing struct {
	mu       sync.Mutex
	accounts map[string]*pacedAccount
	now      func() time.Time
}

// Pacing is the one gate of this process. The holds and the breaker only
// work when every paced send of an account goes through the same one.
var Pacing = NewSendPacing(time.Now)

func NewSendPacing(now func() time.Time) *SendPacing {
	return &SendPacing{now: now}
}

// pacedAccount holds what storage cannot answer yet: sends in flight, sends
// that may have reached WhatsApp without leaving a row, and the conversations
// started since storage was last asked.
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
	seeded   bool           // started was read for this day
	started  int            // conversations begun today before that read
	newChats map[string]int // conversations begun since, with their holds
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
		if p.accounts == nil {
			p.accounts = make(map[string]*pacedAccount)
		}
		account = &pacedAccount{}
		p.accounts[jid] = account
	}
	return account
}

// Reserve admits one send or refuses it with a SendPacingError. The account
// lock spans the storage reads, so concurrent sends cannot pass a cap together.
// A failed read stops the send, as an unknown count must not admit it.
func (p *SendPacing) Reserve(ctx context.Context, repo domainChatStorage.SendPacingStore, client *whatsmeow.Client, sender *DeviceInstance, recipient types.JID) (*PacingHold, error) {
	if !config.SendPacingEnabled {
		return nil, nil
	}
	account := p.account(sender.JID())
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
	// A spent day stays spent, so repeated refusals cost no storage read. The
	// count is kept, not the verdict: two slots paired to one account can have
	// different allowances.
	if account.stored >= limit {
		return spent()
	}
	// The conversation cap goes first. Its lookup stays inside one chat, while
	// the daily count reads the day's rows, on SQLite those of every account.
	// This way only a send that is about to leave pays for that read.
	var chat string
	if len(config.SendPacingNewChatLimits) > 0 {
		// Read before the day's first send. A later read could count a reply
		// stored under the contact's other key as a new conversation.
		if !account.seeded {
			started, err := repo.CountChatsStartedSince(ctx, sender.JID(), day)
			if err != nil {
				return nil, err
			}
			account.started, account.seeded = started, true
		}
		if recipient.Server == types.DefaultUserServer || recipient.Server == types.HiddenUserServer {
			key, keys, err := pacedChat(ctx, client, recipient)
			if err != nil {
				return nil, err
			}
			if account.newChats[key] == 0 {
				known, err := repo.HasChatHistory(ctx, sender.JID(), keys...)
				if err != nil {
					return nil, err
				}
				newChats := config.SendPacingLimit(config.SendPacingNewChatLimits, age)
				if known {
					key = ""
				} else if account.started+len(account.newChats) >= newChats {
					return refuse(day.Add(utcDay), "the daily allowance of %d new conversations is used up", newChats)
				}
			}
			chat = key
		}
	}
	sent, err := repo.CountSentSince(ctx, sender.JID(), day)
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
		if account.newChats == nil {
			account.newChats = make(map[string]int)
		}
		account.newChats[chat]++
	}
	account.sends++
	return &PacingHold{pacing: p, account: account, day: day, chat: chat}, nil
}

// pacedChat returns the keys a direct chat can be stored under, and the one
// its hold uses: the phone number when it is known, so both spellings of a
// contact share a hold.
func pacedChat(ctx context.Context, client *whatsmeow.Client, recipient types.JID) (string, []string, error) {
	var lids store.LIDStore
	if client != nil && client.Store != nil {
		lids = client.Store.LIDs
	}
	chat := recipient.ToNonAD()
	other, err := CounterpartJID(ctx, lids, chat)
	if err != nil {
		return "", nil, err
	}
	keys := []string{chat.String()}
	if !other.IsEmpty() {
		other = other.ToNonAD()
		keys = append(keys, other.String())
		if other.Server == types.DefaultUserServer {
			chat = other
		}
	}
	return chat.String(), keys, nil
}

// drop closes the hold on a send. The conversation it began stays counted
// unless the message provably never left.
func (h *PacingHold) drop(unsent bool) {
	h.account.mu.Lock()
	defer h.account.mu.Unlock()
	h.dropLocked(unsent)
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

// Store runs one attempt to save the sent message and hands the send over to
// its row, which counts from then on. The account lock spans both: a count
// that saw the new row next to its open hold would refuse a send the
// allowance still covers. Only ErrStoreSentMessage means the row is missing: a
// later failure, such as the chat refresh, leaves it behind. A send that is
// never stored keeps its hold until the UTC day ends.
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

// Failed settles a send without an acknowledgement. Only a refusal by WhatsApp
// (463 or another server-returned error) moves the breaker. Validation, client
// and connection errors say nothing about the account.
func (h *PacingHold) Failed(err error, unsent bool) {
	if h == nil {
		return
	}
	if unsent {
		h.drop(true)
		return
	}
	if !errors.Is(err, whatsmeow.ErrServerReturnedError) {
		return
	}
	account := h.account
	account.mu.Lock()
	defer account.mu.Unlock()
	if account.refusals++; account.refusals >= PacingBreakerThreshold {
		account.refusals = 0
		account.pausedUntil = h.pacing.now().Add(PacingBreakerCooldown)
	}
}

// Sent closes the breaker: WhatsApp accepted a message from this account.
func (h *PacingHold) Sent() {
	if h == nil {
		return
	}
	account := h.account
	account.mu.Lock()
	defer account.mu.Unlock()
	account.refusals, account.pausedUntil = 0, time.Time{}
}
