# Chatwoot integration

Use [configuration and routing docs](../../../docs/chatwoot.md) when changing setup,
routing modes, or import configuration. `client.go` owns REST calls, `provision.go` inbox setup,
`client_registry.go` destination routing, and `sync.go` history orchestration.
Direct Postgres changes have a [scoped guide](pgimport/AGENTS.md).

## Routing and live sync

- Preserve device context on Chatwoot-to-WhatsApp sends. Once per-device configs
  exist, `ClientRegistry` must not fall back to the global env inbox for an unmapped
  or disabled device. Numeric account/inbox IDs differ from API-channel identifiers.
- Webhooks in `../../ui/rest/chatwoot.go` bypass app Basic Auth and reject an
  empty effective secret unless `CHATWOOT_WEBHOOK_ALLOW_UNSIGNED` is set. A routed device's own `webhook_secret`
  takes its place, on the shared endpoint too (`chatwootWebhookRouteGate`). Only outgoing messages send back to
  WhatsApp; preserve `source_id = WAID:<message_id>` and sent-message echo guards.
- Persistent links support idempotency, replies, read/delete sync, and reverse
  routing. Preserve device/account/config scope; separate servers can reuse numeric
  IDs. Use `LinkMatchesRoute` in both directions and include the config ID in echo
  checks. Disabled siblings still count for inbox ambiguity. Use per-device webhook
  URLs when multiple servers share account and inbox IDs.
- Install the client registry before starting the persistent forward-retry worker
  in `../whatsapp/webhook_forward.go`.
- Keep `registryStore` limited to destination lookups and `historyStore` to chat,
  message and link operations. Test fakes implement these methods directly.
- Private contacts use normalized phone lookup; groups and unresolved `@lid`
  contacts use identifiers/custom attributes. Keep API tokens and config secrets out of logs.

## History import

- Direct Postgres import is separate from live REST forwarding and is supported
  only in legacy/env mode with the global DSN. Per-device configs use REST import.
  Retry history message POSTs only after HTTP 429. A timeout or server error can
  arrive after Chatwoot has stored the message.
- Direct import writes historical content/metadata. With
  `CHATWOOT_IMPORT_MEDIA_WITH_REST`, downloadable media first goes through REST for
  attachments; shared source IDs prevent duplicate import. Preserve configurable
  placeholders for media that cannot be downloaded.
- Media that expired on WhatsApp's servers is re-requested from the phone through
  `SyncOptions.RecoverExpiredMedia`. This package cannot import `../whatsapp`, so
  callers pass `whatsapp.NewBulkMediaRecovery(repo).Recover`, a new one per run. It
  waits for an answer that arrives on the device event loop: keep `SyncHistory` on
  its own goroutine.
- `SyncService.Close()` closes its importer pool; preserve cleanup of cached sync
  services on shutdown. Use sync/registry tests for routing changes and `pgimport`
  sqlmock tests for direct SQL behavior.
