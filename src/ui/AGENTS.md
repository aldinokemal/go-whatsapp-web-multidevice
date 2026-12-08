# Transport adapters

`rest/`, `mcp/`, and `websocket/` parse transport inputs and delegate to domain
usecases. REST and MCP share the `rest` process and device manager.

## REST and websockets

- `rest/<domain>.go` registers routes with `InitRest*`. Parse bodies/files and use
  the existing `utils.ResponseData` success envelope (`Status: 200`, `Code: "SUCCESS"`).
- Device operations belong behind `DeviceMiddleware`; management routes sit
  outside it. Pass `whatsapp.ContextWithDevice(c.Context(), getDeviceFromCtx(c))`
  to device-bound usecases. Browser websockets select a device with `?device_id=`.
- Route/auth order lives in `../cmd/rest.go`. Chatwoot webhooks are mounted before
  Basic Auth and reject calls when the effective secret is empty, unless
  `CHATWOOT_WEBHOOK_ALLOW_UNSIGNED` is set. A device config's own
  `webhook_secret` replaces it for that device on both endpoints: call
  `chatwootWebhookRouteGate` with the final route before acting on a webhook. Mount
  `ChatwootWebhookReplayGuard` in front of the webhook routes: it remembers a signed
  request only once the whole handler chain answered 2xx, so answer non-2xx for a
  delivery that must be sent again. Keep manual
  sync/config routes authenticated and preserve webhook device routing and echo guards.
  New public routes need an explicit public contract, such as a health check or webhook.

- Preserve route scope: `/app/devices` needs a resolvable device and then lists
  session summaries for all slots. `/devices` and `/chatwoot/configs` are
  administrative lists outside `DeviceMiddleware`. Keep their existing auth gates.

## MCP

- `mcp/<domain>.go` defines tools/handlers and registers them via `Add*Tools`.
  The consolidated `whatsapp_send`, `whatsapp_schedule`, `whatsapp_message`,
  `whatsapp_chat`, `whatsapp_group`, `whatsapp_app`, `whatsapp_newsletter`, and
  `whatsapp_user` tools dispatch on `type` or `action`.
  MCP send arguments cover a subset of REST DTOs; validate types and preserve result formats.
- Resolve device-bound calls with `resolveDeviceContext` in `mcp/device.go`:
  explicit `device_id` overrides the device injected by `mcp/route.go` from
  `X-Device-Id`. An empty header may resolve the default/only device at the HTTP
  layer. If no device reaches the tool, resolution returns an error.
- Keep streaming disabled in the Fiber adaptor: an idle GET SSE connection can
  retain a goroutine/connection until shutdown. `mcp/route.go` mounts POST and DELETE.
- For authentication changes, read [MCP OAuth](../../docs/mcp-oauth.md) and
  `../cmd/mcp_oauth.go`. OAuth-protected MCP mounts before global Basic Auth;
  when OAuth is disabled, MCP uses the ordinary authenticated router.

For equivalent list operations, compare REST `results` with MCP
`structuredContent` and its JSON text fallback on the same device. Include
omitted size, explicit 25, continuation and an empty page. See
[the transport test](../cmd/list_pagination_test.go).

Use the relevant handler tests, Fiber's `app.Test`, or MCP tool tests for changed
routing, auth, parsing, and device resolution behavior.
