# Media storage and cleanup

GOWA saves downloaded media on disk by default. Set `MEDIA_STORAGE=s3` to
save new downloads in a private S3-compatible bucket. Both backends serve the
same `/statics/media/` URLs. Database settings are independent of this choice.

## S3-compatible storage

Check that `whatsapp rest --help` lists `--media-storage`. Create a private
bucket and give GOWA `s3:PutObject` and `s3:GetObject` on a dedicated prefix
such as `gowa/media/*`. GOWA never creates a bucket, lists it or changes its ACL.
Keep unrelated objects outside this prefix. Anyone who knows a GOWA file URL
can fetch it by default, even when the bucket is private.

For example, to use MinIO on the same Docker network, set the following
variables and inject `S3_ACCESS_KEY_ID` and `S3_SECRET_ACCESS_KEY` as secrets.
Use HTTPS for remote endpoints.

```dotenv
MEDIA_STORAGE=s3
S3_BUCKET=whatsapp-media
S3_ENDPOINT=http://minio:9000
S3_REGION=us-east-1
S3_FORCE_PATH_STYLE=true
S3_PREFIX=gowa
```

For AWS S3, leave `S3_ENDPOINT` blank, set the bucket's region and keep
`S3_FORCE_PATH_STYLE=false`. For other providers, use their service URL,
signing region and addressing style. With temporary credentials, also set
`S3_SESSION_TOKEN` and restart with fresh credentials before they expire.
`--media-storage` overrides `MEDIA_STORAGE`. Restart the service or recreate
the Compose container after changes.

