# Public direct voice and video protocol

GOWA supports one optional voice worker, with no extra service or port.
The [installation guide](voice-calls.md) covers online, offline and Docker use.
The Go declarations in [wire.go](../src/infrastructure/voip/wire/wire.go) are
the normative protocol. Forks can keep this interface without importing any
private code. No private Go module or token is needed for builds or tests.

## Trust and installation

GOWA v10.12.0 uses protocol 1 and pins worker v0.2.2. The release path
is `aldinokemal/gowa-voip-releases/releases/download/v0.2.2/`.
Use `gowa-voip-{os}-{arch}`, with `.exe` on Windows. The targets are Linux on
amd64, arm64 and arm (32-bit ARM, including ARMv7), macOS on amd64 and arm64,
and Windows on amd64. Use GOOS names such as darwin.

The exact bytes of the adjacent JSON manifest are signed with Ed25519.
The adjacent `.sig` is the raw 64-byte signature. Both suffixes follow the
complete executable name. A manifest has these fields.

```json
{
  "version": "0.2.2",
  "protocol": 1,
  "os": "linux",
  "arch": "amd64",
  "sha256": "<lowercase hex SHA-256 of this binary>"
}
```

The public key is pinned in [loader.go](../src/infrastructure/voip/loader.go).
Key rotation requires updating the host trust anchor. A signature, digest,
version, protocol or target mismatch prevents execution. Every invocation
uses a fresh private copy of verified bytes. No credentials or parent
environment are copied into the command. The child still runs with the OS
permissions of the service account. Restrict filesystem access to that account.
Never install untrusted code, even for a local override.

The executable limit is 32 MiB. The manifest limit is 4 KiB. The installer
allows 45 seconds for locking and download. It probes the candidate before
promoting its staged directory in `storages/voip/{os}-{arch}/{version}`.
After a cache miss the loader downloads the pinned version. The last known
working version serves new calls until the pinned one is promoted. It stays in
use when the download, its verification or its probe fails. There is no
latest-version polling.
A signed local override accepts another compatible version and uses no download.
To replace a cached version deliberately, use a new signed path and restart.

## Docker builds

The Docker builder retrieves the pinned version from the public release
repository for the target platform. It checks the manifest, signature and
digest, then launches a short handshake probe. A failed probe or missing
notice stops the build. The final image contains only the native worker,
`worker.json`, `worker.sig` and `THIRD_PARTY_NOTICES.txt` under
`/opt/gowa-voip`. That directory stays separate from mounted user data.
The entrypoint respects a nonempty `WHATSAPP_VOIP_PLUGIN_PATH` override.
At runtime the plugin is verified again and only runs when enabled.

To build before public assets are available or use pre-downloaded files,
provide a separate BuildKit context containing only the unmodified release
assets. The directory must include the notices and the three files for each
target. Never use a source checkout or signing directory as this context.

```sh
docker buildx build --load --build-context voip-assets=/path/to/release-files \
  -f docker/golang.Dockerfile -t gowa-local:v10.12.0 .
```

## Framing and ownership

Each launch binds two anonymous pipes to one exact client and at most one
call. A fresh process cannot adopt an old call. Device selection and pairing
are outside this protocol. Both directions use a 4-byte unsigned big-endian
length and one JSON object of at most 262144 bytes. Field names match the Go
declarations, including case. Byte slices use JSON base64 encoding. Stderr
is discarded. Never write diagnostic text to stdout or log frame contents.

