# Webhook Payload Documentation

This document provides comprehensive documentation for the webhook payload structure used by the Go WhatsApp Web
Multidevice application.

## Overview

The webhook system sends HTTP POST requests to configured URLs whenever WhatsApp events occur. Each webhook request
includes event data in JSON format and security headers for verification.

## Available Webhook Events

The following events can be received via webhook:

| Event                | Description                                             |
|----------------------|---------------------------------------------------------|
| `message`            | Text, media, contact, location, and other message types |
| `message.reaction`   | Emoji reactions to messages                             |
| `message.revoked`    | Deleted/revoked messages                                |
| `message.edited`     | Edited messages                                         |
| `message.ack`        | Delivery and read receipts                              |
| `message.scheduled`  | A message scheduled on a phone was revealed or sent     |
| `message.deleted`    | Messages deleted for the user                           |
| `chat_presence`      | Typing and recording indicators from contacts           |
| `presence`           | Online/offline status of subscribed contacts            |
| `group.participants` | Group member join/leave/promote/demote events           |
| `group.info`         | Group settings changed: name, description, photo, permissions, disappearing timer, join approval, invite link |
| `group.joined`       | You were added to a group                               |
| `label.edit`         | WhatsApp label metadata changed                         |
| `label.association`  | Label applied to or removed from a chat                 |
| `chat.archive`       | Chat archived or unarchived on a linked device          |
| `newsletter.joined`  | You subscribed to a newsletter/channel                  |
| `newsletter.left`    | You unsubscribed from a newsletter                      |
| `newsletter.message` | Live counter updates of a subscribed newsletter         |
| `newsletter.mute`    | Newsletter mute setting changed                         |
| `call.offer`         | Incoming call received                                  |
| `call.accept`        | A call was answered (on any linked device)              |
| `call.reject`        | A call was declined                                     |
| `call.terminate`     | A call ended, including unanswered calls                |
| `device.logged_out`  | The device was logged out, with WhatsApp's reason       |
| `device.temporary_ban` | WhatsApp temporarily banned the account               |
| `device.reachout_timelock` | WhatsApp restricted the account from starting new chats |
| `device.paired`      | A QR code or pairing code was accepted                  |
| `device.connected`   | The device connected and authenticated                  |
| `device.disconnected` | The connection closed, with the reason              |
| `device.qr`          | A new login QR code, or the end of the QR login. Sent only when listed |

## Event Filtering

You can configure which events are forwarded to your webhook using the `WHATSAPP_WEBHOOK_EVENTS` environment variable or
`--webhook-events` CLI flag.

### Configuration Examples

**Environment Variable:**

```bash
# Only receive message and read receipt events
WHATSAPP_WEBHOOK_EVENTS=message,message.ack

# Receive all message-related events
WHATSAPP_WEBHOOK_EVENTS=message,message.reaction,message.revoked,message.edited,message.ack,message.deleted

# Receive only group events
WHATSAPP_WEBHOOK_EVENTS=group.participants,group.info,group.joined

# Receive label events
WHATSAPP_WEBHOOK_EVENTS=label.edit,label.association

# Receive newsletter events
WHATSAPP_WEBHOOK_EVENTS=newsletter.joined,newsletter.left,newsletter.message,newsletter.mute

# Receive call events
WHATSAPP_WEBHOOK_EVENTS=call.offer,call.accept,call.reject,call.terminate

# Receive device events
WHATSAPP_WEBHOOK_EVENTS=device.paired,device.connected,device.disconnected,device.logged_out,device.temporary_ban,device.reachout_timelock,device.qr

# Receive all group and newsletter events
WHATSAPP_WEBHOOK_EVENTS=group.participants,group.info,group.joined,newsletter.joined,newsletter.left,newsletter.message
```

**CLI Flag:**

```bash
# Only receive message events
./whatsapp rest --webhook="https://yourapp.com/webhook" --webhook-events="message"

# Receive message and group events
./whatsapp rest --webhook="https://yourapp.com/webhook" --webhook-events="message,group.participants"
```

**Behavior:**

- If `WHATSAPP_WEBHOOK_EVENTS` is empty or not set, **all events** except `device.qr` are forwarded (default behavior)
- `device.qr` is forwarded only when `WHATSAPP_WEBHOOK_EVENTS` or the device's `webhook_events` lists it
- If configured, only the specified events are forwarded to webhooks
- Event names are case-insensitive

### Ignoring chats/JIDs

In addition to filtering by **event type** above, you can skip events by **conversation or sender JID** —
for example, to mute all group traffic from the webhook. This is independent of `WHATSAPP_WEBHOOK_EVENTS`
(the two filters compose: an event is forwarded only if its type is allowed **and** its JID is not ignored).

**Environment Variable:**

```bash
# Drop all group messages/receipts (any chat_id ending in @g.us)
WHATSAPP_WEBHOOK_IGNORE_JIDS=@g.us

# Drop all groups plus one specific 1:1 chat
WHATSAPP_WEBHOOK_IGNORE_JIDS=@g.us,628123456789@s.whatsapp.net
```

**CLI Flag:**

```bash
./whatsapp rest --webhook="https://yourapp.com/webhook" --webhook-ignore-jids="@g.us"
```

**Behavior:**

- Matches the event's `chat_id`, `from`, `chat_lid`, `from_lid` or `group_jid` (set on group
  `call.offer` events) against the list (so an `@lid`
  pattern matches LID-migrated events, whose `@lid` JID lives in the `*_lid` fields).
- An `@`-prefixed entry is an address-space **wildcard** (`@g.us`, `@s.whatsapp.net`, `@lid`); any other
  entry is an **exact** JID match.
- Empty/unset (default) forwards everything.
- Independent from the Chatwoot integration, which keeps its own `CHATWOOT_IGNORE_JIDS`.
- `WHATSAPP_WEBHOOK_DEVICE_MERGE_GLOBAL=true` (`--webhook-device-merge-global`) changes what a per-device
  `webhook_url` means: instead of replacing the global `WHATSAPP_WEBHOOK` targets it is added to them. The
  device URL is signed with the device's `webhook_secret` and filtered by its `webhook_events`; the global
  URLs keep the global secret and `WHATSAPP_WEBHOOK_EVENTS`. The ignore-JID rules above apply to both. A
  global URL that equals the device URL is delivered once. Default `false` keeps the replace behaviour.
