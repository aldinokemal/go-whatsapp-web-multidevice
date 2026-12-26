# MCP server

`./whatsapp rest` serves MCP alongside the REST API. Clients connect over streamable HTTP at
`http://<host>:<port><base-path>/mcp`, which is `http://localhost:3000/mcp` by default. To turn it off,
set `MCP_ENABLED=false` or pass `--mcp-enabled=false`.

The [MCP guide](https://docs.gowaoss.dev/integrations/mcp) has the arguments for each tool. For permissions
and per-device access, see [Device API](device-api.md) and [MCP OAuth](mcp-oauth.md).

## Tools

GOWA has eight tools. The `type` or `action` argument selects the operation:

| Tool               | `type` / `action` values                                                                                                                                     |
|--------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------|
| `whatsapp_send`    | `text`, `image`, `video`, `audio`, `document`, `sticker`, `location`, `contact`, `poll`, `link`, `forward`, `interactive`, `chat_presence`, `presence`        |
| `whatsapp_schedule` | `list`, `get`, `pause`, `resume`, `cancel`                                                                                                                    |
| `whatsapp_message` | `react`, `poll_vote`, `edit`, `revoke`, `delete`, `mark_read`, `mark_played`, `star`, `unstar`, `pin`, `unpin`, `download_media`                                           |
| `whatsapp_chat`    | `list_chats`, `list_contacts`, `get_messages`, `delete`, `archive`, `pin`, `read`, `mute`, `set_disappearing`, `request_history`, `list_labels`, `create_label`, `update_label`, `delete_label`, `label_chat` |
| `whatsapp_group`   | `create`, `join_with_link`, `info_from_link`, `leave`, `info`, `participants`, `add_participants`, `remove_participants`, `promote`, `demote`, `invite_link`, `set_name`, `set_topic`, `set_settings`, `set_photo`, `remove_photo`, `join_requests`, `manage_join_requests` |
| `whatsapp_app`     | `status`, `login_qr`, `login_code`, `logout`, `reconnect`                                                                                                     |
| `whatsapp_newsletter` | `follow`, `unfollow`, `create`, `mute`, `unmute`, `info`, `directory`, `messages`, `message_updates`, `live_updates_subscribe`, `live_updates_unsubscribe`, `live_updates_list`        |
| `whatsapp_user`    | `info`, `check`, `lid`, `business_profile`, `avatar`, `subscribe_presence`, `set_push_name`, `set_about`, `remove_avatar`, `my_privacy`, `set_privacy`, `my_groups`, `my_newsletters`, `my_contacts_detailed` |

[GOWA v10.5.0](migrasi-v10.md#account-and-messaging-updates) adds actions to existing tools.
For example, call `whatsapp_message` with `{"action":"poll_vote","phone":"120363025246125486@g.us","message_id":"POLL-1","options":["Sushi"]}`.
Supply the original poll ID. An explicit empty array withdraws the vote.
To let an MCP OAuth client delete a chat through `whatsapp_chat`, authorize it with the separate `whatsapp:delete_chat` scope.
To let it change privacy settings through `whatsapp_user` `set_privacy`, authorize it with the separate `whatsapp:privacy` scope.

For `whatsapp_message` actions `pin` and `unpin`, supply the chat’s `phone` and the original
`message_id` stored for the selected device. `pin` accepts an optional `duration` in seconds
(`86400`, `604800`, or `2592000`, default `604800`). A successful response acknowledges the request.

For typing indicators, pass `{"type":"chat_presence","phone":"123456789012345@lid","action":"start"}`
to `whatsapp_send`. Use `"recording"` to show recording audio instead, and `"stop"` to clear either one.
Like `POST /send/chat-presence`, the tool keeps explicit LIDs and group JIDs unchanged. For a phone
number or phone JID, GOWA uses the known LID when available and falls back to the phone JID.

`whatsapp_send` also accepts `scheduled_at`, `timezone`, `recurrence`, `weekdays`, `day_of_month`, `end_at`, and
`occurrence_limit` to schedule the message instead of sending it now (except `interactive`, `chat_presence`, and `presence`); manage the result with `whatsapp_schedule`.

For `whatsapp_message` with `action: "download_media"`, the default `return: "path"` keeps
the storage path in `file_path`. While any [Device API](device-api.md) key is active,
`structuredContent.file_url` gives a signed download URL, including for files over 5 MiB.
Resolve it against the MCP server's origin. It already includes `APP_BASE_PATH`.
Keep its query string intact and send the device key or, for a device without a key,
Basic Auth. An MCP OAuth token alone cannot authenticate to `/statics`.

Use `return: "content"` to receive the file directly in the MCP response.
Content mode requires Basic Auth, an authorized MCP OAuth token or a Device API key with `whatsapp:read`.
The result's `content` array contains a text summary followed by an image, audio, or embedded binary resource block
with its MIME type. Clients must support the corresponding block to use the file. `structuredContent` contains only
metadata. The inline limit is 5 MiB before Base64 encoding. GOWA rejects larger files before downloading when
the message reports their size. Otherwise it bounds the transfer and checks the downloaded bytes. The error gives
the media type and size, or a lower bound when the transfer stops early.

## Uploading a private document

From a connected MCP client, call `whatsapp_send` with a local file's bytes in `content_base64`.
Use the device's key with `whatsapp:send`, or Basic Auth or MCP OAuth for a device without a key. These example
tool arguments send a text attachment containing `Hello!` and a newline. Replace the example
recipient and device ID with your own.

```json
{
  "type": "document",
  "phone": "12025550123",
  "device_id": "office",
  "filename": "note.txt",
  "mime_type": "text/plain",
  "content_base64": "SGVsbG8hCg=="
}
```

Encode the file on the client with standard Base64. `filename` is an optional display name.
For a document, supply a concrete MIME type such as `application/pdf`. If omitted, GOWA
uses the filename extension and then the bytes. Documents accept general file types. Images, video, audio, and stickers use their
respective format checks. To send a public document by URL, pass `file_url` as the sole media
source. The existing URL policy blocks private and loopback addresses by default.

The MCP HTTP endpoint accepts up to 4 MiB (4,194,304 bytes) for the entire JSON request.
Base64 takes four characters per three file bytes, so an inline file must be smaller than
3 MiB, with room left for the tool arguments and JSON envelope. A reverse proxy may impose
a smaller limit. For larger private documents, use a multipart `file` upload to
`POST /send/file`, which accepts documents up to 50,000,000 bytes.

## Device selection

A Device API key selects one slot. A conflicting `X-Device-Id` header returns HTTP 403.
For Basic Auth and MCP OAuth, the header supplies a default that a tool's `device_id`
argument may override. The server can select the only registered device if both are
omitted. `initialize` and `tools/list` work without access to that default. GOWA checks
the selected device on each tool call, including for older tokens.

Tools check action scopes before resolving the device. For example, an OAuth client
with only `whatsapp:read` gets an `insufficient scope` error for `whatsapp_message`
with `action: "react"` because it needs `whatsapp:send`.

If the action is allowed but the selected device is outside the grant, the tool returns
`isError: true`. While any Device API key is active, the error is `ACCESS_DENIED`.
Otherwise an OAuth denial names the device and asks the user to authorize it again.

## Connect with Codex CLI or Claude Code

With GOWA running, run the command for your client. Replace `http://localhost:3000/mcp` with your full endpoint (for example, `https://gowa.example.com/mcp`) if you use a remote server or a base path.

```bash
# Codex CLI
codex mcp add gowa-local --url http://localhost:3000/mcp

# Claude Code
claude mcp add --transport http gowa-local http://localhost:3000/mcp
```

Run `codex mcp list` or `claude mcp list` to check that `gowa-local` is registered. If OAuth is enabled, follow the sign-in prompts. For Basic Auth or multiple devices, configure the headers below in your client.

## Client headers

Point your MCP client at `/mcp`. For a protected device, send `Authorization: Bearer gowa_dev_...`
with the key issued for that device. This works with OAuth enabled or disabled. The following
example uses Basic Auth for a device without a key.

```json
{
  "mcpServers": {
    "whatsapp": {
      "url": "http://localhost:3000/mcp",
      "headers": {
        "Authorization": "Basic dXNlcjpzZWNyZXQ=",
        "X-Device-Id": "628123456789"
      }
    }
  }
}
```

## OAuth for remote MCP clients

OAuth 2.1 is available for remote clients that cannot attach a Basic Auth header. It is disabled by default. A minimal
configuration is:

```env
APP_BASIC_AUTH=admin:replace-with-a-strong-password
MCP_ENABLED=true
MCP_OAUTH_ENABLED=true
MCP_OAUTH_ISSUER_URL=https://gowa.example.com
```

For devices without a key, enabling OAuth lets `/mcp` accept OAuth tokens alongside Basic Auth. OAuth does not
authenticate REST or UI routes. See [MCP OAuth](mcp-oauth.md) for client setup, reverse-proxy requirements,
subpath behavior, and the security model.

## Migrating from the standalone MCP mode

- `./whatsapp mcp` → `./whatsapp rest` (MCP is now included automatically).
- `http://localhost:8080/sse` → `http://localhost:3000/mcp`.
- The 40 separate tools were merged into the tools listed above. Pick an operation with `type` or `action`.