| Direction | Op | Meaning |
| --- | --- | --- |
| Child to host | `hello` | First reply includes Protocol and Version matching the verified manifest. Optional Video advertises video support. |
| Both | `ping`, `pong` | Handshake must finish within three seconds. Health checks continue during a call. A `pong` may carry Stats. |
| Host to child | `outgoing`, `incoming` | Bind ID, Self, Peer, From and a single 32-byte ephemeral Key. Outgoing provides Devices, the callee devices that ring. Incoming includes a filtered offer Part. Video selects a video call at setup. |
| Host to child | `event` | Only a scoped offer notice, ACK, preaccept, accept, relay timing, transport, reject or terminate. |
| Host to child | `answer`, `reject`, `hangup` | Explicit authorized control. One control at a time. |
| Child to host | `signal` | Propose a direct-call action in Part to a known peer endpoint in To. |
| Child to host | `ok` | Control completed after the host has handled its required signal. |
| Child to host | `accepted`, `ended` | Peer acceptance and terminal state. `ended` may carry Reason, Code and Stats. Receipt of decoded audio or an H.264 access unit establishes an active call. |
| Child to host | `pull`, `speaker` | Request a microphone or playback frame, or deliver decoded remote PCM. |
| Host to child | `pcm` | Return one 1920-byte mono PCM16LE block at 16 kHz, 60 ms. Send silence when no source is available. |
| Both | `video` | One H.264 Annex B access unit in Frame with a separate Orientation. Only for video calls. |
| Both | `keyframe` | A worker requests a browser IDR. After attaching to an answered call, dropping a received picture or a browser request, the host requests a peer IDR via rate-limited RTCP feedback. |

The host checks ID after the handshake, assigns the wrapper ID, creator and
permitted recipients, and inserts the Signal envelopes, device identity and
privacy token itself. A child has no generic stanza API or store access.
The host handles REST upload validation, playback selection, consent,
bounded recording retention, browser sockets and call tokens.
Relay negotiation, protected packet handling, timing, codecs and network
media processing belong to the worker. Credentials and browser tokens stay
in GOWA. Ephemeral keys, PCM and video frames in the pipes are sensitive.

Video is an optional extension of protocol 1. A missing or false `Video`
in `hello` keeps the worker voice-only. The server advertises `video_calls`
only when both sides support the extension. An enabled host sets `Video`
on `incoming` or `outgoing` only for a video offer. Voice calls never
switch modes. Audio framing stays the same for both modes.

In a `video` message, `Frame` holds up to 184,320 bytes before base64 encoding.
`Orientation` counts clockwise quarter turns from 0 to 3 and defaults to 0.
The browser handles H.264 encoding and decoding at 15 fps. The host maps the
[browser framing](voice-calls.md#browser-video-protocol) to these fields and
forwards `keyframe` requests. Recording and playback use PCM only.

`Reason`, `Code` and `Stats` are optional diagnostics in protocol 1. `Reason`
is one of the `Reason` constants in `wire.go`. The host reports any other value
as `unknown`. `Code` is WhatsApp's own reason or error code. `Stats` holds
cumulative counters for the call, the relay port and the outbound codec, never
addresses, identities or keys. A host or worker without these fields keeps
working. The host reports the end reason, code and media counters through
[`GET /call/status?details=true`](voice-calls.md#find-out-why-a-call-ended).
Worker v0.2.2 adds `Stats.MissingAudio` and `Stats.DecodeError`. GOWA writes
these two fields only to the `Voice call ended` log entry.

Both sides ignore JSON fields they do not know, so an optional field can be
added without a new protocol version. An unknown `Op` is a protocol violation
and ends the call. Never send a new operation unless the other side advertised
support for it in the handshake.

The original whatsmeow call handler always receives its events. The optional
pre-connect observer reads unmatched call ACKs and wrapper age on the pinned
client. Upstream changes to the handler table can make the adapter unavailable.
Check this when upgrading. The original Signal helper attribution is in
[voice-adapter-license.txt](voice-adapter-license.txt).

EOF closes the worker. A stalled or crashed worker ends the owning call.
GOWA closes the pipe, allows one second for cleanup and can force an exit.
A single delayed health probe checks recovery. No call is retried automatically.

## Verification

From `src/`, run `go test ./...`, `go vet ./...` and `go build .`.
The loader tests generate ephemeral keys and use a local test executable
with an HTTP fixture. They never require a released binary. For optional
integration use a signed executable next to its sidecars.

```sh
GOWA_TEST_VOIP=/path/to/signed/worker go test -count=1 -run TestSignedVoiceWorker ./infrastructure/whatsapp
```

This uses fake signaling without login or relay traffic. A successful IPC
test does not establish WhatsApp audio or video delivery. Live video
interoperability with WhatsApp devices remains unverified.
