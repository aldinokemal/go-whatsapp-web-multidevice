# Usecases

Usecases validate requests, resolve the device/client, perform WhatsApp and storage
operations, and return domain responses. Constructors use `New*Service`. Pass domain
interfaces into transport adapters. Startup also retains the base send service
to drain pending writes before shutdown.

- Validate with `validations.Validate*` before network or storage work, even when
  the transport already parsed the request. Use existing `pkg/error` errors and
  contextual wrapping; the package name is `error`, commonly aliased `pkgError`.
- Resolve clients with `whatsapp.ClientFromContext(ctx)` and chat/message scope
  with `storageDeviceID(ctx)`. Missing device context resolves to no client.
  Pass scope through repository filters and sent-message storage. Keep `sendStore`
  and `messageStore` limited to their own operations, including the relevant
  event store and media updates. `messageLookup` is shared with scheduled sends.
- `send.go` owns send payloads and quote context. Use `sendContext` for messages
  embedding `BaseRequest`. An omitted duration inherits the device's stored chat
  timer and an explicit zero disables it. `mergeReplyContext` must use
  `GetMessageByIDAndDevice` to keep quotes scoped to the sending device.
- `group_status.go` posts to a group's status feed. A revoke needs the same stanza
  marker, and GOWA finds out from `is_group_status` in the stored context metadata.
  Store an acknowledged group status before returning its ID, and say so in the
  response when that write fails. `as_group_status` on the revoke covers a
  missing row.
  `CheckPermissions` is required: WhatsApp accepts a member's status in an
  admins-only group and delivers it to nobody.
- `SendForward` reuses stored media by default. `force_reupload` recovers media
  before sending. Newsletter media always needs a fresh upload and its handle.
  Never resend after an ambiguous WhatsApp acknowledgement.
- `wrapSendMessage` calls `whatsapp.SendMessage` and normalizes errors. It sends channel
  polls itself because whatsmeow omits their `polltype`. Channel reactions go through
  `SendChannelReaction` with the post's server ID. Both wait for WhatsApp's answer. Code 463
  is surfaced as a server-side reach-out restriction; whatsmeow owns the token lifecycle.
  Persist the acknowledged poll with its options before releasing the idempotency key.
  On a failed transaction, keep the message ID and warn that local voting data is
  unavailable. A same-key retry repairs storage only. Other sends persist asynchronously.
  Keep the sending account and its slot's webhook policy for both paths.
  Capture the outgoing policy before dispatch and skip the callback if the
  policy later changes or cannot be confirmed. Do not log endpoint URLs.
  Use the paired sender snapshot for idempotency, poll secrets and scheduled
  IDs. Resolve unique mentions within the parent send deadline.
  Resolve recipients through `lookupForSend`: `WHATSAPP_SEND_EXACT_NUMBER` skips
  the phone-number lookup there, so sends never switch spelling.
  After HTTP requests and the scheduler finish, drain the base sender with
  `Wait` before closing storage.
  `sendAndStore` also applies an `Idempotency-Key` from the context
  (`send_idempotency.go`): the key derives the message id per account, concurrent
  repeats wait on one send, and a repeat is answered from memory or chat storage.
  Check completed sends before preparing media and again under the key lock.
  A storage lookup error must stop the send. Keyed polls reuse the secret from
  whatsmeow's message secret store. When outgoing webhooks are enabled, reserve
  capacity before sending and release it after delivery or on send failure.
- Send pacing (`whatsapp.Pacing`, see the WhatsApp infrastructure notes) is
  reserved in `sendAndStore` after the idempotency replay and right before
  dispatch, so a replay or a local failure costs no allowance. Pass the raw
  WhatsApp response to `PacingHold.Finish` once before storage or error mapping.
  Scheduled sends wait for the pacing retry time or 30 seconds after a
  pacing read failure without using an attempt. Blast defers the account
  in the transaction that releases the claim and keeps the row pending
  when a pacing read fails.
