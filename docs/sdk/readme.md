# Official GOWA SDKs

Use the OpenAPI `info.version` shipped with your GOWA release to select a
compatible SDK. GOWA v10.12.0 uses OpenAPI 10.12.0. The packages ship separately.
For local builds, run the corresponding SDK repository's generator against
the [server contract](../openapi.yaml). The release scripts preserve compatibility
and handle request encoding that the stock generator misses.

| SDK | Install once published for OpenAPI 10.12.0 |
| --- | --- |
| Go | `go get github.com/aldinokemal/gowa-sdk-go/v10@v10.12.0` |
| Node / TypeScript | `npm install @aldinokemal2104/gowa-sdk-node@10.12.0` |
| PHP | `composer require aldinokemal/gowa-sdk-php:10.12.0` |

## Group statuses in v10.12.0

Check `results.group_status` in `GET /app/info` before posting. Older servers
ignore `as_group_status` and send an ordinary group message. If you use a
Device API key, ask the administrator to confirm support on that server.

Use the group JID as `phone`. For text, set `as_group_status` to `true` in
the request body. Use the same field on revoke if the local row may be missing.
In Go, call `SetAsGroupStatus(true)` on either request model and use
`.AsGroupStatus(true)` on the image or video request builder.

In Node.js and PHP, the new flag is argument 22 of `sendImage` and argument 24
of `sendVideo`. Argument 23 of `sendVideo` still selects a video note.
Leave it unset for a status. The official SDKs still accept trailing Axios
options or a PHP content type in their previous positions.

## Interactive replies in v10.11.0

