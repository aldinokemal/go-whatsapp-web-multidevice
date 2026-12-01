package whatsapp

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

type chatwootReplySendKey struct{}

// WithChatwootReplySend identifies an agent message that already exists in Chatwoot.
func WithChatwootReplySend(ctx context.Context) context.Context {
	return context.WithValue(ctx, chatwootReplySendKey{}, true)
}

type chatwootSendKey struct{ account, messageID string }

type chatwootSendOrigin struct {
	slot     string
	mu       sync.Mutex
	pending  bool
	handled  bool
	fallback func()
}

var chatwootSendOrigins sync.Map

// PrepareChatwootSend pins the wire ID before SendMessage can deliver a copy to
// a sibling companion. The caller owns opts and reports the result once.
func PrepareChatwootSend(ctx context.Context, client *whatsmeow.Client, to types.JID, msg *waE2E.Message, opts []whatsmeow.SendRequestExtra) ([]whatsmeow.SendRequestExtra, func(whatsmeow.SendResponse, error)) {
	uploads, rest := ctx.Value(restSendKey{}).(uploadedMedia)
	reply, _ := ctx.Value(chatwootReplySendKey{}).(bool)
	device, _ := DeviceFromContext(ctx)
	if !config.ChatwootEnabled || (!rest && !reply) || device == nil || client == nil || client.Store == nil {
		return opts, nil
	}
	account := client.Store.GetJID().ToNonAD()
	if account.IsEmpty() {
		return opts, nil
	}
	if len(opts) == 0 {
		opts = []whatsmeow.SendRequestExtra{{}}
	}
	if opts[0].ID == "" {
		opts[0].ID = client.GenerateMessageID()
	} else {
		opts[0].ID = strings.Clone(opts[0].ID)
	}
	key := chatwootSendKey{account.String(), opts[0].ID}
	pending := rest && !reply && shouldMirrorRESTSend(ctx, to, msg, key.messageID)
	origin := &chatwootSendOrigin{slot: device.ID(), pending: pending, handled: !pending}
	chatwootSendOrigins.Store(key, origin)
	// A stalled request or worker must release any observed companion event.
	// Links in storage cover later echoes after successful delivery.
	time.AfterFunc(5*time.Minute, func() {
		origin.settle(false)
		chatwootSendOrigins.CompareAndDelete(key, origin)
	})
	if !pending {
		clear(uploads)
		return opts, nil
	}
	// A logout/re-pair can replace the slot's client and storage during SendMessage.
	sendingDevice := NewDeviceInstance(origin.slot, client, device.GetChatStorage())
	return opts, func(sent whatsmeow.SendResponse, err error) {
		if err != nil || sent.ID == "" {
			clear(uploads)
			origin.settle(false)
			return
		}
		origin.forwardAcknowledged(sendingDevice, account, to, msg, uploads, sent)
	}
}

// settle releases a companion copy only if neither the REST queue nor an
// intentional filter owns the send. A timeout may have an accepted wire send.
func (origin *chatwootSendOrigin) settle(handled bool) {
	origin.mu.Lock()
	if !origin.pending {
		origin.mu.Unlock()
		return
	}
	fallback := origin.fallback
	origin.pending, origin.handled, origin.fallback = false, handled || fallback != nil, nil
	origin.mu.Unlock()
	if !handled && fallback != nil {
		go fallback()
	}
}

func deferChatwootCompanionCopy(deviceID string, repo domainChatStorage.IChatStorageRepository, payload map[string]any, event string) bool {
	data, _ := payload["payload"].(map[string]any)
	own, _ := data["is_from_me"].(bool)
	id, _ := data["id"].(string)
	if event != EventTypeMessage || !own || id == "" || repo == nil {
		return false
	}
	v, ok := chatwootSendOrigins.Load(chatwootSendKey{deviceID, id})
	if !ok {
		return false
	}
	origin := v.(*chatwootSendOrigin)
	fallback := func() {
		// The worker rechecks that this slot still owns the sending account.
		// Clone the outer map shared with ordinary webhook subscribers.
		job := maps.Clone(payload)
		job[restSendSlotKey] = origin.slot
		err := storeChatwootForwardEvent(repo, deviceID, event, id, job, time.Now(), nil)
		if err == nil {
			wakeChatwootForwardWorker()
		} else if !errors.Is(err, domainChatStorage.ErrChatwootForwardEventExists) {
			origin.mu.Lock()
			origin.handled = false
			origin.mu.Unlock()
		}
	}
	origin.mu.Lock()
	if origin.pending && origin.fallback == nil {
		origin.fallback = fallback
	} else if !origin.pending && !origin.handled {
		origin.handled = true
		origin.mu.Unlock()
		fallback()
		return true
	}
	origin.mu.Unlock()
	return true
}