- `@g.us` is the recommended way to mute groups (it matches the group `chat_id`). The
  `@s.whatsapp.net` wildcard matches the **sender** too, so it also suppresses group messages (whose
  `from` is the participant's `@s.whatsapp.net` JID) — use exact JIDs if you only want to mute specific
  1:1 chats.
- Note: a few events carry the group JID elsewhere or omit `chat_id` — `call.offer` puts the group in
  `group_jid` (not `chat_id`), `message.deleted` only includes `chat_id` when the original message is
  found locally, and `group.participants`/`group.info`/`group.joined` have no `from`. The `@g.us` wildcard still
  covers ordinary group messages and receipts (which is the common case for muting groups).

## Security

### HMAC Signature Verification

All webhook requests include an HMAC SHA256 signature for security verification:

- **Header**: `X-Hub-Signature-256`
- **Format**: `sha256={signature}`
- **Algorithm**: HMAC SHA256
- **Secret**: set `WHATSAPP_WEBHOOK_SECRET` or `--webhook-secret` to a private value. The old published default `secret` is not a signing key. When the secret is unset, the process generates a random key that changes on restart and logs a warning.

### Delivery Headers

Every request also carries:

| Header | Value |
|--------|-------|
| `X-Webhook-Request-Id` | A UUID for the delivery. It stays the same across retries of that delivery, so a receiver can drop one it already processed. |
| `X-Webhook-Attempt` | `1` for the first try, then `2`, `3`, ... |
| `X-Webhook-Timestamp` | Unix seconds when this attempt was sent. |
| `X-Webhook-Signature-256` | `sha256=` + HMAC SHA256 of `<X-Webhook-Timestamp>.<raw body>` with the same secret. |

`X-Hub-Signature-256` covers the body alone, so a captured request still verifies when it is replayed later. To reject replays, verify `X-Webhook-Signature-256` and refuse a timestamp older than a few minutes:

```javascript
function verifyFreshWebhook(rawBody, headers, secret, maxAgeSeconds = 300) {
    const timestamp = headers['x-webhook-timestamp'];
    if (Math.abs(Date.now() / 1000 - Number(timestamp)) > maxAgeSeconds) return false;
    const expected = crypto.createHmac('sha256', secret).update(`${timestamp}.${rawBody}`).digest('hex');
    const received = (headers['x-webhook-signature-256'] || '').replace('sha256=', '');
    return received.length === expected.length &&
        crypto.timingSafeEqual(Buffer.from(expected, 'hex'), Buffer.from(received, 'hex'));
}
```

### Custom Headers

`WHATSAPP_WEBHOOK_HEADERS` (`--webhook-headers`) adds headers to the global `WHATSAPP_WEBHOOK` URLs, as comma-separated `Name: value` entries, for example `Authorization: Bearer abc,X-Tenant: 42`. A part that does not start with a header name continues the previous value, so `Accept: a, b` stays one header. A device webhook takes its own `webhook_headers` object (`POST /devices` or `PATCH /devices/{device_id}/webhook`). Global headers are never sent to a device's URLs and device headers are never sent to the global URLs, because they usually hold a receiver's credentials. GOWA refuses names it sets itself: `Content-Type`, `Content-Length`, `Host`, `Transfer-Encoding`, `Connection`, `X-Hub-Signature-256` and any `X-Webhook-*` header.

### Verification Example (Node.js)

```javascript
const crypto = require('crypto');

function verifyWebhookSignature(payload, signature, secret) {
    const expectedSignature = crypto
        .createHmac('sha256', secret)
        .update(payload, 'utf8')
        .digest('hex');

    const receivedSignature = signature.replace('sha256=', '');
    return crypto.timingSafeEqual(
        Buffer.from(expectedSignature, 'hex'),
        Buffer.from(receivedSignature, 'hex')
    );
}
```

### Verification Example (Python)

```python
import hmac
import hashlib

def verify_webhook_signature(payload, signature, secret):
    expected_signature = hmac.new(
        secret.encode('utf-8'),
        payload,
        hashlib.sha256
    ).hexdigest()

    received_signature = signature.replace('sha256=', '')
    return hmac.compare_digest(expected_signature, received_signature)
```

## Payload Structure

All webhook payloads follow a consistent top-level structure:

```json
{
  "event": "message",
  "device_id": "org_2",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-12-10T08:00:00Z",
  "payload": {
    // Event-specific fields
  }
}
```

### Top-Level Fields

| **Field**    | **Type** | **Description**                                                                                                     |
|--------------|----------|---------------------------------------------------------------------------------------------------------------------|
| `event`      | string   | Event type: `message`, `message.reaction`, `message.revoked`, `message.edited`, `message.ack`, `message.scheduled`, `message.deleted`, `chat_presence`, `presence`, `group.participants`, `group.info`, `group.joined`, `label.edit`, `label.association`, `chat.archive`, `newsletter.joined`, `newsletter.left`, `newsletter.message`, `newsletter.mute`, `call.offer`, `call.accept`, `call.reject`, `call.terminate`, `device.paired`, `device.connected`, `device.disconnected`, `device.logged_out`, `device.temporary_ban`, `device.reachout_timelock`, `device.qr` |
| `device_id`  | string   | Device ID, the same value REST takes in `X-Device-Id` and `/devices/{device_id}` (the ID registered via `POST /devices`; auto-created slots may use a WhatsApp JID). Device events always set it; other events omit it when the account JID maps to no device. |
| `device_jid` | string   | WhatsApp JID of the account that received the event (e.g., `628123456789@s.whatsapp.net`); omitted while a device is not paired |
| `timestamp`  | string   | RFC 3339 time of the event. Every event sets it; `message` events also keep their copy in `payload.timestamp`.      |
| `payload`    | object   | Event-specific payload data                                                                                         |

### Common Payload Fields

Fields commonly found inside the `payload` object:

| **Field**   | **Type** | **Description**                                                               |
|-------------|----------|-------------------------------------------------------------------------------|
| `id`        | string   | Message ID                                                                    |
| `chat_id`   | string   | Chat JID (e.g., `628987654321@s.whatsapp.net` or `120363...@g.us` for groups) |
| `from`      | string   | Full JID of the sender (e.g., `628123456789@s.whatsapp.net`)                  |
| `from_lid`  | string   | LID (Linked ID) of the sender if available                                    |
| `sender_display_name` | string | Dynamic human-readable sender label. Present only when `from` is a non-empty string; see [Sender Display Name Resolution](#sender-display-name-resolution). |
| `from_name` | string   | Legacy message-event push name of the sender. It remains available for compatibility and is not replaced by `sender_display_name`. |
| `timestamp` | string   | RFC3339 formatted timestamp (e.g., `2023-10-15T10:30:00Z`)                    |
| `is_from_me` | boolean | Whether the message was sent by the current user                              |
| `is_business` | boolean | `true` when an incoming message carries the sender's verified-name certificate. Omitted otherwise. A missing field does not establish whether the sender is a business. The v10.5.0 device status field `results.is_business` describes your paired account separately. `GET /user/info` can provide additional upstream account metadata, but does not guarantee a definitive business classification. |
| `verified_name` | string | Business name from the upstream verified-name certificate. Present only with `is_business` and when the name is non-empty. |
| `verified_level` | string | Raw verification level reported with the certificate, as sent by WhatsApp. GOWA does not interpret this value or guarantee that it identifies an official badge. Present only with `is_business` and when WhatsApp sends it. |

### Sender Display Name Resolution

`sender_display_name` is added only when `payload.from` is a non-empty string. It is omitted when `from` is missing,
empty, or not a singular string. Resolution is best-effort and never prevents a webhook from being delivered: a contact
lookup failure falls through the remaining applicable precedence candidates (including a live event push name when
available), then deterministically to the JID user part, or to the original `from` value when it cannot be parsed.

For another sender, the resolver prefers the saved contact full name, then the live WhatsApp push name supplied by the
event (when available), the stored contact push name, the contact business name, and the JID user part. For the active
account, it prefers the stored account push name, account JID user part, account JID, sender JID user part, and raw
sender JID. The label is resolved at webhook-build time, so a saved-contact rename can change labels on later events.
`from_name` remains the legacy message-event push name; it is a separate compatibility field and does not use this
resolution order.

## Message Events

Messages sent from the phone or another linked device arrive as `message` events with `is_from_me: true`.
WhatsApp does not echo messages sent through GOWA's send endpoints. Set `WHATSAPP_WEBHOOK_INCLUDE_OUTGOING=true`
(`--webhook-include-outgoing=true`) to receive these events over HTTP and WebSocket. The default is `false`.
The `message` payload includes `is_from_me: true` and `"source": "api"`. HTTP delivery follows
`WHATSAPP_WEBHOOK_EVENTS` and the ignore-JID rules. Chatwoot mirrors API sends separately.
This option excludes API revokes, edits, and reactions. Bots should skip events with `is_from_me: true`
to avoid replying to their own messages.

With outgoing webhooks enabled, the sender reserves one of 64 slots before sending to WhatsApp.
If all slots are busy, new sends wait for a slot or their request deadline. Delivery runs in
the background after WhatsApp acknowledges the send. Incoming events use a separate pool.
GOWA checks the sending slot's webhook configuration before sending and again before
webhook delivery. If the configuration changed or cannot be verified, GOWA skips
the HTTP callback and logs a warning. This keeps earlier messages from reaching a
replacement destination. The WhatsApp send result and WebSocket delivery are unaffected.

### Raw Message

Set `WHATSAPP_WEBHOOK_INCLUDE_RAW=true` (`--webhook-include-raw=true`) to add whatsmeow's original message to
`message`, `message.reaction`, `message.revoked` and `message.edited` events, including API sends when
`WHATSAPP_WEBHOOK_INCLUDE_OUTGOING` is on. Use it to read fields GOWA does not extract yet. The default is `false`,
which leaves payloads unchanged.

`payload.raw.info` is whatsmeow's `types.MessageInfo` with its Go field names (`Chat`, `Sender`, `IsFromMe`, `ID`,
`PushName`, `Timestamp`, ...). `payload.raw.message` is the `waE2E.Message` as protojson with lowerCamelCase names,
without its device-sent, ephemeral and view-once wrappers, for received and API-sent messages alike. The
`associatedChildMessage` envelope of a [linked message](#linked-messages) is kept. Bytes fields are base64. Both follow whatsmeow
and WhatsApp, so their fields can change with a GOWA update.

This setting applies to all devices. HTTP webhooks receive `raw` only for events that pass their event and JID filters.
[WebSocket subscribers](#websocket-events) using Basic Auth receive `raw` for their selected
device and events, even when no webhook URL is set or `WHATSAPP_WEBHOOK_IGNORE_JIDS` excludes
the chat from HTTP delivery. GOWA omits `payload.raw` for Device API keys.

Enable this option only if you trust all receiving webhooks and WebSocket subscribers. Raw messages can include media keys, direct paths and
URLs that let recipients download and decrypt media. They can also include `messageContextInfo.messageSecret`,
which WhatsApp uses to decrypt poll votes and encrypted edits. GOWA omits group sender-key distributions.
[`message.scheduled`](#scheduled-message) events carry the key of a scheduled message in `raw`.
Base64 thumbnails and other raw fields increase payload size.

```json
{
  "event": "message",
  "device_id": "my-device",
  "payload": {
    "id": "3EB0C127D7BACC83D6A1",
    "body": "Hi, I saw your ad",
    "raw": {
      "info": {
        "Chat": "628123456789@s.whatsapp.net",
        "Sender": "628123456789@s.whatsapp.net",
        "IsFromMe": false,
        "ID": "3EB0C127D7BACC83D6A1",
        "PushName": "John Doe",
        "Timestamp": "2026-12-18T09:00:00Z"
      },
      "message": {
        "extendedTextMessage": {
          "text": "Hi, I saw your ad",
          "contextInfo": {"conversionSource": "FB_Ads"}
        }
      }
    }
  }
}
```

The `info` object above is shortened; it carries every `MessageInfo` field.

### Text Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A1",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_lid": "251556368777322@lid",
    "sender_display_name": "Saved Contact",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T10:30:00Z",
    "is_from_me": false,
    "body": "Hello, how are you?"
  }
}
```

### Reply Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A2",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T10:35:00Z",
    "is_from_me": false,
    "body": "I'm doing great, thanks!",
    "replied_to_id": "3EB0C127D7BACC83D6A1",
    "quoted_body": "Hello, how are you?",
    "replied_to_sender": "628987654321@s.whatsapp.net"
  }
}
```

- `replied_to_sender` is the author of the quoted message, when WhatsApp sends it (`ContextInfo.participant`; in
  groups it is always sent). A LID is resolved to the phone JID where the LID store knows it, and the LID is also given
  as `replied_to_sender_lid` - the same convention as `from`/`from_lid`. Both are omitted when there is no author. The
  stored message's `context_metadata` carries it too, as WhatsApp sent it.

### Mentions

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A3",
    "chat_id": "120363012345678901@g.us",
    "from": "628123456789@s.whatsapp.net",
    "timestamp": "2023-10-15T10:36:00Z",
    "is_from_me": false,
    "body": "@628987654321 can you check this, @628111111111?",
    "mentions": ["628987654321@s.whatsapp.net", "628111111111@s.whatsapp.net"],
    "mentions_lid": ["251556368777322@lid"]
  }
}
```

- `mentions` lists everyone the message @mentions (`ContextInfo.mentionedJID`), in order, without duplicates. A LID is
  resolved to the phone JID where the LID store knows it; one it cannot resolve stays a LID.
- `mentions_lid` lists the mentions WhatsApp sent as LIDs, as sent. Omitted when there are none; `mentions` is omitted
  when nothing is mentioned.
- `mentions_everyone` is `true` when the message mentions the whole group (`ContextInfo.nonJIDMentions`). Omitted
  otherwise, also when `body` only contains the same text typed by hand.
- `group_mentions` lists the community groups the message @mentions (`ContextInfo.groupMentions`), in order, without
  duplicates. Omitted when there are none. Like the other mention fields, it applies to `message` events only.
- Mentions in a media caption are rewritten from `@<lid>` to `@<phone>` in `body`, as they already are in text.

### Reaction Message

```json
{
  "event": "message.reaction",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "88760C69D1F35FEB239102699AE9XXXX",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T10:40:00Z",
    "is_from_me": false,
    "reaction": "👍",
    "reacted_message_id": "3EB0C127D7BACC83D6A1"
  }
}
```

For a removal, `reaction` is an empty string. The optional `removed_reaction`
contains the removed emoji when it was available in GOWA's chat storage. It is
omitted when the original reaction is unknown.

### Poll Messages

Poll creations, votes, edits, and added options keep the normal `message` event name. The structured `poll` object lets
existing `WHATSAPP_WEBHOOK_EVENTS=message` subscriptions receive poll interactions without another event allow-list.
In GOWA v10.5.0, use `payload.poll.poll_id` in `POST /message/{message_id}/poll-vote`, `payload.chat_id` as `phone`, and the event's `device_id` to select the same slot. A vote event's `payload.id` identifies the vote itself. Send the original option names in `options`, or an empty array to withdraw.
Option hashes are lowercase hexadecimal SHA-256 hashes of the exact option names.

Poll creation:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "POLL-1",
    "chat_id": "120363402106XXXXX@g.us",
    "body": "Poll: Lunch?",
    "poll": {
      "type": "creation",
      "poll_id": "POLL-1",
      "question": "Lunch?",
      "options": [
        {"name": "Pizza", "hash": "f12958816a49adfa2c6c8de8dd2144c163e92c5e375de964d533187c7d236c36"},
        {"name": "Sushi", "hash": "670bd9ced0c6bc3fab9bcce97185cdb5a6c6008f0bb7a33c5e432b7faa0e27ed"}
      ],
      "selectable_options_count": 1,
      "version": "v3"
    }
  }
}
```

