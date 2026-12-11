package usecase

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestIdempotentMessageIDShape(t *testing.T) {
	id := idempotentMessageID("628111@s.whatsapp.net", "order-42")
	if len(id) != 22 || id[:4] != whatsmeow.WebMessageIDPrefix {
		t.Fatalf("id %q does not look like a whatsmeow web id", id)
	}
	if id != idempotentMessageID("628111@s.whatsapp.net", "order-42") {
		t.Fatal("the same key must give the same id")
	}
	if id == idempotentMessageID("628222@s.whatsapp.net", "order-42") || id == idempotentMessageID("628111@s.whatsapp.net", "order-43") {
		t.Fatal("the id must depend on the account and the key")
	}
}

func TestSendAndStoreIdempotencyKeySendsOnce(t *testing.T) {
	sendIdempotency.mu.Lock()
	sendIdempotency.sent = map[string]sentRecord{}
	sendIdempotency.mu.Unlock()

	repo := newScopeFixture(t).repo
	jid, _ := types.ParseJID(scopeDeviceA)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	recipient, _ := types.ParseJID("628333333333@s.whatsapp.net")

	var sends atomic.Int32
	var sentIDs sync.Map
	service := NewSendService(nil, repo).(*serviceSend)
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, to types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends.Add(1)
		time.Sleep(20 * time.Millisecond) // let a concurrent duplicate arrive mid-send
		id := extra[0].ID
		sentIDs.Store(id, true)
		return whatsmeow.SendResponse{ID: id, Timestamp: time.Unix(1700000000, 0)}, nil
	}

	ctx := whatsapp.ContextWithIdempotencyKey(context.Background(), "order-42")
	msg := &waE2E.Message{Conversation: proto.String("hello")}

	var wg sync.WaitGroup
	results := make([]whatsmeow.SendResponse, 3)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := service.wrapSendMessage(ctx, client, recipient, msg, "hello")
			if err != nil {
				t.Errorf("send %d: %v", i, err)
			}
			results[i] = resp
		}()
	}
	wg.Wait()

	want := idempotentMessageID(jid.ToNonAD().String(), "order-42")
	if sends.Load() != 1 {
		t.Fatalf("sends = %d, want 1", sends.Load())
	}
	for i, resp := range results {
		if resp.ID != want {
			t.Fatalf("result %d id = %q, want %q", i, resp.ID, want)
		}
	}

	// After a restart only chat storage remembers the send.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if stored, _ := repo.GetMessageByIDAndDevice(jid.ToNonAD().String(), string(want)); stored != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sent message was not stored")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sendIdempotency.mu.Lock()
	sendIdempotency.sent = map[string]sentRecord{}
	sendIdempotency.mu.Unlock()
	if resp, err := service.wrapSendMessage(ctx, client, recipient, msg, "hello"); err != nil || resp.ID != want {
		t.Fatalf("replay from storage = %+v, %v", resp, err)
	}
	if sends.Load() != 1 {
		t.Fatalf("sends after storage replay = %d, want 1", sends.Load())
	}

	// A different key sends again, and so does a send without one.
	if _, err := service.wrapSendMessage(whatsapp.ContextWithIdempotencyKey(context.Background(), "order-43"), client, recipient, msg, "hello"); err != nil {
		t.Fatal(err)
	}
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		if len(extra) != 0 {
			t.Errorf("a send without a key must not pin an id: %+v", extra)
		}
		sends.Add(1)
		return whatsmeow.SendResponse{ID: "random", Timestamp: time.Now()}, nil
	}
	if _, err := service.wrapSendMessage(context.Background(), client, recipient, msg, "hello"); err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 3 {
		t.Fatalf("sends = %d, want 3", sends.Load())
	}
}

func TestIdempotencyKeyReusedForAnotherRecipientIsRejected(t *testing.T) {
	sendIdempotency.mu.Lock()
	sendIdempotency.sent = map[string]sentRecord{}
	sendIdempotency.mu.Unlock()

	jid, _ := types.ParseJID(scopeDeviceA)
	client := &whatsmeow.Client{Store: &store.Device{ID: &jid}}
	customer, _ := types.ParseJID("628333333333@s.whatsapp.net")
	merchant, _ := types.ParseJID("628444444444@s.whatsapp.net")
	var sends atomic.Int32
	service := NewSendService(nil, newScopeFixture(t).repo).(*serviceSend)
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends.Add(1)
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: time.Now()}, nil
	}
	ctx := whatsapp.ContextWithIdempotencyKey(context.Background(), "order-42")
	msg := &waE2E.Message{Conversation: proto.String("hello")}

	if _, err := service.wrapSendMessage(ctx, client, customer, msg, "hello"); err != nil {
		t.Fatal(err)
	}
	_, err := service.wrapSendMessage(ctx, client, merchant, msg, "hello")
	var reused pkgError.IdempotencyKeyReusedError
	if !errors.As(err, &reused) || reused.StatusCode() != 409 {
		t.Fatalf("expected IDEMPOTENCY_KEY_REUSED, got %v", err)
	}
	if sends.Load() != 1 {
		t.Fatalf("sends = %d, want 1", sends.Load())
	}
}

func TestIdempotencyCacheSweepsExpiredRecords(t *testing.T) {
	guard := &idempotencyGuard{inflight: map[string]chan struct{}{}, sent: map[string]sentRecord{}}
	start := time.Unix(1700000000, 0)
	guard.remember("old", "a", whatsmeow.SendResponse{ID: "1"}, start)
	// Within the sweep interval the expired record is not scanned yet...
	guard.remember("new", "a", whatsmeow.SendResponse{ID: "2"}, start.Add(30*time.Second))
	if len(guard.sent) != 2 {
		t.Fatalf("records = %d, want 2", len(guard.sent))
	}
	// ...but a later write past its expiry drops it.
	guard.remember("newer", "a", whatsmeow.SendResponse{ID: "3"}, start.Add(idempotencyWindow+time.Minute))
	if _, ok := guard.sent["old"]; ok {
		t.Fatal("expired record was not swept")
	}
}
