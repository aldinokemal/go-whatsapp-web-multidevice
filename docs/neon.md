# Run GOWA with Neon PostgreSQL

A single `DB_URI` can store WhatsApp sessions and keys, device registrations, chat
history, Chatwoot links and retries, scheduled sends, Blast jobs and recipients,
and [MCP OAuth](mcp-oauth.md) when enabled. Media and queued attachments stay on disk.

This guide uses a repository checkout, Docker Compose and a dedicated Neon database.
Check `whatsapp rest --help` for `--chat-storage-uri` if you use a release binary.
Earlier builds store chat history and OAuth in SQLite even with PostgreSQL sessions.

## Existing installations

Changing a URI does not transfer existing data. Stop GOWA and back up every
configured database together with `storages/` and `statics/`. Restore the matching
queue and attachments together before starting GOWA. Startup cleanup can remove
files that have no matching job in the selected database. GOWA stops before
initializing a missing queue table if it finds existing upload directories for
that queue. It cannot detect a mismatch between two initialized databases.

- **Upgrade in place.** Keep the existing volumes and settings. With a
  PostgreSQL `DB_URI`, GOWA keeps `storages/chatstorage.db` for the registry,
  chat history and queues if present. It checks `storages/oauth.db` independently
  and keeps it for OAuth if present. Each missing store defaults to PostgreSQL.
  Explicit `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI` settings take precedence.
- **Start fresh on Neon.** Use an empty database and new volumes. Keep the old
  deployment stopped and retain its backup. Pair WhatsApp again and reauthorize
  OAuth clients if needed. The old history and pending jobs remain in the old store.

Run only one GOWA server per database. A second server can interfere with paired
sessions and recovery of in-flight sends. Never reuse live session data copied
into another Neon branch.

The Blast worker checks for due jobs every second and the scheduler every five
seconds. These queries can keep the Neon compute active even when no devices
are connected. Stop development instances when you finish testing.

## Create the Neon database

1. In the Neon console, create a project in a region near your GOWA server.
2. Create a fresh database dedicated to this deployment. Use a role that can create
   and alter tables in its schema, as well as read and write them.
3. Open **Connect** and select the branch, compute, database, and role.
4. Turn **Connection pooling** off and copy the direct connection string.
   The direct hostname has no `-pooler` suffix.