Resolved vote:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "VOTE-1",
    "chat_id": "120363402106XXXXX@g.us",
    "body": "Poll vote: Sushi",
    "poll": {
      "type": "vote",
      "poll_id": "POLL-1",
      "question": "Lunch?",
      "options": [
        {"name": "Pizza", "hash": "f12958816a49adfa2c6c8de8dd2144c163e92c5e375de964d533187c7d236c36"},
        {"name": "Sushi", "hash": "670bd9ced0c6bc3fab9bcce97185cdb5a6c6008f0bb7a33c5e432b7faa0e27ed"}
      ],
      "selected_options": ["Sushi"],
      "selected_option_hashes": ["670bd9ced0c6bc3fab9bcce97185cdb5a6c6008f0bb7a33c5e432b7faa0e27ed"],
      "resolution_status": "resolved"
    }
  }
}
```

Clearing all choices is distinct from a resolution failure. Both arrays are present and empty:

```json
{
  "body": "Poll vote cleared",
  "poll": {
    "type": "vote",
    "poll_id": "POLL-1",
    "selected_options": [],
    "selected_option_hashes": [],
    "resolution_status": "resolved"
  }
}
```

Resolution statuses:

| Status | Meaning |
|---|---|
| `resolved` | The vote decrypted and every selected hash matched a stored option. |
| `partially_resolved` | The vote decrypted, but one or more hashes did not match the stored definition. All hashes and the matched names are returned. |
| `definition_missing` | The vote decrypted, but the original poll definition was unavailable. Hashes are returned and names are empty. |
| `decrypt_failed` | The original WhatsApp message secret was missing or authentication failed. Known poll details are returned, but selection fields are omitted. |

Poll edits replace the stored definition and use `"type": "edit"`. Add-option messages use `"type": "add_option"`,
return the current full `options` list when known, and add an `added_option` object:

```json
{
  "body": "Poll option added: Ramen",
  "poll": {
    "type": "add_option",
    "poll_id": "POLL-1",
    "question": "Lunch?",
    "options": [
      {"name": "Pizza", "hash": "f12958816a49adfa2c6c8de8dd2144c163e92c5e375de964d533187c7d236c36"},
      {"name": "Sushi", "hash": "670bd9ced0c6bc3fab9bcce97185cdb5a6c6008f0bb7a33c5e432b7faa0e27ed"},
      {"name": "Ramen", "hash": "8930b1916b28f31f1e9c067cecce8301a2653982e8696f5b78d30229c3e0e988"}
    ],
    "added_option": {"name": "Ramen", "hash": "8930b1916b28f31f1e9c067cecce8301a2653982e8696f5b78d30229c3e0e988"}
  }
}
```

Poll definitions are persisted per device and chat from live messages, sent polls, and recent/bootstrap history sync, so
votes can normally be resolved after a restart. Decryption still depends on WhatsApp having delivered the original
message secret. Older/incomplete history and some upstream LID migration cases may therefore produce `decrypt_failed`;
the webhook is still delivered with a safe degraded payload.

## Receipt Events

Receipt events are triggered when messages receive acknowledgments such as delivery confirmations and read receipts.
These events use the `message.ack` event type and provide information about message status changes.

### Message Delivered

Triggered when a message is successfully delivered to the recipient's device.

```json
{
  "event": "message.ack",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-18T22:44:20Z",
  "payload": {
    "ids": [
      "3EB00106E8BE0F407E88EC"
    ],
    "chat_id": "120363402106XXXXX@g.us",
    "from": "6289685XXXXXX@s.whatsapp.net",
    "from_lid": "251556368777322@lid",
    "sender_display_name": "Saved Contact",
    "receipt_type": "delivered",
    "receipt_type_description": "means the message was delivered to the device (but the user might not have noticed)."
  }
}
```

### Message Read

Triggered when a message is read by the recipient (they opened the chat and saw the message).

```json
{
  "event": "message.ack",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-18T22:44:44Z",
  "payload": {
    "ids": [
      "3EB00106E8BE0F407E88EC"
    ],
    "chat_id": "120363402106XXXXX@g.us",
    "from": "6289685XXXXXX@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "receipt_type": "read",
    "receipt_type_description": "the user opened the chat and saw the message."
  }
}
```

By default, delivery receipts are forwarded from each user's primary device only, so a contact with several linked
devices does not produce duplicate events. Read and played receipts (`"read"`, `"played"`) are forwarded from any
device, because only the device where the chat was opened or the media was played sends them: a contact reading your
message on WhatsApp Web, Desktop or another linked device is reported just like reading it on the phone. The same applies
to read receipts generated by the current account itself (`"read"`, or `"read-self"` when read receipts are disabled in
privacy settings), so opening a chat on another of its devices is reported too. For these, `payload.from` is the
account's own JID (without the device suffix) and `payload.ids` are the IDs of the incoming messages that were read.

Set `WHATSAPP_WEBHOOK_ALL_DEVICE_RECEIPTS=true` or `--webhook-all-device-receipts=true` to also forward
contacts' linked-device delivery receipts, including when their primary phone is offline. The flag overrides the environment
setting, including an explicit `--webhook-all-device-receipts=false`. This opt-in can produce duplicate or out-of-order
acknowledgements for the same message. Consumers should apply updates idempotently per account, chat and message ID,
and never downgrade a message from read to delivered when an older acknowledgement arrives. The payload continues
to use canonical message IDs and sender JIDs without device suffixes.

### Receipt Event Fields

| **Field**                          | **Type** | **Description**                                           |
|------------------------------------|----------|-----------------------------------------------------------|
| `event`                            | string   | Always `"message.ack"` for receipt events                 |
| `device_jid`                       | string   | JID of the device that received this event                |
| `timestamp`                        | string   | RFC3339 formatted timestamp when the receipt was received |
| `payload.ids`                      | array    | Array of message IDs that received the acknowledgment     |
| `payload.chat_id`                  | string   | Chat identifier (group or individual chat). A LID chat whose phone number is known is reported as that phone JID, as on message events |
| `payload.chat_lid`                 | string   | Original LID chat identifier when WhatsApp supplied a LID before normalization, or a 1:1 chat's LID taken from `recipient_alt` |
| `payload.from`                     | string   | JID of the user who triggered the receipt                 |
| `payload.from_lid`                 | string   | LID of the user (if available)                            |
| `payload.sender_alt`               | string   | The user's other address (phone or LID), when WhatsApp supplied one |
| `payload.recipient_alt`            | string   | The recipient's other address (phone or LID) in a 1:1 chat, when WhatsApp supplied one |
| `payload.sender_display_name`      | string   | Dynamic sender label when `payload.from` is non-empty     |
| `payload.receipt_type`             | string   | Type of receipt: `"delivered"`, `"read"`, `"played"`, etc. |
| `payload.receipt_type_description` | string   | Human-readable description of the receipt type            |

## Chat Presence Events

Chat presence events are triggered when a contact starts or stops typing (or recording audio) in a chat.
These events use the `chat_presence` event type and are useful for implementing message batching strategies.

**Note:** WhatsApp only sends chat presence updates when the client is marked as online. GOWA defaults to
`unavailable` on connection, but the daily presence pulse periodically marks connected devices as `available`
and then returns them to `unavailable`.

### User Typing

Triggered when a user starts typing a text message.

```json
{
  "event": "chat_presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:00:00Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "chat_id": "628987654321@s.whatsapp.net",
    "state": "composing",
    "media": "",
    "is_group": false
  }
}
```

### User Stopped Typing

Triggered when a user stops typing (pauses or clears the input field).

```json
{
  "event": "chat_presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:00:05Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "chat_id": "628987654321@s.whatsapp.net",
    "state": "paused",
    "media": "",
    "is_group": false
  }
}
```

### User Recording Audio

Triggered when a user starts recording a voice message.

```json
{
  "event": "chat_presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:01:00Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "chat_id": "628987654321@s.whatsapp.net",
    "state": "composing",
    "media": "audio",
    "is_group": false
  }
}
```

### Group Typing

Triggered when a user starts typing in a group chat.

```json
{
  "event": "chat_presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:02:00Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "from_lid": "251556368777322@lid",
    "sender_display_name": "Saved Contact",
    "chat_id": "120363402106XXXXX@g.us",
    "state": "composing",
    "media": "",
    "is_group": true
  }
}
```

### Chat Presence Event Fields

| **Field**          | **Type** | **Description**                                                    |
|--------------------|----------|--------------------------------------------------------------------|
| `event`            | string   | Always `"chat_presence"` for typing events                         |
| `device_jid`       | string   | JID of the device that received this event                         |
| `timestamp`        | string   | RFC3339 formatted timestamp when the event was processed           |
| `payload.from`     | string   | JID of the user who is typing (e.g., `628987654321@s.whatsapp.net`)|
| `payload.from_lid` | string   | LID of the user (if available, typically in group chats)           |
| `payload.sender_display_name` | string | Dynamic sender label when `payload.from` is non-empty               |
| `payload.chat_id`  | string   | Chat identifier (individual or group)                              |
| `payload.state`    | string   | Typing state: `"composing"` (typing) or `"paused"` (stopped)      |
| `payload.media`    | string   | Media type: `""` (text message) or `"audio"` (voice recording)    |
| `payload.is_group` | boolean  | Whether this is a group chat                                       |

## Presence Events

Presence events are triggered when a subscribed contact goes online or offline. Unlike chat presence
(typing), these require an explicit per-user subscription: call `POST /user/presence/subscribe` with
the contact's phone number first.

WhatsApp only delivers contact presence updates while your device is marked as available (online).
For continuous tracking, set both options below:

```env
WHATSAPP_PRESENCE_ON_CONNECT=available
WHATSAPP_PRESENCE_PULSE_ENABLED=false
```

The presence pulse is enabled by default. It marks the device unavailable after each pulse
(default: five minutes), which stops contact presence updates until the device becomes available again.
Disabling the pulse keeps it from overriding the available-on-connect setting.

Note: marking the device as available tells WhatsApp someone is actively using WhatsApp on the
linked device, which suppresses push notifications on your phone while the server runs. If phone
notifications matter, run the tracker on a secondary account or accept the trade-off.

```json
{
  "event": "presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:05:00Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "state": "unavailable",
    "last_seen": "2026-01-22T12:04:35Z"
  }
}
```

```json
{
  "event": "presence",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:10:00Z",
  "payload": {
    "from": "628987654321@s.whatsapp.net",
    "state": "available"
  }
}
```

### Presence Event Fields

| **Field**          | **Type** | **Description**                                                     |
|--------------------|----------|---------------------------------------------------------------------|
| `event`            | string   | Always `"presence"` for online/offline events                       |
| `device_jid`       | string   | JID of the device that received this event                          |
| `timestamp`        | string   | RFC3339 formatted timestamp when the event was processed            |
| `payload.from`     | string   | JID of the user whose presence changed (e.g., `628987654321@s.whatsapp.net`) |
| `payload.from_lid` | string   | LID of the user (if applicable)                                     |
| `payload.state`    | string   | Presence state: `"available"` (online) or `"unavailable"` (offline) |
| `payload.last_seen`| string   | RFC3339 last-seen timestamp; omitted when the user hides last seen  |

**Note:** `payload.last_seen` reflects the contact's own last-seen privacy setting. When it is
hidden from you, the field is omitted on offline events.

## Label Events

Label events are triggered when WhatsApp label metadata changes or a label is applied to or removed from a chat. These
events come from WhatsApp app-state sync and are forwarded as `label.edit` or `label.association`.

### Label Edit

Triggered when a WhatsApp label is created, renamed, reordered, activated/deactivated, or deleted.

```json
{
  "event": "label.edit",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:03:00Z",
  "payload": {
    "label_id": "9",
    "name": "Important",
    "color": 2,
    "predefined_id": "1",
    "deleted": false,
    "order_index": 1,
    "is_active": true,
    "type": "CUSTOM",
    "is_immutable": false,
    "mute_end_time_ms": 0
  }
}
```

### Label Association

Triggered when a chat-level label is applied to or removed from a chat.

```json
{
  "event": "label.association",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-22T12:04:00Z",
  "payload": {
    "label_id": "9",
    "labeled": true,
    "chat_id": "120363402106XXXXX@g.us"
  }
}
```

### Label Event Fields

| **Field**                | **Type** | **Description**                                                                  |
|--------------------------|----------|----------------------------------------------------------------------------------|
| `event`                  | string   | `"label.edit"` for label metadata changes, or `"label.association"` for chat labels |
| `device_jid`             | string   | JID of the device that received this event                                       |
| `timestamp`              | string   | RFC3339 formatted timestamp from the app-state event, or processing time fallback |
| `payload.label_id`       | string   | WhatsApp label identifier                                                        |
| `payload.name`           | string   | Label display name (only when included by WhatsApp on `label.edit`)              |
| `payload.color`          | number   | Label color value (only when included by WhatsApp on `label.edit`)               |
| `payload.predefined_id`  | string   | Predefined label identifier (only when included by WhatsApp on `label.edit`)      |
| `payload.deleted`        | boolean  | Whether the label was deleted (only when included by WhatsApp on `label.edit`)    |
| `payload.order_index`    | number   | Label ordering value (only when included by WhatsApp on `label.edit`)             |
| `payload.is_active`      | boolean  | Whether the label is active (only when included by WhatsApp on `label.edit`)      |
| `payload.type`           | string   | WhatsApp label type (only when included by WhatsApp on `label.edit`)              |
| `payload.is_immutable`   | boolean  | Whether the label is immutable (only when included by WhatsApp on `label.edit`)   |
| `payload.mute_end_time_ms` | number | Label mute end time in milliseconds (only when included by WhatsApp on `label.edit`) |
| `payload.labeled`        | boolean  | Whether the label was applied (`true`) or removed (`false`) on `label.association` |
| `payload.chat_id`        | string   | Chat JID associated with the label on `label.association`                         |
| `payload.chat_lid`       | string   | Original LID chat identifier when WhatsApp supplied a LID before normalization    |

## Chat Archive Events

Triggered when a chat is archived or unarchived on any device of the account, including the phone. The event comes
from WhatsApp app-state sync and is forwarded as `chat.archive`, whether or not the chat is stored in chat storage.

```json
{
  "event": "chat.archive",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-11-30T21:40:12.345Z",
  "payload": {
    "chat_id": "628987654321@s.whatsapp.net",
    "archived": true,
    "from_full_sync": false
  }
}
```

| **Field**                | **Type** | **Description**                                                                                  |
|--------------------------|----------|--------------------------------------------------------------------------------------------------|
| `timestamp`              | string   | When the chat was archived or unarchived on the device (RFC3339 with milliseconds, UTC), or the time GOWA received the event if WhatsApp sent none |
| `payload.chat_id`        | string   | Chat JID without device suffix; `@g.us` for groups. A LID chat is resolved to its phone JID when known, otherwise it stays `@lid` |
| `payload.chat_lid`       | string   | Original LID chat identifier, present only when WhatsApp supplied a LID                          |
| `payload.archived`       | boolean  | `true` when the chat was archived, `false` when it was unarchived                                |
| `payload.from_full_sync` | boolean  | `true` when the state was replayed by a full app-state sync (for example after pairing) rather than changed on a device. whatsmeow only emits these when `EmitAppStateEventsOnFullSync` is enabled, which GOWA does not do today, so it is normally `false` |

Archiving through GOWA's own `POST /chat/{chat_jid}/archive` also produces a `chat.archive` event: after sending the
change, WhatsApp returns it in the next app-state fetch, which is dispatched like a change from any other device.
Consumers that archive through the API receive their own change back.

Deliveries are not ordered: a retried delivery can arrive after a later change of the same chat. To keep the latest
state, compare `timestamp` with the last change applied to the chat and ignore older ones.

WhatsApp can also resend the current archive state of another chat in the same app-state patch, with the timestamp of
when that chat was originally archived. Such an event is not necessarily a new action; compare `timestamp` with the last
change applied to the chat.

## Group Events

Group events are triggered when group metadata changes. Member join/leave events and admin promotions/demotions use the
`group.participants` event type. Group name (subject) changes use the `group.info` event type.

### Group Member Join

Triggered when users join or are added to a group.

```json
{
  "event": "group.participants",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-28T10:30:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "type": "join",
    "jids": [
      "6289685XXXXXX@s.whatsapp.net",
      "6289686YYYYYY@s.whatsapp.net"
    ]
  }
}
```

### Group Member Leave

Triggered when users leave or are removed from a group.

```json
{
  "event": "group.participants",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-28T10:32:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "type": "leave",
    "jids": [
      "6289687ZZZZZZ@s.whatsapp.net"
    ]
  }
}
```

### Group Member Promotion

Triggered when users are promoted to admin.

```json
{
  "event": "group.participants",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-28T10:33:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "type": "promote",
    "jids": [
      "6289688AAAAAA@s.whatsapp.net"
    ]
  }
}
```

### Group Member Demotion

Triggered when users are demoted from admin.

```json
{
  "event": "group.participants",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-28T10:34:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "type": "demote",
    "jids": [
      "6289689BBBBBB@s.whatsapp.net"
    ]
  }
}
```

### Group Participant Event Fields

| **Field**         | **Type** | **Description**                                              |
|-------------------|----------|--------------------------------------------------------------|
| `event`           | string   | Always `"group.participants"` for participant events         |
| `device_jid`      | string   | JID of the device that received this event                   |
| `timestamp`       | string   | RFC3339 formatted timestamp when the group event occurred    |
| `payload.chat_id` | string   | Group identifier (e.g., `"120363402106XXXXX@g.us"`)          |
| `payload.type`    | string   | Action type: `"join"`, `"leave"`, `"promote"`, or `"demote"` |
| `payload.jids`    | array    | Array of user JIDs affected by this action                   |

### Group Settings Change

Triggered when a group setting changes, by any participant or by this device. One `group.info` event carries every
setting changed in the same WhatsApp notification; `changes` lists them and only those fields are set. Participant
changes in the same notification are sent separately as `group.participants`.

```json
{
  "event": "group.info",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-12-10T08:00:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "changes": ["announce", "ephemeral"],
    "announce": true,
    "disappearing_timer": 86400,
    "changed_by": "6289685XXXXXX@s.whatsapp.net"
  }
}
```

| **`changes` value** | **Fields**                                    | **Meaning**                                                         |
|---------------------|-----------------------------------------------|---------------------------------------------------------------------|
| `name`              | `name`, `name_set_by`                         | Group name (subject)                                                |
| `topic`             | `topic`, `topic_deleted`, `topic_set_by`      | Group description; `topic_deleted` is `true` when it was removed    |
| `picture`           | `picture_removed`, `picture_id`               | Group photo; `picture_id` is set when a new photo was set           |
| `locked`            | `locked`                                      | `true` when only admins can edit group info                         |
| `announce`          | `announce`                                    | `true` when only admins can send messages                           |
| `ephemeral`         | `disappearing_timer`                          | Disappearing messages timer in seconds; `0` when turned off         |
| `join_approval`     | `join_approval_required`                      | `true` when admins must approve new members                         |
| `invite_link`       | `invite_link`                                 | The invite link was reset; holds the new link                       |
| `deleted`           | `deleted`, `delete_reason`                    | The group was deleted                                               |
| `suspended`         | `suspended`                                   | `true` when WhatsApp suspended the group, `false` when it lifted it |

`changed_by` is the JID of the user who made the change, resolved from LID to phone number when possible, and omitted
when WhatsApp does not say. Photo changes of individual users are not forwarded.

#### Group Name Change

```json
{
  "event": "group.info",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2025-07-28T10:35:00Z",
  "payload": {
    "chat_id": "120363402106XXXXX@g.us",
    "name": "Project Team",
    "name_set_by": "6289685XXXXXX@s.whatsapp.net"
  }
}
```

| **Field**             | **Type** | **Description**                                                                           |
|-----------------------|----------|-------------------------------------------------------------------------------------------|
| `event`               | string   | Always `"group.info"`                                                                     |
| `device_jid`          | string   | JID of the device that received this event                                                |
| `timestamp`           | string   | RFC3339 formatted timestamp when the name was changed                                     |
| `payload.chat_id`     | string   | Group identifier (e.g., `"120363402106XXXXX@g.us"`)                                       |
| `payload.name`        | string   | The new group name                                                                        |
| `payload.name_set_by` | string   | JID of the user who changed the name, resolved from LID to phone number when possible. Omitted when WhatsApp does not say who changed it |
| `payload.changes`     | array    | Settings changed in this event, for example `["name"]`                                    |

## Newsletter Events

Newsletter events are triggered when you interact with WhatsApp Channels (newsletters). These include subscribing,
unsubscribing, receiving new messages, and mute setting changes.

### Newsletter Joined

Triggered when you subscribe to a newsletter/channel.

```json
{
  "event": "newsletter.joined",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-18T12:00:00Z",
  "payload": {
    "newsletter_id": "120363123456789@newsletter",
    "name": "Tech News Daily",
    "description": "Latest tech updates and news"
  }
}
```

### Newsletter Left

Triggered when you unsubscribe from a newsletter/channel.

```json
{
  "event": "newsletter.left",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-18T12:00:00Z",
  "payload": {
    "newsletter_id": "120363123456789@newsletter",
    "role": "subscriber"
  }
}
```

### Newsletter Message

Triggered by live counter updates of a channel. WhatsApp only sends them while the device holds a live updates
subscription for that channel: subscribe with `POST /newsletter/live-updates` (GOWA keeps renewing it). Updates usually
carry only counters, so `message_id`, `type` and `timestamp` are present only when WhatsApp includes them. New posts of
followed channels are delivered as regular `message` events whose `chat_id` ends with `@newsletter`.

```json
{
  "event": "newsletter.message",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-18T12:00:00Z",
  "payload": {
    "newsletter_id": "120363123456789@newsletter",
    "messages": [
      {
        "server_id": 123,
        "forwards_count": 42,
        "reaction_counts": {"👍": 50, "❤️": 25}
      }
    ]
  }
}
```

### Newsletter Mute

Triggered when you mute or unmute a newsletter.

```json
{
  "event": "newsletter.mute",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-01-18T12:00:00Z",
  "payload": {
    "newsletter_id": "120363123456789@newsletter",
    "mute": "on"
  }
}
```

### Newsletter Event Fields

| **Field**                      | **Type** | **Description**                                         |
|--------------------------------|----------|---------------------------------------------------------|
| `event`                        | string   | Event type (see table above)                            |
| `device_jid`                   | string   | JID of the device that received this event              |
| `timestamp`                    | string   | RFC3339 formatted timestamp                             |
| `payload.newsletter_id`        | string   | Newsletter identifier (e.g., `120363...@newsletter`)    |
| `payload.name`                 | string   | Newsletter name (only in `newsletter.joined`)           |
| `payload.description`          | string   | Newsletter description (only in `newsletter.joined`)    |
| `payload.role`                 | string   | Your role in the newsletter (only in `newsletter.left`) |
| `payload.mute`                 | string   | Mute state: `"on"` or `"off"` (only in `newsletter.mute`)|
| `payload.messages`             | array    | Array of messages (only in `newsletter.message`)        |
| `payload.messages[].server_id` | number   | Server-assigned message ID                              |
| `payload.messages[].message_id`| string   | Message identifier (if available)                       |
| `payload.messages[].type`      | string   | Message type (e.g., `"text"`, `"media"`) (if available) |
| `payload.messages[].timestamp` | string   | Message timestamp (if available)                        |
| `payload.messages[].views_count`| number  | Number of views (only reported to channel admins)       |
| `payload.messages[].forwards_count`| number | Number of forwards (if available)                     |
| `payload.messages[].reaction_counts`| object | Reaction emoji counts (if available)                 |

## Call Events

Call events are triggered when you receive an incoming WhatsApp call. You can optionally auto-reject calls using the
`WHATSAPP_AUTO_REJECT_CALL` environment variable or `--auto-reject-call` CLI flag.

When chat storage is enabled, each incoming call is also persisted as a synthetic message in the chat history:
`media_type` is `call`, `content` is `Incoming call`, and `call_metadata` (JSON) holds `call_id`, `auto_rejected`, and
optional `remote_platform`, `remote_version`, and `group_jid`. List chat messages via the REST/MCP chat APIs to retrieve these rows.

### Call Offer

Triggered when an incoming call is received.

```json
{
  "event": "call.offer",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-02-05T12:00:00Z",
  "payload": {
    "call_id": "ABC123DEF456",
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "auto_rejected": false,
    "remote_platform": "android",
    "remote_version": "2.24.1.5"
  }
}
```

### Call Offer with Auto-Reject Enabled

When `WHATSAPP_AUTO_REJECT_CALL=true`, calls are automatically rejected and the webhook includes this status:

```json
{
  "event": "call.offer",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-02-05T12:00:00Z",
  "payload": {
    "call_id": "ABC123DEF456",
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "auto_rejected": true,
    "remote_platform": "android",
    "remote_version": "2.24.1.5",
    "group_jid": "120363402106XXXXX@g.us"
  }
}
```

### Call Event Fields

| **Field**                 | **Type** | **Description**                                            |
|---------------------------|----------|------------------------------------------------------------|
| `event`                   | string   | Always `"call.offer"` for call events                      |
| `device_jid`              | string   | JID of the device that received this event                 |
| `timestamp`               | string   | RFC3339 formatted timestamp when the call was received     |
| `payload.call_id`         | string   | Unique identifier for the call                             |
| `payload.from`            | string   | JID of the caller                                          |
| `payload.sender_display_name` | string | Dynamic sender label when `payload.from` is non-empty      |
| `payload.auto_rejected`   | boolean  | Whether the call was auto-rejected                         |
| `payload.video`           | boolean  | Present and true for video offers, including unsupported offers. Check `/call/status` before answering. |
| `payload.remote_platform` | string   | Platform of the caller (e.g., `"android"`, `"ios"`)        |
| `payload.remote_version`  | string   | WhatsApp version of the caller                             |
| `payload.group_jid`       | string   | Group JID if this is a group call (optional)               |
| `payload.is_call_ended`   | boolean  | Present and true when the call was already over when the offer arrived, for example a call missed while the device was offline |
| `payload.terminate_reason` | string  | With `is_call_ended` only: WhatsApp's reason, passed through unchanged, when it sends one |

An offer with `is_call_ended` is a record of a past call. It cannot be answered or rejected, and
`WHATSAPP_AUTO_REJECT_CALL` skips it, so `auto_rejected` is `false`. A `terminate_reason` of `accepted_elsewhere` or
`rejected_elsewhere` means another linked device of this account handled the call.

### Call Accept, Reject, and Terminate

After the offer, WhatsApp reports what happened to the call. `call.accept` means it was answered, `call.reject` that it
was declined, and `call.terminate` that it ended, including a call nobody answered. When the call was answered or
declined on another linked device of this account, `by` is this account's JID.

A `call.reject` with the `reason` `busy` or `enc` means that only the device that sent it could not take the call, and
the other devices may still ring. Without a `reason`, the call was declined.

```json
{
  "event": "call.terminate",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-12-10T08:01:30Z",
  "payload": {
    "call_id": "ABC123DEF456",
    "from": "628987654321@s.whatsapp.net",
    "by": "628987654321@s.whatsapp.net",
    "reason": "timeout"
  }
}
```

| **Field**                 | **Type** | **Description**                                                                    |
|---------------------------|----------|------------------------------------------------------------------------------------|
| `payload.call_id`         | string   | The `call_id` of the matching `call.offer`                                         |
| `payload.from`            | string   | JID of the caller, as in `call.offer`                                              |
| `payload.from_lid`        | string   | LID of the caller when WhatsApp sent one                                           |
| `payload.by`              | string   | JID of who answered, declined, or ended the call                                   |
| `payload.by_device`       | integer  | Linked device number of `by`. Absent for the primary phone or when WhatsApp sends no device |
| `payload.group_jid`       | string   | Group JID if this is a group call (optional)                                       |
| `payload.remote_platform` | string   | `call.accept` only: platform of the client that answered, when WhatsApp sends it   |
| `payload.remote_version`  | string   | `call.accept` only: WhatsApp version of that client, when WhatsApp sends it        |
| `payload.reason`          | string   | `call.reject` and `call.terminate`: WhatsApp's reason, passed through unchanged, when it sends one |

These events are not stored in the chat history.

### Configuration

**Environment Variable:**

```bash
# Auto-reject all incoming calls
WHATSAPP_AUTO_REJECT_CALL=true
```

**CLI Flag:**

```bash
# Auto-reject all incoming calls
./whatsapp rest --auto-reject-call=true
```

### Reject Call via API

Use `POST /call/reject` to decline a ringing call. A [Device API key](device-api.md)
requires both `whatsapp:read` and `whatsapp:send`. It selects the device automatically.
For a device without a key, use the server's usual authentication and select the
device that received the offer with `X-Device-Id`.

**Request Body:**
```json
{
  "caller_jid": "628987654321@s.whatsapp.net",
  "call_id": "ABC123DEF456"
}
```

**Where to get these values:**

When you receive a `call.offer` webhook event, extract the values from the payload:

```json
{
  "event": "call.offer",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "payload": {
    "call_id": "ABC123DEF456",
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "auto_rejected": false
  }
}
```

- `caller_jid` → Use `payload.from` from the webhook
- `call_id` → Use `payload.call_id` from the webhook

**Example (curl):**

```bash
printf 'Authorization: Bearer %s\n' "$DEVICE_API_KEY" | curl -fsS -H @- http://localhost:3000/call/reject \
  -H "Content-Type: application/json" \
  -d '{
    "caller_jid": "628987654321@s.whatsapp.net",
    "call_id": "ABC123DEF456"
  }'
