<!-- markdownlint-disable MD041 -->
<!-- markdownlint-disable-next-line MD033 -->
<div align="center">
  <!-- markdownlint-disable-next-line MD033 -->
  <img src="gallery/gowa.svg" alt="GoWA Logo" width="200" height="200">

## Go WhatsApp — Built for Efficient Memory Use

</div>

[![GitHub Sponsors](https://img.shields.io/badge/Sponsor-on%20GitHub-ea4aaa?logo=githubsponsors&logoColor=white)](https://github.com/sponsors/aldinokemal)
[![Greptile: The War on Bugs](https://www.greptile.com/badge.svg)](https://www.greptile.com/?utm_source=oss_badge&utm_medium=readme&utm_campaign=greptile_for_open_source)

## What's new in GOWA v10

- [Voice and video calls (experimental)](https://gowaoss.dev/blogs/gowa-v10/#video) — Make and answer one-to-one calls in the dashboard. Use REST and WebSockets for custom clients.
- [CSV Blast](https://gowaoss.dev/blogs/gowa-v10/#blast) — Send or schedule personalized messages for people who opted in.
- [Scoped MCP access](https://gowaoss.dev/blogs/gowa-v10/#scopes) — Choose which devices and actions each OAuth client can use.

[More in GOWA v10…](https://gowaoss.dev/blogs/gowa-v10) · [Benchmark (GOWA vs WAHA vs Evolution API)](https://gowaoss.dev/blogs/gowa-vs-waha-vs-evolution-api)

## Try GOWA live in GOWA Labs

[![GOWA Labs: try GOWA live in your browser](gallery/gowa-labs.webp)](https://labs.gowaoss.dev)

[GOWA Labs](https://labs.gowaoss.dev) runs a real GOWA server for you, so you can try the setup before installing anything.

1. Open [My apps](https://labs.gowaoss.dev/?view=apps), sign in with GitHub and create your app.
2. Pair your phone with a QR or pairing code.
3. Send real messages from the Playground, then try webhooks, MCP and the GOWA dashboard.

Free apps run for eight hours and are then deleted with their data. You may wait in a queue when Labs is full.

Just looking around? The [Playground](https://labs.gowaoss.dev) simulates API requests with virtual contacts. It needs no sign-in or phone.

**[Open GOWA Labs →](https://labs.gowaoss.dev)**

## Support GOWA

**Does GOWA save you development time or power your business? Help sustain the project through GitHub Sponsors.**

Sponsorship helps make time for:

- Investigating bugs and keeping up with WhatsApp and whatsmeow changes.
- Improving regression tests, documentation, and integration examples.
- Reviewing contributions and preparing releases.

Monthly sponsorship helps make ongoing maintenance more sustainable. Individuals and teams are welcome.

**[Sponsor GOWA on GitHub →](https://github.com/sponsors/aldinokemal)**

Not ready to sponsor? Reproducible bug reports, documentation improvements, and sharing GOWA also help.

### Supported by

Thanks to **Navicat**, **Unipile**, **Swiftproxy**, and **CapyShield** for sponsoring this project!

<table>
  <thead>
    <tr>
      <th width="24%">Sponsor Name</th>
      <th align="left">Description</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td align="center">
        <a href="https://www.navicat.com">
          <img src="gallery/navicat.png" alt="Navicat" width="150">
        </a>
      </td>
      <td><strong>Navicat Premium</strong> lets developers manage MySQL, PostgreSQL, MongoDB and other databases in one application.</td>
    </tr>
    <tr>
      <td align="center">
        <a href="https://www.unipile.com/communication-api/messaging-api/whatsapp-api/?utm_source=partner&utm_medium=referral&utm_campaign=gowa">
          <picture>
            <source media="(prefers-color-scheme: dark)" srcset="gallery/unipile-logo-dark.png">
            <img src="gallery/unipile-logo-light.png" alt="Unipile" width="140">
          </picture>
        </a>
      </td>
      <td>
        <strong>Hosted WhatsApp API and MCP, no server to set up.</strong>
        Connect your users' WhatsApp accounts by QR code, then send and receive messages through one API.
        Unipile runs the sessions and infrastructure for you. LinkedIn, email and calendar also available. GDPR, SOC 2 Type II.
        <a href="https://www.unipile.com/communication-api/messaging-api/whatsapp-api/?utm_source=partner&utm_medium=referral&utm_campaign=gowa"><strong>Try it free for 7 days →</strong></a>
      </td>
    </tr>
    <tr>
      <td align="center">
        <a href="https://www.swiftproxy.net/?ref=aldinokemal">
          <img src="gallery/swiftproxy.png" alt="Sponsored by Swiftproxy" width="240">
        </a>
      </td>
      <td>
        <strong>Swiftproxy</strong> offers premium 90M+ residential proxies across 220+ locations, ideal for reliable web access, automation, and global data collection. Free testing available, plus 10% off with code PROXY90.
        <a href="https://www.swiftproxy.net/?ref=aldinokemal"><strong>Try&nbsp;now&nbsp;→</strong></a>
      </td>
    </tr>
    <tr>
      <td align="center">
        <a href="https://capyshield.com/?ref=gowa">
          <img src="gallery/capyshield.png" alt="CapyShield" width="200">
        </a>
      </td>
      <td>
        <strong>CapyShield</strong> provides security guardrails for your code, dependencies, infrastructure, websites, mobile apps, and AI agents.
        Its checks draw on OWASP, SLSA, OpenSSF, CVE, and OpenVEX.
        <a href="https://capyshield.com/?ref=gowa"><strong>Try it free →</strong></a>
      </td>
    </tr>
  </tbody>
</table>

---

![release version](https://img.shields.io/github/v/release/aldinokemal/go-whatsapp-web-multidevice)
![Build Image](https://github.com/aldinokemal/go-whatsapp-web-multidevice/actions/workflows/build-docker-image.yaml/badge.svg)
![Binary Release](https://github.com/aldinokemal/go-whatsapp-web-multidevice/actions/workflows/release.yml/badge.svg)

## ARM, AMD64, and MCP Support

Download:

- [Release](https://github.com/aldinokemal/go-whatsapp-web-multidevice/releases/latest)
- [Docker Hub](https://hub.docker.com/r/aldinokemal2104/go-whatsapp-web-multidevice/tags)
- [GitHub Container Registry](https://github.com/aldinokemal/go-whatsapp-web-multidevice/pkgs/container/go-whatsapp-web-multidevice)

## Documentation

Read the detailed [GOWA documentation](https://docs.gowaoss.dev/) for setup,
authentication, device management, webhooks, examples, and the API reference.
The documentation tracks `main`. Check the
release notes and `GET /app/info` when using a pinned binary or container tag.

- [Experimental interactive messages](./docs/interactive-messages.md) covers native-flow buttons, location requests, and image carousels. `POST /send/interactive` (and MCP `whatsapp_send` `type: interactive`) is immediate-only; recipient compatibility varies.
- [GOWA Blast guide](https://docs.gowaoss.dev/examples/scheduled-sends#gowa-blast) covers CSV uploads, template previews, one-time scheduling, and recipient outcomes.
- [Webhook payloads](./docs/webhook-payload.md) describes event schemas and signing.
- [Chatwoot](./docs/chatwoot.md), [MCP OAuth](./docs/mcp-oauth.md), [Neon](./docs/neon.md), and [media storage](./docs/media-storage.md) provide integration and operations guides.
- [OpenAPI](./docs/openapi.yaml) defines the machine-readable REST contract, including `/send/interactive`.

## n8n Community Node

For GOWA v10.6.0, use n8n package v4.4.0 and workflow node version 2 to distinguish video offers from voice calls. Start and answer video calls in the dashboard. **Vote in Poll** requires package v4.3.0 or later. The [n8n guide](https://github.com/aldinokemal/n8n-node-gowa#operations) covers the available operations. The server, dashboard and n8n package have separate releases.

For [chat labels and muting in v10.7.0](docs/migrasi-v10.md#chat-labels-and-notifications-in-v1070), use workflow node version 2 with package v4.5.0 or later. On v4.4.0, use an HTTP Request node.

For CSV Blast, use package v4.2.0 or later and workflow node version 2. Check that the server reports `blast_sends: true`. Run **Send → Preview Blast**, verify the sender and confirm consent before **Send → Create Blast**.

- [n8n package](https://www.npmjs.com/package/@aldinokemal2104/n8n-nodes-gowa)
- Go to **Settings → Community Nodes**, enter `@aldinokemal2104/n8n-nodes-gowa`, and select **Install**.

## Features

- Send WhatsApp messages through the HTTP API. See [docs/openapi.yaml](./docs/openapi.yaml) for details.
- **MCP (Model Context Protocol) server support** — Integrate with AI agents and tools using a standardized protocol.
- **[Device API](#device-api)** — Give a client or agent a key for one device and choose which actions it can perform over REST, WebSocket and MCP.
- **Optional MCP OAuth 2.1** — Connect remote MCP clients that cannot supply a Basic Auth header. On the consent
  page you choose the permissions and devices each client may use. See [MCP OAuth](./docs/mcp-oauth.md).
- Mention users in message text and image, video, or file captions:
  - `@phoneNumber`
  - Example: `Hello @628974812XXXX, @628974812XXXX`
- **Ghost mentions (mention all)** — Mention group participants without showing `@phone` in the message text.
  - Pass phone numbers in the `mentions` field to mention users without a visible `@` in the message.
  - Use the special keyword `@everyone` to automatically mention all group participants.
- **Status updates** — Post and delete WhatsApp status updates.
  - Send text, image, video or audio with `phone` set to `status@broadcast`. Text statuses accept `background_color`,
    `text_color` and `font`; text, image and video accept `allow_reshare`.
  - Delete a status with `POST /message/{message_id}/revoke` and `{"phone":"status@broadcast"}`, using the ID returned
    by the send. Recipients follow your WhatsApp status privacy setting.
- Mark incoming audio messages and voice notes as played.
- **Scheduled sends** — Schedule supported send types once or on a daily, weekly, or monthly repeat.
  - Add `scheduled_at` (RFC3339) and `timezone` (IANA) to a send request; `recurrence`, `weekdays`, `day_of_month`,
    `end_at`, and `occurrence_limit` control repeats.
  - Schedules survive restarts and wait for an offline device; list, pause, resume, or cancel them at
    `/send/schedules`.
  - A failed occurrence is retried under the same WhatsApp message id, so a send whose acknowledgment was lost is not
    retried under a fresh identity. Poll retries also reuse the persisted secret. New-protocol occurrences
    interrupted by a restart resume the same way; legacy attempts with unknown outcomes are skipped or failed.
    This does not guarantee exactly-once delivery.
- **GOWA Blast** — Personalize text, image, video, or document messages for consenting private recipients from a CSV. Start now or schedule once through the dashboard or the device-scoped REST API at `/send/blasts`. Check `results.blast_sends` in `GET /app/info` for availability.
  To start a Blast in [gowa-ui v1.17.0](https://github.com/aldinokemal/gowa-ui/releases/tag/v1.17.0) or later, open **Messaging → Blast**, upload a CSV and verify the sending account.
  The CSV, Blast name and template must be UTF-8 without NUL bytes. A full preview validates the CSV locally and shows up to three messages. Check its `results.sender_ref` against `GET /devices/{device_id}` or `GET /devices?include_sender_ref=true`. Pass it back as `sender_ref` when creating a Blast to require the same sending account. Use a new `Idempotency-Key` for each Blast and keep it unchanged for retries. The server stores rendered messages and discards the source CSV. Run one active server per Blast database.
- **Idempotent sends** — Add an `Idempotency-Key` header (1-255 printable ASCII characters) to an immediate REST
  send. GOWA derives the WhatsApp message id from the key and the sending account, so repeating the request with the
  same key returns the first send's `message_id` instead of sending again. GOWA remembers keys in memory for 24 hours and, with chat
  storage on, in the message history after that or after a restart. Reusing a key for a send to a different recipient
  within that memory window returns `409 IDEMPOTENCY_KEY_REUSED`. GOWA checks for a completed send before fetching or
  uploading media. Concurrent requests may both prepare media, but only one sends it. If the history lookup fails,
  GOWA returns an error so you can retry with the same key. Poll retries reuse the original vote encryption secret.
  For scheduled REST sends, the key is scoped to the device slot. Repeating the key for the same recipient
  returns the original `schedule_id` and times while the schedule is retained, even after a restart or cancellation.
  Changing the recipient returns `409 IDEMPOTENCY_KEY_REUSED`. Use a fresh key for each new schedule.
- **Newsletter channels** — Create channels, follow or unfollow them, mute or unmute their notifications, fetch metadata by JID or invite, query the channel directory, and download channel media.
  - Read messages with `/newsletter/messages`, refresh counters with `/newsletter/message-updates`, and manage renewable live counter subscriptions with `/newsletter/live-updates`.
  - Live subscriptions are in memory. Subscribe again after a server restart; counter events arrive as `newsletter.message` webhooks.
- **Server metrics** — Authenticated `GET /app/metrics` reports process, memory, disk, device counts, and storage metadata without a device header as JSON.
  `GET /metrics` serves the Prometheus text format with the same Basic Auth: per-device `gowa_device_connected` and
  `gowa_device_logged_in`, `gowa_messages_sent_total` and `gowa_messages_received_total` by device,
  `gowa_webhook_deliveries_total` by result, `gowa_webhook_attempts_total`, memory, and disk.
- **Contact presence** — `POST /user/presence/subscribe` subscribes to a contact's online/offline updates, delivered through the `presence` webhook event. Sending your own presence remains under `/send/presence`.
- **Avatar errors** — `GET /user/avatar` distinguishes `404 AVATAR_NOT_SET` from `403 AVATAR_HIDDEN`. Use the error code before invalidating a cached image.
- **Send stickers** — Automatically convert images to WebP sticker format.
  - Supports JPG, JPEG, PNG, WebP, and GIF files or URLs. Single-frame GIFs produce static stickers.
  - Animated GIFs require FFmpeg and webpmux. GOWA uses the system packages in `/usr/bin` on Linux and the standard Homebrew bin directory on macOS. For native Windows or custom installations, set `GOWA_STICKER_FFMPEG_PATH` and `GOWA_STICKER_WEBPMUX_PATH` to the absolute paths of the respective executables. On Unix, only the owner may have write access to each resolved executable and its containing directory. GOWA fits each frame on a transparent 512×512 canvas and preserves frame timing. GIF delays shorter than 20 ms use the usual 100 ms playback delay. Input is limited to 300 frames, 40 million cumulative canvas pixels, and the configured image size. The animated WebP limits below apply to the result.
  - Automatically resizes images to 512×512 pixels.
  - Preserves transparency in PNG images.
  - **Animated WebP stickers** are supported but must meet WhatsApp requirements:
    - Exactly **512×512 pixels**.
    - Less than **500 KB**.
    - No more than **10 seconds** long.
    - If an animated sticker does not meet these requirements, resize it before uploading with a tool such as
      [ezgif.com](https://ezgif.com/resize).
- Compress images before sending.
- Compress videos before sending.
- Customize the OS name shown as the linked device name in WhatsApp:
  - `--os=Chrome` or `--os=MyApplication`
- Basic Auth with multiple credentials:
  - `--basic-auth=kemal:secret,toni:password,userName:secretPassword`
  - Short form: `-b=kemal:secret,toni:password,userName:secretPassword`
- Subpath deployment support:
  - `--base-path="/gowa"` allows deployment under a path such as `/gowa`.
- Customizable port and debug mode:
  - `--port 8000`
  - `--debug true`
- Automatic replies to incoming messages:
  - `--autoreply="Don't reply to this message"`
- Automatically mark incoming messages as read:
  - `--auto-mark-read=true`
- Automatically download media from incoming messages:
  - `--auto-download-media=false` disables automatic media downloads (default: `true`).
  - Use `MEDIA_STORAGE=s3` for a private [S3-compatible bucket](./docs/media-storage.md#s3-compatible-storage). Webhook paths and download URLs stay the same.
- Ignore downloading status media:
  - `--ignore-status-media=true` disables downloading status media (default: `false`).
- Automatically reject incoming calls:
  - `--auto-reject-call=true` or `WHATSAPP_AUTO_REJECT_CALL=true` (see
    [Webhook Payload](./docs/webhook-payload.md#call-events) for call events).
- [Experimental 1:1 voice calls](./docs/voice-calls.md) in v10.2.0 reuse the paired device.
  Set `WHATSAPP_VOIP_ENABLED=true` or `--voip-enabled=true` for browser audio,
  REST call controls, WAV/MP3 playback and recording with consent. The optional
  voice engine is a free, signed binary plugin included in official Docker images.
  GOWA runs it as a child process. No separate service or new login is needed.
  See [offline installation](./docs/voice-calls.md#install-the-voice-plugin).
- [Experimental 1:1 browser video](./docs/voice-calls.md#browser-video-protocol)
  in v10.6.0 requires the signed v0.2.0 worker, gowa-ui v1.19.0 or later and
  H.264 WebCodecs support. Check `results.video_calls` in `GET /app/info`.
  The v0.1.0 worker still supports voice calls.
- Configurable presence on connect:
  - `--presence-on-connect=unavailable` or `WHATSAPP_PRESENCE_ON_CONNECT=unavailable`
  - `available` — Mark the account as online (suppresses phone notifications).
  - `unavailable` — Register the push name without going online (default; preserves phone notifications).
  - `none` — Skip presence entirely (the push name is not registered, so contacts may see `-` as the name).
- Full message history on pairing:
  - `--full-history-sync=true` or `WHATSAPP_FULL_HISTORY_SYNC=true` asks the phone for the full history when a device
    pairs (new pairings only). `--full-history-days` / `WHATSAPP_FULL_HISTORY_DAYS` and `WHATSAPP_FULL_HISTORY_SIZE_MB`
    bound the request.
- Daily presence pulse:
  - `--presence-pulse-enabled=true` or `WHATSAPP_PRESENCE_PULSE_ENABLED=true` (default: `true`).
  - `--presence-pulse-interval=24h` controls how often each connected device is pulsed.
  - `--presence-pulse-duration=5m` controls how long the account stays `available` before returning to `unavailable`.
- Opt-in send pacing, to ramp a new number up instead of running into a WhatsApp restriction:
  - `--send-pacing-enabled=true` with `--send-pacing-daily-limits="20,40,80,160"` caps the sends of each paired
    account per UTC day. Day 1 starts when the number pairs with the slot. The next entry takes effect at
    midnight UTC, and the last entry repeats. `--send-pacing-new-chat-limits="5,10,20"` separately caps the direct
    conversations an account starts per day. Replies never count. GOWA ships no default limits.
  - A send over a limit is not sent. REST answers `429` with code `SEND_PACING_LIMITED`, a `Retry-After` header and
    `results.retry_after` in seconds. MCP returns the same code and `retry_after`. This is separate from
    `WA_REACHOUT_TIMELOCK`, which is WhatsApp's own refusal (error 463).
  - Scheduled sends and Blast wait for the retry time instead of failing. That time is stored with the schedule
    and the Blast account, so it survives a restart: raising the limits or turning pacing off does not release a
    send that is already waiting. After 5 sends in a row that WhatsApp refuses, the account pauses for 15 minutes.
  - The daily count includes outgoing messages from the linked phone. GOWA remembers counted message IDs
    until midnight UTC. **After a restart, only messages still in storage count.** Deleted messages and
    acknowledged messages that could not be saved no longer use the allowance after a restart.
    Pairing a different number in the same slot restarts both schedules at day 1. Reconnecting or pairing the
    same number again preserves its age. Neither action clears messages already counted for that account.
    The auto-reply uses the same allowance and is skipped once it is used up.
    Reactions, edits, revokes and poll votes are not paced.
  - If another send temporarily holds the last place, retry in one second or at midnight UTC if sooner.
    A failed pacing lookup leaves a scheduled send pending for 30 seconds without using an attempt.
- Webhooks for received messages and other events:
  - `--webhook="http://yourwebhook.site/handler"`
  - Short form: `-w="http://yourwebhook.site/handler"`
  - See [Webhook Payload Documentation](./docs/webhook-payload.md) for details.
- **Per-device webhooks** — Each device can have its own webhook URLs, headers, and event filters.
  - Set via API: `PATCH /devices/:device_id/webhook` with `{"webhook_url": "https://device-webhook.site/handler"}`.
    `webhook_url` takes one URL or a comma-separated list. `webhook_headers` (an object such as
    `{"Authorization": "Bearer abc"}`) is sent to the device's URLs only.
    Responses expose `webhook_secret_set` and `webhook_headers_set` without revealing the values.
    `PATCH` preserves omitted fields. Changing the URL list clears both credentials unless supplied again.
    To clear one explicitly, send `"webhook_secret": ""` or `"webhook_headers": {}`.
  - Get via API: `GET /devices/:device_id/webhook`.
  - When a device has a custom webhook, events for that device are sent to the device-specific URL.
  - When no device webhook is set, events fall back to the global webhook (`--webhook`).
  - Set `webhook_url` to an empty string with `PATCH` to clear it and use the global webhook.
  - Set `WHATSAPP_WEBHOOK_DEVICE_MERGE_GLOBAL=true` (or `--webhook-device-merge-global=true`) to make a
    device webhook an addition instead of a replacement: the global `--webhook` URLs still receive the
    device's events (signed with the global secret, filtered by `WHATSAPP_WEBHOOK_EVENTS`) while the
    device URL keeps its own secret and event filter.
- **Webhook delivery** — Each URL is delivered in parallel and retried with [exponential backoff and equal jitter](docs/webhook-payload.md#error-handling)
  (`WHATSAPP_WEBHOOK_MAX_ATTEMPTS`, `WHATSAPP_WEBHOOK_TIMEOUT`). Requests carry
  `X-Webhook-Request-Id` (stable across retries), `X-Webhook-Attempt`, and a timestamped
  `X-Webhook-Signature-256` next to `X-Hub-Signature-256`. `WHATSAPP_WEBHOOK_HEADERS` adds headers to the global URLs.
  See [Webhook Payload Documentation](./docs/webhook-payload.md#delivery-headers).
- **Per-device proxy** — `PUT /devices/:device_id/proxy` with `{"proxy_url": "socks5://user:pass@host:1080"}` routes one
  device's WhatsApp connection and media through its own proxy (`socks5`, `http`, or `https`); an empty `proxy_url`
  returns it to `WHATSAPP_PROXY`. A connected device reconnects to apply the change. `POST /devices` also accepts
  `proxy_url`. `POST /devices/:device_id/proxy/check` tests whether WhatsApp Web is reachable through the device's proxy,
  or through a `proxy_url` in the body, and reports the latency. Responses mask proxy credentials.
- **Outgoing messages in webhooks** — Messages sent from the phone already arrive as `message` events with
  `is_from_me: true`. To also receive messages sent through GOWA's send endpoints, set
  `--webhook-include-outgoing=true` or `WHATSAPP_WEBHOOK_INCLUDE_OUTGOING=true` (default `false`). They carry
  `"source": "api"`. Skip `is_from_me: true` in bots that reply to every message.
- **Raw message in webhooks** — Set `--webhook-include-raw=true` or `WHATSAPP_WEBHOOK_INCLUDE_RAW=true` (default `false`)
  to add whatsmeow's message info and protojson message as `payload.raw` to message events. This setting applies to all
  devices. Only enable it if you trust receiving webhooks and Basic Auth WebSocket
  subscribers with media keys, URLs and message secrets. Device API sockets omit `payload.raw`.
  See [Raw Message](./docs/webhook-payload.md#raw-message).
- **Webhook events over WebSocket** — Connect to `/ws?device_id=<id>&events=message,message.ack` (or `events=*`) to
  receive that device's webhook events without a webhook URL. See [WebSocket Events](./docs/webhook-payload.md#websocket-events).
- **Webhook signatures** — Webhook requests include an HMAC-SHA-256 signature in the `X-Hub-Signature-256`
  header. Set a private key with `--webhook-secret` or `WHATSAPP_WEBHOOK_SECRET`. The old published
  default `secret` is not used. If no secret is configured, the process generates a random key and
  logs a warning; that key changes on restart, so receivers should not rely on it.

  Generate a stable key once, for example with `openssl rand -hex 32`, and set it with:
  - `--webhook-secret="<generated key>"`
- **Webhook payload documentation** — For detailed schemas, security implementation, and integration examples,
  see [Webhook Payload Documentation](./docs/webhook-payload.md).
- **Webhook event filtering** — Filter which events are forwarded to your webhook with:
  - `--webhook-events="message,message.ack"` (a comma-separated list), or
  - `WHATSAPP_WEBHOOK_EVENTS=message,message.ack`.

  **Available Webhook Events:**

  | Event                | Description                                   |
  |----------------------|-----------------------------------------------|
  | `message`            | Text, media, contact, location messages       |
  | `message.reaction`   | Emoji reactions to messages                   |
  | `message.revoked`    | Deleted/revoked messages                      |
  | `message.edited`     | Edited messages                               |
  | `message.ack`        | Delivery and read receipts                    |
  | `message.deleted`    | Messages deleted for the user                 |
  | `presence`           | Contact online/offline changes after presence subscription |
  | `chat_presence`      | Typing and recording indicators from contacts |
  | `group.participants` | Group member join/leave/promote/demote events |
  | `group.info`         | Group settings changed (name, description, photo, permissions, disappearing timer, join approval, invite link) |
  | `group.joined`       | You were added to a group                     |
  | `label.edit`         | WhatsApp label metadata changed               |
  | `label.association`  | Label applied to or removed from a chat       |
  | `newsletter.joined`  | You subscribed to a newsletter/channel        |
  | `newsletter.left`    | You unsubscribed from a newsletter            |
  | `newsletter.message` | Live counter updates from an active `/newsletter/live-updates` subscription |
  | `newsletter.mute`    | Newsletter mute setting changed               |
  | `call.offer`         | Incoming call received                        |
  | `call.accept`        | A call was answered                           |
  | `call.reject`        | A call was declined                           |
  | `call.terminate`     | A call ended, including unanswered calls      |
  | `device.logged_out`  | The device was logged out, with the reason    |
  | `device.temporary_ban` | WhatsApp temporarily banned the account     |
  | `device.reachout_timelock` | WhatsApp restricted starting new chats  |
  | `device.paired`      | A QR code or pairing code was accepted        |
  | `device.connected`   | The device connected                          |
  | `device.disconnected` | The connection closed, with the reason       |
  | `device.qr`          | A new login QR code, or the end of the QR login; sent only when listed |

  If this setting is empty, all events except `device.qr` are forwarded.
- **Webhook JID filtering**

  You can skip events for specific chats or senders (for example, mute all groups) before they are forwarded:
  - `--webhook-ignore-jids="@g.us,628123456789@s.whatsapp.net"` (a comma-separated list), or
  - `WHATSAPP_WEBHOOK_IGNORE_JIDS=@g.us`.
  - Supports the `@g.us` / `@s.whatsapp.net` / `@lid` wildcards (match a whole address space) and exact JIDs.
  - This filters by conversation or sender and is independent of `--webhook-events`, which filters by event type.
    The Chatwoot integration has a separate `CHATWOOT_IGNORE_JIDS` setting.
- **Webhook TLS configuration**

  If you encounter TLS certificate verification errors when using webhooks (e.g., with Cloudflare tunnels or self-signed
  certificates):

  ```text
  tls: failed to verify certificate: x509: certificate signed by unknown authority
  ```

  You can disable TLS certificate verification with:
  - `--webhook-insecure-skip-verify=true`, or
  - `WHATSAPP_WEBHOOK_INSECURE_SKIP_VERIFY=true`.

  **Security Warning**: This option disables TLS certificate verification and should only be used in:
  - Development or testing environments.
  - Internal networks with self-signed certificates.

  A Cloudflare tunnel does not make an unverified outbound TLS connection safe.
  **For production environments**, use a valid TLS certificate (for example, from Let's Encrypt) instead of
  disabling verification.

## Configuration

GOWA uses SQLite by default. For a new installation with `--chat-storage-uri` support, set `DB_URI` to a direct
`postgres://` or `postgresql://` connection to store sessions, keys, the device registry,
chat history, Chatwoot mappings, schedules and Blast in one PostgreSQL database.
MCP OAuth also uses this database when enabled. Leave `DB_KEYS_URI`, `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI` blank for this layout.
Run one GOWA server per database. Keep `storages/` and `statics/` mounted for media and
queued attachments. See the [Neon setup guide](./docs/neon.md).

**Upgrading in place?** Keep your volumes. SQLite installations need no change.
With PostgreSQL sessions, GOWA keeps each existing `storages/chatstorage.db` and
`storages/oauth.db` independently and uses PostgreSQL for each missing store.
Explicit `CHAT_STORAGE_URI` and `MCP_OAUTH_DB_URI` settings take precedence.
Changing a URI does not copy existing data. [Back up the databases and volumes together](./docs/neon.md#existing-installations)
before switching stores.

Explicit flags take precedence over environment variables. The `.env` file fills
variables missing from the process environment. Include units in durations,
for example `APP_UI_UPDATE_INTERVAL=1h` and `CHATWOOT_WEBHOOK_SIGNATURE_TOLERANCE=5m`.
Unitless intervals prevent startup.

### Environment Variables

To use environment variables:

1. From the repository root, copy the example file: `cp src/.env.example src/.env`.
2. Update the values in `src/.env` as needed.
3. Alternatively, set the same variables in the process environment.

#### Available Environment Variables

| Variable                                | Description                                                   | Default                                      | Example                                       |
|-----------------------------------------|---------------------------------------------------------------|----------------------------------------------|-----------------------------------------------|
| `APP_PORT`                              | Application port                                              | `3000`                                       | `APP_PORT=8080`                               |
| `APP_HOST`                              | Host address to bind the server                               | `0.0.0.0`                                    | `APP_HOST=127.0.0.1`                          |
| `APP_DEBUG`                             | Enable debug logging (request paths and protocol traces can include phone numbers and device IDs) | `false`                                      | `APP_DEBUG=true`                              |
| `APP_OS`                                | Full name for newly linked devices (`--os` overrides env)      | `GOWA <version>` when empty                  | `APP_OS=MyApp`                                |
| `APP_TIMEZONE`                          | IANA timezone for chat, message and newsletter timestamps in REST and MCP responses, as RFC3339 with that offset. `TZ` is not used; storage, webhooks and other responses stay in UTC. Flag: `--timezone` | `UTC`                                        | `APP_TIMEZONE=Europe/Paris`                   |
| `APP_BASIC_AUTH`                        | Global admin accounts. Required on a non-loopback bind by default, and always required with Device API keys. Each entry needs a username and password. | - | `APP_BASIC_AUTH=user1:pass1,user2:pass2` |
| `APP_STATICS_REQUIRE_AUTH`              | Require authentication for `/statics` (`--statics-require-auth`). Set to `true` before issuing a [Device API](#device-api) key. While any key is active, fetch the signed URL returned by REST with the same credentials. | `false` | `APP_STATICS_REQUIRE_AUTH=true` |
| `APP_ALLOW_UNAUTHENTICATED`             | Expose the API with no Basic Auth on a non-loopback bind (insecure; for reverse proxies) | `false`                       | `APP_ALLOW_UNAUTHENTICATED=true`              |
| `APP_TRUSTED_ORIGINS`                   | Extra browser origins for state-changing requests (request host and specific CORS origins are included). A reverse proxy that rewrites `Host` needs `proxy_set_header Host $host`, or `APP_TRUSTED_PROXIES` with `X-Forwarded-Host`, or the public origin listed here. App and extension origins such as `capacitor://localhost` are matched as written. `null` is never trusted: gowa-ui opened from a `file://` URL cannot make changes or open `/ws`, so serve it from gowa (the default) or from an http(s) origin listed here | -          | `APP_TRUSTED_ORIGINS=https://ui.example.com`  |
| `APP_BASE_PATH`                         | Base path for subpath deployment                              | -                                            | `APP_BASE_PATH=/gowa`                         |
| `APP_TRUSTED_PROXIES`                   | Trusted proxy IP ranges for reverse proxy                     | -                                            | `APP_TRUSTED_PROXIES=10.0.0.5/32`               |
| `APP_CORS_ALLOWED_ORIGINS`              | Allowed CORS origins (any origin when empty). A wildcard (`*`, the default) does not authorize state-changing requests or `/ws`; a dashboard on a separate origin must be listed in `APP_TRUSTED_ORIGINS` or here as a specific origin | -                                            | `APP_CORS_ALLOWED_ORIGINS=https://ui.example.com` |
| `APP_UI_ENABLED`                        | Serve the downloaded gowa-ui dashboard                        | `true`                                       | `APP_UI_ENABLED=false`                        |
| `APP_UI_AUTO_UPDATE`                    | Download and periodically refresh the latest dashboard        | `true`                                       | `APP_UI_AUTO_UPDATE=false`                    |
| `APP_UI_REPO`                           | GitHub repository containing gowa-ui releases                 | `aldinokemal/gowa-ui`                        | `APP_UI_REPO=my-org/gowa-ui`                  |
| `APP_UI_ASSET_NAME`                     | Dashboard release asset filename                              | `gowa-ui.html`                               | `APP_UI_ASSET_NAME=gowa-ui.html`              |
| `APP_UI_UPDATE_INTERVAL`                | Interval between dashboard update checks                      | `3h`                                         | `APP_UI_UPDATE_INTERVAL=6h`                   |
| `APP_UI_GITHUB_TOKEN`                   | Optional GitHub token for a higher API rate limit             | -                                            | `APP_UI_GITHUB_TOKEN=github_pat_xxx`          |
| `APP_UI_ASSET_SHA256`                   | Optional SHA-256 pin for the dashboard asset                  | -                                            | `APP_UI_ASSET_SHA256=<hex-digest>`            |
| `MCP_ENABLED`                           | Serve the streamable HTTP MCP endpoint at `/mcp`              | `true`                                       | `MCP_ENABLED=false`                           |
| `MCP_OAUTH_ENABLED`                     | Enable OAuth 2.1 authentication for MCP                       | `false`                                      | `MCP_OAUTH_ENABLED=true`                      |
| `MCP_OAUTH_ISSUER_URL`                  | Public HTTPS OAuth issuer URL                                 | -                                            | `MCP_OAUTH_ISSUER_URL=https://gowa.example.com` |
| `MCP_OAUTH_RESOURCE_URL`                | Optional canonical public MCP URL                             | Derived from issuer and base path            | `MCP_OAUTH_RESOURCE_URL=https://gowa.example.com/mcp` |
| `MCP_OAUTH_DB_URI`                      | Optional SQLite or PostgreSQL URI for OAuth clients, consents, codes and token hashes | PostgreSQL `DB_URI` or `file:storages/oauth.db` | `MCP_OAUTH_DB_URI=file:storages/oauth.db` |
| `DB_URI`                                | WhatsApp session store. A PostgreSQL URI supplies the default for new chat and OAuth stores. Without an effective TLS setting, remote hosts use `sslmode=verify-full` and loopback addresses and Unix sockets use `disable`. | `file:storages/whatsapp.db` | `DB_URI=postgres://user:pass@host/db?sslmode=verify-full` |
| `DB_KEYS_URI`                           | Optional database URI for encryption/session key cache. Leave blank to use `DB_URI`; avoid in-memory storage in production because restarts can lose WhatsApp session state. A Postgres URI gets the same `sslmode` default as `DB_URI`. | - | `DB_KEYS_URI=file:storages/whatsapp-keys.db?_foreign_keys=on` |
| `CHAT_STORAGE_URI`                      | Optional SQLite or PostgreSQL URI for the registry, chat and message history, Chatwoot mappings, schedules and Blast. CLI flag `--chat-storage-uri`. | PostgreSQL `DB_URI` or `file:storages/chatstorage.db` | `CHAT_STORAGE_URI=file:storages/chatstorage.db` |
| `CHAT_STORAGE_MAX_OPEN_CONNS`           | Maximum open connections in the chat storage pool             | `5`                                          | `CHAT_STORAGE_MAX_OPEN_CONNS=10`              |
| `MEDIA_STORAGE` | Backend for downloaded media under `/statics/media` (`--media-storage`). See [setup and retention](./docs/media-storage.md). | `local` | `MEDIA_STORAGE=s3` |
| `S3_BUCKET` | Existing private bucket for S3 media | Required in S3 mode | `S3_BUCKET=whatsapp-media` |
| `S3_REGION` | Signing region | `us-east-1` | `S3_REGION=eu-west-1` |
| `S3_ENDPOINT` | Service URL without the bucket. Leave blank for AWS S3. | Empty | `S3_ENDPOINT=http://minio:9000` |
| `S3_FORCE_PATH_STYLE` | Put the bucket name in the URL path for services such as MinIO | `false` | `S3_FORCE_PATH_STYLE=true` |
| `S3_PREFIX` | Deployment prefix. Reserve `<prefix>/media/` for GOWA. | `gowa` | `S3_PREFIX=production/gowa` |
| `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` | Credentials with read and write access to the media prefix | Required in S3 mode | Supply as secrets |
| `S3_SESSION_TOKEN` | Session token for temporary credentials | Empty | Supply as a secret |
| `WHATSAPP_AUTO_REPLY`                   | Auto-reply message                                            | -                                            | `WHATSAPP_AUTO_REPLY="Auto reply message"`    |
| `WHATSAPP_AUTO_MARK_READ`               | Auto-mark incoming messages as read (statuses are skipped)    | `false`                                      | `WHATSAPP_AUTO_MARK_READ=true`                |
| `WHATSAPP_AUTO_DOWNLOAD_MEDIA`          | Auto-download media from incoming messages                    | `true`                                       | `WHATSAPP_AUTO_DOWNLOAD_MEDIA=false`          |
| `WHATSAPP_IGNORE_STATUS_MEDIA`          | Ignore downloading status media (status@broadcast)            | `false`                                      | `WHATSAPP_IGNORE_STATUS_MEDIA=true`           |
| `WHATSAPP_AUTO_REJECT_CALL`             | Auto-reject incoming WhatsApp calls                           | `false`                                      | `WHATSAPP_AUTO_REJECT_CALL=true`              |
| `WHATSAPP_VOIP_ENABLED`                 | Enable the optional signed voice plugin                       | `false`                                      | `WHATSAPP_VOIP_ENABLED=true`                  |
| `WHATSAPP_VOIP_PLUGIN_PATH`             | Signed local executable for offline use                       | Empty                                        | `WHATSAPP_VOIP_PLUGIN_PATH=/opt/voice/worker` |
| `WHATSAPP_WEBHOOK`                      | Webhook URL(s) for events (comma-separated)                   | -                                            | `WHATSAPP_WEBHOOK=https://webhook.site/xxx`   |
| `WHATSAPP_WEBHOOK_SECRET`               | Webhook HMAC secret; generate one with `openssl rand -hex 32`. Empty or a published value (`secret`, `super-secret-key`, `your-private-key`) is replaced by a random per-process key | -            | `WHATSAPP_WEBHOOK_SECRET=<generated key>`    |
| `WHATSAPP_WEBHOOK_INSECURE_SKIP_VERIFY` | Skip TLS verification for webhooks (insecure)                 | `false`                                      | `WHATSAPP_WEBHOOK_INSECURE_SKIP_VERIFY=true`  |
| `WHATSAPP_WEBHOOK_EVENTS`               | Whitelist of events to forward (comma-separated, empty = all except `device.qr`) | -                                            | `WHATSAPP_WEBHOOK_EVENTS=message,message.ack` |
| `WHATSAPP_WEBHOOK_IGNORE_JIDS`          | JIDs/wildcards to skip when forwarding (comma-separated)      | -                                            | `WHATSAPP_WEBHOOK_IGNORE_JIDS=@g.us`          |
| `WHATSAPP_WEBHOOK_ALL_DEVICE_RECEIPTS`  | Forward all linked-device receipts; consumers must handle duplicates and out-of-order updates   | `false`                                      | `WHATSAPP_WEBHOOK_ALL_DEVICE_RECEIPTS=true`   |
| `WHATSAPP_WEBHOOK_INCLUDE_OUTGOING`     | Also send messages sent through the API as `message` events (`is_from_me: true`, `source: "api"`) | `false` | `WHATSAPP_WEBHOOK_INCLUDE_OUTGOING=true` |
| `WHATSAPP_WEBHOOK_INCLUDE_RAW`          | Add whatsmeow's message info and protojson message as `payload.raw` to message events across all devices (may include media keys, URLs and message secrets) | `false` | `WHATSAPP_WEBHOOK_INCLUDE_RAW=true` |
| `WHATSAPP_WEBHOOK_DEVICE_MERGE_GLOBAL`  | Per-device webhook adds to the global URLs instead of replacing them | `false`                               | `WHATSAPP_WEBHOOK_DEVICE_MERGE_GLOBAL=true`   |
| `WHATSAPP_WEBHOOK_HEADERS`              | Extra headers for the global webhook URLs (`Name: value`, comma-separated) | -                                       | `WHATSAPP_WEBHOOK_HEADERS="Authorization: Bearer abc"` |
| `WHATSAPP_WEBHOOK_MAX_ATTEMPTS`         | Delivery attempts per webhook URL, the first included (1-20)  | `5`                                          | `WHATSAPP_WEBHOOK_MAX_ATTEMPTS=8`             |
| `WHATSAPP_WEBHOOK_TIMEOUT`              | HTTP timeout of one webhook attempt (at most 2m)              | `10s`                                        | `WHATSAPP_WEBHOOK_TIMEOUT=15s`                |
| `WHATSAPP_PRESENCE_ON_CONNECT`          | Presence on connect: `available`, `unavailable`, or `none`    | `unavailable`                                | `WHATSAPP_PRESENCE_ON_CONNECT=unavailable`    |
| `WHATSAPP_FULL_HISTORY_SYNC`            | Pair as Desktop and ask the phone for the FULL history (new pairings only) | `false`                                      | `WHATSAPP_FULL_HISTORY_SYNC=true`             |
| `WHATSAPP_FULL_HISTORY_DAYS`            | Days of history requested when full history sync is on        | `3650`                                       | `WHATSAPP_FULL_HISTORY_DAYS=365`              |
| `WHATSAPP_FULL_HISTORY_SIZE_MB`         | Size limit (MB) requested when full history sync is on        | `10240`                                      | `WHATSAPP_FULL_HISTORY_SIZE_MB=2048`          |
| `WHATSAPP_PROXY`                        | Outbound proxy for the WhatsApp WebSocket (SOCKS5/HTTP/HTTPS); a device's own proxy wins | -                    | `WHATSAPP_PROXY=socks5://user:pass@host:1080` |
| `WHATSAPP_PRESENCE_PULSE_ENABLED`       | Enable daily available/unavailable presence pulse             | `true`                                       | `WHATSAPP_PRESENCE_PULSE_ENABLED=false`       |
| `WHATSAPP_PRESENCE_PULSE_INTERVAL`      | Interval between presence pulses                              | `24h`                                        | `WHATSAPP_PRESENCE_PULSE_INTERVAL=24h`        |
| `WHATSAPP_PRESENCE_PULSE_DURATION`      | Duration to stay available during each pulse                  | `5m`                                         | `WHATSAPP_PRESENCE_PULSE_DURATION=5m`         |
| `WHATSAPP_SEND_PACING_ENABLED`          | Limit daily sends and new conversations per paired account    | `false`                                      | `WHATSAPP_SEND_PACING_ENABLED=true`           |
| `WHATSAPP_SEND_PACING_DAILY_LIMITS`     | Sends per UTC day by pairing age, last entry repeats (required when pacing is enabled) | -                    | `WHATSAPP_SEND_PACING_DAILY_LIMITS=20,40,80,160` |
| `WHATSAPP_SEND_PACING_NEW_CHAT_LIMITS`  | New direct conversations per UTC day, same format (`0` = no cap) | `0`                                       | `WHATSAPP_SEND_PACING_NEW_CHAT_LIMITS=5,10,20` |
| `CHATWOOT_ENABLED`                      | Enable Chatwoot integration                                   | `false`                                      | `CHATWOOT_ENABLED=true`                       |
| `CHATWOOT_URL`                          | Chatwoot instance URL                                         | -                                            | `CHATWOOT_URL=https://app.chatwoot.com`       |
| `CHATWOOT_API_TOKEN`                    | Chatwoot API access token                                     | -                                            | `CHATWOOT_API_TOKEN=your-api-token`           |
| `CHATWOOT_ACCOUNT_ID`                   | Chatwoot account ID                                           | -                                            | `CHATWOOT_ACCOUNT_ID=12345`                   |
| `CHATWOOT_INBOX_ID`                     | Chatwoot inbox ID                                             | -                                            | `CHATWOOT_INBOX_ID=67890`                     |
| `CHATWOOT_DEVICE_ID`                    | WhatsApp device ID for Chatwoot (single-device/env fallback)  | -                                            | `CHATWOOT_DEVICE_ID=628xxx@s.whatsapp.net`    |
| `CHATWOOT_ALLOWED_HOSTS`                | Allowlist of Chatwoot hosts for per-device configs (SSRF guard) | -                                          | `CHATWOOT_ALLOWED_HOSTS=app.chatwoot.com,chat.example.com` |
| `CHATWOOT_IMPORT_MESSAGES`              | Enable message history sync to Chatwoot                       | `false`                                      | `CHATWOOT_IMPORT_MESSAGES=true`               |
| `CHATWOOT_DAYS_LIMIT_IMPORT_MESSAGES`   | Days of history to import                                     | `3`                                          | `CHATWOOT_DAYS_LIMIT_IMPORT_MESSAGES=7`       |
| `CHATWOOT_IMPORT_DB_URI`                | Direct Chatwoot PostgreSQL URI for history sync               | -                                            | `CHATWOOT_IMPORT_DB_URI=postgresql://user:pass@host:5432/chatwoot_production?sslmode=disable` |
| `CHATWOOT_IMPORT_PLACEHOLDER_MEDIA_MESSAGE` | Insert text placeholders for media rows during direct DB import | `true`                                    | `CHATWOOT_IMPORT_PLACEHOLDER_MEDIA_MESSAGE=true` |
| `CHATWOOT_IMPORT_MEDIA_WITH_REST`       | Upload direct-DB import media rows through Chatwoot REST       | `false`                                      | `CHATWOOT_IMPORT_MEDIA_WITH_REST=true`        |
| `CHATWOOT_AUTO_CREATE`                  | Auto-create or reuse the Chatwoot API inbox at startup        | `false`                                      | `CHATWOOT_AUTO_CREATE=true`                   |
| `CHATWOOT_INBOX_NAME`                   | Inbox name used when auto-create is enabled                   | `WhatsApp`                                   | `CHATWOOT_INBOX_NAME=WhatsApp Support`        |
| `CHATWOOT_WEBHOOK_URL`                  | Public GOWA Chatwoot reply webhook URL                        | -                                            | `CHATWOOT_WEBHOOK_URL=https://api.example.com/chatwoot/webhook` |
| `CHATWOOT_WEBHOOK_SECRET`               | Secret for incoming Chatwoot webhooks (verifies Chatwoot's signature). Empty rejects calls | -               | `CHATWOOT_WEBHOOK_SECRET=channel-webhook-secret` |
| `CHATWOOT_WEBHOOK_ALLOW_UNSIGNED`       | Accept Chatwoot webhooks when no secret is configured (insecure) | `false`                                  | `CHATWOOT_WEBHOOK_ALLOW_UNSIGNED=true`        |
| `CHATWOOT_WEBHOOK_SIGNATURE_TOLERANCE`  | Maximum age of a signed Chatwoot webhook's timestamp           | `5m`                                         | `CHATWOOT_WEBHOOK_SIGNATURE_TOLERANCE=2m`     |
| `CHATWOOT_REOPEN_CONVERSATION`          | Reopen resolved Chatwoot conversations for returning contacts  | `true`                                       | `CHATWOOT_REOPEN_CONVERSATION=false`          |
| `CHATWOOT_CONVERSATION_PENDING`         | Create new Chatwoot conversations as pending                  | `false`                                      | `CHATWOOT_CONVERSATION_PENDING=true`          |
| `CHATWOOT_IGNORE_JIDS`                  | JIDs or wildcards to exclude from Chatwoot forwarding          | -                                            | `CHATWOOT_IGNORE_JIDS=@g.us,628123@s.whatsapp.net` |
| `CHATWOOT_SIGN_MSG`                     | Prefix Chatwoot agent replies with the agent name             | `false`                                      | `CHATWOOT_SIGN_MSG=true`                      |
| `CHATWOOT_SIGN_DELIMITER`               | Delimiter between Chatwoot agent signature and message body   | `\n\n`                                       | `CHATWOOT_SIGN_DELIMITER=" - "`               |
| `CHATWOOT_FORWARD_REST_SENDS`           | Mirror immediate REST text and file sends to the sending device’s Chatwoot inbox | `false`                     | `CHATWOOT_FORWARD_REST_SENDS=true`            |
| `CHATWOOT_FORWARD_EDITS`                | Mirror WhatsApp edits into Chatwoot threaded notes            | `true`                                       | `CHATWOOT_FORWARD_EDITS=false`                |
| `CHATWOOT_FORWARD_DELETES`              | Mirror WhatsApp delete-for-everyone events into Chatwoot notes | `true`                                      | `CHATWOOT_FORWARD_DELETES=false`              |
| `CHATWOOT_EVENTS`                       | Events forwarded to Chatwoot (empty = follow `WHATSAPP_WEBHOOK_EVENTS`) | -                                   | `CHATWOOT_EVENTS=message`                     |
| `CHATWOOT_MESSAGE_READ`                 | Sync read state for linked WhatsApp/Chatwoot messages         | `false`                                      | `CHATWOOT_MESSAGE_READ=true`                  |
| `CHATWOOT_MESSAGE_DELETE`               | Delete linked opposite-side messages when deletion is reported | `false`                                     | `CHATWOOT_MESSAGE_DELETE=true`                |
| `CHATWOOT_REVOKE_ON_DELETE`             | Revoke on WhatsApp the messages deleted in Chatwoot only      | `false`                                      | `CHATWOOT_REVOKE_ON_DELETE=true`              |

**Documentation:**

- For detailed webhook payload schemas, security implementation, and integration examples, see
  [Webhook Payload Documentation](./docs/webhook-payload.md).
- For the comprehensive Chatwoot integration guide, see
  [Chatwoot Integration Documentation](./docs/chatwoot.md).
- For OAuth deployment and security details, see [MCP OAuth](./docs/mcp-oauth.md).

Run `./whatsapp --help` to see all command-line flags.

## Requirements

### System Requirements

- **Go 1.27.5 or later** (when building from source)
- **FFmpeg** (for media processing)

### Supported Platforms

- Linux (x86_64, ARM64)
- macOS (Intel, Apple Silicon)
- Windows (x86_64; WSL recommended)

### Dependencies (without Docker)

- macOS:
  - `brew install ffmpeg webp`
  - For animated GIF stickers, install `ffmpeg-full` if your FFmpeg lacks the `libwebp` encoder. GOWA prefers Homebrew's `ffmpeg-full` for GIF conversion when installed.
  - `export CGO_CFLAGS_ALLOW="-Xpreprocessor"`
- Linux:
  - `sudo apt update`
  - `sudo apt install ffmpeg webp`
- Windows (WSL is recommended; see [Install WSL](https://docs.microsoft.com/en-us/windows/wsl/install)):
  - Install [FFmpeg](https://www.ffmpeg.org/download.html#build-windows).
  - Install [libwebp](https://developers.google.com/speed/webp/download), then extract it and add its `bin` directory
    to `PATH`.

> **Note**: The `webp` package provides `cwebp` (encoder), `dwebp` (decoder), and `webpmux` (frame extractor) tools.
> Static stickers use `cwebp` if FFmpeg cannot encode WebP. Animated WebP stickers use `webpmux` and `dwebp`.

## How to use

For releases that list `setup` and `doctor` in `whatsapp --help`, see the
[CLI installation and diagnostic guide](docs/cli.md). Existing installations can skip setup.

### Basic

1. Clone the repository: `git clone https://github.com/aldinokemal/go-whatsapp-web-multidevice`.
2. Open the cloned directory in a terminal.
3. Run `cd src`.
4. Run `go run . rest`.
5. Open `http://localhost:3000`.

### Docker

Docker avoids the need to install Go, FFmpeg, and libwebp directly on the host.
Official images since v10.2.0 ship the [voice plugin](docs/voice-calls.md) for Linux
AMD64, ARM64 and ARMv7 under `/opt/gowa-voip`. Voice is off by default.
Building an image from source requires the pinned public plugin assets or
an [offline release directory](docs/voice-plugin.md#docker-builds).

1. Clone the repository: `git clone https://github.com/aldinokemal/go-whatsapp-web-multidevice`.
2. Open the cloned directory in a terminal.
3. Copy the environment file: `cp src/.env.example src/.env`.
4. Run `docker compose up -d --build`.
5. Open `http://localhost:3000`.

### Build your own binary

1. Clone the repository: `git clone https://github.com/aldinokemal/go-whatsapp-web-multidevice`.
2. Open the cloned directory in a terminal.
3. Run `cd src`.
4. Build the binary:
   - Linux and macOS: `go build -o whatsapp`
   - Windows (Command Prompt or PowerShell): `go build -o whatsapp.exe`
5. Start the server:
   - Linux and macOS: `./whatsapp rest`
   - Windows: `.\whatsapp.exe rest`
6. Open `http://localhost:3000` in a browser.

Run `./whatsapp --help` (or `.\whatsapp.exe --help` on Windows) to see all flags. Run `./whatsapp version` to
print only the version number (for example, `9.6.0`).

### Cross-compile for Raspberry Pi (ARM)

To build for a Raspberry Pi or another ARM device without a C toolchain (CGO), use the `purego` build tag. This
selects a pure-Go SQLite implementation.

1. Clone the repository: `git clone https://github.com/aldinokemal/go-whatsapp-web-multidevice`.
2. Open the cloned directory in a terminal.
3. Run `cd src`.
4. **Build for Raspberry Pi Zero / 1 (ARMv6):**

   ```bash
   CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build -tags purego -o whatsapp-armv6
   ```

5. **Build for Raspberry Pi 2 / 3 / 4 (ARMv7 32-bit):**

   ```bash
   CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -tags purego -o whatsapp-armv7
   ```

6. Transfer the binary to your Pi, give it execution permission (`chmod +x`), and run it:
   - If you built ARMv6: `./whatsapp-armv6 rest`
   - If you built ARMv7: `./whatsapp-armv7 rest`

### Device API

Use a Device API key to give a client access to one registered device. A device without a key
keeps its existing authentication behavior. Once you issue a key, GOWA refuses Basic Auth and
MCP OAuth for that device's WhatsApp operations, including login, logout and reconnect.

Keep `APP_BASIC_AUTH` credentials with trusted administrators. Every account can manage keys,
list, create and delete devices, configure webhooks, proxies and Chatwoot, and access the
dashboard and metrics. Device API keys cannot perform those tasks. Manual Chatwoot history
sync and its status are unavailable for protected devices. Different slots linked to the
same WhatsApp account can share chat history. Use separate numbers for separate clients.

#### Issue and use a key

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
an unknown device.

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

#### Rotate or revoke a key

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

#### WebSockets, QR codes and media

Use the same Bearer header to open `/ws`, `/call/audio` or `/call/video`. In browsers,
pass the key as the second WebSocket subprotocol over WSS.

```js
const url = "wss://gowa.example.com/ws?events=message,message.ack"
const socket = new WebSocket(url, ["gowa.device", deviceApiKey])
```

GOWA echoes only `gowa.device`. A Device API key automatically selects its slot. If you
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

### MCP Server (Model Context Protocol)

MCP is not a separate mode or process — it's served by the REST server itself. Whenever `./whatsapp rest` is
running, the MCP endpoint is available at `http://<host>:<port><base-path>/mcp` (default
`http://localhost:3000/mcp`) using the streamable HTTP transport. Disable it with `MCP_ENABLED=false` or
`--mcp-enabled=false` (default: enabled).

#### Available MCP Tools

There are eight consolidated tools; agents choose behavior through a `type`/`action` argument instead of one tool per
operation:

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

[GOWA v10.5.0](docs/migrasi-v10.md#account-and-messaging-updates) adds actions to existing tools.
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

For `whatsapp_message` with `action: "download_media"`, the default `return: "path"` gives a
storage path under `statics/media/`. A path alone lacks the signature required while any
[Device API](#device-api) key is active. Remote clients should use `return: "content"` to
receive media from the specified chat and message on the selected device.
Content mode requires Basic Auth, an authorized MCP OAuth token or a Device API key with `whatsapp:read`.
The result's `content` array contains a text summary followed by an image, audio, or embedded binary resource block
with its MIME type. Clients must support the corresponding block to use the file. `structuredContent` contains only
metadata. The inline limit is 5 MiB before Base64 encoding. GOWA rejects larger files before downloading when
the message reports their size. Otherwise it bounds the transfer and checks the downloaded bytes. The error gives
the media type and size, or a lower bound when the transfer stops early.

#### Uploading a private document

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

#### Device selection

A Device API key selects one slot. A conflicting `X-Device-Id` header returns HTTP 403.
For Basic Auth and MCP OAuth, the header supplies a default that a tool's `device_id`
argument may override. The server can select the only registered device if both are
omitted. `initialize` and `tools/list` work without access to that default. GOWA checks
the selected device on each tool call, including for older tokens. A denied device
selection returns a tool result with `isError: true` and `ACCESS_DENIED`.

### MCP Configuration

#### Connect with Codex CLI or Claude Code

With GOWA running, run the command for your client. Replace `http://localhost:3000/mcp` with your full endpoint (for example, `https://gowa.example.com/mcp`) if you use a remote server or a base path.

```bash
# Codex CLI
codex mcp add gowa-local --url http://localhost:3000/mcp

# Claude Code
claude mcp add --transport http gowa-local http://localhost:3000/mcp
```

Run `codex mcp list` or `claude mcp list` to check that `gowa-local` is registered. If OAuth is enabled, follow the sign-in prompts. For Basic Auth or multiple devices, configure the headers below in your client.

#### Client headers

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

#### OAuth for remote MCP clients

OAuth 2.1 is available for remote clients that cannot attach a Basic Auth header. It is disabled by default. A minimal
configuration is:

```env
APP_BASIC_AUTH=admin:replace-with-a-strong-password
MCP_ENABLED=true
MCP_OAUTH_ENABLED=true
MCP_OAUTH_ISSUER_URL=https://gowa.example.com
```

When OAuth is enabled, `/mcp` accepts either a Bearer token or the configured Basic Auth credentials. OAuth does not
authenticate REST or UI routes. See [MCP OAuth](./docs/mcp-oauth.md) for client setup, reverse-proxy requirements,
subpath behavior, and the security model.

#### Migrating from the standalone MCP mode

- `./whatsapp mcp` → `./whatsapp rest` (MCP is now included automatically).
- `http://localhost:8080/sse` → `http://localhost:3000/mcp`.
- 40 granular tools → 5 consolidated tools (agents choose actions through the `type`/`action` field).

### Production REST Server (Docker)

Using Docker Hub:

```bash
docker volume create whatsapp-storages
docker volume create whatsapp-statics
docker run --detach \
  --publish 3000:3000 \
  --name whatsapp \
  --restart always \
  --volume whatsapp-storages:/app/storages \
  --volume whatsapp-statics:/app/statics \
  aldinokemal2104/go-whatsapp-web-multidevice \
  rest --autoreply="Don't reply to this message, please"
```

Using GitHub Container Registry:

```bash
docker volume create whatsapp-storages
docker volume create whatsapp-statics
docker run --detach \
  --publish 3000:3000 \
  --name whatsapp \
  --restart always \
  --volume whatsapp-storages:/app/storages \
  --volume whatsapp-statics:/app/statics \
  ghcr.io/aldinokemal/go-whatsapp-web-multidevice \
  rest --autoreply="Don't reply to this message, please"
```

### Production REST Server (Docker Compose)

Create a `docker-compose.yml` file with one of the following configurations.

Using Docker Hub:

```yml
services:
  whatsapp:
    image: aldinokemal2104/go-whatsapp-web-multidevice
    container_name: whatsapp
    restart: always
    ports:
      - "3000:3000"
    volumes:
      - whatsapp_storages:/app/storages
      - whatsapp_statics:/app/statics
    command:
      - rest
      - --basic-auth=admin:admin
      - --port=3000
      - --os=Chrome

volumes:
  whatsapp_storages:
  whatsapp_statics:
```

Using GitHub Container Registry:

```yml
services:
  whatsapp:
    image: ghcr.io/aldinokemal/go-whatsapp-web-multidevice
    container_name: whatsapp
    restart: always
    ports:
      - "3000:3000"
    volumes:
      - whatsapp_storages:/app/storages
      - whatsapp_statics:/app/statics
    command:
      - rest
      - --basic-auth=admin:admin
      - --port=3000
      - --os=Chrome

volumes:
  whatsapp_storages:
  whatsapp_statics:
```

Using environment variables with Docker Hub:

```yml
services:
  whatsapp:
    image: aldinokemal2104/go-whatsapp-web-multidevice
    container_name: whatsapp
    restart: always
    ports:
      - "3000:3000"
    volumes:
      - whatsapp_storages:/app/storages
      - whatsapp_statics:/app/statics
    environment:
      - APP_BASIC_AUTH=admin:admin
      - APP_PORT=3000
      - APP_OS=Chrome

volumes:
  whatsapp_storages:
  whatsapp_statics:
```

Using environment variables with GitHub Container Registry:

```yml
services:
  whatsapp:
    image: ghcr.io/aldinokemal/go-whatsapp-web-multidevice
    container_name: whatsapp
    restart: always
    ports:
      - "3000:3000"
    volumes:
      - whatsapp_storages:/app/storages
      - whatsapp_statics:/app/statics
    environment:
      - APP_BASIC_AUTH=admin:admin
      - APP_PORT=3000
      - APP_OS=Chrome

volumes:
  whatsapp_storages:
  whatsapp_statics:
```

Start the selected stack with `docker compose up -d`.

### Production Server (Binary)

Download a binary from the [releases page](https://github.com/aldinokemal/go-whatsapp-web-multidevice/releases), then
run it with the `rest` subcommand.

You may also fork or modify the source code.

## Current API

### MCP (Model Context Protocol) API

- Served at `/mcp` by the REST server using streamable HTTP whenever `MCP_ENABLED` is true. With `APP_BASE_PATH`
  set, the route is `<base-path>/mcp`.
- Available tools are listed in the "Available MCP Tools" section above.
- Compatible with MCP-enabled AI tools and agents.

### HTTP REST API

- Check [docs/openapi.yaml](./docs/openapi.yaml) for detailed API specifications.
- Use [Swagger Editor](https://editor.swagger.io) to visualize the API.
- See the [official Go, Node, and PHP SDKs](./docs/sdk/readme.md) for installation and release details.
- Generate HTTP clients using [openapi-generator](https://openapi-generator.tech/#try).

| Status   | Operation                              | Method | URL                                 |
|----------|----------------------------------------|--------|-------------------------------------|
| ✅       | Server Metrics                         | GET    | /app/metrics                        |
| ✅       | Prometheus Metrics                     | GET    | /metrics                            |
| ✅       | Subscribe Contact Presence             | POST   | /user/presence/subscribe             |
| Experimental | Send Buttons, Location Request, Carousel | POST | /send/interactive                   |
| ✅       | Health Check                           | GET    | /health                             |
| ✅       | List Devices                           | GET    | /devices                            |
| ✅       | Add Device                             | POST   | /devices                            |
| ✅       | Get Device Info                        | GET    | /devices/:device_id                 |
| ✅       | Remove Device                          | DELETE | /devices/:device_id                 |
| ✅       | Login Device (QR)                      | GET    | /devices/:device_id/login           |
| ✅       | Login Device (Code)                    | POST   | /devices/:device_id/login/code      |
| ✅       | Logout Device                          | POST   | /devices/:device_id/logout          |
| ✅       | Reconnect Device                       | POST   | /devices/:device_id/reconnect       |
| ✅       | Get Device Status                      | GET    | /devices/:device_id/status          |
| ✅       | Passkey Pairing Status                 | GET    | /devices/:device_id/passkey         |
| ✅       | Passkey Pairing Response               | POST   | /devices/:device_id/passkey/response |
| ✅       | Confirm Passkey Pairing                | POST   | /devices/:device_id/passkey/confirm |
| ✅       | Get Device Webhook                     | GET    | /devices/:device_id/webhook         |
| ✅       | Set Device Webhook                     | PATCH  | /devices/:device_id/webhook         |
| ✅       | Get Device Proxy                       | GET    | /devices/:device_id/proxy           |
| ✅       | Set Device Proxy                       | PUT    | /devices/:device_id/proxy           |
| ✅       | Check Device Proxy                     | POST   | /devices/:device_id/proxy/check     |
| ✅       | App Info (version, limits)             | GET    | /app/info                           |
| ✅       | User Info                              | GET    | /user/info                          |
| ✅       | User Avatar                            | GET    | /user/avatar                        |
| ✅       | Change User Avatar                     | POST   | /user/avatar                        |
| ✅       | Remove User Avatar                     | DELETE | /user/avatar                        |
| ✅       | Change Profile About                   | POST   | /user/about                         |
| ✅       | Change User Push Name                  | POST   | /user/pushname                      |
| ✅       | List My Groups*                        | GET    | /user/my/groups                     |
| ✅       | List My Newsletters                    | GET    | /user/my/newsletters                |
| ✅       | Get My Privacy Settings                | GET    | /user/my/privacy                    |
| ✅       | Change My Privacy Setting              | POST   | /user/my/privacy                    |
| ✅       | List My Contacts                       | GET    | /user/my/contacts                   |
| ✅       | List My Contacts (detailed names)      | GET    | /user/my/contacts/detailed          |
| ✅       | Check WhatsApp User                    | GET    | /user/check                         |
| ✅       | Look Up Contact LID and Phone          | GET    | /user/lid                           |
| ✅       | Get Business Profile                   | GET    | /user/business-profile              |
| ✅       | Send Message                           | POST   | /send/message                       |
| ✅       | Send Image                             | POST   | /send/image                         |
| ✅       | Send Audio                             | POST   | /send/audio                         |
| ✅       | Send File                              | POST   | /send/file                          |
| ✅       | Send Video                             | POST   | /send/video                         |
| ✅       | Send Sticker                           | POST   | /send/sticker                       |
| ✅       | Send Contact                           | POST   | /send/contact                       |
| ✅       | Send Link                              | POST   | /send/link                          |
| ✅       | Send Location                          | POST   | /send/location                      |
| ✅       | Create Poll                            | POST   | /send/poll                          |
| ✅       | Send Presence                          | POST   | /send/presence                      |
| ✅       | Send Chat Presence (Typing, Recording) | POST   | /send/chat-presence                 |
| ✅       | List Scheduled Sends                   | GET    | /send/schedules                     |
| ✅       | Get Scheduled Send                     | GET    | /send/schedules/:schedule_id        |
| ✅       | Pause Scheduled Send                   | POST   | /send/schedules/:schedule_id/pause  |
| ✅       | Resume Scheduled Send                  | POST   | /send/schedules/:schedule_id/resume |
| ✅       | Cancel Scheduled Send                  | POST   | /send/schedules/:schedule_id/cancel |
| ✅       | Preview a Blast                        | POST   | /send/blasts/preview                |
| ✅       | Create a Blast                         | POST   | /send/blasts                        |
| ✅       | List Blasts                            | GET    | /send/blasts                        |
| ✅       | Get a Blast                            | GET    | /send/blasts/:id                    |
| ✅       | List Blast Recipients                  | GET    | /send/blasts/:id/recipients         |
| ✅       | Pause a Blast                          | POST   | /send/blasts/:id/pause              |
| ✅       | Resume a Blast                         | POST   | /send/blasts/:id/resume             |
| ✅       | Cancel a Blast                         | POST   | /send/blasts/:id/cancel             |
| ✅       | Revoke Message                         | POST   | /message/:message_id/revoke         |
| ✅       | Vote in a Poll                         | POST   | /message/:message_id/poll-vote      |
| ✅       | React Message                          | POST   | /message/:message_id/reaction       |
| ✅       | Delete Message                         | POST   | /message/:message_id/delete         |
| ✅       | Edit Message                           | POST   | /message/:message_id/update         |
| ✅       | Mark Message as Read                   | POST   | /message/:message_id/read           |
| ✅       | Mark Audio Message as Played           | POST   | /message/:message_id/played         |
| ✅       | Star Message                           | POST   | /message/:message_id/star           |
| ✅       | Unstar Message                         | POST   | /message/:message_id/unstar         |
| ✅       | Pin Message                            | POST   | /message/:message_id/pin            |
| ✅       | Unpin Message                          | POST   | /message/:message_id/unpin          |
| ✅       | Forward Message                        | POST   | /message/:message_id/forward        |
| ✅       | Download Message Media                 | GET    | /message/:message_id/download       |
| ✅       | Reject Call                            | POST   | /call/reject                        |
| ✅       | Get Call Logs                          | GET    | /call/logs                          |
| Beta     | Start Voice or Video Call              | POST   | /call/start                         |
| Beta     | Answer Voice or Video Call             | POST   | /call/answer                        |
| Beta     | Hang Up Call                           | POST   | /call/hangup                        |
| Beta     | Call Status                            | GET    | /call/status                        |
| Beta     | Live Voice Audio                       | WS     | /call/audio                         |
| Beta     | Live H.264 Video                       | WS     | /call/video                         |
| Beta     | Playback and Recording Controls        | POST   | /call/media                         |
| Beta     | Download Call Recording                | GET    | /call/recording                     |
| ✅       | Join Group with Link                   | POST   | /group/join-with-link               |
| ✅       | Get Group Info from Link               | GET    | /group/info-from-link               |
| ✅       | Get Group Info                         | GET    | /group/info                         |
| ✅       | Leave Group                            | POST   | /group/leave                        |
| ✅       | Create Group                           | POST   | /group                              |
| ✅       | List Group Participants                | GET    | /group/participants                 |
| ✅       | Add Group Participants                 | POST   | /group/participants                 |
| ✅       | Remove Group Participants              | POST   | /group/participants/remove          |
| ✅       | Promote Group Participants             | POST   | /group/participants/promote         |
| ✅       | Demote Group Participants              | POST   | /group/participants/demote          |
| ✅       | Export Group Participants (CSV)        | GET    | /group/participants/export          |
| ✅       | List Group Join Requests               | GET    | /group/participant-requests         |
| ✅       | Approve Group Join Requests            | POST   | /group/participant-requests/approve |
| ✅       | Reject Group Join Requests             | POST   | /group/participant-requests/reject  |
| ✅       | Set or Remove Group Photo              | POST   | /group/photo                        |
| ✅       | Set Group Name                         | POST   | /group/name                         |
| ✅       | Lock or Unlock Group Settings          | POST   | /group/locked                       |
| ✅       | Set Group Member Add Mode              | POST   | /group/member-add-mode              |
| ✅       | Set Group Join Approval                | POST   | /group/join-approval                |
| ✅       | Set Group Announcement Mode            | POST   | /group/announce                     |
| ✅       | Set Group Topic                        | POST   | /group/topic                        |
| ✅       | Get Group Invite Link                  | GET    | /group/invite-link                  |
| ✅       | Follow Newsletter                      | POST   | /newsletter/follow                  |
| ✅       | Unfollow Newsletter                    | POST   | /newsletter/unfollow                |
| ✅       | Create Newsletter                      | POST   | /newsletter/create                  |
| ✅       | Mute Newsletter                        | POST   | /newsletter/mute                    |
| ✅       | Unmute Newsletter                      | POST   | /newsletter/unmute                  |
| ✅       | Get Newsletter Info (JID or invite)    | GET    | /newsletter/info                    |
| ✅       | Search Newsletter Directory            | GET    | /newsletter/directory               |
| ✅       | Get Newsletter Messages                | GET    | /newsletter/messages                |
| ✅       | Get Newsletter Message Updates         | GET    | /newsletter/message-updates         |
| ✅       | List Newsletter Live Updates           | GET    | /newsletter/live-updates            |
| ✅       | Subscribe Newsletter Live Updates      | POST   | /newsletter/live-updates            |
| ✅       | Unsubscribe Newsletter Live Updates    | DELETE | /newsletter/live-updates            |
| ✅       | Download Newsletter Message Media      | GET    | /newsletter/messages/{server_id}/download |
| ✅       | Get Chat List                          | GET    | /chats                              |
| ✅       | Get Chat Messages                      | GET    | /chat/:chat_jid/messages            |
| ✅       | Pin Chat                               | POST   | /chat/:chat_jid/pin                 |
| ✅       | Delete Chat                            | POST   | /chat/:chat_jid/delete              |
| ✅       | Archive Chat                           | POST   | /chat/:chat_jid/archive             |
| ✅       | Mark Chat as Read or Unread            | POST   | /chat/:chat_jid/read                |
| ✅       | Mute Chat                              | POST   | /chat/:chat_jid/mute                |
| ✅       | Set Disappearing Messages              | POST   | /chat/:chat_jid/disappearing        |
| ✅       | Request Chat History (Load Older Msgs) | POST   | /chat/:chat_jid/history             |
| ✅       | Add or Remove Chat Label               | POST   | /chat/:chat_jid/label               |
| ✅       | List Labels                            | GET    | /labels                             |
| ✅       | Create Label                           | POST   | /labels                             |
| ✅       | Update Label                           | PATCH  | /labels/:label_id                   |
| ✅       | Delete Label                           | DELETE | /labels/:label_id                   |
| ✅       | Chatwoot Sync History                  | POST   | /chatwoot/sync                      |
| ✅       | Chatwoot Sync Status                   | GET    | /chatwoot/sync/status               |
| ✅       | List Chatwoot Configurations           | GET    | /chatwoot/configs                   |
| ✅       | Get Device Chatwoot Configuration      | GET    | /devices/:device_id/chatwoot/config |
| ✅       | Set Device Chatwoot Configuration      | PUT    | /devices/:device_id/chatwoot/config |
| ✅       | Delete Device Chatwoot Configuration   | DELETE | /devices/:device_id/chatwoot/config |
| ✅       | Chatwoot Reply Webhook                 | POST   | /chatwoot/webhook                   |
| ✅       | Device Chatwoot Reply Webhook          | POST   | /chatwoot/webhook/:device_id        |

`✅` = available. `*` = has known limitations; see the notes below.

**Notes:**

- List My Groups returns every group summary by default; send `limit` (1-100) and `offset` to read it in
  pages. GOWA filters the groups returned by WhatsApp for the selected device. WhatsApp answers this query once and has
  capped it at 500 groups ([#553](https://github.com/aldinokemal/go-whatsapp-web-multidevice/issues/553)), so
  `pagination.total` counts what WhatsApp returned. Starting in v10.4.0, set `participants=true`
  (MCP `whatsapp_user`, action `my_groups`, `"participants": true`)
  to include members of each returned group without extra WhatsApp requests. Use `/group/participants`
  for display names or member pagination, or export one group as CSV. [v10 migration guide](docs/migrasi-v10.md)
- `/health` is public and always registered at the root path, even when `APP_BASE_PATH` is set.
- Chatwoot routes are registered only when `CHATWOOT_ENABLED=true`.

## User Interface

### MCP UI

- Set up MCP (tested in Cursor)
  ![Setup MCP](https://i.ibb.co/vCg4zNWt/mcpsetup.png)
- Test MCP
  ![Test MCP](https://i.ibb.co/B2LX38DW/mcptest.png)
- Successful MCP setup
  ![Success MCP](https://i.ibb.co/1fCx0Myc/mcpsuccess.png)

### Web dashboard (gowa-ui)

The dashboard lives in its own repository: [aldinokemal/gowa-ui](https://github.com/aldinokemal/gowa-ui). Each
gowa-ui release publishes a single self-contained `gowa-ui.html`; the server downloads the latest release at
startup (and every `APP_UI_UPDATE_INTERVAL`, which defaults to 3h), verifies its SHA-256 digest, caches it under
`storages/ui/`, and serves it at `/` behind Basic Auth.

| Setting                  | Default              | Purpose                                                             |
|--------------------------|----------------------|---------------------------------------------------------------------|
| `APP_UI_ENABLED`         | `true`               | Serve the dashboard at `/`; `false` returns a JSON banner (API-only) |
| `APP_UI_AUTO_UPDATE`     | `true`               | Download/refresh from GitHub; disable for air-gapped deployments     |
| `APP_UI_REPO`            | `aldinokemal/gowa-ui` | Repository the updater follows—always its latest release, not a version pin |
| `APP_UI_ASSET_NAME`      | `gowa-ui.html`       | Release asset filename to download                                   |
| `APP_UI_UPDATE_INTERVAL` | `3h`                 | How often to check `releases/latest`                                 |
| `APP_UI_GITHUB_TOKEN`    | (empty)              | Optional token to raise the GitHub API rate limit                    |
| `APP_UI_ASSET_SHA256`    | (empty)              | Supply-chain pin: refuse any dashboard whose SHA-256 differs         |

Trust model: the release digest proves the download matches what GitHub advertises, not who published it.
Operators who audit a specific build can pin it with `APP_UI_ASSET_SHA256` (each release ships a `.sha256`
asset—this is the only setting that pins an exact build), point `APP_UI_REPO` at a fork they control
(the updater still tracks that repo's latest release), or pre-seed the cache and disable auto-update entirely.

Air-gapped servers: place a downloaded `gowa-ui.html` at `storages/ui/index.html` and set
`APP_UI_AUTO_UPDATE=false`. The dashboard can also be self-hosted anywhere static and pointed at this
server's URL (see the gowa-ui README).

### macOS Note

If you see `invalid flag in pkg-config --cflags: -Xpreprocessor`, run:

```bash
export CGO_CFLAGS_ALLOW="-Xpreprocessor"
```

## Important

- This project is unofficial and not affiliated with WhatsApp.
- Use the official WhatsApp Business Platform when you require a supported, production-grade integration.
- This project follows the [Code of Conduct](./CODE_OF_CONDUCT.md).
