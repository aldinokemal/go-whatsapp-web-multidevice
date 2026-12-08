# Chat storage

`sqlite_repository.go` implements `domains/chatstorage.IChatStorageRepository`.
For a contract change, update the domain interface and WhatsApp wrapper together.

## Identity and queries

- `chats` uses `(jid, device_id)`; `messages` uses `(id, chat_jid, device_id)`.
  Use device-scoped chat, message, delete, and count methods for user-facing flows.
- `GetMessages` and `SearchMessages` require device IDs. Quote lookups use
  `GetMessageByIDAndDevice`; use `GetMessageByIDChatAndDevice` when chat identity
  is part of the request. Do not copy legacy global lookups into scoped flows.
- Event/sent-message storage derives device identity from the whatsmeow client
  context. `status@broadcast` must display as `Status`.
- `scheduled_sends` is keyed by the registry slot alias (`instance.ID()`), not the
  storage JID, because the worker resolves clients with `DeviceManager.GetDevice`.
- `scheduled_sends.pending_message_id` is the WhatsApp id of the occurrence being
  attempted: set under the lease before the first attempt, kept across retries,
  cleared when the occurrence completes or is given up (`RetryScheduledSend` with
  attempts 0, or a paused job resumed at a later slot). A job whose lease lapsed
  goes back to the queue with the id kept, so the same occurrence is resent under it.
- Poll occurrences persist `pending_poll_secret` atomically with the id; clear both
  when moving to a new occurrence. `legacy_attempt_unknown` marks pre-protocol
  running/retried rows for conservative skip/fail recovery, including paused retries.
- For public pages, reuse the same device and filter predicates for rows and
  total; apply a unique tie-breaker after the business sort. History uses
  `GetMessages` and `GetFilteredMessageCount` with the same `MessageFilter`.
  Keep `ListChatwootDeviceConfigsPage`'s total and rows in one read transaction
  and retain the complete list for webhook routing.
- Parameterize values in SQL; dynamic clauses use fixed fragments plus arguments.
- `message_edits` retains append-only history while the current message updates.

## Schema and cleanup

- Append migrations to `getMigrations()`; do not reorder or rewrite applied entries.
  Read the current schema there instead of relying on a documented migration count.
- `chatwoot_message_links` uses `(device_id, wa_message_id)`; reverse conversation
  lookup also needs account/config scope. Legacy account `0` is allowed only in
  legacy single-account mode, never as a wildcard for per-device routing.
- `chatwoot_forward_queue` uniqueness is `(device_id, event_name, wa_message_id)`.
  Device deletion/truncation must clean up related links and retry jobs. Config
  deletion removes its owned links so stale rows cannot route a rebound destination.
- `DeleteDeviceData` and `TruncateAllChats` delete `scheduled_sends`. Scheduled media
  under `storages/scheduled/<id>` is removed on completion, failure, or cancel, and
  by the startup GC.
- Preserve device registry operations during purge/load changes. Poll definitions
  use `(device_id, chat_jid, poll_message_id)` and must retain that scope.

Storage tests use real SQLite with temporary or in-memory databases. For schema,
isolation, or cleanup changes, cover the affected query and deletion behavior with
those fixtures; exercise CGO/purego variants when driver behavior is involved.
