# WhatsApp infrastructure

This package owns clients, device lifecycle, JIDs, events, presence, and forwarding.

- Lifecycle: `device_manager.go`, `device_instance.go`, `client_lifecycle.go`.
  `EnsureClient` only initializes an existing slot by its exact ID. Use
  `PurgeDevice` for persistent deletion. `RemoveDevice` only detaches the slot.
  Registry aliases differ from logged-in storage identities: use
  `client.Store.ID.ToNonAD().String()` for chat/message `device_id`, not `instance.ID()`.
  Use `ConnectionStatus` for a single session's login state, JID and Business
  indicator. Only read pairing metadata when adopting a confirmed identity.
- Shutdown: cancel the boot and retry workers, drain HTTP, then call
  `DeviceManager.DisconnectAll` before closing chat storage. Keep client lookup
  scoped to the context. whatsmeow owns reconnects after startup, and
  `reconnect_watchdog.go` recovers the drops it does not report. The watchdog must
  skip expected disconnects, or two processes sharing a session replace each other
  forever. It never resends a message.
- On a temporary ban or active reach-out restriction, pause queued and running
  blasts by the emitting account’s non-AD JID, including sibling slots.
  Do not automatically resume when the restriction lifts. `TryLockLogin` lets
  the worker skip a busy slot at claim. Use `PairedSender` to capture the
  confirmed identity before dispatch. `BeginSend` keeps the original slot
  alive through history and webhook work. Use the captured contact store
  for deferred lookups. Adopt the session stores only on client restoration,
  PairSuccess or Connected. Polling must not publish a provisional pairing.
  A restored session can receive its first LID at Connected. Keep that LID
  with the paired sender snapshot so poll encryption survives identity changes.
  Purge and explicit logout drain that slot before
  detaching it. From the moment a purge is requested, a remote logout only
  detaches the client. Keep the slot's JID so the purge can find its history.
  Before deleting an account partition, also wait for admitted
  writers from remotely logged-out companions. Queue restriction events for
  confirmed accounts only and keep SQLite writes off the event handler.
- Restore the registered creation time on startup and persist newly adopted
  slots. Blast retries and dashboard state use this time across restarts.
  Session callbacks update only the existing slot generation. A named alias
  may contain an @ character.
- Voice calls are opt-in. Install the small ACK and stale-offer observer in
  `voice_adapter.go` before Connect and ahead of the normal event handler.
  Keep the original handlers and check the pinned nodeHandlers layout. Never
  install it on a running client. Only the host may use Signal internals, the
  identity store, privacy tokens and outgoing addressing. Keep the plugin
  independent of whatsmeow. Use the exact client, call and generation when
  admitting media. Revoke pending work on disconnect or replacement. Leave
  auto-reject, group, unsupported video and proxy-routed calls on the native path.
  Only initial H.264 video calls with a verified video-capable worker can use
  the two browser sockets. Never activate a camera through an audio-only
  request or send browser video before the peer has accepted.
  Keep browser tokens and the bounded WAV cache local to their owner.
  See [the IPC contract](../../../docs/voice-plugin.md).
- Events: register event types in `event_handler.go` and carry
  `ContextWithDevice(ctx, instance)` downstream. Keep event-side storage access
  behind `chatstorage_wrapper.go`. It embeds the base repository and binds each
  event to an account snapshot. Keep caller filters reusable across devices.
  Map events to domain records in `chatstorage_messages.go`, `event_call.go` and
  `reaction_removal.go`. Use `StorageDeviceID(ctx, client)` for the account and
  preserve the wrapper snapshot in delayed writes. Keep group admin verification
  here, outside SQLite transactions. Display `status@broadcast` as `Status`.
  Use `startMessageTask` for asynchronous message delivery and auto-reply.
  It bounds concurrency and tracks admitted work for shutdown. Log metadata only.
- Send pacing: `sendAndStore` and auto-replies share `Pacing`. When disabled
  the gate must skip all queries, locks and map access. `PacingHold.Finish`
  receives the raw whatsmeow response. Release only proven unsent holds and
  count only `ErrServerReturnedError` toward the breaker. Track acknowledged
  message IDs before storage so echoes and retries count once. Keep the
  daily count monotonic across deletions for this process. After a restart
  restore only rows still present in chat storage. Auto-replies join the
  send drain through their last storage write so purge waits for the reply.
  Use the confirmed pairing time for both schedules. Keep it across logout
  and same-number re-pairing. A change of bare JID starts day 1 without
  changing the slot's creation time or resetting the account's counts.
  Reconcile phone sends after outgoing events and imports. On new chat
  admission, check current history and both phone and LID keys with
  `GetAltJID`. Keep storage I/O outside the ACK lock. Drop refused auto-replies.
- Group statuses arrive under the group JID inside `GroupStatusMessageV2`, which
  whatsmeow does not unwrap. Call `utils.IsGroupStatus` on the message before
  `utils.UnwrapMessage`. Keep them out of auto mark read, history anchors and
  app state message keys.
