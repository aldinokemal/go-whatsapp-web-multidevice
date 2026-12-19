# Transport adapters

`rest/`, `mcp/`, and `websocket/` parse transport inputs and delegate to domain
usecases. REST and MCP share the `rest` process and device manager.

## REST and websockets

- `rest/<domain>.go` registers routes with `InitRest*`. Parse bodies/files and use
  the existing `utils.ResponseData` success envelope (`Status: 200`, `Code: "SUCCESS"`).
- Device operations belong behind `DeviceMiddleware`; management routes sit
  outside it. Pass `c.Context()` through directly. The middleware already sets
  the device. Only text and file sends opt in via `ContextForChatwootRESTSend`.
  Browser websockets select a device with `?device_id=`.
  Only exact, nonempty slot matches receive device events. Startup injects
  `whatsapp.NotifyDeviceEvent` for bounded notifications. Webhook events
  (`WEBHOOK_EVENT`) reach a socket only when it lists them in `?events=` or `*`. Never log event
  bodies or pairing credentials. `FETCH_DEVICES` replies only to the requester.
- Blast is REST-only under `/send/blasts`, behind device middleware. Accept one
  `recipients_csv` file and at most one matching media upload. CSV-only preview
  discovers columns. A paired full preview returns an opaque `sender_ref`.
  Only create accepts this optional precondition. The dashboard compares it
  with the selected device's registry reference before consent, then echoes
  it on create. Keep `blast_sends` and OpenAPI in sync. Percent-decode the
  device header while preserving literal plus signs and whitespace. Reject
  empty or repeated Idempotency-Key headers on Blast. On earlier REST routes
  a raw plus still represents a space. Use `%20` and `%2B` across both.
  Preserve the default list response for strict v10.2 clients. Include sender
  references only on `GET /devices?include_sender_ref=true` and device detail.
- Keep `labels` out of REST chat lists and message `chat_info` unless
  `include_labels=true`. Go SDK v10.6.0 rejects the extra field. The
  `label_id` filter works independently. MCP requests labels on both reads.
- Use the runtime `voip` status in `/app/info` for voice availability. Older
  clients still use the `voice_calls` and `call_media` booleans. Native reject
  and logs remain independent of the worker.
- Voice calls use the same trusted-origin and authentication checks as `/ws`.
  `CALL_INCOMING` prompts a status refresh. Keep `/call/audio` separate from
  the event hub. Gate H.264 controls on `video_calls`. Require explicit
  video opt-in on start and answer and a separate `video_token` on
  `/call/video`. Both browser sockets belong to the same call. For each,
  require an exact slot and accept its single-use token only
  in the first text frame. After that the video socket accepts only the
  text `keyframe`, a throttled request for a peer IDR. Any other text ends
  the call. Use the separate `X-Call-Token` header for media
  commands and WAV downloads. Never log tokens or media. See
  [voice calls](../../docs/voice-calls.md).
- Use `webhookFields` for device registration and webhook responses. Never return
  signing secrets or custom headers. Omission in a PATCH preserves credentials
  only while the destination stays the same. Prefer a JSON body for pairing
  phone numbers when `/app/info` advertises `login_code_body`.
- Route/auth order lives in `buildApp` in `../cmd/rest.go`. Use Fiber's `app.Test`
  with injected services for route-order tests. Disable UI updates, point OAuth
  storage at a temporary file, and call `app.Shutdown()` during cleanup.
- Keep `/statics` public by default. With `APP_STATICS_REQUIRE_AUTH`, apply Basic
  Auth after CORS and before serving files. Keep `results.statics_require_auth`
  in `/app/info` in sync and disable the file shortcut in `pkg/utils/safe_http.go`.
  Read downloaded media through `mediastore.OpenStatic` or `mediastore.OpenMedia`.
  Preserve MIME sniffing and attachment handling regardless of object metadata.
- Chatwoot webhooks are mounted before
  Basic Auth and reject calls when the effective secret is empty, unless
  `CHATWOOT_WEBHOOK_ALLOW_UNSIGNED` is set. A device config's own
  `webhook_secret` replaces it for that device on both endpoints: call
  `chatwootWebhookRouteGate` with the final route before acting on a webhook. Mount
  `ChatwootWebhookReplayGuard` in front of the webhook routes: it remembers a signed
  request only once the whole handler chain answered 2xx, so answer non-2xx for a
  delivery that must be sent again. Keep manual
  sync/config routes authenticated and preserve webhook device routing and echo guards.
  New public routes need an explicit public contract, such as a health check or webhook.

## MCP

- `mcp/<domain>.go` defines tools/handlers and registers them via `Add*Tools`.
  The consolidated `whatsapp_send`, `whatsapp_schedule`, `whatsapp_message`,
  `whatsapp_chat`, `whatsapp_group`, `whatsapp_app`, and `whatsapp_user` tools dispatch on `type` or `action`.
  MCP send arguments cover a subset of REST DTOs; validate types and preserve result formats.
- `whatsapp_chat.list_contacts` and `whatsapp_user.my_contacts_detailed` use
  separate, typed subsets of the user service. Keep blocklist operations REST only.
- `whatsapp_chat.delete` removes local history as well as the linked chat. Keep
  it under the separate, opt-in `whatsapp:delete_chat` scope. Keep `whatsapp_user.set_privacy` under the
  opt-in `whatsapp:privacy` scope so older manage grants do not gain it. Use `whatsapp:send` for `whatsapp_message.poll_vote`
  and `whatsapp:manage` for profile About and group membership settings.
- Map every new tool action to an OAuth scope in `mcp/scopes.go`;
  `TestEveryToolActionHasAScope` fails for unmapped or stale actions, and an
  unmapped action is denied to OAuth tokens. When an argument widens what an
  action does, require the extra scope in `argumentScope` (for example
  `add_participants` with `send_invite` also needs `whatsapp:send`).
- Resolve device-bound calls with `resolveDeviceContext` in `mcp/device.go`:
  explicit `device_id` overrides the device injected by `mcp/route.go` from
  `X-Device-Id`. An empty header may resolve the default/only device at the HTTP
  layer. If no device reaches the tool, resolution returns an error.
- Keep streaming disabled in the Fiber adaptor: an idle GET SSE connection can
  retain a goroutine/connection until shutdown. `mcp/route.go` mounts POST and DELETE
  plus GET so mcp-go rejects SSE probes with 405 before REST device middleware.
- For authentication changes, read [MCP OAuth](../../docs/mcp-oauth.md) and
  `../cmd/mcp_oauth.go`. OAuth-protected MCP mounts before global Basic Auth;
  when OAuth is disabled, MCP uses the ordinary authenticated router.
  Keep `BrowserOriginGuard` and `IdempotencyKey` on both paths. Pass
  `c.Context()` through `adaptor.HTTPHandlerWithContext` and copy the validated
  key from `adaptor.LocalContextFromHTTPRequest` into the MCP request context
  without losing the OAuth grant or Basic Auth identity.

Use the relevant handler tests, Fiber's `app.Test`, or MCP tool tests for changed
routing, auth, parsing, and device resolution behavior.