Use `SendAPI.SendInteractiveReply` in Go or `sendInteractiveReply` in Node.js
and PHP to [answer a stored menu](../interactive-messages.md#answer-a-menu).
In Node.js and PHP, pass the body first, then the device ID and idempotency key.
Device API keys need both `whatsapp:read` and `whatsapp:send`.

On HTTP 503 `RECIPIENT_LOOKUP_FAILED`, retry with backoff. GOWA stopped before
dispatch. If a send times out after dispatch, check its outcome before retrying.

For [Chatwoot signatures](../chatwoot.md), omit `sign_msg` or `sign_delimiter` to
keep its device setting. Send `null` to inherit the server default. Set `sign_msg`
to `false` to disable signatures.

## Device access in v10.10.0

Use separate clients for administrator Basic Auth and a device's Bearer token.
Administrators can list permissions with `GET /devices?include_api_key_scopes=true`.
When rotating a [Device API key](../device-api.md), omit the request body to keep
its scopes. To replace them, send the full list. JSON `null` and `{}` are invalid.

In Go, use `device.GetId()` for map keys. The new `ApiKeyScopes` slice makes
`DeviceInfo` values non-comparable.

The Node and PHP SDKs preserve the previous argument order for `openCallVideo`
and `openVoiceCallAudio`. Pass the device ID first and the call ID second.
A device key can supply the slot if you pass `undefined` in Node or `null` in PHP.
For `listDevices` and `sendVideo`, the new optional arguments come before the
trailing Axios options or PHP content type. Existing calls with those options
still work. Stock OpenAPI clients may reorder arguments.

## Group invitations and error codes in v10.9.0

When adding participants, set `send_invite` to true to message an invitation to people WhatsApp refuses to add.
Read each result's `add_request` for the outcome. In Go, set a retry key with `.IdempotencyKey("key")`.

In Node.js and PHP, `addParticipantToGroup` takes the key before the request body.
Published packages also accept the old order. Clients generated directly from OpenAPI need the new one.

| SDK | Up to v10.8.0 | v10.9.0 |
| --- | --- | --- |
| Node.js | `(deviceId, body, options)` | `(deviceId, key, body, options)` |
| PHP | `($deviceId, $body, $contentType)` | `($deviceId, $key, $body, $contentType)` |

`SendLocationRequest` accepts an optional `name` and `address`.

If you check `code` on HTTP 400, replace `BAD_REQUEST`, `INVALID_REQUEST` and `INVALID_GROUP_ID` with `VALIDATION_ERROR`.

## Send limits in v10.8.0

Send and forward requests keep their existing parameters. On HTTP 429, check the response code before retrying.
For `SEND_PACING_LIMITED`, wait at least `results.retry_after` seconds. The `Retry-After` header gives the same delay.
For `WA_REACHOUT_TIMELOCK`, WhatsApp rejected the send with error 463 and supplied no retry time.

## Chat labels and notifications

Existing clients can keep reading chats. REST omits label IDs by default so that Go SDK v10.6.0 can decode the response.
Check the [server flags and permissions](../migrasi-v10.md#chat-labels-and-notifications-in-v1070) before using the new methods.

| Operation | Go service and method | TypeScript and PHP class and method |
| --- | --- | --- |
| List labels | `ChatAPI.ListLabels` | `ChatApi.listLabels` |
| Create a label | `ChatAPI.CreateLabel` | `ChatApi.createLabel` |
| Rename or recolor a label | `ChatAPI.UpdateLabel` | `ChatApi.updateLabel` |
| Delete a label | `ChatAPI.DeleteLabel` | `ChatApi.deleteLabel` |
| Add or remove a label on one chat | `ChatAPI.LabelChat` | `ChatApi.labelChat` |
| Mute or unmute a chat | `ChatAPI.MuteChat` | `ChatApi.muteChat` |

In Go, use `.IncludeLabels(true)` on `ListChats` or `GetChatMessages` to read label IDs.
Filter chats independently with `.LabelId("5")` on `ListChats`.
The new Go `Chat` model contains a slice. Use the device ID and chat JID as a map key
instead of comparing whole chat structs.

| Node.js and PHP method | Label ID filter | Include label IDs | Axios options or PHP content type |
| --- | --- | --- | --- |
| `listChats` | 7th | 8th | 9th |
| `getChatMessages` | — | 10th | 11th |

For clients generated directly from OpenAPI, move trailing request options to argument 9 of
`listChats` or argument 11 of `getChatMessages`. Otherwise the generator treats them as a label
filter or inclusion flag. To skip the filter, pass `undefined` in Node.js or `null` in PHP.
Use `false` for the inclusion flag to keep the original response shape. PHP also supports named arguments.

When renaming a label, omit `color` to keep its current color. Sending `0` selects the first palette color.

## Video calls and Chatwoot inboxes

Upgrade Go clients that poll `GET /call/status`
before enabling video. The v10.5.0 Go client rejects video status fields.

Check `results.video_calls` in `GET /app/info`. For a video call set both
`video` and `browser_audio` to true on start or answer. A separate WebSocket
client handles [audio and video](../voice-calls.md#browser-video-protocol).
For [automatic Chatwoot inbox setup](../chatwoot.md#creating-the-inbox-automatically),
set `auto_create` and omit `inbox_id` in the device configuration.

## Profile photos and channels

OpenAPI 10.6.0 adds these [device-scoped actions](../migrasi-v10.md#profile-photos-and-channels-in-v1060).
Use the channel ID returned by creation to mute or unmute notifications.

| Operation | Go service and method | TypeScript and PHP class and method |
| --- | --- | --- |
| Remove the account photo | `UserAPI.UserRemoveAvatar` | `UserApi.userRemoveAvatar` |
| Create a channel | `NewsletterAPI.CreateNewsletter` | `NewsletterApi.createNewsletter` |
| Mute a channel | `NewsletterAPI.MuteNewsletter` | `NewsletterApi.muteNewsletter` |
| Unmute a channel | `NewsletterAPI.UnmuteNewsletter` | `NewsletterApi.unmuteNewsletter` |

## Account and messaging methods

These methods first appeared in OpenAPI 10.5.0. Check the [server flags](../migrasi-v10.md#account-and-messaging-updates) on the deployment you use.

| Operation | Go service and method | TypeScript and PHP class and method |
| --- | --- | --- |
| Profile About | `UserAPI.UserChangeAbout` | `UserApi.userChangeAbout` |
| Poll vote | `MessageAPI.VoteInPoll` | `MessageApi.voteInPoll` |
| Chat deletion | `ChatAPI.DeleteChat` | `ChatApi.deleteChat` |
| Member add mode | `GroupAPI.SetGroupMemberAddMode` | `GroupApi.setGroupMemberAddMode` |
| Join approval | `GroupAPI.SetGroupJoinApproval` | `GroupApi.setGroupJoinApproval` |
| Styled text status | `SendAPI.SendMessage` | `SendApi.sendMessage` |
| Custom link preview | `SendAPI.SendLink` | `SendApi.sendLink` |
| Business indicator | `DeviceAPI.GetDeviceStatus` | `DeviceApi.getDeviceStatus` |

A poll vote uses the original message ID, a request body and the device selector. In Go, pass a non-nil empty slice to withdraw. Node.js and PHP accept an empty array. Sending a link or a text status still takes the device selector and optional idempotency key before the request body in Node.js and PHP. The poll vote action has no idempotency key parameter.

## Joined groups

OpenAPI 10.4.0 adds the optional `participants` query to
`GET /user/my/groups`. To include members in the same request,
use `.Participants(true)` in Go or pass `true` after `offset` in Node and PHP.
If you pass Axios options or the PHP content type positionally, move that
argument to sixth place and pass `false` in fifth place for summaries only.
Use the separate participant endpoint for display names.

## CSV Blast and storage

OpenAPI 10.3.0 adds eight Blast operations to the send API.
Check `GET /app/info` for `results.blast_sends` and use a client generated from
that contract. The 10.2.0 packages predate Blast.

| SDK | Install for OpenAPI 10.3.0 |
| --- | --- |
| Go | `go get github.com/aldinokemal/gowa-sdk-go/v10@v10.3.1` |
| Node / TypeScript | `npm install @aldinokemal2104/gowa-sdk-node@10.3.0` |
| PHP | `composer require aldinokemal/gowa-sdk-php:10.3.0` |

For Blast images and videos, use [Go SDK v10.3.1](https://github.com/aldinokemal/gowa-sdk-go/tree/v10.3.1)
or later, even after upgrading the server to v10.4.0. Go SDK v10.3.0 sends
these files as `application/octet-stream`. Both GOWA v10.3.0 and v10.4.0
reject that content type for Blast images and videos.

See the [REST examples](https://docs.gowaoss.dev/examples/scheduled-sends#gowa-blast)
and [OpenAPI specification](../openapi.yaml) for the CSV and media fields.

Use the same device for preview and creation. Compare the preview's
`sender_ref` with `GET /devices/{device_id}`. The default device list omits
this field for compatibility with older clients. Include that value and a unique
`Idempotency-Key` when creating the campaign. Reuse the key only for an
unchanged retry. Keep database URIs on the server. Changing chat storage to
[PostgreSQL](../neon.md) requires no SDK configuration.

## Legacy SDKs

The legacy SDKs published for GOWA v9.11.0 contain OpenAPI 9.7.0 and use the
following install commands:

| SDK | Install |
| --- | --- |
| [Go](https://github.com/aldinokemal/gowa-sdk-go) | `go get github.com/aldinokemal/gowa-sdk-go/v9@v9.11.0` |
| [Node / TypeScript](https://github.com/aldinokemal/gowa-sdk-node) | `npm install @aldinokemal2104/gowa-sdk-node@9.11.0` |
| [PHP](https://github.com/aldinokemal/gowa-sdk-php) | `composer require aldinokemal/gowa-sdk-php:9.11.0` |

PHP keeps the `SdkWhatsappWebMultiDevice` namespace. The Go import path includes
the OpenAPI major version. Node and PHP consumers using an older SDK should
review generated method signatures when moving to GOWA 9.

## Automatic releases

After both GOWA binary release jobs succeed for a stable tag, GitHub Actions
sends the tag and its commit SHA to each SDK repository. Each SDK generates from
that exact `docs/openapi.yaml` when the OpenAPI version increases. Each workflow
skips versions already covered by its SDK. Go publishes a module tag, Node
publishes to npm, and PHP publishes a tag for Composer. Configure automatic
Packagist updates in the PHP repository.

Before changing the API, check all three SDK registries for an unused version.
An SDK patch can have a higher version than its contract. For example,
Go SDK v10.3.1 covers OpenAPI 10.3.0.

During the transition, pin new packages explicitly if their OpenAPI version
sorts below the legacy SDK version `9.11.0`. Node puts those releases on
npm's `openapi` dist-tag.

The legacy `9.11.0` packages provide OpenAPI `9.7.0` only. If a GOWA release
uses OpenAPI `9.11.0`, the SDK workflows reject publication because that version
is already occupied. To publish SDKs for that contract, set `info.version` to
a higher unused version, such as `9.11.1` if available, before tagging a new
GOWA release. Install the SDK at that new OpenAPI version once it is published.

Install a GitHub App under `aldinokemal` with repository Contents write access
and limit the installation to `gowa-sdk-go`, `gowa-sdk-node`, and `gowa-sdk-php`.
Set `SDK_RELEASE_APP_CLIENT_ID` as a GOWA Actions variable and
`SDK_RELEASE_APP_PRIVATE_KEY` as a GOWA Actions secret. The dispatch job mints a
short-lived token separately for each SDK repository. Each SDK's README
documents any registry setup. GOWA's binary release can run before the SDK
dispatcher is configured. Its SDK job writes a warning and skips dispatch in
that case.

Run **Release SDKs** in this repository to dispatch a previously published
stable GOWA release. For a validation run that does not publish, run the
individual SDK's release workflow with its publish option unchecked.