- JIDs: use `NormalizeJIDFromLID` in `jid_utils.go` before phone-JID lookups/storage
  and `ToNonAD()` for stable identities. LID lookup may fail or have nil client,
  store, or LID store; preserve the original JID fallback.
- Webhooks: `event_message.go` and `webhook_forward.go`; use
  [the payload contract](../../../docs/webhook-payload.md) for payload changes.
  Keep work bounded and failures observable without blocking the event loop.
  Preserve the `shouldForwardReceipt` guard: linked-device delivery receipts stay
  dropped to prevent duplicates; read and played receipts pass from any device.
  Resolve webhook and Chatwoot policy by the emitting slot ID, including when
  companions share a bare JID. Keep the bare JID for message links and queue keys.
  Device events (`event_device.go`) capture the session id before returning,
  since `handleLoggedOut` forwards
  just before `TriggerLoggedOut` clears the JID; delivery starts before the bounded
  websocket broadcast. Stream the finished body to subscribed sockets using
  the emitting slot before HTTP destination filtering, including when no URL is set.
  Use `publishWebSocketEvent` to drop delayed frames after the slot replaces its client.
  `device.qr` carries a live pairing code. Webhooks receive it only when a list names it,
  and it must never be logged. A replaced login needs no cancellation: whatsmeow stops
  emitting codes once `Disconnect` runs, and `Login` disconnects the old client first.
  Items already in the QR channel stay readable, so a report is dropped once the slot has
  paired or replaced the login's client. Webhooks check this before every attempt.
  Never block the QR channel's reader: a code's lifetime starts when whatsmeow emits it.
- Webhook delivery: `forwardToWebhooks` delivers URLs in parallel on
  `webhookDeliveryBudget`, detached from the event handler's deadline; retry and
  header settings live in `config`. Global headers go only to global URLs, device
  headers only to device URLs. Keep connection pools separate by TLS verification
  policy. Test stubs of `submitWebhookFn` must be goroutine-safe.
- Proxy: `EnsureClient` resolves the proxy under the final slot ID after startup
  reconciliation. Use `WHATSAPP_PROXY` only when the device has no proxy. A
  lookup or configuration failure must leave the client disconnected. Serialize
  proxy updates with login and reconnect using the slot's `LockLogin`. whatsmeow
  reads the transport on `Connect`, so `ApplyDeviceProxy` reconnects live clients.
- Chatwoot retries: `RunChatwootForwardRetryWorker` uses durable chat-storage jobs
  keyed by device, event name, and WhatsApp message ID. Initialize the client registry
  before the retry worker; preserve device routing when replaying queued events.
- Presence: `presence_pulse.go` targets connected, logged-in devices, then returns
  them to unavailable. `../../cmd/helpers.go` guards process-wide startup with
  `sync.Once`; do not introduce a second scheduler.
- Session keys: `key_cache.go` redirects selected stores on the first `Device.Save`.
  The phone identity is written before `PairSuccess`. Leave privacy tokens in
  durable primary WhatsApp storage.
- Create clients with `newClient`. It keeps sent messages in the session database
  so whatsmeow can answer retry requests after a restart. Copies older than
  7 days are removed when that account sends again, not when a chat is deleted.
- Expired media: `media_retry.go` routes `events.MediaRetry` to the downloads
  waiting for it; `media_recovery.go` is the recovery shared by stored-media
  download paths. It waits up to `DefaultMediaRetryTimeout` for the phone, so call
  it from request or worker goroutines, never from an event handler.
- App state: change chat settings, stars and the push name through `SendAppState`
  in `app_state_send.go`, never `client.SendAppState`. Patches of one account and
  collection take turns there. whatsmeow's own conflict resend writes the session's
  app state without its sync lock and corrupts it when a fetch runs at the same time.
- Labels: `labels.go` reads existing labels by decoding `WAPatchRegular` through an
  in-memory store. Never touch the session's app state versions or MACs in
  `client.Store.AppState`. Writes hold `LockLabels`, which first applies newer
  patches through `FetchAppState`. Label edits send without whatsmeow's conflict
  resend and are rebuilt once from refreshed storage when WhatsApp rejects them.
  Label writes and the background read are admitted with `BeginSend`, so a purge
  waits for their storage writes. Keep PN and LID association timestamps
  independent. A local removal sends both mutations and emits one webhook.
- History: `history_sync.go` reads group subjects from `Conversation.Name` before
  `DisplayName`. Only a rename event may replace a saved subject. Joins and
  `group_backfill.go` use `FillGroupSubject` for existing placeholders on that account.
  Map live, sent and imported poll options onto the same storage message.
  Webhook preparation only formats creation data. Never dump raw history to disk.
  Store a sync's own LID mappings before reading its chats. An `@lid` row written
  earlier is not moved to the phone chat later.

Tests commonly exercise unexported helpers and replace package globals. Restore
replacements and keep scheduler tests serial; use fake clients/clocks and bounded
waits for presence behavior.