```

**Example (JavaScript/Node.js):**

A shared receiver can get offers for several devices. Map each registered
`device_id` to its own key and verify the webhook signature before dispatch.
Use the original ID for the lookup and percent-encode it for `X-Device-Id`
so a literal `+` arrives as `%2B`.

For this synchronous example, set `WHATSAPP_WEBHOOK_TIMEOUT=15s` on GOWA.
The receiver waits up to 12 seconds for the API, allowing for the native
rejection timeout of 10 seconds and the round trip. The default webhook
timeout of 10 seconds could trigger a retry while the request is in flight.

```javascript
const axios = require('axios');
const deviceKeys = new Map([
  ['my-device', process.env.DEVICE_API_KEY],
  ['sales+east', process.env.SALES_EAST_API_KEY],
]);

app.post('/webhook', async (req, res) => {
  const { event, payload, device_id } = req.body;

  if (event !== 'call.offer' || payload.auto_rejected || payload.is_call_ended) {
    return res.sendStatus(200);
  }
  if (!checkBusinessHours() && !isBlacklisted(payload.from)) {
    return res.sendStatus(200);
  }

  const key = deviceKeys.get(device_id);
  if (!key) return res.sendStatus(503);

  try {
    await axios.post('http://localhost:3000/call/reject', {
      caller_jid: payload.from,
      call_id: payload.call_id
    }, {
      headers: {
        Authorization: `Bearer ${key}`,
        'X-Device-Id': encodeURIComponent(device_id)
      },
      maxRedirects: 0,
      timeout: 12000
    });
    res.sendStatus(200);
  } catch (error) {
    if (error.response?.status === 504 || error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') {
      console.warn('Call rejection unconfirmed. Outcome unknown.');
      return res.sendStatus(202);
    }
    res.sendStatus(502);
  }
});
```

**Important Notes:**

- **Timing:** The call must still be ringing. Rejection will fail if the call has already ended or been answered.
- **Device selection:** If you supply `X-Device-Id` with a key, it must resolve to the same device.
- **Error handling:** HTTP 504 (`GATEWAY_TIMEOUT`) or a client timeout leaves the outcome unknown. The worker or WhatsApp may have received the rejection. The receiver returns 202 to acknowledge the webhook without repeating the request. Check that the same call is still ringing before trying again. A missing key or other request error returns a non-2xx response so GOWA can retry delivery.
- **Complementary to auto-reject:** If `WHATSAPP_AUTO_REJECT_CALL=true`, all ringing calls are rejected automatically before the webhook is sent. The API is for selective rejection when auto-reject is disabled.

**Webhook Integration Pattern:**

1. Enable `call.offer` in `WHATSAPP_WEBHOOK_EVENTS`
2. Set up a webhook receiver endpoint in your application
3. When a `call.offer` event arrives, apply your business logic
4. If the call should be rejected, call `POST /call/reject` with the values from the webhook payload
5. A successful API response means GOWA sent the rejection. It does not confirm what the caller saw.

## Device Events

Device events report the device's connection state (paired, connected, disconnected) and what WhatsApp tells a device
about its account: a logout and its reason, a temporary ban, or a restriction on starting new chats. Without them a temporary ban only shows as a disconnected device, and a reach-out
timelock only shows as sends failing with error 463.

The codes are WhatsApp's, forwarded unchanged; the reason texts are whatsmeow's descriptions of them. A code whatsmeow
does not know is still forwarded, with its generic reason text. Device events are not sent to Chatwoot.

`device_id` is always set on device events, to the device the event is about, so slots that share one WhatsApp number
can be told apart.

### Device Logged Out

Triggered when the device is logged out remotely: unlinked from the phone, or logged out by WhatsApp. The device slot
is kept for re-pairing, as before. `device_id` and `device_jid` are the ones the device had before the logout.

```json
{
  "event": "device.logged_out",
  "device_id": "org_2",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-10-28T09:00:00Z",
  "payload": {
    "code": 401,
    "reason": "logged out from another device",
    "on_connect": true
  }
}
```

| **`code`** | **`reason`**                   | **Notes**                                                                  |
|------------|--------------------------------|----------------------------------------------------------------------------|
| 401        | logged out from another device | The usual code when the device is removed from the phone                   |
| 403        | primary device was logged out  | Called LOCKED in WhatsApp Web; seen both on bans and when switching phones |
| 406        | logged out for unknown reason  | Called BANNED in WhatsApp Web                                              |

### Device Temporary Ban

Triggered when WhatsApp refuses the connection because the account is temporarily banned. The session is kept, so the
device can connect again once the ban expires.

```json
{
  "event": "device.temporary_ban",
  "device_id": "org_2",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-10-28T09:00:00Z",
  "payload": {
    "code": 101,
    "reason": "you sent too many messages to people who don't have you in their address books",
    "expires_in_seconds": 86400,
    "expires_at": "2026-10-29T09:00:00Z"
  }
}
```

| **`code`** | **`reason`**                                                                      |
|------------|-----------------------------------------------------------------------------------|
| 101        | you sent too many messages to people who don't have you in their address books    |
| 102        | too many people blocked you                                                       |
| 103        | you created too many groups with people who don't have you in their address books |
| 104        | you sent the same message to too many people                                      |
| 106        | you sent too many messages to a broadcast list                                    |

### Device Reach-out Timelock

Triggered when WhatsApp notifies the account that it is restricted from starting new chats. While the restriction is
active, sends to people the account has no conversation with fail with error 463. `is_active` is `false` when WhatsApp
reports the restriction as no longer active.

```json
{
  "event": "device.reachout_timelock",
  "device_id": "org_2",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-10-28T09:00:00Z",
  "payload": {
    "is_active": true,
    "ends_at": "2026-10-28T21:00:00Z"
  }
}
```

### Device Paired, Connected, and Disconnected

`device.paired` is sent when a QR code or pairing code is accepted; `jid` is the newly paired account, and `lid`,
`platform`, and `business_name` are set when WhatsApp sends them. `device.connected` is sent each time the device
connects and authenticates, including after an automatic reconnect; its payload is empty.

`device.disconnected` is sent when the connection closes without a logout or ban:

| **`reason`**      | **`auto_reconnect`** | **Meaning**                                                                                 |
|-------------------|----------------------|---------------------------------------------------------------------------------------------|
| `connection_lost` | `true`               | The server closed the connection unexpectedly; GOWA reconnects and sends `device.connected`. A slot that is not paired yet reports `false` and stays disconnected |
| `stream_replaced` | `false`              | Another client connected with the same session; this device stays disconnected               |
| `connect_failure` | `false`              | WhatsApp refused the connection with a code GOWA does not handle; `code` and `message` hold it |
| `client_outdated` | `false`              | WhatsApp rejected this GOWA version; update GOWA                                             |

A logout or temporary ban is sent as `device.logged_out` or `device.temporary_ban` instead.

```json
{
  "event": "device.disconnected",
  "device_id": "org_2",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-12-10T08:00:00Z",
  "payload": {
    "reason": "connection_lost",
    "auto_reconnect": true
  }
}
```

### Device QR

Sent during a QR login (`GET /devices/{device_id}/login`) for every QR code, including the one the login request
returns, and for the states that end or interrupt it:

| **`status`**                      | **Meaning**                                                                              |
|-----------------------------------|------------------------------------------------------------------------------------------|
| `code`                            | A new QR code to show                                                                    |
| `timeout`                         | The codes ran out without a scan, or the server closed the connection; the login ended   |
| `error`                           | Pairing failed after a scan, or a passkey step failed                                    |
| `err-unexpected-state`            | A connect, connect failure or ban arrived during the login; the login ended              |
| `err-client-outdated`             | WhatsApp rejected this GOWA version; the login ended                                     |
| `err-scanned-without-multidevice` | A phone without multi-device support scanned the code; new codes still follow            |

A successful scan is sent only as `device.paired`, so list that event as well. No final status is sent when a new login
or a logout replaces the login, or when its three-minute limit passes, so stop showing a code at `expires_at`. Webhooks
can arrive late or out of order: ignore an expired code, and any `device.qr` or `device.paired` with a lower `sequence`
than the highest one you handled for that device. Pairing codes (`POST /devices/{device_id}/login/code`) have no event.

**Treat `qr_code` as a secret.** Until it expires, anyone who scans it links their own account to this device slot.
Webhooks receive `device.qr` only when an event list names it. WebSockets can subscribe through
`events=device.qr` or `events=*`. Device API subscribers need both `whatsapp:read` and
`whatsapp:session` to receive it.

```json
{
  "event": "device.qr",
  "device_id": "org_2",
  "timestamp": "2026-12-25T09:00:00Z",
  "payload": {
    "status": "code",
    "sequence": 1798185600007,
    "qr_code": "https://wa.me/settings/linked_devices#2@AbCdEf...",
    "expires_in_seconds": 60,
    "expires_at": "2026-12-25T09:01:00Z"
  }
}
```

### Device Event Fields

| **Field**                    | **Type** | **Description**                                                                                                     |
|------------------------------|----------|---------------------------------------------------------------------------------------------------------------------|
| `event`                      | string   | `device.paired`, `device.connected`, `device.disconnected`, `device.logged_out`, `device.temporary_ban`, `device.reachout_timelock` or `device.qr` |
| `device_id`                  | string   | Device ID: the ID registered via `POST /devices`, or a WhatsApp JID for devices gowa created; always set            |
| `device_jid`                 | string   | WhatsApp JID of the device the event is about; omitted when the device has no JID yet                                |
| `timestamp`                  | string   | RFC3339 formatted timestamp when the event was received                                                             |
| `payload.code`               | number   | Logged out and temporary ban: the reason code                                                                       |
| `payload.reason`             | string   | Logged out and temporary ban: whatsmeow's description of the code                                                   |
| `payload.on_connect`         | boolean  | Logged out: `true` when WhatsApp refused the connection, `false` when it closed an open one                         |
| `payload.expires_in_seconds` | number   | Temporary ban: seconds until the ban expires, as WhatsApp reported it; `0` when it gave none                        |
| `payload.expires_at`         | string   | Temporary ban: RFC3339 expiry, computed from `expires_in_seconds` when the event was received; omitted when unknown |
| `payload.is_active`          | boolean  | Reach-out timelock: whether the restriction is in force                                                             |
| `payload.enforcement_type`   | string   | Reach-out timelock: WhatsApp's enforcement type, passed through unchanged; omitted when empty                       |
| `payload.ends_at`            | string   | Reach-out timelock: RFC3339 time the restriction ends; omitted when WhatsApp gave none                              |
| `payload.jid`                | string   | Paired: JID of the paired account                                                                                   |
| `payload.reason`             | string   | Disconnected: `connection_lost`, `stream_replaced`, `connect_failure` or `client_outdated`                          |
| `payload.auto_reconnect`     | boolean  | Disconnected: whether GOWA reconnects by itself                                                                     |
| `payload.status`             | string   | QR: `code` for a new QR code, otherwise the state from the table above                                              |
| `payload.sequence`           | number   | QR and paired: a higher number is a newer event, also after a restart unless the server clock was set back          |
| `payload.qr_code`            | string   | QR: the text to render as a QR code; only with `code`                                                               |
| `payload.expires_in_seconds` | number   | QR: seconds until the next code replaces this one; only with `code`                                                 |
| `payload.expires_at`         | string   | QR: approximate RFC3339 end time, computed from `expires_in_seconds` when GOWA reads the code; only with `code`     |

## Media Messages

Webhook payloads use the same relative `statics/media/…` paths for [local and S3 storage](media-storage.md).
If the server has no [Device API keys](../README.md#device-api), resolve those paths against
the GOWA base URL. Files are public by default. With `APP_STATICS_REQUIRE_AUTH=true`, send
Basic Auth when fetching a file over HTTPS.

While any Device API key is active, GOWA rejects bare paths for every device. Request
the message through `GET /message/{message_id}/download` with the chat's `phone` parameter,
then fetch the complete signed `results.file_url` with the same `Authorization` header.
Use a Device API key with `whatsapp:read` for a protected slot or Basic Auth for an
unprotected one. Never append credentials to the URL. Obtain a fresh link after a server
restart, key change, device replacement or change of WhatsApp account.

### Image Message

When `WHATSAPP_AUTO_DOWNLOAD_MEDIA` is enabled, media is downloaded and `image` contains the file path.
When disabled, `image` contains an object with the URL.

If a caption is present, it is included in the top-level `body` field (consistent with text messages).
When auto-download is enabled and a caption exists, `image` becomes an object with `path` and `caption`.
When no caption exists, `image` remains a plain file path string for backward compatibility.

With auto-download enabled (no caption):

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A3",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:05:51Z",
    "image": "statics/media/1752404751-ad9e37ac-c658-4fe5-8d25-ba4a3f4d58fd.jpeg"
  }
}
```

