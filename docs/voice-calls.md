# Experimental 1:1 voice and video calls

Enable `WHATSAPP_VOIP_ENABLED=true` or pass `--voip-enabled=true`
when starting the REST server. Restart to change this setting. It is off by
default. When disabled, GOWA skips plugin downloads and execution.
The existing [call webhooks](webhook-payload.md#call-events),
`POST /call/reject` and `GET /call/logs` work with either setting.

Use consenting test accounts and protect the REST API with authentication.
GOWA reuses each paired device and supports one live call per device.
It needs direct UDP access to the WhatsApp media relay. Allow outbound UDP to
ports 3478 and 3480 for worker v0.2.2. No inbound port or
port mapping is needed. Devices using a proxy keep regular messaging and native
call signaling, with direct calls disabled.
Group offers and unsupported video offers stay on the native path.
Auto-reject takes precedence over manual answering.

**Video is experimental.** Check `results.video_calls` in `GET /app/info`.
The server returns `true` only when both it and the verified worker support
video. GOWA v10.12.0 pins worker v0.2.2. A missing or false flag means video
is unavailable. Use gowa-ui v1.19.0 or later, or build a REST client with
WebSockets. MCP has no call tools. Test both directions on the devices
and browsers you plan to support.

If you poll `GET /call/status` with the Go SDK, upgrade to the Go SDK for OpenAPI 10.6.0 before enabling video. Go SDK v10.5.0 rejects video status fields, even after the call ends.

## Install the voice plugin

GOWA runs the free, binary-only plugin as a child process.
The official Docker images for Linux amd64, arm64 and ARMv7 contain the
signed worker, manifest, signature and notices in `/opt/gowa-voip`.
No plugin download is needed when the container starts. Persist
`/app/storages` for the WhatsApp session. A source build, modified build
or fork can use the same binary as long as it implements the
[public contract](voice-plugin.md). There is no account registration,
activation service, license key or required telemetry.

On native installations the loader checks its verified cache for the pinned
v0.2.2 first. If that version is missing, it requests the files from
[gowa-voip-releases](https://github.com/aldinokemal/gowa-voip-releases/releases).
A previous working version, such as v0.2.1, serves calls until the new worker
is installed, without a restart. If the download fails or the new worker does
not start, the loader keeps the previous version and logs a warning with both
versions. It tries the download again on the next restart. Without a previous
version, voice is not available while the download runs, for at most 45 seconds.
A download failure leaves the other GOWA services available.

For offline installations set `WHATSAPP_VOIP_PLUGIN_PATH` or
`--voip-plugin-path` to the native executable. Keep the matching `.json`
manifest and `.sig` signature next to the file. For example, a Linux x86-64
installation has these files together in a directory the GOWA process can read.

```text
gowa-voip-linux-amd64
gowa-voip-linux-amd64.json
gowa-voip-linux-amd64.sig
```

The override never falls back to an online download or skips verification.
Use the container's Linux architecture for Docker, even on a Mac. The cache
volume must allow execution. Restrict write access to the GOWA user.
Restart the server after switching to a newer compatible signed bundle, or
restore an older verified bundle to roll back. No running call is migrated.

Check `GET /app/info`. The `voip` object reports configuration, availability,
state and the verified version. `checking` and `downloading` are transient.
For `unavailable`, check the path, permissions and release availability.
For `incompatible`, match the OS, CPU and protocol. For `failed`, replace
the entire bundle from a trusted source and restart. A failed worker ends
its own call. GOWA probes once after five seconds and never redials.

## Call from the dashboard

For voice, use gowa-ui v1.16.0 or later on localhost or HTTPS.
The dashboard shows a phone icon when `/app/info` reports `voice_calls: true`.
Select a logged-in device. Open the dialer from the header, a direct chat, or
**Channels & Calls → Calls**. Enter the country code and number and select
**Call** or **Voice**. For an incoming voice call use **Answer** or **Decline**
in the call bar.

Allow microphone access when prompted. GOWA asks for permission before
dialing or answering. You can mute, unmute, navigate between pages, and end
the call. Closing the tab, reloading, switching devices, or disconnecting the
audio socket ends a browser call. Use headphones to reduce echo.

For video, use a dashboard with video controls and a browser that can encode
and decode H.264 with WebCodecs. Choose **New call** and then **Video**,
or select **Answer video** for a ringing video call. The dashboard requests
camera and microphone access only after your action. An incoming offer alone
never activates the camera.
**Turn camera off** sends a black keyframe and pauses the camera stream. The microphone keeps its current mute setting.
The dashboard automatically rotates incoming video. Use **Maximize video**
or double-click the picture to fill the screen. Press Escape to return.
You cannot add video to an existing voice call.

When `/app/info` advertises `call_media`, choose **Play audio** to play a WAV or
MP3 to the other participant. **Stop playback** or the end of the file restores
the microphone with its previous mute setting. Mute applies to the microphone.
Stop the clip separately to silence playback.

Choose **Record** or **Record audio** only after everyone agrees. The dashboard asks for confirmation.
Use **Stop recording** or end the call to finalize the WAV. Download it before
refreshing the page, switching devices or making another call. **Delete recording**
removes the server copy. The browser keeps the media token in memory for this
call only. Playback and recording handle audio only, even during video calls.

### Browser audio protocol

For devices with a [Device API key](../README.md#device-api), call controls and
media require both `whatsapp:read` and `whatsapp:send`. Open audio and video
sockets with the Bearer header or `new WebSocket(url, ["gowa.device", deviceApiKey])`
in browsers. Only `gowa.device` is echoed. Omit `device_id` or use the key's
slot ID or a JID resolving to it. Keep the key out of URLs and redact
`Authorization` and `Sec-WebSocket-Protocol` in logs.

1. Send `browser_audio: true` with `/call/start` or `/call/answer`. The response
   contains a one-use `audio_token` for that call. Keep it in memory only.
   The selected device's notification socket emits `CALL_INCOMING` to prompt
   a status refresh. Status includes `peer_jid` and never includes the token.
2. Within 15 seconds connect to `/call/audio?device_id=...&call_id=...` using
   WSS or loopback WS. Use the exact slot, the configured base path and the
   same browser authentication as `/ws`. Keep credentials out of access logs.
3. Send the token as the first text frame within 5 seconds of upgrade.
   Wait for the text response `ready`. A second connection cannot reuse the token.
4. Stream binary signed 16-bit little-endian mono PCM at 16 kHz. Send exactly
   960 samples per message every 60 ms, including silence while muted. Play
   received PCM in order. GOWA discards microphone frames before acceptance
   and drops old frames if a queue fills. A missing or disconnected browser,
   an invalid frame or 30 seconds without microphone frames ends the call.

### Browser video protocol

Video uses a second WebSocket alongside the required [audio stream](#browser-audio-protocol).
Configure the reverse proxy to upgrade `/ws`, `/call/audio` and `/call/video`
under the same base path. Keep the call tokens out of URLs, logs and storage.

1. Check `results.video_calls` before requesting video. The `call.offer`
   webhook may include `payload.video: true` even for an unsupported offer.
   Check `GET /call/status` on the ringing device. The answer's `video` flag
   must match `results.video` exactly. An omitted flag means `false`. Decline
   an unsupported video offer with `POST /call/reject`, unless
   `payload.is_call_ended` is true.
2. After getting user permission, send one of the following JSON bodies
   with `X-Device-Id`. Leave `test_tone` off.

   | Endpoint | JSON body |
   | --- | --- |
   | `POST /call/start` | `{"target":"+15550100101","browser_audio":true,"video":true}` |
   | `POST /call/answer` | `{"call_id":"CALL_ID","browser_audio":true,"video":true}` |

3. Use `results.call_id` and the same device slot to attach both sockets
   within 15 seconds. Open `/call/video?device_id=...&call_id=...` with the same
   authentication and origin as `/call/audio`. Within five seconds of each
   upgrade, send its one-use token as plain text. Use `results.video_token`
   for video and `results.audio_token` for audio. Only start and answer issue
   these tokens. Wait for `ready` on each socket before sending that stream.
4. Start sending video after acceptance (`connecting` or `active`) at 15
   frames per second. In either direction, each binary message starts with
   one orientation byte (`0`, `1`, `2` or `3` clockwise
   quarter turns), followed by a single H.264 Annex B access unit of up to
   180 KiB (184,320 bytes, excluding the orientation byte). Send an IDR
   frame when the server sends the text message `keyframe`. Send the same
   text when your decoder needs a new IDR from the peer. The server
   rate-limits these requests and ignores them before acceptance. The dashboard
   uses H.264 Constrained Baseline (`avc1.42E01E`) at 640 × 360 and sends
   parameter sets in the Annex B stream.
5. Keep both sockets open while the camera is paused. Respond to video
   WebSocket pings and continue sending audio or silence every 60 ms.
   Closing either socket or sending an invalid frame ends the browser call.

## Test a call

Use the same `X-Device-Id` and credentials throughout. Send JSON bodies with
`Content-Type: application/json`.

| Action | Request | JSON body |
| --- | --- | --- |
| Place a call | `POST /call/start` | `{"target":"+15550100101","test_tone":true}` |
| Inspect the selected device | `GET /call/status` | None |
| Answer an incoming call | `POST /call/answer` | `{"call_id":"CALL_ID","test_tone":true}` |
| Decline a ringing call | `POST /call/reject` | `{"call_id":"CALL_ID","caller_jid":"15550100101@s.whatsapp.net"}` |
| Cancel an outgoing call or end an answered call | `POST /call/hangup` | `{"call_id":"CALL_ID"}` |

For an outgoing call, take `results.call_id` from the start response. For an
incoming call, match `payload.call_id` from `call.offer` to the ringing call in
`/call/status`. Use the webhook's `payload.from` as `caller_jid` when declining.
Skip an offer with `payload.is_call_ended: true`, because that call is already over.
GOWA never auto-answers. Automatic retries of `/call/start` can place another
call after the previous call ends. Check the device status first.

Without browser audio the server sends silence by default. Setting `test_tone` to true plays two
short beeps after acceptance. Ask the peer to confirm both beeps and speak
for several seconds. Use `test_tone` alone. GOWA counts decoded frames in
memory and leaves recording off by default.

## Automate playback and recording

1. Set `media_control` to true on `POST /call/start` or `POST /call/answer`.
   A standalone client can send `{"target":"+15550100101","media_control":true}`.
   Include `browser_audio: true` only when also using the browser socket.
2. Keep `results.call_id` and `results.media_token` from that response.
   Send the token as `X-Call-Token` with the same device and authentication
   on every media command and recording download. Keep it out of URLs and
   logs. The status response never includes tokens.
3. Use the following actions with `POST /call/media`. Include `call_id` in
   every request. Use JSON or multipart form data for commands without files.

| Action | Additional input | Behavior |
| --- | --- | --- |
| `play` | Multipart file named `audio` | Queue a single clip. Playback waits for acceptance and replaces the microphone while playing. |
| `stop_playback` | None | Clear the clip and resume microphone input or silence. |
| `start_recording` | `"consent":true` | Record both channels after acceptance. Confirm consent with all participants first. |
| `stop_recording` | None | Finalize the WAV without ending the call. |
| `discard_recording` | None | Remove the finished WAV. This also works after hangup. |

For example, send `{"action":"start_recording","call_id":"CALL_ID","consent":true}`
after the call reaches `connecting` or `active`. Poll `GET /call/status` for
`playing`, `recording` and `recording_ready`. Omitted flags are false.
When ready, fetch `GET /call/recording?call_id=CALL_ID` with the media token.
The response is a stereo 16 kHz PCM16 WAV. The left channel contains the local
microphone or clip and the right channel contains the remote participant.

Playback requires FFmpeg on the server. GOWA uses `/usr/bin/ffmpeg` on Linux
and the standard Homebrew bin directory on macOS. For Windows or custom
installations, set `GOWA_CALL_FFMPEG_PATH` in the server environment to the
absolute executable path. On Unix, only the owner may have write access to
the resolved executable and its containing directory.

Upload WAV or MP3 data up to 120 seconds
and 8 MiB, subject to the server's smaller audio upload limit. File paths and
remote URLs are unsupported. Stop an existing clip before starting another.

Recording ends after five minutes of audio, on manual stop, or at hangup.
Each device keeps one completed WAV in memory for up to ten minutes. A new
completed recording replaces it. Discard the current recording before starting
another on the same call. Device disconnect, logout or server restart clears
the recording. No recording is written to `/statics` or stored in chat history.

## Interpret the result

| `results.state` | Meaning |
| --- | --- |
| `idle` | The client has no current or recently ended call. |
| `calling` | The device is placing an outbound call or waiting for acceptance. |
| `ringing` | An incoming call is available to answer or reject. Check `video` before answering. |
| `connecting` | The peer accepted or GOWA sent an answer. Media is still pending. |
| `active` | GOWA received decoded audio or an H.264 access unit. |
| `ended` | The last call ended. Its counters remain until the next call or disconnect. |

`received_frames` counts decoded audio frames delivered after acceptance.
`received_video_frames` counts received H.264 access units. An omitted count
means zero. Neither `active` nor this counter confirms that the browser
decoded and displayed the video or that the peer saw your camera.
`audio_detected` becomes true when a sample exceeds 1% of full scale in
either direction. Noise can trigger it. Only the peer can confirm playback.
A call that nobody answers within one minute expires. An answered call gets
another minute to reach `active`. An unanswered incoming call expires locally so
other devices can keep ringing.

### Find out why a call ended

Send `GET /call/status?details=true` to add a `details` object. It is opt-in
because published Go SDKs reject unknown fields in this response. The SDK
methods have no argument for it, so call the endpoint directly. No other
call endpoint returns it. The object is absent while the state is `idle`.

```json
{
  "end_reason": "server_error",
  "end_code": "463",
  "media": {
    "packets_sent": 0,
    "packets_received": 0,
    "auth_failures": 0,
    "unknown_payloads": 0,
    "late_audio": 0,
    "decode_failures": 0
  }
}
```

`end_reason` appears once the call has ended. The first cause wins. A worker
timeout reports `worker_failed` only if GOWA has no earlier cause. A local
hangup, rejection, call expiry or browser disconnect keeps its own reason
even if the worker times out during cleanup. Late replies cannot change it.
Treat a value you do not know like `unknown`, since later versions can add more.

| `end_reason` | Meaning |
| --- | --- |
| `local_hangup` | Ended through `POST /call/hangup`. |
| `local_reject` | Declined through `POST /call/reject`. |
| `no_answer` | Nobody answered within one minute. |
| `no_media` | The call was answered, but no audio or video arrived before the one-minute deadline or an earlier end reported by a legacy worker. |
| `browser_disconnected` | The browser never attached, or its audio or video socket closed. |
| `signaling_failed` | GOWA could not send call signaling to WhatsApp. |
| `worker_failed` | The voice worker crashed, stalled or broke the protocol. |
| `peer_ended` | The other party or WhatsApp ended the call. |
| `declined` | The callee declined an outgoing call. |
| `server_error` | WhatsApp refused the call, for example with 463. |
| `relay_refused` | The media relay rejected the call's allocation. |
| `relay_timeout` | No media relay answered in time. |
| `media_lost` | The media connection went silent or closed. |
| `unsupported_media` | The other party chose a codec the worker lacks. |
| `unknown` | The call ended without a known cause. |

`end_code` is WhatsApp's own reason or error code, when there is one. For
`peer_ended` it can be `timeout`, `accepted_elsewhere` or `rejected_elsewhere`,
as in the [call webhooks](webhook-payload.md#call-events). GOWA keeps up to 64
letters, digits, dots, dashes and underscores of it.

`media` holds counters from the worker. It updates about every ten seconds
during a call and once more when the call ends. Worker v0.2.0 and earlier send no
counters, so `media` is absent. They send no end reason either, so GOWA infers
one from the last call event and never reports `relay_refused`, `relay_timeout`
or `unsupported_media`. If an older worker ends an answered call without a
final signaling event, GOWA reports `no_media` until it receives the first
audio or video frame after the answer. After that it reports `media_lost`.

The details of the last call stay readable while the worker is unavailable,
for example after a crash. A disconnect or logout clears them together with
the last call.

The server log has one `Voice call ended` line per call with the call ID, reason,
code and counters. A call that could not be placed logs its cause as
`Could not place voice call`, while the API keeps its general error message.

Starting with worker v0.2.2, two values in that log line help diagnose gaps in
speech. They appear only in the log. If they stay zero and empty, check
`results.voip.version` in `GET /app/info`. Older workers omit both values.

- `MissingAudio` counts audio packets that had not arrived when a later one did. Each is
  usually 60 ms of speech. A packet that arrives out of order counts here and in `LateAudio`.
- `DecodeError` says why the last packet in `DecodeFailures` was rejected, for example
  `unsupported_frame-70-pt120-len63`. It holds the first byte, the RTP payload type and
  the length in bytes, and no audio.

The plugin routes are absent when disabled. Using `video: true` without
`browser_audio: true` or with `test_tone: true` returns HTTP 400. A missing
call on the selected device returns HTTP 404. A busy slot, an invalid
transition, an answer that mismatches the offer, an unavailable call mode
or a proxied connection returns HTTP 409. The existing call log still lists
incoming offers only.