Set `APP_BASIC_AUTH` and `APP_STATICS_REQUIRE_AUTH=true` to protect downloads.
Use the complete REST `file_url` with the same `Authorization` header. While any
[Device API key](../README.md#device-api) is active, GOWA requires the signed
`device_id` and `sig` parameters, including on devices using Basic Auth. A key
needs `whatsapp:read` for media. Request a new link after a restart, key change
or change of device or account. A webhook path alone lacks this signature.
[MCP](mcp.md) `download_media` in path mode also returns a signed `file_url` while
any key is active. Resolve it against the server origin and use the same device key
or Basic Auth. OAuth-only clients can use `return: "content"` up to 5 MiB.
With no active keys, you can still resolve `statics/media/…` against the base URL
including `APP_BASE_PATH`.

GOWA streams the file from the bucket. Clients never need S3 credentials. For example,
`statics/media/123/2026-01-01/photo.jpg` maps to `gowa/media/123/2026-01-01/photo.jpg`
with the default prefix. In S3 mode, `file_path` can name a file that exists
only in the bucket.

Each public lookup that misses on disk can cost a bucket request. With
`APP_STATICS_REQUIRE_AUTH=false`, each GOWA process allows 32 such lookups
per second with a burst of 64. Excess requests to `/statics/media/` return
`429` with `Retry-After: 1`. Local reads, authenticated static routes, MCP
inline downloads and Chatwoot attachments do not share this limit.

- **Scope.** Webhook downloads, message and newsletter downloads, and media
  recovered from a phone use the selected backend. GOWA verifies downloads in
  temporary files before upload. Keep enough local temporary space for active
  downloads. QR codes, send preparation, private broadcast and status images,
  Chatwoot staging, scheduled uploads and Blast attachments stay local.
- **First switch from local storage.** When upgrading from a build without S3
  support, keep `MEDIA_STORAGE=local` until every process serving media URLs or
  replaying Chatwoot attachments supports S3. Drain and stop the old server
  before starting its replacement on the same store. Then enable S3 with the
  same bucket and prefix for all readers. Older builds return `404` for files
  stored only in S3.
- **Already using S3.** Keep `MEDIA_STORAGE=s3`, the existing bucket and prefix,
  and access to the same endpoint throughout the upgrade. Switching to local
  mode would break links and Chatwoot retries for S3-only files.
- **Switching backends.** GOWA reads local files first. It does not migrate
  files automatically. Before changing the bucket or prefix, switching back to
  local storage or downgrading to a build without S3 support, follow the steps
  below.
- **Verification.** Startup validates the settings. To check bucket access,
  download a message and fetch its `file_url`. A failed upload returns an error
  for explicit downloads. Automatic downloads omit the failed attachment and
  log the error. Neither case silently saves a local copy.
- **Retention.** Use a bucket lifecycle rule on the media prefix. Allow time
  for webhook consumers and Chatwoot retries before expiration. The disk metrics
  and cleanup commands below cover local files only.

### Moving or restoring S3 media

1. Drain active downloads, stop GOWA and pause any other writers before
   copying files. Keep the source bucket intact.
2. Copy the objects you need, including pending Chatwoot attachments, from
   `<prefix>/media/` to `statics/media/` for local storage or to the new
   bucket's media prefix. Preserve the relative paths. Check conflicts before
   overwriting any existing files.
3. Verify the copied files and read permissions before restarting. Update the
   storage settings and remove `--media-storage` if the older build does not
   support it. Start the server and check a stored media file before resuming
   traffic. Request a fresh signed URL if Device API keys are active.

## Storage locations

Paths are relative to GOWA's working directory: normally `src/` when running from
source, the directory where you start the binary, or `/app` inside Docker. The
repository's `docker-compose.yml` mounts `./storages` and `./statics` from the
project root into `/app/storages` and `/app/statics`.

| Path | Contents |
| --- | --- |
| `statics/media/` | Local webhook downloads and explicit downloads, including chat and date subdirectories. |
| `storages/<timestamp>-<uuid>-<name>` | Private status and broadcast images, plus any older image copies. |
| `storages/whatsapp.db` | Default SQLite store for WhatsApp sessions and keys. Also keeps sent messages, so a recipient that cannot decrypt one can ask for it again. Copies older than 7 days are removed when that account sends again. Deleting a chat or message does not remove them; logging out or deleting the device does. |
| `storages/chatstorage.db` | Default SQLite store for the device registry, chat history, schedules, Blast and other application records. |
| `storages/oauth.db` | Default SQLite store for MCP OAuth when enabled. |
| `storages/scheduled/` | Attachments retained for scheduled sends. Let the scheduler manage these files. |
| `storages/blasts/` | Reserved for shared Blast attachments. Keep exports, backups and other files outside this directory. |
| `storages/ui/` | Cached web dashboard. |
| `storages/history-*.json` | Plaintext history dumps from older versions. The commands below leave them intact. |

On a fresh volume, a PostgreSQL `DB_URI` covers every table by default.
Upgrades retain each existing default SQLite chat or OAuth store. Explicit
`DB_KEYS_URI`, `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI` settings take precedence.
Preserve both volumes, all configured databases and any S3 media.
[Check the existing stores](neon.md#existing-installations) before switching databases.
Startup cleanup can remove uploads that have no matching job in the selected store.

GOWA v10 stores ordinary incoming images once in the media backend and processes
history sync directly into the database. Review any old dumps separately because
they can contain private conversations. Upgrading leaves existing files in place.
Never delete the whole `storages/` directory to reclaim media space. Keep database files,
their SQLite `-wal`/`-shm` sidecars, and all Scheduled and Blast attachments. If you use custom
database paths or store your own files in these directories, exclude them before
running cleanup.

Blast keeps one shared attachment at `storages/blasts/<job-id>/<upload-uuid>/attachment`.
At startup, GOWA removes orphan uploads only under generated job IDs (UUIDv4 or
64 lowercase hex digits) and UUIDv4 upload directories. It also recognizes the
older `file-`, `image-` and `video-` filename prefixes. Startup skips symlinks and
upload directories containing more than one entry. Restore the chat database and
its matching uploads together before starting GOWA.

Run only one GOWA server per chat database. Before downgrading to a version
without Blast, let all Blasts finish or cancel them. Wait until every job
reports `sending: 0`, then stop GOWA before starting the older version.
Older versions leave Blast jobs in place even when you delete a device.
Pending sends can resume on a later upgrade.

To generate a PDF thumbnail, GOWA writes a copy of the document and the
rendered page to a private directory under the system temporary directory.
It removes the directory when processing finishes. If you override `TMPDIR`,
keep it outside the public `statics/` directory.

## Preview and remove old media

Choose a retention period that allows webhook consumers and Chatwoot to finish
copying attachments. Deletion makes previously returned local file paths and
static URLs unavailable. It does not delete messages from WhatsApp or GOWA's chat
history. A later media download may succeed if the stored metadata and WhatsApp's
copy are still available; do not rely on that as a backup.

Pause GOWA and any other writers during cleanup, and back up files you still need.
Run these commands from the directory containing the deployment's `statics/` and
`storages/`. For the repository's Docker Compose bind mounts, this is the project
root on the host. For named volumes or custom mounts, use their actual mounted
directories. Restart GOWA after cleanup.

The examples use GNU find on a Linux host. First preview files whose
modification time is at least 31 full days ago (`-mtime +30` rounds down to whole
24-hour periods). This is the local file age, not the original message date.

```sh
find ./statics/media -type f -mtime +30 -print
find ./storages -maxdepth 1 -type f -mtime +30 \
  -name '[0-9]*-????????-????-????-????-????????????*' -print
```

The second command only matches top-level filenames with the generated
timestamp/UUID shape. It skips `storages/scheduled/`, `storages/blasts/` and `storages/ui/`.
Neither command filters by extension, so extensionless downloads are included.
Neither follows symbolic links. Review every selected path before deletion.

After checking the preview, remove files with the same filters:

```sh
find ./statics/media -type f -mtime +30 -delete
find ./storages -maxdepth 1 -type f -mtime +30 \
  -name '[0-9]*-????????-????-????-????-????????????*' -delete
```

These commands leave directories in place and do not shrink the chat database.
There is currently no age-based chat-history pruning API. Deleting a session or
chat database is not a substitute for media retention.

## Reduce future downloads

Set `WHATSAPP_AUTO_DOWNLOAD_MEDIA=false` or start GOWA with
`rest --auto-download-media=false`, then restart the service. For Docker Compose,
recreate the container after changing its environment so the new setting takes
effect. This stops automatic incoming-media downloads. Existing files and explicit
REST/MCP media downloads remain available. Webhook consumers that require local
media files must account for this setting.

If you only want to skip status media, use `WHATSAPP_IGNORE_STATUS_MEDIA=true` or
`--ignore-status-media=true`. This covers personal statuses and statuses posted to a
group. Chat and message records can still grow independently
of media downloads.
