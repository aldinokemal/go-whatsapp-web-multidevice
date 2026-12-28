package whatsapp

import (
	"context"

	"go.mau.fi/whatsmeow"
)

type deviceContextKey struct{}

// ContextWithDevice stores a device instance into the provided context for per-request scoping.
func ContextWithDevice(ctx context.Context, device *DeviceInstance) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithValue(ctx, deviceContextKey{}, device)
}

// DeviceFromContext retrieves a device instance from context if present.
func DeviceFromContext(ctx context.Context) (*DeviceInstance, bool) {
	if ctx == nil {
		return nil, false
	}
	if value := ctx.Value(deviceContextKey{}); value != nil {
		if inst, ok := value.(*DeviceInstance); ok {
			return inst, true
		}
	}
	return nil, false
}

type sendMessageIDContextKey struct{}

// ContextWithSendMessageID asks the send path to use the given WhatsApp
// message id for the next message sent with this context instead of a random
// one. An empty id leaves the context unchanged.
func ContextWithSendMessageID(ctx context.Context, messageID string) context.Context {
	if ctx == nil || messageID == "" {
		return ctx
	}
	return context.WithValue(ctx, sendMessageIDContextKey{}, messageID)
}

// SendMessageIDFromContext returns the id set by ContextWithSendMessageID.
func SendMessageIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(sendMessageIDContextKey{}).(string)
	return id
}

type idempotencyKeyContextKey struct{}

// ContextForQueuedSend keeps worker metadata but clears request-only send policy.
func ContextForQueuedSend(ctx context.Context, sender *DeviceInstance) context.Context {
	ctx = context.WithValue(ctx, idempotencyKeyContextKey{}, "")
	ctx = context.WithValue(ctx, restSendMirrorKey{}, (*DeviceInstance)(nil))
	return ContextWithDevice(ctx, sender)
}

// ContextWithIdempotencyKey carries a client's Idempotency-Key to the send
// path, which turns it into a stable message id. Empty leaves ctx unchanged.
func ContextWithIdempotencyKey(ctx context.Context, key string) context.Context {
	if ctx == nil || key == "" {
		return ctx
	}
	return context.WithValue(ctx, idempotencyKeyContextKey{}, key)
}

// IdempotencyKeyFromContext returns the key set by ContextWithIdempotencyKey.
func IdempotencyKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	key, _ := ctx.Value(idempotencyKeyContextKey{}).(string)
	return key
}

// ClientFromContext returns only the selected device's client, never another session.
func ClientFromContext(ctx context.Context) *whatsmeow.Client {
	if inst, ok := DeviceFromContext(ctx); ok && inst != nil {
		return inst.GetClient()
	}
	return nil
}

// pollSecretContextKey carries a durable scheduled occurrence's poll secret.
type pollSecretContextKey struct{}

// ContextWithPollSecret carries the persisted secret for a scheduled poll.
func ContextWithPollSecret(ctx context.Context, secret []byte) context.Context {
	if len(secret) == 0 {
		return ctx
	}
	return context.WithValue(ctx, pollSecretContextKey{}, append([]byte(nil), secret...))
}

// PollSecretFromContext returns a copy of the scheduled poll secret, if any.
func PollSecretFromContext(ctx context.Context) []byte {
	if ctx == nil {
		return nil
	}
	secret, _ := ctx.Value(pollSecretContextKey{}).([]byte)
	return append([]byte(nil), secret...)
}

type confirmedStorageKey struct{}

// WithConfirmedStorage prevents a slot alias or an unconfirmed registry JID
// from selecting an account's history, even if logout races the request.
func WithConfirmedStorage(ctx context.Context) context.Context {
	return context.WithValue(ctx, confirmedStorageKey{}, true)
}

// StorageDeviceID keeps the event's original account after a slot is re-paired.
// The slot alias is a fallback only while the account identity is unavailable.
func StorageDeviceID(ctx context.Context, client *whatsmeow.Client) string {
	instance, _ := DeviceFromContext(ctx)
	if instance != nil {
		if ctx.Value(confirmedStorageKey{}) == true {
			jid, _, _ := instance.Identity()
			return jid
		}
		if jid := instance.JID(); jid != "" {
			return jid
		}
	}
	if jid := OwnSenderJID(client); jid != "" {
		return jid
	}
	if instance != nil {
		return instance.ID()
	}
	return ""
}
