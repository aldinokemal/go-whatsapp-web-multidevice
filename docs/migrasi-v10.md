# Migrating to GOWA v10

GOWA v10 changes 17 list operations. Check client and SDK compatibility before upgrading the server.

## Upgrading from v10.11.1 to v10.12.0

Stop GOWA and back up the databases, `storages` and `statics` together.
Startup adds a table to SQLite and PostgreSQL chat storage to keep replayed
reactions from undoing later changes. GOWA v10.11.1 rejects the upgraded
PostgreSQL schema. To roll back, save newer writes and restore the backup.

- Before posting a [group status](sdk/readme.md#group-statuses-in-v10120),
  check that `GET /app/info` returns `results.group_status: true`. Older
  servers ignore the flag and send an ordinary group message. Use the group
  JID and the returned message ID to revoke your own status. Include
  `as_group_status: true` if the chat was deleted or the send reported a local
  storage failure. Star, unstar and delete-for-me return HTTP 400 for stored
  group statuses.
- Check chat bot filters before upgrading. A [group status](webhook-payload.md#group-status)
  arrives as a `message` with `payload.is_group_status`. A [linked clip or HD copy](webhook-payload.md#linked-messages)
  can repeat the parent's caption with a different message ID. To avoid a
  second reply, check for `payload.association.type` equal to `motion_photo`
  or ending in `_dual_upload`. Keep album items separate.
- History sync can now import reactions from the parent message. Chatwoot
  skips duplicate HD uploads during live forwarding and history import.
- For [direct calls](voice-calls.md#install-the-voice-plugin), wait for active
  calls to finish before upgrading. If you set `WHATSAPP_VOIP_PLUGIN_PATH`
  or `--voip-plugin-path`, install the signed v0.2.2 worker and its matching
  sidecars together. Check `results.voip.version` in `GET /app/info` for
  `0.2.2` before using the new call diagnostics.

## Upgrading from v10.11.0 to v10.11.1

- For [direct calls](voice-calls.md), allow outbound UDP on ports 3478 and 3480.
  Wait for active calls to finish before upgrading. The official v10.11.1
  Docker image includes worker v0.2.1. With calls enabled and no path
  override, native installations download it on startup if needed.
- For a [manual installation](voice-calls.md#install-the-voice-plugin), put
  the signed worker for your platform and its matching `.json` and `.sig`
  files in a new directory. Update `WHATSAPP_VOIP_PLUGIN_PATH` or
  `--voip-plugin-path` to point to the new executable. The flag takes
  precedence. Restart native installations. With Docker Compose, bind-mount
  the host directory read-only, use the path inside the container and
  recreate the GOWA service with your existing data volumes. A restart alone
  keeps the old environment.
- With calls enabled, check `GET /app/info` for both `results.voip.state` set to
  `available` and `results.voip.version` set to `0.2.1`. A cached worker can
  remain available while GOWA downloads the new one or if the download fails.
- On Windows or if you installed [media tools](cli.md#media-tools-for-sending-messages)
  in custom locations, set their absolute paths in the server process environment.
  Sending media no longer searches `PATH`.

## Upgrading from v10.10.0 to v10.11.0

Stop GOWA and back up the databases and the `storages` and `statics` volumes together.
Startup migrates SQLite and PostgreSQL even if [send pacing](#send-pacing) is off.
GOWA v10.10.0 rejects the upgraded PostgreSQL schema. To roll back, stop GOWA,
save newer writes and restore the pre-upgrade backup.

- The session database now keeps [copies of sent messages](media-storage.md) for resend
  requests. Deleting a message or chat leaves those copies in place. GOWA removes
  copies older than 7 days the next time the account sends a message.
- `WHATSAPP_FULL_HISTORY_SYNC=true` also enables importing incoming `FULL` batches.
  Only a new Desktop pairing requests the full history from the phone.
- To send only to the number supplied, set `WHATSAPP_SEND_EXACT_NUMBER=true`.
  By default GOWA can use the number as registered with WhatsApp.
- Check webhook filters for [`chat.archive`](webhook-payload.md#chat-archive-events).
  Native-flow button parameters can include sensitive payment details.
- Review [SDK changes](sdk/readme.md#interactive-replies-in-v10110) before using menu
  replies, per-device Chatwoot signatures or retrying failed lookups.

## Upgrading from v10.9.0 to v10.10.0

Back up all databases and the `storages` and `statics` volumes together before starting
the new server. Startup migrates both [PostgreSQL](../src/infrastructure/chatstorage/postgres_migrations.go)
and [SQLite](../src/infrastructure/chatstorage/sqlite_repository_migrations.go) application
storage, even if you never issue a Device API key.
GOWA v10.9.0 rejects the new PostgreSQL schema. It can open the upgraded SQLite
file but does not enforce Device API keys. To roll back, stop the server, preserve
newer writes and restore a consistent pre-upgrade backup. Check access before
reopening the service.

Review `WHATSAPP_WEBHOOK` and replace any sample administrator credentials in
existing installations. The new `.env.example` leaves both settings empty and
sets `APP_STATICS_REQUIRE_AUTH=true`, so set `APP_BASIC_AUTH` before starting.
The runtime default for static file authentication remains off when unset.

Before issuing a [Device API key](device-api.md), check that the device's clients
support Bearer authentication. Basic Auth and MCP OAuth lose access to that device's
WhatsApp operations immediately. While any key exists, every device must use the
complete signed `qr_link` or `file_url` with the original credentials.
Review the [SDK changes](sdk/readme.md#device-access-in-v10100) before regenerating clients.

## Send pacing

The optional `WHATSAPP_SEND_PACING_PER_MINUTE` limit defaults to 0 (off).
To enable it, set `WHATSAPP_SEND_PACING_ENABLED=true`, a positive minute limit
and `WHATSAPP_SEND_PACING_DAILY_LIMITS`. Slots paired to the same account share
the rolling limit. Startup creates `send_pacing_slots` even when the limit is off.

With the limit enabled, each attempt holds a slot until it finishes. The slot
then counts for 60 seconds unless GOWA can confirm the message never left.
Interrupted attempts count for 60 seconds from server startup. GOWA also counts
synced phone sends and ignores echoes of its own sends.

### Daily schedules

Back up chat storage before upgrading. Startup adds two columns to `devices` even when
pacing is disabled. GOWA v10.7.0 rejects the upgraded PostgreSQL schema. To roll back,
preserve newer writes before restoring the backup.

Existing paired slots use their creation time because earlier versions did not record
pairing time. GOWA keeps the last paired number and pairing time across logout so the
same number keeps its age. A first pairing or a different number starts both
[send pacing schedules](https://docs.gowaoss.dev/configuration#send-pacing) on day 1.

## Chat labels and notifications in v10.7.0

Back up chat storage before the first start. GOWA v10.6.1 rejects the upgraded PostgreSQL schema.
If you need to roll back, preserve any newer writes before restoring a compatible backup.

Read `results` in `GET /app/info` before showing these controls. Treat missing flags as unavailable.
Select the device with `X-Device-Id` in REST or `device_id` in the `whatsapp_chat` MCP tool.

| Server flag | REST request | MCP action | OAuth scope |
| --- | --- | --- | --- |
| `labels` | `GET /labels` or `GET /chats?label_id=5` | `list_labels` or `list_chats` | `whatsapp:read` |
| `labels` | `POST /labels` or `PATCH /labels/{label_id}` | `create_label` or `update_label` | `whatsapp:manage` |
| `labels` | `POST /chat/{chat_jid}/label` with `label_id` and `labeled` | `label_chat` | `whatsapp:manage` |
| `labels` | `DELETE /labels/{label_id}` | `delete_label` | `whatsapp:delete` |
| `chat_mute` | `POST /chat/{chat_jid}/mute` with `muted` | `mute` | `whatsapp:manage` |

**Review existing [OAuth grants](mcp-oauth.md#permissions-and-devices).** Clients with `whatsapp:delete` can now delete labels. To remove a label from just one chat, send `labeled: false` with the label ID.

WhatsApp may reject labels on non-Business accounts. The server adds label tables to chat storage on startup.
Label lists use local data and can lag behind WhatsApp while the account syncs.
To keep Go SDK v10.6.0 working, REST omits label IDs by default. Use `GET /chats?include_labels=true`
or `GET /chat/{chat_jid}/messages?include_labels=true` for IDs on each chat or in `chat_info`.
Filtering by `label_id` works independently. MCP includes IDs automatically. Unlabeled chats omit `labels`.
See the [SDK examples](sdk/readme.md#chat-labels-and-notifications).

For a timed mute, send `muted: true` with `duration_seconds` set to `28800` (8 hours) or `604800` (1 week).
Omit the duration or use `0` for an indefinite mute. Send `muted: false` to unmute.

For [automatic Chatwoot inbox setup](chatwoot.md#creating-the-inbox-automatically), check `results.chatwoot_device_auto_create`.
[Raw webhook data](webhook-payload.md#raw-message) stays off by default. Before enabling `WHATSAPP_WEBHOOK_INCLUDE_RAW`, review every global and device webhook destination. Matching events can carry media keys and message secrets.

## Video calls in v10.6.0

Direct calls remain off by default. If you already use voice, update any Go SDK
status pollers to v10.6.0 or later before enabling video. Check `results.video_calls` in
`GET /app/info`. A cached v0.1.0 worker still supports voice. For video use
the signed v0.2.0 worker and gowa-ui v1.19.0 or later. Forward WebSocket
upgrades for `/call/video` alongside `/call/audio` and `/ws`. See the
[call guide](voice-calls.md) for permissions and offline upgrades.

Chatwoot integrations can [create or reuse an inbox](chatwoot.md#creating-the-inbox-automatically)
with `auto_create`. Existing configurations with an explicit `inbox_id` keep manual setup.

## Profile photos and channels in v10.6.0

Check `results` in `GET /app/info` before offering these actions. Older servers omit the flags.
Select the account with `X-Device-Id` in REST or `device_id` in MCP. All four MCP actions require `whatsapp:manage`.

| Server flag | REST request | MCP tool and action |
| --- | --- | --- |
| `remove_avatar` | `DELETE /user/avatar` without a body | `whatsapp_user` → `remove_avatar` |
| `newsletter_management` | `POST /newsletter/create` with `name` and optional `description` | `whatsapp_newsletter` → `create` |
| `newsletter_management` | `POST /newsletter/mute` with `newsletter_id` | `whatsapp_newsletter` → `mute` |
| `newsletter_management` | `POST /newsletter/unmute` with `newsletter_id` | `whatsapp_newsletter` → `unmute` |

Removing the profile photo affects the selected account. To replace it, keep using `POST /user/avatar`.
Channel creation returns the channel JID in `results.id`. Pass that value as `newsletter_id` to change notifications without unfollowing the channel.

## Account and messaging updates

**GOWA v10.5.0** adds five routes, new fields on two send routes and an account indicator on device status. For mixed deployments, read the flags under `results` in `GET /app/info`. Treat a missing flag as unavailable. The dashboard and n8n node ship separately.

| Task | REST request | Server flag | MCP tool and argument |
| --- | --- | --- | --- |
| Change profile About | `POST /user/about` with `about` | `profile_about` | `whatsapp_user` with `action: "set_about"` |
| Vote or withdraw | `POST /message/{message_id}/poll-vote` with `phone` and `options` | `poll_vote` | `whatsapp_message` with `action: "poll_vote"` |
| Delete a chat | `POST /chat/{chat_jid}/delete` without a body | `delete_chat` | `whatsapp_chat` with `action: "delete"` |
| Choose who can add members | `POST /group/member-add-mode` with `group_id` and `member_add_mode` | `group_membership_settings` | `whatsapp_group` with `action: "set_settings"` |
| Require admin approval | `POST /group/join-approval` with `group_id` and `join_approval` | `group_membership_settings` | `whatsapp_group` with `action: "set_settings"` |
| Style a text status | `POST /send/message` to `status@broadcast` with `background_color`, `text_color` or `font` | `status_styling` | `whatsapp_send` with `type: "text"` |
| Customize a link preview | `POST /send/link` with `phone`, `link`, `caption` and custom preview fields | `custom_link_preview` | `whatsapp_send` with `type: "link"` |
| Check for a Business account | `GET /devices/{device_id}/status` | Read `results.is_business` directly | REST only |

Send the original slot ID in `X-Device-Id` for the seven POST requests. Encode spaces as `%20` and literal plus signs as `%2B`. In n8n version 2, enter the raw ID and let the node encode it. For device status, the URL selects the slot.

- **Polls** use the creation message ID and exact option names from the [poll event](webhook-payload.md#poll-messages). Send `"options":[]` to withdraw. GOWA needs the original message, its option list and the account's encryption secret. For an older group poll created with a phone JID, GOWA checks the current group mode before encrypting a vote. Keep the same group JID and poll ID after a switch to LID addressing.
- **Chat deletion** removes the conversation for this account across linked devices. After WhatsApp accepts the request, GOWA removes the corresponding local history. Other participants, downloaded files, call logs and scheduled sends are unaffected. The session database also keeps [copies of sent messages](media-storage.md) for resend requests until that account sends again after 7 days. To let an MCP OAuth client delete chats, authorize it again and select `whatsapp:delete_chat`. Existing permissions stay unchanged.
- **Group settings** accept `admin_add` or `all_member_add`. Pass an explicit boolean for `join_approval`. Changing it leaves pending requests alone. Read `member_add_mode` and `is_join_approval_required` from `GET /group/info` after a partial failure.
- **Status colors** use `#RRGGBB`. For links, any nonempty `preview_title`, `preview_description` or `preview_thumbnail_url` replaces automatic metadata. Omit all three to keep automatic previews.
- **Business status** is true when a logged-in account has a recognized Business platform or a nonblank business name. False can mean no login or missing metadata. The incoming webhook's `is_business` describes the message sender separately.

See the [SDK method names](sdk/readme.md#account-and-messaging-methods) and [MCP permissions](mcp-oauth.md#permissions-and-devices).

## What changes for v9 users

**Upgrade to [gowa-ui v1.14.0](https://github.com/aldinokemal/gowa-ui/releases/tag/v1.14.0) or later first.** The server downloads the latest dashboard at runtime. Older dashboards expect an array from `/devices` and read group details from `Name` and `Participants`. On a v10 server they show an empty device picker and unnamed groups. Dashboard v1.14.0 reads both formats.

List responses use `{data, pagination}`. The default page size depends on the operation.

- Chats, message history, schedules and call logs come from the GOWA database. These lists and cursor-based channel queries return 25 items by default.
- Ten collections still return all items when you omit `limit` or set it to `0`. These include groups, members, join requests, contacts, detailed contacts, the blocklist, followed channels, live update subscriptions, devices and Chatwoot configurations. Set `limit` to 1 through 100 to request a page. For collections WhatsApp sends in full, pagination reduces only the response size.

Clients that read full collections in v9 should switch from `results` to `results.data`. Only group summaries and group members have different row formats.

The existing routes and actions use the v10 contract directly. There are no temporary aliases such as `/page` or `_page`. Stay on v9 until your clients are ready, or test v10 in a separate environment. Explicit exports such as the group member CSV still include every row.

| Operation | v9 | v10 |
|---|---|---|
| Chats, scheduled sends and call logs | 25 per page | 25. The chat filter `archived` distinguishes omitted, true and false. |
| Chat history | 50 per page | 25. Send `limit=50` to keep the previous size. |
| Channel directory | 20 per page with a cursor | 25. Keep using `cursor` and `next_cursor`. The maximum is 50. |
| Channel messages and updates | 50 per page with ID markers | 25. Send `count=50` for the previous size. Keep the same direction (`before` or `after`) and `since` filter. |
| Joined groups, members and join requests | Full lists with members embedded in groups | Separate lists, complete by default. Group summaries contain `jid`, `name`, `participant_count` and `created_at`. |
| Contacts, detailed contacts and blocklist | Full lists | Complete by default. GOWA merges verified PN/LID pairs before counting and paging. |
| Followed channels and active live update subscriptions | Full lists | Complete by default for the selected device. |
| Device registry and Chatwoot configurations | Full lists | Complete by default within each operation's access rules. |

## Chats, messages, scheduled sends and call logs

| REST (GET) | MCP | Client changes |
|---|---|---|
| `/chats` | `whatsapp_chat`, action `list_chats` | Still 25 by default. On both transports, omit `archived` for all chats, use `true` for archived chats or `false` for active chats. |
| `/chat/{chat_jid}/messages` | `whatsapp_chat`, action `get_messages` | The default drops from 50 to 25. To keep 50 messages, send `limit=50` over REST or `"limit": 50` over MCP. |
| `/send/schedules` | `whatsapp_schedule`, action `list` | Still 25 by default. Keep the status, message type and search filters on subsequent pages. |
| `/call/logs` | REST only | Still 25 by default. Keep the device and `chat_jid` filter unchanged. |

All four operations accept `limit` from 1 to 100 and `offset` starting at 0. Omit both for the first page. If you sent `limit=0` to request the default in v9, omit it in v10. Empty or mistyped parameters now return HTTP 400. This includes `limit=` and `offset=` on all lists and the chat filters `archived=`, `has_media=`, `media_only=` and `is_from_me=`. Omit unused parameters instead of sending empty values as v9 allowed. The selected device and filters determine `pagination.total`.

Suppose one device has 26 archived chats. Request the first page with `GET /chats?archived=true` or pass these parameters to MCP `tools/call`.

```json
{"name":"whatsapp_chat","arguments":{"action":"list_chats","archived":true}}
```

Both return 25 chats with `pagination` set to `{"limit":25,"offset":0,"total":26}`. For the last chat, request `GET /chats?archived=true&offset=25` or add `"offset": 25` to the MCP `arguments`. Keep `X-Device-Id` unchanged. Read the page from `results` in REST or `structuredContent` in MCP.

For message history, use the same full chat JID on both transports (for example, `628123456789@s.whatsapp.net`). The page also includes `chat_info`. You can combine `search` with time, media and sender filters. `pagination.total` counts all matches across those filters. GOWA applies `offset` after filtering.

## Groups, members and join requests

| REST (GET) | MCP | Changes from v9 |
|---|---|---|
| `/user/my/groups` | `whatsapp_user`, action `my_groups` | By default, each entry in `data` contains `jid`, `name`, `participant_count` and `created_at`. These replace `JID`, `Name`, `ParticipantCount` and `GroupCreated` respectively. |
| `/group/participants` | `whatsapp_group`, action `participants` | Read members from `data` (previously `participants`). The page still includes `group_id` and `name`. |
| `/group/participant-requests` | `whatsapp_group`, action `join_requests` | The former array is now an object with `data` and `pagination`. |

All three return every row if you omit `limit` or set it to `0`. Set `limit` to 1 through 100 to request a page. For groups, `search` matches part of a name or JID regardless of case. Keep the device and `search` unchanged across pages. For members and join requests, keep the same `group_id` and device.

Starting in v10.4.0, use `GET /user/my/groups?participants=true` or pass `{"action":"my_groups","participants":true}` to `whatsapp_user`. Each returned group includes a `participants` array without `display_name`. Pagination applies to groups, not members. An empty array means WhatsApp returned no members for that group. WhatsApp has capped this query at 500 groups ([#553](https://github.com/aldinokemal/go-whatsapp-web-multidevice/issues/553)), so `pagination.total` counts the groups it returned. See the [SDK upgrade guide](sdk/readme.md#joined-groups) if you pass optional arguments by position.

For earlier v10 builds, display names or member pagination, use the group `jid` to request its members. For a group with 26 members, `GET /group/participants?group_id=120363000000000000@g.us` returns all 26. With `limit=25`, the first page contains 25 members and `limit=25&offset=25` returns the last one. The equivalent MCP request for page two uses these arguments.

```json
{"name":"whatsapp_group","arguments":{"action":"participants","group_id":"120363000000000000@g.us","limit":25,"offset":25}}
```

Download the complete CSV with `GET /group/participants/export?group_id=120363000000000000@g.us`. The export includes every member even when the group exceeds the JSON page limit of 100.

## Contacts and blocklist

| REST (GET) | MCP | Row fields |
|---|---|---|
| `/user/my/contacts` | `whatsapp_chat`, action `list_contacts` | `jid` and one display `name`. |
| `/user/my/contacts/detailed` | `whatsapp_user`, action `my_contacts_detailed` | Individual contacts with `jid` and, when available, `lid`, `full_name`, `first_name`, `push_name` and `business_name`. |
| `/user/my/blocklist` | REST only | `lid`, optional `pn` and `active`, which is either `true` or `null` (unknown). |

All three keep rows in `data` and add `pagination`. Omit `limit` or send `limit=0` for all rows. For pages, use `limit` from 1 to 100 and `offset` starting at 0. GOWA sorts rows by JID.

A PN is a phone number JID. A LID is a WhatsApp local identifier. When the device identity store links both entries, GOWA returns one contact under the phone number JID. Contacts with only a LID keep it. Matching names or digits alone never merge contacts.

For detailed contacts, each name field comes from the PN entry first. If that field is empty, GOWA uses the corresponding field from the linked LID entry. A failed mapping lookup returns an error so the client can retry. If no mapping exists yet, the two entries remain separate.

With exactly one PN/LID pair among 27 individual entries, GOWA returns 26 contacts and sets `pagination.total` to 26. Omit `limit` for all 26. With `limit=25`, get the last contact with `GET /user/my/contacts/detailed?limit=25&offset=25` or send these MCP parameters on the same device.

```json
{"name":"whatsapp_user","arguments":{"action":"my_contacts_detailed","limit":25,"offset":25}}
```

GOWA merges blocklist entries only when WhatsApp supplies an unambiguous active PN/LID link. The `lid` field can hold a phone number JID if WhatsApp supplied that identifier. Check subsequent pages when confirming a block. Only list reads change. `POST /user/block` and `POST /user/unblock` still return the entries WhatsApp sends for each command.

## Followed channels and live updates

| REST (GET) | MCP | Contents of `data` |
|---|---|---|
| `/user/my/newsletters` | `whatsapp_user`, action `my_newsletters` | Channels the device follows, with metadata such as `id` and `thread_metadata.subscribers_count`. |
| `/newsletter/live-updates` | `whatsapp_newsletter`, action `live_updates_list` | Subscriptions the device registered so GOWA can renew permission to receive channel updates. |

Both lists sort by channel JID. Omit `limit` or send `limit=0` for the full v9 collection. To read pages on the same device, use `limit` from 1 to 100 and `offset` starting at 0. With 26 followed channels and `limit=25`, fetch the last channel with `GET /user/my/newsletters?limit=25&offset=25` or this MCP request.

```json
{"name":"whatsapp_user","arguments":{"action":"my_newsletters","limit":25,"offset":25}}
```

GOWA fetches the channel list from WhatsApp and selects the requested rows. It requests details only for channels on that page with a missing or zero subscriber count. If a detail request fails, the client still receives the original metadata.

For live updates, `pagination.total` counts all subscriptions registered for renewal on the selected device. They still count during retries, even after the previous permission expires. Check `expires_at` and `last_error` for renewal status.

## Channel directory, messages and updates

REST and the `whatsapp_newsletter` MCP tool support all three operations. Read continuation markers from `results` in REST or `structuredContent` in MCP. Keep the device, channel and filters unchanged throughout.

| REST (GET) | MCP action | Default size (v9 to v10) | How to continue |
|---|---|---|---|
| `/newsletter/directory` | `directory` | `limit` changes from 20 to 25 (maximum 50) | While `has_more=true`, pass `next_cursor` as `cursor` with the same search or browsing filters. Stop when `has_more=false`. |
| `/newsletter/messages` | `messages` | `count` changes from 50 to 25 (maximum 100) | Omit `before` for the latest messages. Use `next_before` from each nonempty page to fetch older messages. |
| `/newsletter/message-updates` | `message_updates` | `count` changes from 50 to 25 (maximum 100) | Start with a known positive server ID in `after`. Replace `after` with `next_after` on each subsequent request. If you use `since`, keep the original Unix timestamp in seconds. |

Suppose a directory query for `search_text=news` returns `next_cursor` with the value `abc+/=`. Over REST, send `GET /newsletter/directory?search_text=news&cursor=abc%2B%2F%3D`. Over MCP, send the original `"cursor":"abc+/="` with `"search_text":"news"`. A cursor works only for the query that produced it.

For server IDs 138, 145 and 141, a message page returns `next_before=138`, the smallest ID. An update page with the same IDs returns `next_after=145`, the largest. Use those values directly as exclusive bounds even when IDs have gaps or several updates share a timestamp. This MCP request keeps the same time filter.

```json
{"name":"whatsapp_newsletter","arguments":{"action":"message_updates","newsletter_id":"120363024512399999@newsletter","after":145,"since":1782777600}}
```

A short message or update page can still have a successor. The final request may return `data: []` without a marker. GOWA reports an error if WhatsApp returns a cursor that fails to advance or a message page with duplicate, invalid or out-of-range IDs.

Save each marker only after processing the whole page. When reading the full directory, track every cursor and report an error if one repeats. Each request reads the current WhatsApp data, so changes between requests can affect the results.

## Device registry and Chatwoot configurations

Both REST operations use the server's configured API authentication. In v9, rows appeared directly in `results`. In v10, read `results.data` and `results.pagination`. Omit `limit` or send `limit=0` for the full list. The maximum explicit `limit` is 100 and the initial offset is 0.

| GET route | Access and row fields |
|---|---|
| `/devices` | This administrative route needs no device selection. It lists slots from the same device manager with `id`, `state` and `created_at`. It includes `jid`, `phone_number` and `display_name` when available. |
| `/chatwoot/configs` | With `CHATWOOT_ENABLED=true`, this administrative route lists saved per-device configurations without a device selection. API tokens stay masked on every page. `webhook_secret_set` indicates whether a webhook secret exists. |

Devices sort by creation time, oldest first, then by device ID. Chatwoot configurations sort by `device_id`. For 26 slots, `GET /devices` returns all 26 with `total=26`. With `limit=25`, the first page contains 25 rows and `GET /devices?limit=25&offset=25` returns one.

## Device routes and response formats

In v10, `/devices/{device_id}/...` selects the device in the path for all lifecycle operations. The old `/app` routes that selected a device by header have no aliases.

| Removed v9 route | v10 replacement |
|---|---|
| `GET /app/login` | `GET /devices/{device_id}/login` |
| `GET /app/login-with-code?phone=` | `POST /devices/{device_id}/login/code` with JSON `{"phone":"628912344551"}` |
| `GET /app/logout` | `POST /devices/{device_id}/logout` |
| `GET /app/reconnect` | `POST /devices/{device_id}/reconnect` |
| `GET /app/status` | `GET /devices/{device_id}/status` (now includes `jid`) |
| `GET /app/devices` | `GET /devices` |
| `GET /app/passkey` | `GET /devices/{device_id}/passkey` |
| `POST /app/passkey/response` | `POST /devices/{device_id}/passkey/response` |
| `POST /app/passkey/confirm` | `POST /devices/{device_id}/passkey/confirm` |

Only server routes remain under `/app`, namely `/app/info` and `/app/metrics`. Logout and reconnect use POST and return `device_id` like the other device routes.

`GET /group/info` and the MCP `whatsapp_group` action `info` now use the same snake_case fields as group lists and invitation previews. The fields are `jid`, `name`, `topic`, `owner_jid`, `owner_pn`, `created_at`, `participant_count`, `admin_count`, `is_locked`, `is_announce`, `is_ephemeral`, `disappearing_timer`, `is_join_approval_required`, `member_add_mode`, `addressing_mode`, `is_parent`, `linked_parent_jid`, `is_default_sub_group` and `is_suspended`. REST and MCP return the same object. MCP previously wrapped it in `data`. Fetch the roster separately with `GET /group/participants`.

Each `devices` entry in `GET /user/info` now uses `user`, `agent`, `device`, `server` and `ad` in place of `User`, `Agent`, `Device`, `Server` and `AD`.

**Check webhook routing before upgrading.** Webhook `device_id` now holds the REST device ID (`X-Device-Id` and `/devices/{device_id}`). The account JID moves to `device_jid` and GOWA removes `session_id`. The `device_id` field keeps its name, so consumers that interpret `device_id` as a JID can fail silently. Switch them to `device_jid` before upgrading. Events with no mapping from JID to device omit `device_id`. Device events always include it.

Contact messages use `display_name` and locations use `latitude` and `longitude`. For list messages, read `button_text`, `footer_text`, `list_type` and `sections[].rows[].id`. Orders use only snake_case fields, including `order_id`, `item_count` and `currency`. See the [payload examples](webhook-payload.md). Webhooks omit protocol context and quoted media keys.

If a WhatsApp session is starting or disconnected, check device status when you receive HTTP 409 `DEVICE_NOT_READY`. HTTP 401 still indicates an API authentication problem.

Every webhook now includes a top-level `timestamp`, including `message`, `message.reaction`, `message.revoked`, `message.edited` and `message.deleted`. Message events keep a copy in `payload.timestamp`.

## MCP OAuth permissions

OAuth tokens for `/mcp` carry explicit permissions for `whatsapp:read`, `whatsapp:send`, `whatsapp:manage`, `whatsapp:privacy`, `whatsapp:delete`, `whatsapp:delete_chat` and `whatsapp:session`. Users first sign in with their `APP_BASIC_AUTH` username and password. The consent page then lists devices without a Device API key and lets users deselect individual permissions.

The page leaves `whatsapp:privacy`, `whatsapp:delete`, `whatsapp:delete_chat` and `whatsapp:session` unchecked even when the client requests them. If any registered device has a key, the page hides **All devices** and users must select eligible devices individually. Otherwise, **All devices** is available and starts unchecked. Neither Basic Auth nor an existing **All devices** grant can operate a protected device.

Tools with no permitted actions disappear from `tools/list`. An unauthorized action or device returns a tool error.

When GOWA opens the OAuth store, it revokes old grants with the `mcp` scope. Clients such as the Claude connector must authorize again after the upgrade. See [MCP OAuth](mcp-oauth.md#permissions-and-devices).

**Revoke all OAuth grants before downgrading.** GOWA v9 ignores these scopes and gives restricted v10 tokens full access. Stop GOWA and revoke the grants in every OAuth store that v9 will use. If the database also holds WhatsApp sessions or application records, clear only the OAuth grants. Deleting the database would remove those records too.

## Webhook delivery and device settings

- A device `webhook_url` (`POST /devices` or `PATCH /devices/{device_id}/webhook`) accepts one or more comma-separated `http` or `https` URLs. Other values return `VALIDATION_ERROR`. GOWA sends `webhook_headers` only to device URLs and `WHATSAPP_WEBHOOK_HEADERS` only to global URLs. Responses expose only `webhook_secret_set` and `webhook_headers_set` for credentials. `PATCH` preserves omitted fields unless the URL list changes. When it changes, GOWA clears the old credentials, so resend any you need. To clear a setting, send `"webhook_secret":""` or `"webhook_headers":{}`.
- GOWA delivers to each URL in parallel. `WHATSAPP_WEBHOOK_MAX_ATTEMPTS` and `WHATSAPP_WEBHOOK_TIMEOUT` replace the old 30-second cutoff. The defaults allow five attempts of ten seconds each. Retries use exponential backoff with equal jitter, starting at 0.5–1 second and doubling up to 30–60 seconds. Receivers get `X-Webhook-Request-Id`, `X-Webhook-Attempt`, `X-Webhook-Timestamp` and `X-Webhook-Signature-256` alongside the unchanged `X-Hub-Signature-256`.
- **v10.4.0** — Remove `--webhook-retry-delay` from startup commands before upgrading. GOWA rejects this flag and ignores the old `WHATSAPP_WEBHOOK_RETRY_DELAY` environment variable.
- A device proxy (`PUT /devices/{device_id}/proxy`) overrides `WHATSAPP_PROXY`. After a downgrade to v9, the device uses `WHATSAPP_PROXY` again.
- The `Idempotency-Key` header prevents duplicate sends on REST retries. For scheduled sends, reusing the same key on the same slot returns the original schedule. Wait until the server runs v10 before relying on this header because v9 ignores it.

### Blast compatibility

- Keep using `GET /devices` for the existing list shape. To verify a Blast sender, request `GET /devices?include_sender_ref=true` or `GET /devices/{device_id}`. The dashboard opts in on every page.
- Encode spaces as `%20` and plus signs as `%2B` in REST device headers. A raw `+` means a space on earlier routes and a plus on Blast routes. Encoded leading and trailing spaces are part of the slot ID. Check padded aliases before sending.
- Send one nonempty `Idempotency-Key` per intended operation. A single empty key on earlier REST routes or MCP counts as omitted. Identical valid repeats are accepted there. Blast rejects empty and repeated keys. Conflicting keys return HTTP 400.

## Reading results

REST and MCP share the same DTO and use case for each operation. Given the same device, permissions, filters and data, both should return identical rows, fields, order and page metadata. REST places offset pages in `results` and MCP places them in `structuredContent`. A page with one group looks like this.

```json
{
  "data": [
    {
      "jid": "120363000000000000@g.us",
      "name": "Operasional",
      "participant_count": 42,
      "created_at": "2026-01-15T08:00:00Z"
    }
  ],
  "pagination": { "limit": 0, "offset": 0, "total": 1 }
}
```

- Start at offset 0. Apply access rules and filters before counting rows. Advance by the number of rows returned and stop on an empty page or when the next offset reaches the total. Use a unique ID to break sort ties. Changes between requests can affect later pages.
- Pass the original cursor or valid ID marker with the same filters and device. Channel updates still require `after`. Follow the stopping rules for each [channel operation](#channel-directory-messages-and-updates). Totals appear only when the source supplies them.
- Database lists and cursor-based channel queries default to 25 and accept 1 through 100, with a maximum of 50 for the directory. They reject zero. For the ten full collections, omitting `limit` or sending `limit=0` returns all rows. Positive sizes range from 1 to 100. An unlimited response sets `pagination.limit` to 0. Invalid types, negative sizes and values above the limit fail. Empty results use `data: []`.
- At whatsmeow revision `c9d56b97bb4c`, `Client.GetJoinedGroups` requests participants in the same group query. GOWA selects the page from that response and includes members only when requested.

## Implementation and acceptance criteria

Server changes target `v10`. The UI, n8n node, public documentation and SDKs have independent release cycles. Run integration tests against the server candidate from this branch before release.

| Planned PR | Scope | Acceptance criteria |
|---|---|---|
| 1 · Server | Chats, chat history, schedules and call logs (4 operations) | Exercise Fiber and MCP. Verify the default of 25, all archived filter states and stable SQL pages for equal timestamps, including search results. |
| 2 · Server | Groups, members and join requests (3) | Summaries omit member and owner details. Counts use the roster when the upstream size is missing. CSV exports include every member. |
| 3 · Server | Contacts, detailed contacts and blocklist (3) | Preserve PN/LID handling and access rules. Test deduplication across page boundaries. |
| 4 · Server | Followed channels and active subscriptions (2) | Check device scope and stable ordering. Fetch expensive details only for the selected page when they do not affect selection. |
| 5 · Server | Directory, channel messages and updates (3) | Verify direction, final pages, directory limits and fields available in the installed whatsmeow version. |
| 6 · Server | Device registry and Chatwoot configurations (2) | Preserve inventory and access differences. Check that configuration responses mask tokens. |
| 7 · UI | List views and pickers | Users can find the 26th device and group. Changing a filter or device resets pagination. Test the dashboard's automatic updates against supported server versions. |
| 8 · n8n | Node versions and workflow migration | Complete lists default to Page Size 0. Others start with 25 rows. Fetching all pages must finish or fail without partial success on a second-page error. Use the member operation or export for rosters. |
| 9 · Documentation and SDKs | OpenAPI, REST and MCP documentation, Go, Node and PHP SDKs | For every changed operation, show v9 and v10 examples, moved or removed fields, old and new sizes and the next request. Candidate SDKs must decode and continue pages. |
| 10 · Release verification | Cross-client tests and release notes | Test all 17 operations under their primary names. List available client and SDK versions and explain the risks of upgrading before migrating existing workflows. |

Update DTOs, use cases, applicable adapters, OpenAPI and MCP schemas together in each server PR. PRs 1 through 6 implement the final behavior directly on v10. PR 10 verifies and documents the results.

## Client migration order

1. Prepare the v10 server candidate and the specification from the same revision. Pin deployments that still serve legacy workflows to v9.
2. Build candidate SDKs from that specification. Test the UI and n8n against v9 and the v10 candidate according to their stated support. Check that an automatic dashboard update never sends v10 requests to a v9 server.
3. Migrate consumers. For n8n, distinguish single-page jobs, jobs that read all pages and jobs that need detailed records. Compare counts and contents against a fixed dataset and test failures midway through a read. State the minimum server version for v10-only clients.
4. Publish the upgrade guide and version matrix before asking users to switch. Coordinate server tags, SDK releases based on `info.version` and client releases. Keep affected deployments on v9 until compatible packages are available.

## Release verification

- For the 13 operations available over both REST and MCP, use a temporary database or deterministic WhatsApp fixtures with production use cases. Send requests through Fiber and MCP `tools/call` using the active schema. Supply required business parameters and omit page size. Compare IDs, order and contents against the fixture.
- Put 26 entries on device A and unrelated entries on B. With an explicit size of 25, both transports must return the same 25 rows followed by one row. Test equal timestamps and names at page boundaries. Compare types, values, field names, order and metadata, including JSON in the MCP fallback text when present. Without a size, expect 26 rows for full collections and 25 for paged lists.
- Apply equivalent checks within each operation's scope for the four REST-only lists (call logs, blocklist, device registry and Chatwoot configurations). Check token masking and administrative access.
- Test fields, search, empty results and offsets past the end. Try sizes 1, 25, 100 and 101, directory sizes 50 and 51, negative numbers and invalid types. Use fixed data to test cursor continuation and termination against the source contract.
- Test 450 groups and members with identifiable test numbers. Measure REST and both MCP representations. Verify that default group summaries exclude those numbers and that exports and clients reading all pages return complete results.
- Run tests, vet and build from `src/`. Validate OpenAPI and MCP schemas and run the affected UI, n8n and SDK tests. Record which checks used fixtures and which used WhatsApp.

## Before upgrading the server

- Review explicit flags because they now override environment variables. Include units in durations, such as `1h` or `300s`. Intervals without units prevent startup.
- Rotate credentials previously logged through `WHATSAPP_WEBHOOK_HEADERS`. Check archived logs and old `storages/history-*.json` files. The server no longer creates these dumps and leaves existing files in place.
- If you imported history directly into Chatwoot PostgreSQL, back up the databases and verify account, inbox and contact mappings. Repeat the import for the affected period so existing conversation links use `display_id`. The import reads up to 500 messages per chat. Check older links beyond that limit separately.
- Keep existing SQLite volumes. With PostgreSQL sessions, GOWA keeps `storages/chatstorage.db` and `storages/oauth.db` independently when present. Each missing store defaults to PostgreSQL. An explicit `CHAT_STORAGE_URI` or `MCP_OAUTH_DB_URI` overrides that choice. Changing a URI does not copy data. [Review the backup procedure](neon.md#existing-installations).
- For v10.3 voice playback, Windows and custom installations need an absolute `GOWA_CALL_FFMPEG_PATH` in the server environment. Playback no longer searches `PATH`.
- If you use `DB_KEYS_URI`, test sessions paired while the server was already running. The fix for new pairings does not migrate existing keys automatically.
- Select the pairing slot in `/ws?device_id=...` before requesting a code. `/app/info` advertises support for a phone number in the request body through `login_code_body`.
- To forward media with expired references, enable `force_reupload` before sending. The forward handler does not retry with a new ID when WhatsApp has yet to acknowledge the send. Starring a message or deleting it for yourself requires a stored copy in the selected chat and account.
