# Chat storage

`sqlite_repository.go` defines the repository and constructor. Find queries by
topic in `sqlite_repository_*.go`. Chatwoot links, configs and the retry queue
live in `sqlite_repository_chatwoot.go`, `sqlite_repository_chatwoot_config.go`
and `sqlite_repository_chatwoot_queue.go`. SQLite migrations live in
`sqlite_repository_migrations.go`. PostgreSQL starts from the embedded
`postgres_schema.sql`. Append PostgreSQL changes in `postgres_migrations.go`
and keep both dialects aligned.
For a contract change, update `domains/chatstorage.IChatStorageRepository`
and check whether the WhatsApp wrapper needs a device-scoped override.

## Identity and queries

- `chats` uses `(jid, device_id)`; `messages` uses `(id, chat_jid, device_id)`.
  Use device-scoped chat, message, delete, and count methods for user-facing flows.
- Use `GetMessages` with `MessageFilter.Search` for text searches. Always pass
  the device ID. Use `GetMessageByIDChatAndDevice` when the chat is known and
  `GetMessageByIDAndDevice` when only the account and message ID are available.
  A reaction has one row for both keys of its chat. `MessageFilter.ChatAlias`
  adds the other key to the reaction lookup only. Keep that lookup scoped to
  the chat, since senders choose message IDs.
- Keep SQL independent of WhatsApp clients and protocol events. The WhatsApp
  adapter in [chatstorage_messages.go](../whatsapp/chatstorage_messages.go) resolves
  the account, chat name and permissions before passing domain records to storage.
  `ApplyMessageEdit` checks authorship against the locked row and commits the
  content and edit history together. `StoreSentMessage` preserves earlier edits.
  Use the caller’s context for both chat lookups and writes after a send. Poll
  deletion needs the same PostgreSQL snapshot for all cleanup statements.
- `labels` and `chat_labels` are keyed by the storage JID (`ToNonAD()` of the paired
  account), unlike the slot-keyed tables below. Deleted labels stay as tombstones that
  keep their ID taken. Both tables are purged with the account's chat data.
  Rows carry WhatsApp's mutation time in `updated_at`, and upserts skip an older
  write, because whatsmeow dispatches app state events asynchronously. A removed
  chat label stays as `labeled = false` for the same reason; reads filter it out,
  along with associations of deleted labels. A full read upserts labels with the
  same guard but replaces every association. Store each PN or LID mutation
  under its own chat_jid. Use alias_jid only for matching and deduplicate
  label IDs on read. Removing one key must preserve the other.
- `scheduled_sends` is keyed by the registry slot alias (`instance.ID()`), not the
  storage JID, because the worker resolves clients with `DeviceManager.GetDevice`.
- `blasts` also uses the slot alias. Its `account` binds the original sender and
  shares one in-flight recipient across sibling slots. Keep the account deadline
  in `blast_cooldowns` even after the last slot is purged. The same account can
  return before its deadline. Startup prunes expired deadlines. Compare
  `formatMessageTime` UTC timestamps and compute deadlines in Go to keep nanoseconds.
  A started job keeps its slot even while paused. Otherwise use the earliest
  schedule, then creation time and ID to break ties. Recheck eligibility
  at claim time, and update counters and recipient state in the same transaction.
  Reserve `resolved_jid` per Blast under the active message ID. Keep the
  reservation on unknown outcomes. Only a proven pre-dispatch release may
  clear the reservation and restore pending, or honour concurrent cancellation.
  If the first claim did not dispatch, return a running job to queued.
  Apply a pacing delay in the release transaction without shortening an
  existing deadline for that account.
  The internal `restricted` outcome fails the row and pauses the sending
  account in one transaction. For restrictions from other sends or events,
  block claims on that account until the pending pause write succeeds.
  A writer owns only the pause it took. Keep any newer restriction queued
  even if it arrives after SQL commit but before the writer returns. Flush
  at the next scan and during shutdown, including HTTP or sender timeout.
  On startup, recover interrupted sends as unknown and never retry them.
