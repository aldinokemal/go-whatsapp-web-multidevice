package usecase

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/stretchr/testify/require"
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

func TestIdempotencyUsesPairedAccountDuringRemoteLogout(t *testing.T) {
	account := types.NewADJID("12025550101", 0, 7)
	device := &store.Device{ID: &account, Container: &store.NoopStore{}}
	client := whatsmeow.NewClient(device, nil)
	slot := whatsapp.NewDeviceInstance("sales", client, nil)
	ctx := whatsapp.ContextWithIdempotencyKey(whatsapp.ContextWithDevice(t.Context(), slot), t.Name())
	service := NewSendService(nil)
	want := idempotentMessageID(account.ToNonAD().String(), t.Name())
	offline := errors.New("disconnected")
	var dispatched bool
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		dispatched = true
		require.Len(t, extra, 1)
		require.Equal(t, want, extra[0].ID)
		return whatsmeow.SendResponse{}, offline
	}
	checkSend := func() {
		t.Helper()
		dispatched = false
		_, err := service.wrapSendMessage(ctx, client, scopeMember, &waE2E.Message{}, "test")
		if dispatched {
			require.ErrorIs(t, err, offline)
		} else {
			require.ErrorIs(t, err, pkgError.ErrNotLoggedIn)
		}
	}

	// The library can clear its store before the slot receives LoggedOut.
	done := make(chan error, 1)
	go func() { done <- device.Delete(ctx) }()
	checkSend()
	require.NoError(t, <-done)
	checkSend()
}

func TestIdempotentMediaLookupRejectsReplacedClient(t *testing.T) {
	ctx := whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), t.Name())
	old := whatsapp.ClientFromContext(ctx)
	slot, _ := whatsapp.DeviceFromContext(ctx)
	slot.SetClient(whatsapp.ClientFromContext(scopeContext(scopeDeviceB)))
	_, err := NewSendService(nil).completedSend(ctx, old, scopeMember)
	require.ErrorIs(t, err, pkgError.ErrNotLoggedIn)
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
	service := NewSendService(repo)
	t.Cleanup(service.Wait)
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
	service.Wait()
	if stored, err := repo.GetMessageByIDAndDevice(jid.ToNonAD().String(), want); err != nil || stored == nil {
		t.Fatalf("sent message missing after draining the service: %v", err)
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
	service := NewSendService(newScopeFixture(t).repo)
	t.Cleanup(service.Wait)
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
	guard.remember("old", sentRecord{}, start)
	// Within the sweep interval the expired record is not scanned yet...
	guard.remember("new", sentRecord{}, start.Add(30*time.Second))
	if len(guard.sent) != 2 {
		t.Fatalf("records = %d, want 2", len(guard.sent))
	}
	// ...but a later write past its expiry drops it.
	guard.remember("newer", sentRecord{}, start.Add(idempotencyWindow+time.Minute))
	if _, ok := guard.sent["old"]; ok {
		t.Fatal("expired record was not swept")
	}
}

func TestIdempotentLookupFailureReleasesKeyWithoutSending(t *testing.T) {
	unavailable := errors.New("history unavailable")
	repo := &replyMessageRepo{err: unavailable}
	service := NewSendService(repo)
	service.sendMessage = func(*whatsmeow.Client, context.Context, types.JID, *waE2E.Message, ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		t.Fatal("sent despite failed lookup")
		return whatsmeow.SendResponse{}, nil
	}
	ctx, cancel := context.WithTimeout(whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), t.Name()), time.Second)
	defer cancel()
	for range 2 {
		_, err := service.wrapSendMessage(ctx, whatsapp.ClientFromContext(ctx), scopeGroup, &waE2E.Message{}, "test")
		require.ErrorIs(t, err, unavailable)
	}
}

func TestIdempotentFileReplaySkipsExpiredURL(t *testing.T) {
	t.Cleanup(utils.AllowUntrustedLoopbackForTest())
	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if downloads.Add(1) > 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("document"))
	}))
	defer server.Close()
	f := newScopeFixture(t)
	service := NewSendService(f.repo)
	t.Cleanup(service.Wait)
	service.validateRecipient = func(*whatsmeow.Client, string) (types.JID, error) { return scopeMember, nil }
	uploads, sends := 0, 0
	service.uploadMediaFn = func(context.Context, *whatsmeow.Client, whatsmeow.MediaType, []byte, types.JID) (whatsmeow.UploadResponse, error) {
		uploads++
		return whatsmeow.UploadResponse{}, nil
	}
	service.sendMessage = func(_ *whatsmeow.Client, _ context.Context, _ types.JID, _ *waE2E.Message, extra ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
		sends++
		return whatsmeow.SendResponse{ID: extra[0].ID, Timestamp: time.Now().UTC()}, nil
	}
	ctx := whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), t.Name())
	req := domainSend.FileRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeMember.String()}, FileURL: proto.String(server.URL + "/doc.txt")}
	first, err := service.SendFile(ctx, req)
	require.NoError(t, err)
	service.Wait()
	for range 2 {
		replay, err := service.SendFile(ctx, req)
		require.NoError(t, err)
		require.Equal(t, first.MessageID, replay.MessageID)
		require.Equal(t, first.RecipientJID, replay.RecipientJID)
		sendIdempotency.mu.Lock()
		delete(sendIdempotency.sent, scopeDeviceA+"/"+first.MessageID)
		sendIdempotency.mu.Unlock()
	}
	require.EqualValues(t, 1, downloads.Load())
	require.Equal(t, 1, uploads)
	require.Equal(t, 1, sends)
}

func TestAnimatedStickerReplayFromHistory(t *testing.T) {
	f := newScopeFixture(t)
	id := idempotentMessageID(scopeDeviceA, t.Name())
	f.storeMessage(t, domainChatStorage.Message{ID: id, DeviceID: scopeDeviceA, IsFromMe: true, Content: animatedStickerContent, MediaType: "sticker"})
	service := NewSendService(f.repo)
	service.validateRecipient = f.service.validateJIDFn
	ctx := whatsapp.ContextWithIdempotencyKey(scopeContext(scopeDeviceA), t.Name())
	got, err := service.SendSticker(ctx, domainSend.StickerRequest{BaseRequest: domainSend.BaseRequest{Phone: scopeGroup.String()}, StickerURL: proto.String("https://example.invalid/expired.gif")})
	require.NoError(t, err)
	require.Equal(t, id, got.MessageID)
	require.Contains(t, got.Status, "Animated sticker sent to")
}