Downloaded media paths use `<unix>-<uuid>-<display-name>`. The display name is
sanitized, and the unique prefix distinguishes files with the same name.
Consumers should treat the path as opaque rather than parse its filename.

With auto-download enabled (with caption):

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A3",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:05:51Z",
    "body": "Check this out!",
    "image": {
      "path": "statics/media/1752404751-ad9e37ac-c658-4fe5-8d25-ba4a3f4d58fd.jpeg",
      "caption": "Check this out!"
    }
  }
}
```

With auto-download disabled:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A3",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:05:51Z",
    "body": "Check this out!",
    "image": {
      "url": "https://mmg.whatsapp.net/...",
      "caption": "Check this out!"
    }
  }
}
```

### Video Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A4",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:07:24Z",
    "body": "Watch this!",
    "video": {
      "path": "statics/media/1752404845-b9393cd1-8546-4df9-8a60-ee3276036aba.mp4",
      "caption": "Watch this!"
    }
  }
}
```

### Audio Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A5",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T10:55:00Z",
    "audio": "statics/media/1752404905-b9393cd1-8546-4df9-8a60-ee3276036aba.ogg"
  }
}
```

### Document Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A6",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:00:00Z",
    "body": "Monthly report",
    "document": {
      "path": "statics/media/1752404965-document.pdf",
      "caption": "Monthly report"
    }
  }
}
```

With auto-download disabled:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A6",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:00:00Z",
    "body": "Monthly report",
    "document": {
      "url": "https://mmg.whatsapp.net/...",
      "filename": "report.pdf"
    }
  }
}
```

