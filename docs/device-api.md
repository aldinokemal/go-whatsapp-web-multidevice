# Device API

Use a Device API key to give a client access to one registered device. A device without a key
keeps its existing authentication behavior. Once you issue a key, GOWA refuses Basic Auth and
MCP OAuth for that device's WhatsApp operations, including login, logout and reconnect.

Keep `APP_BASIC_AUTH` credentials with trusted administrators. Every account can manage keys,
list, create and delete devices, configure webhooks, proxies and Chatwoot, and access the
dashboard and metrics. Device API keys cannot perform those tasks. Manual Chatwoot history
sync and its status are unavailable for protected devices. Different slots linked to the
same WhatsApp account can share chat history. Use separate numbers for separate clients.

## Issue and use a key

Configure `APP_BASIC_AUTH` with a nonempty username and password for each account and set
`APP_STATICS_REQUIRE_AUTH=true`. GOWA also checks these settings on startup while keys exist.
In this example, `admin` is the Basic Auth username and `sales-1` is an existing device ID.
Include `APP_BASE_PATH` in the base URL if configured. The example uses `jq` to capture
the key without printing it. Enter the admin password at the curl prompt.

```bash
GOWA_URL=https://gowa.example.com
DEVICE_API_KEY=$(curl -fsS --user admin \
  -H 'Content-Type: application/json' \
  -d '{"scopes":["whatsapp:read","whatsapp:send"]}' \
  "$GOWA_URL/devices/sales-1/api-key" | jq -er '.results.api_key')

printf 'Authorization: Bearer %s\n' "$DEVICE_API_KEY" | curl -fsS -H @- "$GOWA_URL/chats"
```

Store `results.api_key` securely. GOWA returns the secret once and saves its hash and scopes
in the device registry in the application database (SQLite or PostgreSQL). The key selects
its device automatically. Any supplied device ID or JID must resolve to that same slot.
On REST, an invalid key returns `401 INVALID_DEVICE_API_KEY`. A valid key gets the same
`403 ACCESS_DENIED` for an unknown device, another device or insufficient scope. Neither
failure falls back to Basic Auth. An administrator using Basic Auth still gets `404` for
an unknown device. If GOWA cannot read the device registry, it cannot tell whether a slot
has a key and answers `503 DEVICE_API_UNAVAILABLE` for either credential.

| Scope | Device API permissions |
| --- | --- |
| `whatsapp:read` | Device detail and status, chats, messages, media downloads, contacts, labels, groups, channels, account settings, schedules, Blasts, call logs and status, and `/ws` |
| `whatsapp:send` | Send or schedule messages, preview and create Blasts, send presence, react, edit and vote in polls |
| `whatsapp:manage` | Change chat settings and message flags, request history, manage labels, groups, invite links, channels and profile, subscribe to presence, pause, resume or cancel schedules and Blasts |
| `whatsapp:privacy` | Change privacy settings, block or unblock users |
| `whatsapp:delete` | Revoke or delete messages, delete labels, leave groups and remove participants |
| `whatsapp:delete_chat` | Delete a chat and its local history |
| `whatsapp:session` | Pair by QR code, phone code or passkey, log out and reconnect |

Forwarding or quoting a stored message, controlling calls and accessing call media require
both `whatsapp:read` and `whatsapp:send`. Call media still requires the corresponding call
token. Adding participants with `send_invite=true` requires `whatsapp:manage` and `whatsapp:send`.

## Rotate or revoke a key

Only one key can be active per device. Use Basic Auth for all three operations.

| Request | Effect |
| --- | --- |
| `POST /devices/{device_id}/api-key` | Generate a key. Supply a nonempty `scopes` array of unique names from the table above. |
| `POST /devices/{device_id}/api-key/rotate` | Replace the current key. Omit the body to keep its scopes or provide a new `scopes` array to replace them. |
| `DELETE /devices/{device_id}/api-key` | Revoke the key and restore Basic Auth and any applicable MCP OAuth access. |