- `schedule.go` owns the worker and the `scheduledSendService` decorator. Keep
  `scheduleStore` limited to `ScheduledSendRepository` and scoped forward lookups.
  Branch on `IsScheduled()` in the decorator and register each schedulable type
  once in `schedule_payload.go` with its validator, base sender and optional upload
  setter. Preserve persisted type names and the matching `assets_json` keys.
  Add the list filter and extend `TestScheduleOperationBindings`. The worker
  dispatches through the undecorated base sender.
  Jobs use the registry slot (`instance.ID()`) so the worker can resolve them with
  `DeviceManager.GetDevice`. Scheduled REST sends derive a durable schedule ID
  from the slot and `Idempotency-Key`. Replays return the first receipt while the
  row exists, and a different recipient gets a conflict.
  Every attempt of an occurrence is sent under the WhatsApp message id stored in
  `pending_message_id` before the first attempt (`pinOccurrenceMessageID`), so a
  retry after a lost acknowledgment does not create a fresh message identity. An occurrence whose
  lease lapsed (crash, or a send that outlived it) is requeued by
  `recoverInterrupted` and resent under that id, not skipped; a send path the worker
  dispatches to must go through `wrapSendMessage` (or `sendAndStore`, its body), which applies
  the pinned id.
  Polls also persist `pending_poll_secret` with the id and reuse it in the builder.
  Keep both through pre-dispatch waits, including pacing at zero attempts.
  Legacy unknown attempts are skipped/failed; no exactly-once delivery is promised.
- `blast.go` and `blast_worker.go` use the undecorated sender. Store one rendered
  row per recipient and one shared upload. The registry and full preview
  share a `sender_ref` bound to the confirmed account and persisted slot
  creation time. Check it on create when supplied. A legacy key can replay
  an existing receipt only. Purge must invalidate old URLs and references.
  Recheck slot ownership under the login gate at insert and claim, and read
  the current asset there. Release the gate before network I/O. The admitted
  sender protects the claim and its asynchronous writes from purge.
  Reserve the resolved destination before `SendMessage`. Return a claim to
  pending only when dispatch provably did not happen. An uncertain ACK stays
  unknown. A Blast 463 pauses the account in the outcome transaction.
  Cancellation affects pending rows immediately and leaves the current attempt
  to settle. Preserve the account cooldown after every attempt across blasts.
  For private sends, the pinned client can fail while filling its LID cache
  before assigning the response chat. Only release a proven pre-frame
  disconnect. A disconnect after dispatch remains unknown.
  Flush account pauses during shutdown and again on exit, including a drain
  timeout. Shutdown may retry a known outcome but must never resend it.
- `chat.go` owns history queries; `message.go` owns reactions, revokes, edits, and
  other message actions. Message actions read the calling device's own stored copy
  in the requested chat; a lookup by ID alone can return another device's row,
  whose "from me" flag and media keys differ. Media downloads use
  `storedMessageForAction`; resolve scope with `storageDeviceID(ctx)` and refuse
  that read when it is empty. Pin, star and delete-for-me use `storedMessageKey`
  to resolve PN/LID aliases and the original sender. Reject missing targets
  before sending a patch or deleting local data.
- Poll votes require a device- and chat-scoped message and poll definition.
  Preserve the poll creator in the original message key. For a group poll
  created under a phone JID, refresh group info before voting. Use the
  current group addressing mode for the voter, including withdrawals.
  Direct votes use the paired LID. Only whatsmeow, and `whatsapp.SendMessage` for
  channel polls, write the actual poll ID in the message secret store. Reserve
  keyed retries under `gowa-poll-retry:` so a phone alias cannot mask the
  original LID. An explicit empty option list withdraws a vote. Never infer a
  missing list.
  Chat deletion uses the latest message across phone and LID aliases. Clean up
  only the acknowledged range, after `SendAppState` succeeds.
- `group.go` handles participant JIDs and group settings, `user.go` account/contact
  operations, and `device.go` delegates pairing, logout, reconnect and status
  to the same app service as MCP. App and device services use an injected
  `DeviceNotifier` for slot updates. Pass nil in tests that need no notifications.
  Validate proxy and webhook settings before registering a slot. Insert them
  with the device so a write failure leaves no partially registered slot.

For mapping, media, quote, or isolation changes, use the colocated tests and stubs
to cover the affected behavior. Choose test scope from the change rather than
requiring every usecase suite for each edit.