### Sticker Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "446AC2BAF2061B53E24CA526DBDFBD4E",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:09:45Z",
    "sticker": "statics/media/1752404986-ff2464a6-c54c-4e6c-afde-c4c925ce3573.webp"
  }
}
```

### Video Note Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A7",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:02:00Z",
    "video_note": "statics/media/1752404990-videonote.mp4"
  }
}
```

## Special Message Types

In v10, shared contacts use `display_name`. Lists, locations, live locations and orders expose the fields documented below.
They exclude embedded WhatsApp context and thumbnail bytes. Read quote information from the message's `replied_to_id` and `quoted_body` fields.

### Contact Message

When a user shares a single contact:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "56B3DFF4994284634E7AAFEEF6F1A0A2",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:10:19Z",
    "contact": {
      "display_name": "3Care",
      "vcard": "BEGIN:VCARD\nVERSION:3.0\nN:;3Care;;;\nFN:3Care\nTEL;type=Mobile:+62 132\nEND:VCARD",
      "phone_number": "+62 132"
    }
  }
}
```

### Contacts Array Message

When a user shares multiple contacts at once (via WhatsApp's multi-contact share feature):

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "A1B2C3D4E5F6789012345678",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:10:19Z",
    "contacts_array": [
      {
        "display_name": "Alice",
        "vcard": "BEGIN:VCARD\nVERSION:3.0\nN:;Alice;;;\nFN:Alice\nTEL;type=Mobile:+62 812 3456 7890\nEND:VCARD",
        "phone_number": "+62 812 3456 7890"
      },
      {
        "display_name": "Bob",
        "vcard": "BEGIN:VCARD\nVERSION:3.0\nN:;Bob;;;\nFN:Bob\nTEL;type=Mobile:+62 813 9876 5432\nEND:VCARD",
        "phone_number": "+62 813 9876 5432"
      }
    ]
  }
}
```

> **Note:** WhatsApp uses `ContactMessage` (field 4) for a single contact and `ContactsArrayMessage` (field 13) for multiple contacts. A single contact produces `"contact"`, while multiple contacts produce `"contacts_array"`.

### Business Template Message

Sent by WhatsApp Business / Cloud API senders (order confirmations, OTPs, booking updates):

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0A1B2C3D4E5F60718",
    "chat_id": "628123456789@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "Acme Store",
    "timestamp": "2026-09-25T10:00:00Z",
    "body": "Order confirmed\nHi John, your order #1234 has shipped.\nAcme Store\n🔗 Track order: https://acme.example/track/1234\n📞 Call us: +15550100\n[Stop updates]",
    "template": {
      "title": "Order confirmed",
      "body": "Hi John, your order #1234 has shipped.",
      "footer": "Acme Store",
      "template_id": "order_confirmed",
      "buttons": [
        { "type": "url", "text": "Track order", "url": "https://acme.example/track/1234" },
        { "type": "call", "text": "Call us", "phone_number": "+15550100" },
        { "type": "quick_reply", "text": "Stop updates", "id": "stop", "reply_kind": "template" }
      ]
    }
  }
}
```

- `body` is the whole message as plain text: title, body and footer, then one line per button. Chat storage keeps the same text, and Chatwoot receives it with its usual WhatsApp-to-Markdown conversion. A template with no text gets `Template message`.
- `buttons[].type` is `url`, `call`, `quick_reply` or `copy` (`code` holds the value to copy). Other native-flow buttons keep their name as the type.
- For other native-flow buttons, `params` contains the original JSON object. GOWA omits it for `quick_reply`, `single_select`, invalid or non-object JSON, `{}` and inputs over 8192 bytes. A `payment_info` object can contain a merchant name and Pix key. Treat these fields as sensitive.
- To answer a `quick_reply` button, pass its `reply_kind` as `kind` to `POST /send/interactive-reply`. This distinguishes classic `buttons`, hydrated `template` and `native_flow` replies even when the displayed text and ID match. For `native_flow`, also set `name` to `quick_reply`. Use the button's `id` as `selected_id`.
- A `single_select` button lists its options in `rows` (`id`, `title`, `description`).
- `header_type` is set when the header is media: `image`, `video`, `document`, `location` or `product`. The header media itself is not included.
- Templates wrapping an interactive message use the same shape, plus `subtitle`, and `cards` for carousels. Their `body` is rendered like an interactive message (`[quick_reply] Stop updates`, `Card 1: …`, and `Interactive message` when empty).
- Interactive messages include the same text in `interactive` and `body`. Lists and orders have a plain-text `body` with the title, remaining text and any list rows.

### Buttons Message

Same shape as a template, under `buttons`. `body` renders it the same way (`Buttons message` when there is no text). A top-level interactive message with native-flow buttons (Cloud API reply buttons, CTAs, single select) also fills `buttons`, next to its `interactive` text — so a client can tell it apart and answer it as a native-flow reply:

```json
"buttons": {
  "title": "Support",
  "body": "Please choose the service",
  "footer": "Reply with a button",
  "buttons": [
    { "type": "quick_reply", "text": "Sales", "id": "sales", "reply_kind": "buttons" },
    { "type": "quick_reply", "text": "Support", "id": "support", "reply_kind": "native_flow" }
  ]
}
```

### Product Message

Prices are in WhatsApp's unit (amount × 1000). `body` is `Product: <title> (<currency> <price>)` with the price in major units, e.g. `Product: Weekend package (IDR 3500.00)`, using the sale price when set, followed by the message body and footer:

```json
"product": {
  "product_id": "p-77",
  "title": "Weekend package",
  "description": "2 nights, breakfast included",
  "currency_code": "IDR",
  "price_amount_1000": 3500000,
  "catalog_title": "Packages",
  "business_owner_jid": "628111222333@s.whatsapp.net"
}
```

### List Message

The `list` object can include `title`, `description`, `button_text`, `footer_text`, `list_type` and `sections`.
For a single selection (`list_type: 1`), read the available options from `sections[].rows[]`.

```json
{
  "title": "Menu",
  "button_text": "Choose",
  "list_type": 1,
  "sections": [
    {"title": "Drinks", "rows": [{"id": "tea", "title": "Tea", "description": "Black tea"}]}
  ]
}
```

Product lists (`list_type: 2`) can include `product_list_info` with `business_owner_jid`, `header_product_id`
and `product_sections`. Each product section contains `title` and an array of `product_ids`.

### List / Button Reply

A tap on a list row, a button, a template quick reply or a native-flow button produces a selection.
The `selected_id` matches the row or button `id`.

```json
"selection": {
  "kind": "list",
  "text": "Void PNR",
  "description": "Cancel the booking",
  "selected_id": "row-void-pnr"
}
```

- `kind` is `list`, `buttons`, `template` or `interactive` (native-flow replies, whose `selected_id` comes from the reply's `id` param).
- `body` is the selected text, falling back to `description`. Recent clients often send replies with only the id; `body` is then `Selected option <selected_id>`, or `Selection message` when there is nothing at all.

### Location Message

Both `location` and `live_location` use `latitude` and `longitude` in degrees. Optional measurements are
`accuracy_in_meters`, `speed_in_mps` and `degrees_clockwise_from_magnetic_north`. A location can also include
`name`, `address`, `url`, `is_live` and `comment`.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6A9",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:15:00Z",
    "location": {
      "latitude": -6.2088,
      "longitude": 106.8456,
      "name": "Jakarta, Indonesia",
      "address": "Central Jakarta, DKI Jakarta, Indonesia"
    }
  }
}
```

### Live Location Message