Key changes take effect without a restart and disconnect the device's existing WebSockets.
Rotate a leaked key to keep the device protected. Logging out keeps the key. Deleting the
device removes it. Generating a second key or rotating or revoking a missing key
returns `409 DEVICE_API_KEY_CONFLICT`.

To see which devices have a key, request `GET /devices?include_api_key_scopes=true` with
Basic Auth. Protected devices include `api_key_scopes`. Other devices omit it. The secret
and its hash are never returned. `/app/info` reports `device_api_keys: true` when the
server is configured to issue keys.

## Pairing recovery

WhatsApp can save a session before GOWA records which device owns it. While any Device API
key is active, GOWA restores only sessions with a matching companion ID in the device
registry. An unlinked session stays in storage and GOWA skips it on startup. This also
applies to older registry entries that contain only a phone number.

If a pairing write failed, fix the database error first. Check Linked Devices on the
phone, unlink the affected session and pair the original slot again. Keep its key active
and use `whatsapp:session` for pairing. Removing the last key restores legacy session
discovery and may expose an unlinked session to Basic Auth.

## Delete a device and its history

`DELETE /devices/{device_id}` removes the chat history of the WhatsApp account the device
is paired with, unless another device uses the same account. Delete a device while it is
still paired if its history must go too. If the phone ends the session while the delete is
running, the history is still removed. If that delete fails, send it again. Until then the
device cannot log in without another logout, which keeps the history.

A failed delete can also leave the device paired and usable. A logout after that is an
ordinary logout and keeps the history.

After a logout, the device no longer proves which account it had. Deleting it then keeps
that account's chats and messages and still returns success. The exception is a device
whose ID is the account JID itself, such as `628123456789@s.whatsapp.net`. GOWA removes
its history as well, but only while no Device API key is active, because that name alone
could otherwise select another client's history.

To remove history left behind, pair the same account again on any device and delete that
device while it is paired.

## WebSockets, QR codes and media

Use the same Bearer header to open `/ws`, `/call/audio` or `/call/video`. In browsers,
pass the key as the second WebSocket subprotocol over WSS.

```js
const url = "wss://gowa.example.com/ws?events=message,message.ack"
const socket = new WebSocket(url, ["gowa.device", deviceApiKey])
```

For a cross-origin web app, add its exact origin to `APP_TRUSTED_ORIGINS` to keep
REST CORS settings unchanged. Trust only sites you control. If a browser sends cached
Basic Auth credentials, a trusted site can use them to open a socket for a device
without a key. Specific origins in `APP_CORS_ALLOWED_ORIGINS` are also trusted.
Setting that list replaces the default `*`, so include every required REST origin.
The wildcard alone does not authorize WebSocket upgrades.

GOWA echoes only `gowa.device`. The explicit key takes precedence over a Basic Auth
header that the browser sends automatically. If the key is invalid, the handshake fails.
A Device API key automatically selects its slot. If you
supply `device_id`, use the same slot ID or a JID that resolves to it. Never put a Device
API key in the URL. The legacy `authorization` query parameter accepts only Basic Auth.
Exclude `Authorization`, `Sec-WebSocket-Protocol` and credential-bearing queries from
application and proxy logs. The event socket requires `whatsapp:read`. QR and passkey
notifications also require `whatsapp:session`, even with `events=*`. Device API subscribers
never receive `payload.raw`.

Use the complete `qr_link` or `file_url` returned by REST to fetch a QR image or media.
While any Device API key is active, preserve the `device_id` and `sig` query parameters
on these `/statics` URLs. The signature binds the file path to the device registration,
paired account and current credentials. This applies to devices without a key too.
GOWA rejects unsigned paths. Send the original credentials in the `Authorization`
header, never in the URL. A Device API key needs `whatsapp:session` for a QR image
or `whatsapp:read` for media. Request a fresh link after a restart, key change,
device replacement or change of WhatsApp account. Keep the backing directory or
S3 bucket private.
