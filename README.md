<!-- markdownlint-disable MD033 MD041 -->
<div align="center">
  <img src="gallery/gowa.svg" alt="GOWA logo" width="180" height="180">

# GOWA: Go WhatsApp Web MultiDevice

### Built for Efficient Memory Use

WhatsApp REST API and MCP server in one Go binary, with voice and video calls

[Try it in the cloud](https://labs.gowaoss.dev/?view=apps) · [Quick start](#quick-start) · [Documentation](https://docs.gowaoss.dev) · [What's new in v10](https://gowaoss.dev/blogs/gowa-v10)

![release version](https://img.shields.io/github/v/release/aldinokemal/go-whatsapp-web-multidevice)
![Build Image](https://github.com/aldinokemal/go-whatsapp-web-multidevice/actions/workflows/build-docker-image.yaml/badge.svg)
![Binary Release](https://github.com/aldinokemal/go-whatsapp-web-multidevice/actions/workflows/release.yml/badge.svg)
[![GitHub Sponsors](https://img.shields.io/badge/Sponsor-on%20GitHub-ea4aaa?logo=githubsponsors&logoColor=white)](https://github.com/sponsors/aldinokemal)
[![Greptile: The War on Bugs](https://www.greptile.com/badge.svg)](https://www.greptile.com/?utm_source=oss_badge&utm_medium=readme&utm_campaign=greptile_for_open_source)

</div>

Link your WhatsApp accounts, then send messages, make calls and receive events over HTTP. GOWA runs in a single container and keeps its data in SQLite, so you don't need to set up a database first. It's MIT licensed and needs no license key or activation.

| Server | Idle RAM | Smallest memory limit that passed |
| --- | --- | --- |
| **GOWA** | **28 MiB** | **128 MiB** |
| Evolution API | 194 MiB | 256 MiB |
| WAHA | 255 to 281 MiB | 512 MiB |

We measured these servers with no WhatsApp accounts connected. Idle RAM is the median over 30 minutes and includes PostgreSQL and Redis for Evolution API. The memory limit applies to the app container only, and 128 MiB was the smallest we tried. WAHA's range covers three of its engines. The [benchmark](https://gowaoss.dev/blogs/gowa-vs-waha-vs-evolution-api) has the versions, test scripts and full results.

## Try it in the cloud

[![GOWA Labs: try GOWA live in your browser](gallery/gowa-labs.webp)](https://labs.gowaoss.dev)

[GOWA Labs](https://labs.gowaoss.dev) starts a real GOWA server for you in the cloud, so you can test it without installing anything.

1. Open [My apps](https://labs.gowaoss.dev/?view=apps), sign in with GitHub and select **Create app**.
2. Pair your phone with a QR or pairing code.
3. Send real messages from the live Playground. You can test webhooks, MCP and the GOWA dashboard with the same app.

Apps are free for eight hours and are then deleted with their data. When Labs is full, you wait in a queue.

To look around first, open the [Playground](https://labs.gowaoss.dev) without signing in. It simulates API requests with virtual contacts.

## Quick start

On a new Ubuntu or Debian server, you can use the [VPS installer with HTTPS](https://docs.gowaoss.dev/installation#new-vps-with-https). To run GOWA locally with Docker, follow these steps.

1. Start the server. Replace `changeme` with your own password.

   ```bash
   docker run -d --name gowa \
     -p 3000:3000 \
     -v gowa_storages:/app/storages \
     -v gowa_statics:/app/statics \
     -e APP_BASIC_AUTH=admin:changeme \
     aldinokemal2104/go-whatsapp-web-multidevice:latest
   ```

2. Open `http://localhost:3000` and sign in. Select **Add device**, then link your phone with a QR or pairing code.

3. Send a message. Write the number with its country code and without the `+`.

   ```bash
   curl -u admin:changeme -X POST http://localhost:3000/send/message \
     -H "Content-Type: application/json" \
     -d '{"phone": "628123456789", "message": "Hello from GOWA"}'
   ```

If you link more than one device, add an `X-Device-Id` header to choose the sender.

The image is also on [GitHub Container Registry](https://github.com/aldinokemal/go-whatsapp-web-multidevice/pkgs/container/go-whatsapp-web-multidevice). To run GOWA without Docker, download a [Linux, macOS or Windows binary](https://github.com/aldinokemal/go-whatsapp-web-multidevice/releases/latest). The [installation guide](https://docs.gowaoss.dev/installation) covers Docker Compose, ARM boards, reverse proxies and building from source.

## Features

### Voice and video calls

Make and answer one-to-one WhatsApp calls from the GOWA dashboard, on the same linked account you use for messages.

- On a **voice call**, you can mute yourself, play a WAV or MP3 file to the other person, and record the audio once everyone agrees.
- On a **video call**, you can turn your camera off and on or fill the screen with the other person's video.
- To build **your own call client**, start, answer and end calls over REST and stream the media over WebSocket. Webhooks tell you when a call comes in and when it ends.

Calls are experimental and off by default. The official Docker images already include the call plugin, so add `-e WHATSAPP_VOIP_ENABLED=true` and open the dashboard on localhost or over HTTPS. Video needs a browser with H.264 WebCodecs support. Group calls aren't supported, and a device that uses a proxy can't make direct calls.

[Set up voice and video calls →](https://docs.gowaoss.dev/examples/voice-calls)

### Messaging and automation

- **Many accounts, one server:** give each device its own [webhook and proxy](https://docs.gowaoss.dev/concepts/multidevice).
- **MCP for AI agents:** let an agent send messages, read chats and manage groups. With [OAuth](https://docs.gowaoss.dev/integrations/mcp#remote-clients-with-oauth), you choose the devices and actions each client can use.
- **Webhooks and WebSocket:** receive messages, read receipts, group changes and calls as [events](https://docs.gowaoss.dev/concepts/webhooks). Webhooks are signed and retried if your server doesn't respond.
- **Chatwoot and n8n:** answer WhatsApp chats from a [Chatwoot inbox](https://docs.gowaoss.dev/integrations/chatwoot) or build workflows with the [n8n node](https://github.com/aldinokemal/n8n-node-gowa).
- **Scheduled messages and Blast:** send later or on a daily, weekly or monthly repeat. [Blast](https://docs.gowaoss.dev/examples/scheduled-sends#gowa-blast) personalizes messages from a CSV for people who opted in.
- **Messages, groups and channels:** send text, media, stickers, polls, locations, contacts and status updates, and manage groups and channels. [Buttons, image carousels and menu replies](docs/interactive-messages.md) are experimental.

For larger setups, GOWA also supports [PostgreSQL](docs/neon.md), [S3-compatible media storage](docs/media-storage.md), [Prometheus metrics](https://docs.gowaoss.dev/api-reference/metrics) and [per-minute and daily send limits](https://docs.gowaoss.dev/configuration#send-pacing) for each account.

### Device API

Give a client or AI agent access to one device and choose which actions it can perform over REST, WebSocket and MCP. Once a device has a key, its WhatsApp operations require that key. Administrators still use Basic Auth to manage devices and keys.

[Issue, rotate or revoke a Device API key →](docs/device-api.md)

## Documentation

| I want to | Read |
| --- | --- |
| Pair a phone and send a message | [Quickstart](https://docs.gowaoss.dev/quickstart) |
| Look up a flag or environment variable | [Configuration](https://docs.gowaoss.dev/configuration) |
| Find an endpoint | [API reference](https://docs.gowaoss.dev/api-reference/introduction) or [OpenAPI file](docs/openapi.yaml) |
| Connect an AI agent | [MCP server](docs/mcp.md) and [MCP OAuth](docs/mcp-oauth.md) |
| Handle webhook events | [Webhook payloads](docs/webhook-payload.md) |
| Pin or self-host the dashboard | [Web dashboard](docs/dashboard.md) |
| Check an installation | [CLI setup and diagnostics](docs/cli.md) |
| Upgrade from v9 | [v10 migration guide](docs/migrasi-v10.md) |

The files in this repository describe `main`, which can be ahead of the latest release. `GET /app/info` shows the version you're running.

### Clients and tools

| Project | Install |
| --- | --- |
| [Go SDK](https://github.com/aldinokemal/gowa-sdk-go) | `go get github.com/aldinokemal/gowa-sdk-go/v10` |
| [Node.js and TypeScript SDK](https://www.npmjs.com/package/@aldinokemal2104/gowa-sdk-node) | `npm install @aldinokemal2104/gowa-sdk-node` |
| [PHP SDK](https://packagist.org/packages/aldinokemal/gowa-sdk-php) | `composer require aldinokemal/gowa-sdk-php` |
| [n8n node](https://github.com/aldinokemal/n8n-node-gowa) | `@aldinokemal2104/n8n-nodes-gowa` in **Settings → Community Nodes** |
| [Dashboard (gowa-ui)](https://github.com/aldinokemal/gowa-ui) | Included. GOWA downloads it at startup. |

Use an SDK version that matches your server. The [SDK guide](docs/sdk/readme.md) lists the compatible versions.

## Sponsors

If GOWA saves you time or runs part of your business, please consider [sponsoring it on GitHub](https://github.com/sponsors/aldinokemal). Sponsorship makes time for fixing bugs, keeping up with WhatsApp changes, and reviewing contributions.

Thanks to **Snyk**, **Navicat**, **Unipile**, **Swiftproxy**, **CapyShield**, and **VPSDime** for sponsoring this project!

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
        <a href="https://snyk.io">
          <picture>
            <source media="(prefers-color-scheme: dark)" srcset="gallery/snyk-logo-dark.png">
            <img src="gallery/snyk-logo-light.png" alt="Snyk" width="140">
          </picture>
        </a>
      </td>
      <td>
        <strong>Snyk</strong> helps developers find and fix vulnerabilities in code, dependencies, containers and infrastructure as code. It supports GOWA through its open source program.
        <a href="https://snyk.io"><strong>Try&nbsp;now&nbsp;→</strong></a>
      </td>
    </tr>
    <tr>
      <td align="center">
        <a href="https://www.navicat.com">
          <img src="gallery/navicat.png" alt="Navicat" width="150">
        </a>
      </td>
      <td>
        <strong>Navicat Premium</strong> lets developers manage MySQL, PostgreSQL, MongoDB and other databases in one application.
        <a href="https://www.navicat.com"><strong>Try&nbsp;now&nbsp;→</strong></a>
      </td>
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
    <tr>
      <td align="center">
        <a href="https://vpsdime.com">
          <picture>
            <source media="(prefers-color-scheme: dark)" srcset="gallery/vpsdime-logo-dark.png">
            <img src="gallery/vpsdime-logo-light.png" alt="VPSDime" width="150">
          </picture>
        </a>
      </td>
      <td>
        <strong>VPSDime</strong> offers cheap Linux and Windows VPS in multiple locations across the US and Europe. VPSDime also sponsors established open source projects.
        <a href="https://vpsdime.com"><strong>Buy&nbsp;your&nbsp;Cheap&nbsp;VPS&nbsp;→</strong></a>
      </td>
    </tr>
  </tbody>
</table>

## Contributing

Bug reports with steps to reproduce, documentation fixes and pull requests are all welcome. Start with the [contribution guidelines](https://gowaoss.dev/contributing/) and the [Code of Conduct](CODE_OF_CONDUCT.md). Please report security issues privately, as described in the [security policy](SECURITY.md).

## Important

GOWA is an unofficial client and is not affiliated with WhatsApp. WhatsApp says it may [temporarily or permanently ban accounts](https://faq.whatsapp.com/1217634902127718) that use unofficial apps. Don't use GOWA for spam. If you need a supported, production-grade integration, use the official WhatsApp Business Platform.

## License

GOWA is released under the [MIT License](LICENCE.txt). The optional call plugin is a free, signed binary, [distributed separately](https://github.com/aldinokemal/gowa-voip-releases) from this source code.