Live locations can also include `caption`, `sequence_number` and `time_offset`.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "94D13237B4D7F33EE4A63228BBD79EC0",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:11:22Z",
    "live_location": {
      "latitude": -7.8050297,
      "longitude": 110.4549165
    }
  }
}
```

### Group Invite Message

A private group invite, such as the one `POST /group/participants` sends with `send_invite`, carries its
caption in `body`. The invite code is absent from the standard payload. Enabling `WHATSAPP_WEBHOOK_INCLUDE_RAW` can expose it in `payload.raw`.

## Protocol Messages

### Message Deleted

Triggered when a message is deleted for the current user (DeleteForMe event).

```json
{
  "event": "message.deleted",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "payload": {
    "deleted_message_id": "3EB0C127D7BACC83D6A1",
    "timestamp": "2025-07-13T11:12:00Z",
    "from": "628987654321@s.whatsapp.net",
    "sender_display_name": "Saved Contact",
    "chat_id": "628987654321@s.whatsapp.net",
    "original_content": "Hello, how are you?",
    "original_sender": "628987654321@s.whatsapp.net",
    "original_timestamp": "2025-07-13T10:30:00Z",
    "was_from_me": false
  }
}
```

**Fields:**

| **Field**                      | **Type** | **Description**                                       |
|--------------------------------|----------|-------------------------------------------------------|
| `payload.deleted_message_id`   | string   | ID of the deleted message                             |
| `payload.timestamp`            | string   | RFC3339 timestamp when the delete event occurred      |
| `payload.from`                 | string   | JID of the user who deleted the message               |
| `payload.from_lid`             | string   | LID of the user who deleted the message, when the event named them by LID |
| `payload.sender_display_name`  | string   | Dynamic sender label when `payload.from` is non-empty |
| `payload.chat_id`              | string   | Chat identifier where the message was deleted         |
| `payload.chat_lid`             | string   | Original LID chat identifier when the event named the chat by LID |
| `payload.original_content`     | string   | Original message content (if available from storage)  |
| `payload.original_sender`      | string   | Original sender of the deleted message                |
| `payload.original_timestamp`   | string   | Original message timestamp                            |
| `payload.was_from_me`          | boolean  | Whether the deleted message was sent by current user  |
| `payload.original_media_type`  | string   | Media type if the message contained media (optional)  |
| `payload.original_filename`    | string   | Filename if the message contained media (optional)    |

### Message Revoked

```json
{
  "event": "message.revoked",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "F4062F2BBCB19B7432195AD7080DA4E2",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:13:30Z",
    "is_from_me": true,
    "revoked_message_id": "94D13237B4D7F33EE4A63228BBD79EC0",
    "revoked_from_me": true,
    "revoked_chat": "628987654321@s.whatsapp.net"
  }
}
```

### Message Edited

When a message is edited, the webhook includes the original message ID to track which message was modified.

```json
{
  "event": "message.edited",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "D6271D8223A05B4DA6AE9FE3CD632543",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2025-07-13T11:14:19Z",
    "is_from_me": false,
    "original_message_id": "94D13237B4D7F33EE4A63228BBD79EC0",
    "body": "Updated message text"
  }
}
```

**Fields:**

- `original_message_id`: The ID of the message that was edited (use this to update the correct message in your database)
- `body`: The new text content after editing
- `id`: The ID of the edit event itself (different from the original message ID)

### Scheduled Message

A message scheduled in the WhatsApp app reaches linked devices as soon as it is scheduled, still encrypted. It arrives as
a `message` event without a body whose `raw.message.conditionalRevealMessage` holds the encrypted content and a
`revealKeyID`. `message.scheduled` is the follow-up at the scheduled time:

- `reveal`: you received the message. WhatsApp sends the key that opens it.
- `post`: this account scheduled the message. WhatsApp reports whether it was sent. The key came with the original
  message, in `raw.info.MsgMetaInfo.ScheduledMessage.RevealKey`.

GOWA does not decrypt the message. Enable [`WHATSAPP_WEBHOOK_INCLUDE_RAW`](#raw-message) to receive the encrypted content
and the key; without it the event only says that the message was released.

The two events are delivered independently and can arrive out of order. Match them by `reveal_key_id`.

```json
{
  "event": "message.scheduled",
  "device_id": "my-device",
  "device_jid": "628123456789@s.whatsapp.net",
  "timestamp": "2026-11-30T21:40:13Z",
  "payload": {
    "action": "reveal",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628987654321@s.whatsapp.net",
    "reveal_key_id": "3EB0C127D7BACC83D6A1",
    "scheduled_at": "2026-11-30T21:40:00Z",
    "raw": {
      "chat_jid": "628987654321@s.whatsapp.net",
      "sender_user_jid": "628987654321@s.whatsapp.net",
      "rkid": "3EB0C127D7BACC83D6A1",
      "rk": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
      "st": 1796074800
    }
  }
}
```

| **Field**               | **Type** | **Description**                                                                  |
|-------------------------|----------|----------------------------------------------------------------------------------|
| `payload.action`        | string   | `reveal` or `post`                                                               |
| `payload.chat_id`       | string   | Chat JID. A LID chat is resolved to its phone JID when known                     |
| `payload.chat_lid`      | string   | Original LID chat identifier, present only when WhatsApp supplied a LID          |
| `payload.from`          | string   | Sender JID (`reveal` only), with `from_lid` when WhatsApp supplied a LID         |
| `payload.reveal_key_id` | string   | Matches `conditionalRevealMessage.revealKeyID` of the encrypted message          |
| `payload.scheduled_at`  | string   | RFC3339 time the message was scheduled for (`reveal` only, when WhatsApp sends it) |
| `payload.status`        | string   | Result reported by WhatsApp, such as `SUCCESS` (`post` only)                     |
| `payload.raw`           | object   | whatsmeow's original event, only with `WHATSAPP_WEBHOOK_INCLUDE_RAW`. On `reveal`, `rk` is the base64 key |

## Special Flags

### View Once Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B2",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:40:00Z",
    "image": "statics/media/1752405060-image.jpeg",
    "view_once": true
  }
}
```

### Group Status

A status that a member posts to a group arrives as a `message` event of that group with `is_group_status`. Members see
it as a status, not in the conversation, so a bot that answers every group message should check this field. Ordinary
messages omit it, including replies to a status.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6C3",
    "chat_id": "120363402106123456@g.us",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2027-01-01T11:40:00Z",
    "body": "Today's highlight",
    "is_group_status": true
  }
}
```

With `WHATSAPP_IGNORE_STATUS_MEDIA=true` the media field holds the WhatsApp URL instead of a downloaded file. Incoming
personal statuses (`status@broadcast`) are never sent to webhooks. Your own API posts to either kind of status are, when
`WHATSAPP_WEBHOOK_INCLUDE_OUTGOING=true`.

### Media Album

When several photos or videos are sent together, WhatsApp first sends an album header that only announces how many items
follow, then each item as a regular image or video message. The header is forwarded with an `album` object (and no body):

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0A1B2C3D4E5F6A7B8",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:42:00Z",
    "album": {
      "expected_image_count": 3,
      "expected_video_count": 1
    }
  }
}
```

Each item carries `album_id`, the `id` of its header, so the items can be grouped:

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0F1E2D3C4B5A6F7E8",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:42:01Z",
    "image": "statics/media/1752405121-image.jpeg",
    "album_id": "3EB0A1B2C3D4E5F6A7B8"
  }
}
```

The header is not forwarded to Chatwoot, since it has no content of its own.

### Linked Messages

Some messages belong to another message that was sent just before them. For example, the video clip of a motion photo
follows the photo as a separate message with its own `id`. Such a message carries an `association` object:

| **Field**   | **Type** | **Description**                                                                             |
|-------------|----------|---------------------------------------------------------------------------------------------|
| `type`      | string   | Kind of link, as WhatsApp's `MessageAssociation.AssociationType` in lower case, e.g. `media_album`, `motion_photo`, `hd_image_dual_upload`, `hd_video_dual_upload` |
| `parent_id` | string   | `id` of the message this one belongs to                                                     |

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0D4C3B2A1F0E9D8C7",
    "chat_id": "120363012345678901@g.us",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:42:02Z",
    "video": "statics/media/1752405122-video.mp4",
    "association": {
      "type": "motion_photo",
      "parent_id": "3EB0A9B8C7D6E5F4A3B2"
    }
  }
}
```

Use `parent_id` to attach the message to its parent, or `type` to skip kinds you don't need. Album items carry both
`association` (with `type` `media_album`) and `album_id`. `association` is omitted when WhatsApp sends no parent ID.

Types ending in `_dual_upload` (such as `hd_image_dual_upload`) are a second, higher-quality copy of the parent's media,
and repeat its caption. They are not forwarded to Chatwoot, live or by history sync, since the parent was already
posted there. The stored message's `context_metadata` carries the same `association` object.

An HD photo or video, or a motion photo, sent with a caption gives two `message` webhooks with the same `body`: one for
the parent and one for the linked message. A bot that answers on `body` should check `association.type`, or it will
answer twice.

### Forwarded Message

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B3",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "John Doe",
    "timestamp": "2023-10-15T11:45:00Z",
    "body": "This is a forwarded message",
    "forwarded": true
  }
}
```

### Meta Ads Referral (Click-to-WhatsApp)

When a conversation starts from a Meta Click-to-WhatsApp ad, the first inbound message includes ad attribution metadata in the `referral` field. This is extracted from the WhatsApp protocol's `contextInfo.externalAdReply`.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B4",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "Jane Customer",
    "timestamp": "2023-10-15T12:00:00Z",
    "is_from_me": false,
    "body": "Hello! I would like more information about the property.",
    "referral": {
      "ctwa_clid": "FAKE_CLID_abc123xyz",
      "source_url": "https://fb.me/fake-ad-link",
      "source_id": "123456789012345",
      "ref": "landing_page_01",
      "source_app": "facebook",
      "media_type": "IMAGE",
      "ad_title": "Your Dream Farm",
      "ad_body": "Discover exclusive rural properties in the countryside.",
      "thumbnail_url": "https://example.com/ad-thumbnail.jpg",
      "original_image_url": "https://example.com/ad-image.jpg",
      "show_ad_attribution": true,
      "click_to_whatsapp_call": false,
      "contains_auto_reply": false,
      "automated_greeting_message_shown": true,
      "greeting_message_body": "Hello! I want to know more about this ad.",
      "source_type": "ad",
      "ad_type": "CTWA"
    }
  }
}
```

**Referral fields** (all optional, only present when the message originated from a Meta ad):

| **Field**                          | **Type** | **Description**                                                    |
|------------------------------------|----------|--------------------------------------------------------------------|
| `ctwa_clid`                        | string   | Meta Click-to-WhatsApp click ID for ad attribution                 |
| `source_url`                       | string   | Landing page / ad destination URL                                  |
| `source_id`                        | string   | Meta ad creative or ad set ID                                      |
| `ref`                              | string   | The `ref` parameter set on the WhatsApp button in the ad           |
| `source_app`                       | string   | Origin platform: `"facebook"` or `"instagram"`                     |
| `media_type`                       | string   | Ad creative media type: `"NONE"`, `"IMAGE"`, or `"VIDEO"`         |
| `ad_title`                         | string   | Ad creative title                                                  |
| `ad_body`                          | string   | Ad creative description/body text                                  |
| `thumbnail_url`                    | string   | URL of the ad thumbnail image                                      |
| `original_image_url`               | string   | URL of the original ad image                                       |
| `media_url`                        | string   | URL of the ad media                                                |
| `show_ad_attribution`              | boolean  | Whether to show the ad attribution badge                           |
| `contains_auto_reply`              | boolean  | Whether the ad has a pre-filled auto-reply message                 |
| `automated_greeting_message_shown` | boolean  | Whether the automated greeting was shown to the user               |
| `greeting_message_body`            | string   | Body text of the automated greeting message                        |
| `click_to_whatsapp_call`           | boolean  | Whether this is a Click-to-WhatsApp Call ad (vs chat)              |
| `source_type`                      | string   | Source type (e.g., `"ad"`)                                         |
| `ad_type`                          | string   | Ad type: `"CTWA"` (Click-to-WhatsApp) or `"CAWC"` (Click-to-Call) |

### Conversion Attribution and Media Metadata

Regular `message` events may also carry conversion attribution, media metadata and a few `contextInfo` values. They are
read from the message's own `contextInfo` (never from a quoted message) after unwrapping ephemeral and view-once
containers. Every field is optional: a key is present only when WhatsApp sent a non-empty, non-zero value, and
`conversion` or `media_info` is omitted entirely when it would be empty.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B5",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "Jane Customer",
    "timestamp": "2023-10-15T12:05:00Z",
    "is_from_me": false,
    "body": "Is this still available?",
    "image": {
      "url": "https://mmg.whatsapp.net/...",
      "caption": "Is this still available?"
    },
    "conversion": {
      "conversion_source": "FB_Ads",
      "conversion_data": "AQI=",
      "entry_point_conversion_source": "ctwa_ad",
      "entry_point_conversion_app": "instagram",
      "entry_point_conversion_delay_seconds": 4
    },
    "media_info": {
      "mime_type": "image/jpeg",
      "file_length": 204800,
      "file_sha256": "n4bQgYhMfWWaL+qgxVrQFaO/TxsrC4Is0V1sFbDwCgg=",
      "width": 1080,
      "height": 1350
    },
    "forwarding_score": 6,
    "mentioned_jids": ["628111222333@s.whatsapp.net"],
    "expiration": 86400
  }
}
```

**Conversion fields** (`conversion`, from `contextInfo`):

| **Field**                                | **Type** | **Description**                                                   |
|------------------------------------------|----------|-------------------------------------------------------------------|
| `conversion_source`                      | string   | Conversion source reported by WhatsApp (e.g., `"FB_Ads"`)         |
| `conversion_data`                        | string   | Opaque conversion data, standard base64-encoded                   |
| `conversion_delay_seconds`               | integer  | Delay between the conversion and the message, in seconds          |
| `entry_point_conversion_source`          | string   | Entry point that opened the chat (e.g., `"ctwa_ad"`)              |
| `entry_point_conversion_app`             | string   | App the entry point came from (e.g., `"instagram"`, `"facebook"`) |
| `entry_point_conversion_delay_seconds`   | integer  | Delay between the entry point and the message, in seconds         |
| `entry_point_conversion_external_source` | string   | External source of the entry point                                |
| `entry_point_conversion_external_medium` | string   | External medium of the entry point                                |

**Media metadata fields** (`media_info`, for image, video, video note, audio, document and sticker messages). It
describes the media without download URLs or keys, and is present whether or not `WHATSAPP_AUTO_DOWNLOAD_MEDIA` is
enabled:

| **Field**      | **Type** | **Description**                                               |
|----------------|----------|---------------------------------------------------------------|
| `mime_type`    | string   | MIME type of the media                                        |
| `file_name`    | string   | Original file name (documents only)                           |
| `file_length`  | integer  | File size in bytes                                            |
| `file_sha256`  | string   | SHA-256 of the decrypted file, standard base64-encoded        |
| `width`        | integer  | Width in pixels (image, video, video note and sticker)        |
| `height`       | integer  | Height in pixels (image, video, video note and sticker)       |
| `seconds`      | integer  | Duration in seconds (audio, video and video note)             |
| `ptt`          | boolean  | `true` for voice notes; omitted otherwise                     |
| `is_animated`  | boolean  | `true` for animated stickers; omitted otherwise               |
| `gif_playback` | boolean  | `true` for videos sent as GIFs; omitted otherwise             |

**Context fields** (top level of `payload`, from `contextInfo`):

| **Field**          | **Type** | **Description**                                                                                 |
|--------------------|----------|-------------------------------------------------------------------------------------------------|
| `forwarding_score` | integer  | How many times the message has been forwarded                                                   |
| `mentioned_jids`   | array    | JIDs mentioned in the message; LIDs are resolved to phone JIDs when possible, as with `from`    |
| `expiration`       | integer  | Disappearing-message timer of the chat, in seconds                                              |

### Interactive Replies and Orders

When a user taps a button, picks a list row, answers a template button or submits a native flow, the `message` event
carries an `interactive_reply` object next to the [`selection`](#list--button-reply) object. It adds the native-flow
`name` and raw `response_json`. When no text `body` is present, `body` is set to the reply's `title`.
The existing `selection.kind` values `buttons`, `template`, and `interactive` correspond to `interactive_reply.kind`
values `button`, `template_button`, and `native_flow`. The `list` value stays the same.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B7",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "from_name": "Jane Customer",
    "timestamp": "2023-10-15T12:06:00Z",
    "is_from_me": false,
    "body": "Monthly plan",
    "interactive_reply": {
      "kind": "list",
      "id": "plan_monthly",
      "title": "Monthly plan",
      "description": "Billed every month"
    }
  }
}
```