See [Neon's connection instructions](https://neon.com/docs/connect/connect-from-any-app).
GOWA initializes and upgrades its schemas at startup. This guide uses a
direct connection. See [Neon's guidance on pooled and direct connections](https://neon.com/docs/connect/connection-pooling).

## Set GOWA's environment

From the repository root, create `src/.env` if it does not exist. If it already
exists, edit the matching entries without replacing the rest of the file. For a
new file, use this minimal configuration instead of copying the sample webhooks:

```dotenv
APP_PORT=3000
APP_HOST=0.0.0.0
APP_BASIC_AUTH='admin:replace-with-strong-password'
DB_URI='postgres://ROLE:PASSWORD@DIRECT_HOST/DATABASE?sslmode=verify-full'
DB_KEYS_URI=
CHAT_STORAGE_URI=
MCP_OAUTH_DB_URI=
WHATSAPP_WEBHOOK=
```

Replace the Basic Auth password and the database placeholders locally. Keep
credentials in `src/.env`, exclude the file from version control, and restrict
access with `chmod 600 src/.env`.

Adapt the connection string from Neon before setting `DB_URI`:

- GOWA accepts both `postgresql://` and `postgres://`.
- Use `DB_URI`. GOWA does not read Neon's conventional `DATABASE_URL` variable.
- Replace `sslmode=require` with `sslmode=verify-full` to require TLS and verify
  the server certificate and hostname. The driver uses the system CA store by
  default. If you use a custom image, include trusted CA certificates. See
  [Neon's secure connection guide](https://neon.com/docs/connect/connect-securely).
- Remove `channel_binding=require` if Neon includes it, preserving the other query
  parameters and valid `?` and `&` separators. GOWA uses `lib/pq` v1.12.3, whose
  [authentication implementation](https://github.com/lib/pq/blob/v1.12.3/conn.go)
  supports SCRAM-SHA-256 without channel binding.
- Keep the copied password's URL encoding. Special characters in URI credentials
  must be percent-encoded. The single quotes in the example also prevent Compose
  from expanding dollar signs in the value.

On a fresh volume, leave `DB_KEYS_URI`, `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI`
blank to use Neon for every table. Explicit flags override the environment. Check for `--db-uri`,
`--db-keys-uri`, `--chat-storage-uri` and `--mcp-oauth-db-uri` in the startup command.

Keep both volumes mounted. GOWA stores scheduled and Blast attachments under
`storages/scheduled/` and `storages/blasts/`. Downloaded media, uploads and QR
images also use local files. See [Media storage and cleanup](media-storage.md).

## Start GOWA with Docker Compose

Create `compose.neon.yml` in the repository root with the following content.
This builds the checked-out source and keeps local state in named volumes:

```yaml
services:
  gowa:
    build:
      context: .
      dockerfile: docker/golang.Dockerfile
    command: ["rest"]
    restart: unless-stopped
    env_file:
      - src/.env
    ports:
      - "127.0.0.1:3000:3000"
    volumes:
      - gowa_storages:/app/storages
      - gowa_statics:/app/statics

volumes:
  gowa_storages:
  gowa_statics:
```

Start the service and inspect its status and logs:

```sh
docker compose -f compose.neon.yml up -d --build
docker compose -f compose.neon.yml ps
docker compose -f compose.neon.yml logs --tail=100 gowa
```

Check for database initialization errors and confirm that the service stays
running. Keep raw logs private because startup output can include credentials.
The example exposes GOWA on the Docker host's loopback address.
For remote access, configure an authenticated HTTPS reverse proxy separately.

## Verify the database and restart behavior

1. In Neon's SQL Editor, select the branch and database from `DB_URI`. This query
   counts selected table names in the default schema without reading any records.

   ```sql
   SELECT
     count(*) FILTER (WHERE table_name IN ('whatsmeow_version', 'whatsmeow_device')) AS session_tables,
     count(*) FILTER (WHERE table_name IN (
       'gowa_schema', 'devices', 'chats', 'messages', 'message_edits',
       'message_reactions', 'poll_definitions', 'chatwoot_device_configs',
       'chatwoot_message_links', 'chatwoot_forward_queue', 'scheduled_sends',
       'blasts', 'blast_recipients', 'blast_cooldowns'
     )) AS application_tables,
     count(*) FILTER (WHERE table_name IN (
       'oauth_clients', 'oauth_consents', 'oauth_authorization_codes', 'oauth_tokens'
     )) AS oauth_tables
   FROM information_schema.tables
   WHERE table_schema = 'public' AND table_type = 'BASE TABLE';
   ```

   On a new database, expect `2` session tables and `14` application tables in this
   sample. Expect `0` OAuth tables until you first enable MCP OAuth, then `4`.
   Keep private session keys, message contents and OAuth records out of logs
   and screenshots.
2. Open `http://localhost:3000` on the Docker host, sign in with Basic Auth,
   add a device and pair WhatsApp. Check that the dashboard shows it as connected.
3. Run `docker compose -f compose.neon.yml restart gowa`. Check that the same
   device reconnects without pairing again. If you have chat history, schedules,
   Blasts or downloaded media, confirm they remain available after the restart.

Keep the same Neon database and named volumes on subsequent starts. Do not use
`docker compose down -v` unless you intend to delete the local state.

## Troubleshoot startup and persistence

- If GOWA reports an unknown database type, check the `postgresql://` or
  `postgres://` prefix.
- If GOWA logs that it kept an existing SQLite file, that store continues
  to use the local file. Review [existing installations](#existing-installations)
  before changing the selected store.
- If GOWA still creates SQLite files, check `DB_URI`, `env_file`, individual store
  overrides and command-line flags. After an environment change, run the Compose `up` command again to
  recreate the container. A restart alone does not reload container environment.
- For permission or schema errors, check the selected Neon database and role.
  The role needs permission to create and alter tables, as well as read and write them.
- For TLS errors, keep TLS enabled and check the hostname, network access, and CA
  configuration. Remove the unsupported `channel_binding` parameter if present.
- If pairing is lost after restart, confirm that `DB_URI` still points to the same
  branch and database and that `DB_KEYS_URI` is blank. If history or jobs are
  missing, check `CHAT_STORAGE_URI`. If attachments are missing, verify that the
  original named volumes are mounted.
