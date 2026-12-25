# Working on GOWA

GOWA is a Go WhatsApp API server using whatsmeow, Fiber, SQLite and PostgreSQL. The Go module
and local runtime directory are `src/`. `rest` also mounts MCP at `/mcp` when
enabled; both transports share the same device manager and usecases.

## WhatsApp protocol verification

- [whatsmeow](https://github.com/tulir/whatsmeow) is GOWA's base WhatsApp library.
  Every agent working on WhatsApp protocol behavior must verify relevant assumptions
  against upstream source and documentation before implementing or reviewing changes.
- Use the version pinned in `src/go.mod` (and any applicable module replacement).
  Inspect the matching module source or upstream revision; do not assume upstream
  `main` matches GOWA's dependency. This applies to messages, events, JIDs, receipts,
  presence, authentication, sessions, and protocol types.
- Identify the upstream files or symbols checked in the work summary. If the relevant
  source is unavailable or behavior remains uncertain, state that limitation rather
  than claiming protocol verification. Preserve GOWA's own API contracts and
  application behavior when integrating upstream behavior.

## Working scope and completion

- Use the applicable scoped `AGENTS.md` and task-relevant source. The entry points
  below are routing hints; follow the ones needed for the affected behavior.
- For multi-step work, identify the requested outcome and how to verify it. Continue
  through implementation, relevant checks, and fixes caused by the change. When the
  request includes running or inspecting the result, include that in completion.
  If blocked, report what remains and the specific missing input or access.
- Preserve unrelated working-tree changes. Keep `.env`, SQLite databases, session
  data, QR codes, generated media, and history dumps out of commits.
- Local tests using temporary databases, mocks, and fake clients can be run and
  repaired within the task without repeated approval. Running the app against saved
  sessions can reconnect real WhatsApp devices; use that runtime only within the
  user's authorized scope.

## Task entry points

- [CLI installation and diagnostics](docs/cli.md) use `src/cmd/` and
  `src/internal/{cli,setup,doctor}/`. Keep offline checks independent of server
  startup. Use private temporary projects and mock receivers for acceptance tests.
- DTOs and interfaces: [domains](src/domains/AGENTS.md). Business orchestration:
  [usecases](src/usecase/AGENTS.md). Input rules: [validation](src/validations/AGENTS.md).
- REST, MCP, and websocket transport: [UI adapters](src/ui/AGENTS.md). For MCP
  authentication, use [the OAuth guide](docs/mcp-oauth.md).
- Device lifecycle, events, JIDs, and presence: [WhatsApp infrastructure](src/infrastructure/whatsapp/AGENTS.md).
  For webhook payload changes, consult [the payload contract](docs/webhook-payload.md).
- SQL queries, migrations, and cleanup: [chat storage](src/infrastructure/chatstorage/AGENTS.md).
- [Downloaded media](docs/media-storage.md) under `statics/media/` uses
  `src/pkg/mediastore`. Preserve relative paths, local reads of older files and
  `/statics` authentication with either backend. Leave private staging, QR codes,
  scheduled uploads and Blast on disk. Test S3 with synthetic files.
- Chatwoot routing, live sync, and history: [Chatwoot infrastructure](src/infrastructure/chatwoot/AGENTS.md).
  Setup or routing-mode changes: [configuration](docs/chatwoot.md).
  Direct Postgres changes: [scoped guide](src/infrastructure/chatwoot/pgimport/AGENTS.md).
- CSV Blast runs in REST alongside Scheduled. See [the Blast usecase](src/usecase/blast.go)
  and [its worker](src/usecase/blast_worker.go). The dashboard shows Messaging → Blast
  when `/app/info` reports `blast_sends`. Use synthetic CSVs and fake senders for tests.
- Dashboard: the separate gowa-ui repository, released as one HTML file that the
  server downloads and serves at `/`. Its contract is `/app/info`, `X-Device-Id`, and
  WebSocket query authentication.
- Optional direct voice and H.264 video use the [signed plugin contract](docs/voice-plugin.md).
  Keep the public build independent of all private sources and signing secrets.
  Only the existing paired client owns the WhatsApp connection and Signal store.
  Never add a local fork to the Go module graph or Docker context.
  The Docker builder verifies the Linux worker for the target architecture.
  Use a release-files-only `voip-assets` build context for an offline rehearsal.
  Test with an empty storage mount, no network and no runtime plugin mount.
  Build the worker, server, SDKs and Docker bundler with standard Go. Only
  the v0.1.0 worker used Garble. The signed manifest and IPC handshake
  identify a worker independently of embedded Go build metadata.
- Route families: `/app` holds server routes only (`/app/info`, `/app/metrics`);
  device lifecycle lives under `/devices/:device_id/...`; everything else is device
  scoped through `X-Device-Id`. API responses use snake_case fields, never raw
  whatsmeow structs. Webhook event names are the `EventType*` constants.
- Startup and configuration: `src/cmd/root.go`, `src/cmd/rest.go`,
  `src/cmd/helpers.go`, `src/config/settings.go`, and `src/.env.example`. Configuration
  uses package globals. Explicit flags override environment and `.env` values.
  On fresh installations PostgreSQL `DB_URI` covers sessions, application
  tables and MCP OAuth. Preserve each existing default SQLite chat and OAuth
  file independently on upgrade unless the corresponding override is set.
  Keep `DB_KEYS_URI`, `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI` independent.
  Never switch queued uploads to an empty database silently. Keep one REST
  process per store.
  `initApp` assembles services for REST and MCP. Use `buildApp` to exercise the
  production routes with injected dependencies without reconnecting devices.
- Packaging: `docker/golang.Dockerfile`, `docker/entrypoint.sh`, and `.github/workflows/`.
  Read toolchain versions from those files and `src/go.mod`. `AppVersion` is a source
  constant in `src/config/settings.go`; release builds do not inject it with ldflags.
  Release jobs require a pushed tag and generate GoReleaser configuration in `/tmp`;
  there is no committed `.goreleaser.yml`. Both release workflows require the
  reusable Go checks. A manual branch build publishes a commit-based Docker tag.
  Keep the Docker context restricted to build inputs when adding embedded files.
- Publishing a stable release: use [new-release](.agents/skills/new-release/SKILL.md)
  only when explicitly invoked. For an existing release's notes, use
  [update-release-note](.agents/skills/update-release-note/SKILL.md).

## Cross-layer contracts

- Keep transport parsing in `ui/`, orchestration in `usecase/`, and DTOs/interfaces
  in `domains/`. Preserve JSON/form fields used by REST, MCP, and browser clients.
- User-facing chat/message access must carry device scope. After login, storage
  uses `client.Store.ID.ToNonAD().String()`, not the user-facing device alias.
- For repository changes, check `src/domains/chatstorage/interfaces.go`, the matching
  `src/infrastructure/chatstorage/sqlite_repository*.go` and the device wrapper
  `src/infrastructure/whatsapp/chatstorage_wrapper.go`. The wrapper embeds the base
  repository. Override methods only when they need device-specific behavior.
- Tests that mutate config, package globals, or scheduler state stay serial and
  restore that state. Use existing colocated test helpers and stubs.

## Local commands and validation

Run Go commands from `src/`; select checks for the affected behavior:

```sh
go test ./path/to/affected/package/...
go test ./...
go vet ./...
go build -o whatsapp .
```

Choose checks for the changed behavior. Use the full suite for shared contracts,
startup, or broad changes. After relevant checks pass, repeat or broaden them only
for new edits, failures, or unresolved risks. For Markdown-only changes, check the
diff and references; application tests are unnecessary. Report checks actually run
and any unverified behavior.

Go commands share one machine with other agents and the user's own servers:

- Run one full suite, `-race` run or image build at a time. Reviewers of the same
  source tree and build tags reuse its result instead of starting their own.
- Omit `-count=1`. Go reruns a cached test when its code, files or environment change.
  Add it only for a flaky test, one that depends on a database or network service,
  or after installing a tool that a test skips without, such as `ffmpeg`.
- Repeat or mutate with `-run` on the affected package, not alongside a full suite.
- Export `GOFLAGS="-trimpath -p=2"`. Without `-trimpath`, Go recompiles every GOWA
  package for each checkout path. Each extra `-p` slot can run another linker of
  about 650 MB.
- Use the default `GOCACHE`. A private one starts cold and can reach gigabytes, so
  delete it when the task ends.

Default SQLite builds use CGO; `-tags purego` selects `modernc.org/sqlite` when that
build variant is relevant. Run `go mod tidy` when changing dependencies.

For an authorized runtime check, `go run . rest` starts the server. Runtime paths
are relative to the process directory. Direct runs use `src/storages`
and `src/statics`; Docker Compose mounts the root-level directories into `/app`.
Keep these paths excluded from hot reload in `src/.air.toml`. The Docker entrypoint
fixes volume ownership before dropping to `gowauser`.
