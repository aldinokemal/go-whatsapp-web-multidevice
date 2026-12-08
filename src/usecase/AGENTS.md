# Usecases

Usecases validate requests, resolve the device/client, perform WhatsApp and storage
operations, and return domain responses. Constructors use `New*Service` and return
the matching domain interface; keep Fiber/MCP response types in the adapters.

- Validate with `validations.Validate*` before network or storage work, even when
  the transport already parsed the request. Use existing `pkg/error` errors and
  contextual wrapping; the package name is `error`, commonly aliased `pkgError`.
- Resolve clients with `whatsapp.ClientFromContext(ctx)` and chat/message scope
  with `deviceIDFromContext(ctx)`. An explicit device context must not fall back to
  the global client. Pass scope through repository filters and sent-message storage.
- `send.go` owns send payloads and quote context. `mergeReplyContext` must use
  `GetMessageByIDAndDevice`; an unscoped lookup can quote another device's message.
- `wrapSendMessage` calls whatsmeow's `SendMessage` and normalizes errors. Code 463
  is surfaced as a server-side reach-out restriction; whatsmeow owns the token lifecycle.
  Async sent-message persistence retains device context while detaching cancellation.
- `schedule.go` owns `ScheduleService` (durable worker, pause/resume/cancel) and
  `scheduledSendService`, a decorator over `ISendUsecase`. A new send method whose
  request embeds `ScheduleOptions` must branch on `IsScheduled()` and get
  `validateScheduledPayload`/`dispatch` cases. The worker dispatches through the
  undecorated base usecase, never the decorator. Rows are keyed by `instance.ID()`
  (slot alias) so the worker can resolve them with `DeviceManager.GetDevice`.
  Every attempt of an occurrence is sent under the WhatsApp message id stored in
  `pending_message_id` before the first attempt (`pinOccurrenceMessageID`), so a
  retry after a lost acknowledgment does not create a fresh message identity. An occurrence whose
  lease lapsed (crash, or a send that outlived it) is requeued by
  `recoverInterrupted` and resent under that id, not skipped; a send path the worker
  dispatches to must go through `wrapSendMessage` (or `sendAndStore`, its body), which applies
  the pinned id.
  Polls also persist `pending_poll_secret` with the id and reuse it in the builder.
  Legacy unknown attempts are skipped/failed; no exactly-once delivery is promised.
- `chat.go` owns history queries; `message.go` owns reactions, revokes, edits, and
  other message actions. Message actions read the calling device's own stored copy
  in the requested chat; a lookup by ID alone can return another device's row,
  whose "from me" flag and media keys differ. Media downloads use
  `storedMessageForAction`; resolve scope with `storageDeviceID(ctx)` and refuse
  that read when it is empty.
- `user_contacts.go` resolves verified PN/LID aliases before counting and paging
  contact rows. Preserve the basic and detailed views' distinct scopes.
- `user.go` projects the four-field joined-group summary and enriches missing
  subscriber counts only on the selected newsletter page. `group.go` pages
  participants before enrichment; the explicit CSV export reads the full roster.
- `newsletter_directory.go` passes through opaque cursors. For message history
  and updates in `newsletter.go`, keep the exclusive minimum `next_before` and
  maximum `next_after` respectively; retain `since` across update pages. A
  short nonempty message page still has a continuation.
- `device.go` delegates lifecycle operations to `DeviceManager`. Keep the
  complete `FetchDevices` used by internal callers when editing session pages.

For mapping, media, quote, or isolation changes, use the colocated tests and stubs
to cover the affected behavior. Choose test scope from the change rather than
requiring every usecase suite for each edit.
