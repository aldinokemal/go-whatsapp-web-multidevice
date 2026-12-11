# WhatsApp infrastructure

This package owns clients, device lifecycle, JIDs, events, presence, and forwarding.

- Lifecycle: `device_manager.go`, `device_instance.go`, `client_lifecycle.go`.
  Registry aliases differ from logged-in storage identities: use
  `client.Store.ID.ToNonAD().String()` for chat/message `device_id`, not `instance.ID()`.
- Events: register event types in `event_handler.go` and carry
  `ContextWithDevice(ctx, instance)` downstream. Keep event-side storage access
  behind `chatstorage_wrapper.go`, including new repository methods.
- JIDs: use `NormalizeJIDFromLID` in `jid_utils.go` before phone-JID lookups/storage
  and `ToNonAD()` for stable identities. LID lookup may fail or have nil client,
  store, or LID store; preserve the original JID fallback.
- Webhooks: `event_message.go` and `webhook_forward.go`; use
  [the payload contract](../../../docs/webhook-payload.md) for payload changes.
  Keep work bounded and failures observable without blocking the event loop.
  Preserve the `shouldForwardReceipt` guard: linked-device delivery receipts stay
  dropped to prevent duplicates; read and played receipts pass from any device.
  Device events (`event_device.go`) take the webhook config by stable slot ID with a
  bounded context-aware SQL lookup. They capture the session id before returning,
  since `handleLoggedOut` forwards
  just before `TriggerLoggedOut` clears the JID; delivery starts before the bounded
  websocket broadcast.
- Webhook delivery: `forwardToWebhooks` delivers URLs in parallel on
  `webhookDeliveryBudget`, detached from the event handler's deadline; retry and
  header settings live in `config`. Global headers go only to global URLs, device
  headers only to device URLs. Test stubs of `submitWebhookFn` must be goroutine-safe.
- Proxy: `applyClientProxy` uses the device's stored `proxy_url`, else
  `WHATSAPP_PROXY`. whatsmeow reads it on `Connect`, so a change reconnects a
  connected client (`DeviceManager.ApplyDeviceProxy`).
- Chatwoot retries: `StartChatwootForwardRetryWorker` uses durable chat-storage jobs
  keyed by device, event name, and WhatsApp message ID. Initialize the client registry
  before the retry worker; preserve device routing when replaying queued events.
- Presence: `presence_pulse.go` targets connected, logged-in devices, then returns
  them to unavailable. `../../cmd/helpers.go` guards process-wide startup with
  `sync.Once`; do not introduce a second scheduler.
- Session keys: `key_cache.go` redirects selected key stores. Leave privacy tokens
  in durable primary WhatsApp storage rather than moving them to a volatile keys DB.
- Expired media: `media_retry.go` routes `events.MediaRetry` to the downloads
  waiting for it; `media_recovery.go` is the recovery shared by stored-media
  download paths. It waits up to `DefaultMediaRetryTimeout` for the phone, so call
  it from request or worker goroutines, never from an event handler.
- History: `history_sync.go` reads group subjects from `Conversation.Name` before
  `DisplayName`. Only a rename event may replace a saved subject. Joins and
  `group_backfill.go` use `FillGroupSubject` for existing placeholders on that account.

Tests commonly exercise unexported helpers and replace package globals. Restore
replacements and keep scheduler tests serial; use fake clients/clocks and bounded
waits for presence behavior.
