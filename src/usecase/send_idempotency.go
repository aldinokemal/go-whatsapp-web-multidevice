package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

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
	resp            whatsmeow.SendResponse
	recipient       string
	expires         time.Time
	animatedSticker bool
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

func (g *idempotencyGuard) remember(id string, rec sentRecord, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// At capacity, still sweep at most once a minute, not on every send.
	if now.After(g.nextSweep) {
		for key, rec := range g.sent {
			if now.After(rec.expires) {
				delete(g.sent, key)
			}
		}
		g.nextSweep = now.Add(idempotencySweepInterval)
	}
	// Evict one record at capacity. History still covers evicted sends.
	if len(g.sent) >= maxIdempotencyRecords {
		for key := range g.sent {
			delete(g.sent, key)
			break
		}
	}
	rec.expires = now.Add(idempotencyWindow)
	g.sent[id] = rec
}

func keyedMessage(ctx context.Context, client *whatsmeow.Client) (string, types.MessageID) {
	key := whatsapp.IdempotencyKeyFromContext(ctx)
	if key == "" || client == nil || client.Store == nil || client.Store.ID == nil {
		return "", ""
	}
	account := client.Store.ID.ToNonAD().String()
	return account, idempotentMessageID(account, key)
}

// Check for completed sends before preparing media. A concurrent send may
// finish during preparation, so beginIdempotentSend checks again under the lock.
func (service *serviceSend) completedSend(ctx context.Context, client *whatsmeow.Client, recipient types.JID) (*sentRecord, error) {
	account, id := keyedMessage(ctx, client)
	if id == "" {
		return nil, nil
	}
	return priorIdempotentSend(service.chatStorageRepo, account, id, recipient)
}

func priorIdempotentSend(repo messageLookup, account string, id types.MessageID, recipient types.JID) (*sentRecord, error) {
	if rec, ok := sendIdempotency.lookup(account+"/"+id, time.Now()); ok {
		if rec.recipient != recipient.String() {
			return nil, pkgError.IdempotencyKeyReusedError("Idempotency-Key was already used for a send to a different recipient")
		}
		metrics.Inc(metrics.IdempotentReplays)
		return &rec, nil
	}
	if repo == nil {
		return nil, nil
	}
	stored, err := repo.GetMessageByIDAndDevice(account, id)
	if err != nil {
		return nil, fmt.Errorf("check prior send: %w", err)
	}
	if stored == nil || !stored.IsFromMe {
		return nil, nil
	}
	// Stored chat JIDs may have been normalized from a LID or device JID.
	metrics.Inc(metrics.IdempotentReplays)
	return &sentRecord{resp: whatsmeow.SendResponse{ID: id, Timestamp: stored.Timestamp}, animatedSticker: stored.Content == animatedStickerContent}, nil
}

// beginIdempotentSend prepares a send that carries an Idempotency-Key. When a
// send with the same key already succeeded it returns that result and
// replayed=true; otherwise it returns ctx pinned to the derived id and a
// finish func the caller must call with the send's outcome.
func beginIdempotentSend(ctx context.Context, repo messageLookup, client *whatsmeow.Client, recipient types.JID, animatedSticker bool) (context.Context, whatsmeow.SendResponse, bool, func(*whatsmeow.SendResponse), error) {
	account, id := keyedMessage(ctx, client)
	if id == "" {
		return ctx, whatsmeow.SendResponse{}, false, func(*whatsmeow.SendResponse) {}, nil
	}
	guardKey := account + "/" + string(id)

	release, err := sendIdempotency.acquire(ctx, guardKey)
	if err != nil {
		return ctx, whatsmeow.SendResponse{}, false, nil, err
	}
	prior, err := priorIdempotentSend(repo, account, id, recipient)
	if err != nil {
		release()
		return ctx, whatsmeow.SendResponse{}, false, nil, err
	}
	if prior != nil {
		release()
		return ctx, prior.resp, true, nil, nil
	}
	finish := func(sent *whatsmeow.SendResponse) {
		if sent != nil {
			sendIdempotency.remember(guardKey, sentRecord{resp: *sent, recipient: recipient.String(), animatedSticker: animatedSticker}, time.Now())
		}
		release()
	}
	return whatsapp.ContextWithSendMessageID(ctx, string(id)), whatsmeow.SendResponse{}, false, finish, nil
}
