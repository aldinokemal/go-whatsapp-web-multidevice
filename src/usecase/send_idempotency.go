package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/metrics"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// idempotencyWindow is how long a send is remembered in memory. After a
// restart, or past this window, chat storage still answers when it is on.
const idempotencyWindow = 24 * time.Hour

// idempotentMessageID derives the WhatsApp message id for an Idempotency-Key.
// It has whatsmeow's web id shape (3EB0 + 18 hex digits) and is scoped to the
// sending account, so the same key on two accounts sends two messages.
func idempotentMessageID(account, key string) types.MessageID {
	sum := sha256.Sum256([]byte("gowa-idempotency\x00" + account + "\x00" + key))
	return whatsmeow.WebMessageIDPrefix + types.MessageID(strings.ToUpper(hex.EncodeToString(sum[:9])))
}

// maxIdempotencyRecords bounds the in-memory cache; chat storage still answers
// for evicted keys when it is on.
const maxIdempotencyRecords = 100_000

// idempotencySweepInterval spaces out full scans for expired records.
const idempotencySweepInterval = time.Minute

type sentRecord struct {
	resp      whatsmeow.SendResponse
	recipient string
	expires   time.Time
}

// idempotencyGuard serialises sends that share a message id and remembers
// the ones that succeeded.
type idempotencyGuard struct {
	mu        sync.Mutex
	inflight  map[string]chan struct{}
	sent      map[string]sentRecord
	nextSweep time.Time
}

var sendIdempotency = &idempotencyGuard{inflight: map[string]chan struct{}{}, sent: map[string]sentRecord{}}

// acquire waits until no other send holds id, then holds it.
func (g *idempotencyGuard) acquire(ctx context.Context, id string) (func(), error) {
	for {
		g.mu.Lock()
		wait, busy := g.inflight[id]
		if !busy {
			done := make(chan struct{})
			g.inflight[id] = done
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				delete(g.inflight, id)
				g.mu.Unlock()
				close(done)
			}, nil
		}
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (g *idempotencyGuard) lookup(id string, now time.Time) (sentRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.sent[id]
	if !ok || now.After(rec.expires) {
		return sentRecord{}, false
	}
	return rec, true
}

func (g *idempotencyGuard) remember(id, recipient string, resp whatsmeow.SendResponse, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Scan for expired records at most once a minute, or when the cache is full.
	if now.After(g.nextSweep) || len(g.sent) >= maxIdempotencyRecords {
		for key, rec := range g.sent {
			if now.After(rec.expires) {
				delete(g.sent, key)
			}
		}
		g.nextSweep = now.Add(idempotencySweepInterval)
	}
	// shortcut: past the cap an arbitrary live record is dropped; its key then
	// relies on chat storage. Track expiry order if the cap is reached in practice.
	for key := range g.sent {
		if len(g.sent) < maxIdempotencyRecords {
			break
		}
		delete(g.sent, key)
	}
	g.sent[id] = sentRecord{resp: resp, recipient: recipient, expires: now.Add(idempotencyWindow)}
}

// priorIdempotentSend finds an earlier send with this id: in memory first,
// then in chat storage, which also covers sends from before a restart. The
// recipient is known only for sends remembered in memory.
func priorIdempotentSend(repo domainChatStorage.IChatStorageRepository, account string, id types.MessageID) (whatsmeow.SendResponse, string, bool) {
	if rec, ok := sendIdempotency.lookup(account+"/"+string(id), time.Now()); ok {
		return rec.resp, rec.recipient, true
	}
	if repo == nil {
		return whatsmeow.SendResponse{}, "", false
	}
	stored, err := repo.GetMessageByIDAndDevice(account, string(id))
	if err != nil || stored == nil || !stored.IsFromMe {
		return whatsmeow.SendResponse{}, "", false
	}
	// Stored chat JIDs can be normalised (LID, device), so they are not compared.
	return whatsmeow.SendResponse{ID: id, Timestamp: stored.Timestamp}, "", true
}

// beginIdempotentSend prepares a send that carries an Idempotency-Key. When a
// send with the same key already succeeded it returns that result and
// replayed=true; otherwise it returns ctx pinned to the derived id and a
// finish func the caller must call with the send's outcome.
func beginIdempotentSend(ctx context.Context, repo domainChatStorage.IChatStorageRepository, client *whatsmeow.Client, recipient types.JID) (context.Context, whatsmeow.SendResponse, bool, func(*whatsmeow.SendResponse), error) {
	key := whatsapp.IdempotencyKeyFromContext(ctx)
	if key == "" || client == nil || client.Store == nil || client.Store.ID == nil {
		return ctx, whatsmeow.SendResponse{}, false, func(*whatsmeow.SendResponse) {}, nil
	}
	account := client.Store.ID.ToNonAD().String()
	id := idempotentMessageID(account, key)
	guardKey := account + "/" + string(id)

	release, err := sendIdempotency.acquire(ctx, guardKey)
	if err != nil {
		return ctx, whatsmeow.SendResponse{}, false, nil, err
	}
	if prior, priorRecipient, ok := priorIdempotentSend(repo, account, id); ok {
		release()
		if priorRecipient != "" && priorRecipient != recipient.String() {
			return ctx, whatsmeow.SendResponse{}, false, nil, pkgError.IdempotencyKeyReusedError(
				"Idempotency-Key was already used for a send to a different recipient")
		}
		metrics.Inc(metrics.IdempotentReplays)
		return ctx, prior, true, nil, nil
	}
	finish := func(sent *whatsmeow.SendResponse) {
		if sent != nil {
			sendIdempotency.remember(guardKey, recipient.String(), *sent, time.Now())
		}
		release()
	}
	return whatsapp.ContextWithSendMessageID(ctx, string(id)), whatsmeow.SendResponse{}, false, finish, nil
}