- `scheduled_sends.pending_message_id` is the WhatsApp id of the occurrence being
  attempted: set under the lease before the first attempt, kept across retries,
  cleared when the occurrence completes or is given up (`RetryScheduledSend` with
  attempts 0, or a paused job resumed at a later slot). Use `DeferScheduledSend`
  to wait for pacing or a device without losing a pinned identity, even at
  zero attempts. Lease recovery retries the same occurrence under its pinned id.
- Poll occurrences persist `pending_poll_secret` atomically with the id; clear both
  when moving to a new occurrence. `legacy_attempt_unknown` marks pre-protocol
  running/retried rows for conservative skip/fail recovery, including paused retries.
- Send pacing counts the account's outgoing messages since UTC midnight.
  Advance `OutgoingRevision` after a successful outgoing event or history
  batch. GOWA dispatch already records the ID before `StoreSentMessage`.
  Exclude synthetic calls from sends and conversation history. Incoming
  messages win timestamp ties. Keep `INDEXED BY idx_messages_timestamp` on
  SQLite to avoid scanning the account's whole history on every send.
- Build `sqlTemplate` values from fixed SQL fragments only. Pass the template
  with `?` or `?N` placeholders to `r.bind` once, then pass the database or
  transaction and values separately, as in `r.bind(query).row(tx, id)`.
  Never convert request data to `sqlTemplate`. The converter treats every question mark as a
  placeholder. Use `scanTime` for PostgreSQL C-collated UTC timestamps that
  must preserve nanoseconds. For SQLite times written by both drivers, use
  `timeProjection` with `scanTime` to retain legacy offsets and fractions.
  Keep indexed predicates and orderings on the original columns.
  Keep `messages.has_edits` atomic with edit history.
- `message_edits` retains append-only history while the current message updates.

## Schema and cleanup

- Append migrations to `getMigrations()`; do not reorder or rewrite applied entries.
  Read the current schema there instead of relying on a documented migration count.
- `chatwoot_message_links` uses `(device_id, wa_message_id)`; reverse conversation
  lookup also needs account/config scope. Legacy account `0` is allowed only in
  legacy single-account mode, never as a wildcard for per-device routing.
- Reject ambiguous Chatwoot account/inbox lookups even when a matching config
  is disabled. Delete each config and its owned links in one transaction.
- `chatwoot_forward_queue` uniqueness is `(device_id, event_name, wa_message_id)`.
  Clean up related links and retry jobs only for the partitions being purged.
- `CreateDeviceRecord` inserts a slot with proxy and webhook settings before
  it can be selected. Reserve `SaveDeviceRecord` upserts for startup adoption.
  Connect and logout callbacks use `UpdateDeviceSession` with the slot's
  original `created_at` so a delayed write cannot recreate a purged slot or
  change its replacement. Keep that timestamp in `formatMessageTime` UTC
  across SQLite drivers. Keep partial webhook updates atomic and clear
  credentials when URLs change. Preserve `last_paired_jid` and `paired_at`
  on logout for send pacing only. Never use them to restore a session.
- `PurgeDeviceData` deletes the slot, its `scheduled_sends`, blasts and recipients, Chatwoot config
  and unshared history in one transaction. Recheck persisted sibling slots
  before deleting account data. Capture the deleted Blast IDs and asset metadata
  in that transaction. Run the configured cleanup only after commit and only
  for each removed upload generation. A reused ID may already own a new file.
  Scheduled media
  under `storages/scheduled/<id>` is removed on completion, failure, or cancel, and
  by the startup GC.
- Preserve device registry operations during purge/load changes. Poll definitions
  use `(device_id, chat_jid, poll_message_id)` and must retain that scope. Commit live, sent and imported
  poll definitions in the same transaction as their messages. Delete only standalone catalogues
  inside both the local insertion cutoff and the acknowledged WhatsApp range.

Run PostgreSQL tests with `GOWA_TEST_POSTGRES_URI` set to a direct URL for a
dedicated test database. Each test creates and drops its own random schema.
Use `pgtest.Open` to share that isolated schema between connections.
SQLite tests use real SQLite with temporary or in-memory databases. For schema,
isolation, or cleanup changes, cover the affected query and deletion behavior with
those fixtures; exercise CGO/purego variants when driver behavior is involved.