**Interactive reply fields** (`interactive_reply`):

| **Field**       | **Type** | **Description**                                                                                  |
|-----------------|----------|--------------------------------------------------------------------------------------------------|
| `kind`          | string   | `"button"`, `"list"`, `"template_button"` or `"native_flow"`                                     |
| `id`            | string   | ID of the selected button or list row (`button`, `list` and `template_button`)                   |
| `title`         | string   | Text shown on the selected button or row; for `native_flow`, the response body text              |
| `description`   | string   | Description of the selected row (`list` only)                                                    |
| `name`          | string   | Name of the native flow (`native_flow` only)                                                     |
| `response_json` | string   | Raw JSON string with the submitted flow parameters (`native_flow` only)                          |

### Order Message

The `order` object uses snake_case fields. Read the rendered summary from `body` and the original text from
`order.title` and `order.message`.

```json
{
  "event": "message",
  "device_id": "my-device",
  "device_jid": "628987654321@s.whatsapp.net",
  "payload": {
    "id": "3EB0C127D7BACC83D6B8",
    "chat_id": "628987654321@s.whatsapp.net",
    "from": "628123456789@s.whatsapp.net",
    "timestamp": "2023-10-15T12:07:00Z",
    "is_from_me": false,
    "body": "Order: Jane's Store\nI'd like these, please",
    "order": {
      "message": "I'd like these, please",
      "order_id": "1234567890",
      "title": "Jane's Store",
      "item_count": 2,
      "total_amount_1000": 150000,
      "currency": "BRL"
    }
  }
}
```

**Order fields**

| **Field**           | **Type** | **Description**                                                |
|---------------------|----------|----------------------------------------------------------------|
| `order_id`          | string   | Order ID                                                       |
| `title`             | string   | Order title                                                    |
| `message`           | string   | Message the customer sent with the order                       |
| `item_count`        | integer  | Number of items in the order                                   |
| `total_amount_1000` | integer  | Order total multiplied by 1000 (e.g., `150000` is 150.00)      |
| `currency`          | string   | ISO 4217 currency code of the total                            |
| `seller_jid`        | string   | JID of the seller                                              |
| `token`             | string   | Order token needed to fetch the order details                  |
| `status`            | integer  | Inquiry (1), accepted (2) or declined (3)                        |
| `surface`           | integer  | Catalog (1)                                                    |
| `catalog_type`      | string   | Catalog type provided by the sender                            |
| `order_request_message_id` | string | ID of the original order request message                  |

## Integration Guide

### Setting Up Webhook Endpoint

1. **Configure webhook URL(s)**:

   ```bash
   ./whatsapp rest --webhook="https://yourapp.com/webhook"
   ```

2. **Set webhook secret**:

   ```bash
   ./whatsapp rest --webhook-secret="your-secret-key"
   ```

3. **Multiple webhooks**:

   ```bash
   ./whatsapp rest --webhook="https://app1.com/webhook,https://app2.com/webhook"
   ```

### Webhook Endpoint Implementation (Express.js)

```javascript
const express = require('express');
const crypto = require('crypto');
const app = express();

app.use(express.raw({type: 'application/json'}));

app.post('/webhook', (req, res) => {
    const signature = req.headers['x-hub-signature-256'];
    const payload = req.body;
    const secret = 'your-secret-key';

    // Verify signature
    if (!verifyWebhookSignature(payload, signature, secret)) {
        return res.status(401).send('Unauthorized');
    }

    // Parse and process webhook data
    const data = JSON.parse(payload);
    console.log('Received webhook:', data);

    // Handle different event types based on data.event
    switch (data.event) {
        case 'message':
            console.log('New message:', {
                id: data.payload.id,
                from: data.payload.from,
                body: data.payload.body,
                chat_id: data.payload.chat_id
            });
            break;

        case 'message.reaction':
            console.log('Reaction:', {
                reaction: data.payload.reaction,
                reacted_message_id: data.payload.reacted_message_id
            });
            break;

        case 'message.revoked':
            console.log('Message revoked:', data.payload.revoked_message_id);
            break;

        case 'message.edited':
            console.log('Message edited:', {
                original_id: data.payload.original_message_id,
                new_body: data.payload.body
            });
            break;

        case 'message.ack':
            console.log(`Message ${data.payload.receipt_type}:`, {
                chat_id: data.payload.chat_id,
                message_ids: data.payload.ids,
                description: data.payload.receipt_type_description
            });
            break;

        case 'group.participants':
            console.log(`Group ${data.payload.type} event:`, {
                chat_id: data.payload.chat_id,
                affected_users: data.payload.jids
            });
            break;

        case 'newsletter.joined':
            console.log('Joined newsletter:', {
                newsletter_id: data.payload.newsletter_id,
                name: data.payload.name
            });
            break;

        case 'newsletter.left':
            console.log('Left newsletter:', {
                newsletter_id: data.payload.newsletter_id,
                role: data.payload.role
            });
            break;

        case 'newsletter.message':
            console.log('Newsletter message:', {
                newsletter_id: data.payload.newsletter_id,
                messages: data.payload.messages
            });
            break;

        case 'newsletter.mute':
            console.log('Newsletter mute changed:', {
                newsletter_id: data.payload.newsletter_id,
                mute: data.payload.mute
            });
            break;

        case 'call.offer':
            console.log('Incoming call:', {
                call_id: data.payload.call_id,
                from: data.payload.from,
                auto_rejected: data.payload.auto_rejected,
                platform: data.payload.remote_platform
            });
            break;
    }

    res.status(200).send('OK');
});

function verifyWebhookSignature(payload, signature, secret) {
    const expectedSignature = crypto
        .createHmac('sha256', secret)
        .update(payload, 'utf8')
        .digest('hex');

    const receivedSignature = signature.replace('sha256=', '');
    return crypto.timingSafeEqual(
        Buffer.from(expectedSignature, 'hex'),
        Buffer.from(receivedSignature, 'hex')
    );
}

app.listen(3001, () => {
    console.log('Webhook server listening on port 3001');
});
```

### Error Handling

GOWA sends the first request immediately. Starting in v10.4.0, retries after network
errors or non-2xx responses use exponential backoff with equal jitter. Each URL independently picks a random
wait between half the current limit and the full limit. The limit starts at 1 second
and doubles after each failure up to 60 seconds. Set the attempt count to 1 to disable retries.

| Setting | Default | Environment / flag |
|---------|---------|--------------------|
| Attempts per URL, the first included (1-20) | `5` | `WHATSAPP_WEBHOOK_MAX_ATTEMPTS` / `--webhook-max-attempts` |
| HTTP timeout of one attempt (at most 2 minutes) | `10s` | `WHATSAPP_WEBHOOK_TIMEOUT` / `--webhook-timeout` |

The four default retry waits are 0.5–1, 1–2, 2–4 and 4–8 seconds after each failure.
If every attempt times out, delivery can take up to **65 seconds per URL** (five 10-second attempts
plus up to 15 seconds of waiting). Payload preparation has a separate deadline. GOWA delivers to
all URLs in parallel and keeps retries in memory. Pending retries are lost when the process exits.

Ensure your webhook endpoint:

- Responds within the webhook timeout (10 seconds by default)
- Returns HTTP 2xx status for successful processing
- Handles duplicate events gracefully
- Validates signatures for security

## WebSocket Events

Authenticated `/ws` clients can subscribe without a webhook URL. With Basic Auth, select
one device slot with `device_id` and list event names with `events`. Use `events=*` for
all permitted events.

```
/ws?device_id=org_2&events=message,message.ack
```

A [Device API key](../README.md#device-api) with `whatsapp:read` selects its own slot.
If supplied, `device_id` must be that slot's ID or a JID that resolves to it. Use the
`Authorization: Bearer gowa_dev_...` header or, for browsers, offer the following
WebSocket subprotocols over WSS.

```js
const url = "wss://gowa.example.com/ws?events=message,message.ack"
const socket = new WebSocket(url, ["gowa.device", deviceApiKey])
```

GOWA echoes only `gowa.device`. The same authentication options apply to `/call/audio`
and `/call/video`, which also need `whatsapp:send` and their own one-use call tokens.
Never put a Device API key in a URL. The legacy `authorization` query parameter accepts
only Base64-encoded Basic Auth credentials. Exclude `Authorization`, `Sec-WebSocket-Protocol`
and credential-bearing queries from application and proxy logs.

Each event arrives as a text frame:

```json
{
  "code": "WEBHOOK_EVENT",
  "message": "message.ack",
  "result": {
    "event": "message.ack",
    "device_id": "org_2",
    "device_jid": "628123456789@s.whatsapp.net",
    "timestamp": "2026-12-18T09:00:00Z",
    "payload": {}
  }
}
```

`result` contains the webhook body. GOWA omits `payload.raw` on Device API sockets and
requires `whatsapp:session` for QR and passkey notifications, even with `events=*`.
A socket receives only the events of its resolved device and only those it listed.
Names are case-insensitive and unknown names are ignored. Send one
comma-separated `events` parameter. Without `events` the socket keeps receiving only
the existing device codes. Webhook URLs, `WHATSAPP_WEBHOOK_EVENTS`, device `webhook_events` and
`WHATSAPP_WEBHOOK_IGNORE_JIDS` do not filter websocket delivery. Events that occur while the socket is disconnected are
not replayed, and a socket that falls behind is disconnected. Issuing, rotating or revoking a key
disconnects existing sockets for that device. `/app/info` reports `ws_events: true` when the server supports this.

## Configuration

### Environment Variables

```bash
# Single webhook URL
WHATSAPP_WEBHOOK=https://yourapp.com/webhook

# Multiple webhook URLs (comma-separated)
WHATSAPP_WEBHOOK=https://app1.com/webhook,https://app2.com/webhook

# Webhook secret for HMAC verification
WHATSAPP_WEBHOOK_SECRET=your-super-secret-key

# Extra headers for the global URLs, and retry settings
WHATSAPP_WEBHOOK_HEADERS="Authorization: Bearer abc"
WHATSAPP_WEBHOOK_MAX_ATTEMPTS=8
WHATSAPP_WEBHOOK_TIMEOUT=15s
```

### Command Line Flags

```bash
# Single webhook
./whatsapp rest --webhook="https://yourapp.com/webhook"

# Multiple webhooks
./whatsapp rest --webhook="https://app1.com/webhook,https://app2.com/webhook"

# Custom secret
./whatsapp rest --webhook-secret="your-secret-key"
```

## Best Practices

1. **Always verify signatures** to ensure webhook authenticity
2. **Handle duplicates** - the same event might be sent multiple times
3. **Process quickly** - respond within 10 seconds to avoid timeouts
4. **Log errors** for debugging webhook integration issues
5. **Use HTTPS** for webhook URLs to ensure secure transmission
6. **Store media files** locally if you need to process them later
7. **Implement proper error handling** for different event types

## Troubleshooting

### Common Issues

1. **Webhook not receiving events**:
    - Check webhook URL is accessible from the internet
    - Verify webhook configuration
    - Check firewall and network settings

2. **Signature verification fails**:
    - Ensure webhook secret matches configuration
    - Use raw request body for signature calculation
    - Check HMAC implementation

3. **Timeouts**:
    - Optimize webhook processing speed
    - Implement asynchronous processing
    - Return response quickly, process in background

4. **Missing media files**:
    - Check `MEDIA_STORAGE`, temporary disk space and local file permissions.
    - For S3, check the bucket, prefix, endpoint, region and read/write permissions.

### Debug Logging

Enable debug mode to see webhook logs:

```bash
./whatsapp rest --debug=true --webhook="https://yourapp.com/webhook"
```

This will show detailed logs of webhook delivery attempts and errors.
