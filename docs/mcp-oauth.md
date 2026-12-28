# MCP OAuth

GOWA can embed an OAuth 2.1 authorization server for its streamable-HTTP MCP endpoint. This is useful for remote MCP clients such as Claude custom connectors that cannot attach GOWA's existing Basic Auth header themselves.

OAuth is **disabled by default**. When it is enabled:

- Devices without a Device API key accept OAuth access tokens or the existing Basic Auth credentials at `/mcp`.
- All authentication methods use the REST browser origin checks and pass validated `Idempotency-Key` headers to send operations.
- The browser authorization page authenticates against the same `APP_BASIC_AUTH` accounts used by the REST API; there is no second user database.
- GOWA keeps an existing `storages/oauth.db` on upgrade. A new OAuth store defaults to the PostgreSQL `DB_URI` or to `storages/oauth.db` in SQLite mode.
- Existing REST/UI authentication is unchanged.

## Device API keys

For a device with an active [Device API key](../README.md#device-api), configure the MCP
client with `Authorization: Bearer gowa_dev_...`. This works with OAuth enabled or disabled.
The key selects its own device. A conflicting `X-Device-Id` header fails at the HTTP
boundary with `403 ACCESS_DENIED`. The tool's `device_id` argument must also resolve
to the key's slot. GOWA filters `tools/list` and checks the key's scopes on each call.
Forwarding and quoting stored messages require both `whatsapp:read` and `whatsapp:send`.
OAuth-only clients can use `download_media` with `return: "content"` for files up to 5 MiB.
While any Device API key is active, `return: "path"` also supplies a signed `file_url`
for [downloads from the same origin](mcp.md). The `/statics` endpoint requires the
device key or, for an unprotected slot, separate Basic Auth credentials. It does
not accept MCP OAuth tokens.

OAuth consent hides protected devices and the **All devices** option while any registered
device has a key. GOWA checks the selection again on submission. With Basic Auth or OAuth,
`X-Device-Id` supplies a default that the tool's `device_id` argument can override.
`initialize` and `tools/list` require no access to the default device. Each tool call
checks the selected slot against its current policy. A protected slot stays off limits
even through a JID alias or a previously issued or refreshed **All devices** token.
Attempts to use a protected slot through Basic Auth or OAuth, or to exceed a Device API
key's slot or action permissions, return a tool result with `isError: true` and
`ACCESS_DENIED`.

An administrator can rotate a key to invalidate the old credential and keep the device
protected. **Revoking the key restores Basic Auth and any still-valid OAuth grants** for
that device. Revoke unwanted OAuth grants [separately](#revoking-a-grant).

## Configuration

A minimal public deployment without `APP_BASE_PATH` looks like this:

```env
APP_BASIC_AUTH=admin:replace-with-a-strong-password
MCP_ENABLED=true
MCP_OAUTH_ENABLED=true
MCP_OAUTH_ISSUER_URL=https://gowa.example.com
# Optional; defaults to issuer origin + APP_BASE_PATH + /mcp
MCP_OAUTH_RESOURCE_URL=https://gowa.example.com/mcp
```

`MCP_OAUTH_ISSUER_URL` and the canonical MCP resource must be public HTTPS URLs. OAuth-enabled startup fails if `APP_BASIC_AUTH` is empty or the public URL configuration is invalid.

Leave `MCP_OAUTH_DB_URI` empty to use the default. Set it to a separate PostgreSQL URI or a SQLite file URI to override the selection. PostgreSQL uses the same TLS defaults as `DB_URI`. OAuth creates its `oauth_*` tables when first enabled.

Changing stores does not copy existing registrations or grants. Existing default OAuth files stay in use automatically. Point `MCP_OAUTH_DB_URI` at a different store only if you intend to switch. An empty store requires clients to register and authorize again. Before reusing an old store, reconcile it with the current account list as described under [Security model](#security-model).

The equivalent CLI flags are:

```text
--mcp-oauth-enabled
--mcp-oauth-issuer-url
--mcp-oauth-resource-url
--mcp-oauth-db-uri
```

## Claude custom connector

Expose the GOWA MCP resource over HTTPS, then use the canonical MCP URL when adding the custom connector:

```text
https://gowa.example.com/mcp
```

Claude can dynamically register itself with GOWA and start the authorization-code flow. The browser will show GOWA's authorization page; sign in with one of the users from `APP_BASIC_AUTH`. The page displays both the registered client name and the redirect hostname before credentials are submitted.

GOWA implements RFC 7591 Dynamic Client Registration for compatibility with clients such as Claude. DCR is retained by the current MCP specification for backwards compatibility; GOWA does not advertise Client ID Metadata Document support until that mechanism is implemented.

Because registration is unauthenticated, GOWA limits registration documents to 16 KiB, each redirect URI to 2 KiB, new registrations to 40 per hour, and stored dynamic clients to 1,000. Before accepting new clients, GOWA prunes registrations at least 24 hours old that have no active consent ticket, authorization code, or token. These limits persist across restarts. If a deployment still reaches the client cap, remove obsolete rows from `oauth_clients` during a maintenance window. Deleting a client also invalidates its grants and tokens.

## `APP_BASE_PATH`

For a deployment using:

```env
APP_BASE_PATH=/gowa
MCP_OAUTH_ISSUER_URL=https://gowa.example.com/gowa
```

the default canonical resource is:

```text
https://gowa.example.com/gowa/mcp
```

OAuth endpoints are under the issuer path:

```text
https://gowa.example.com/gowa/oauth/authorize
https://gowa.example.com/gowa/oauth/token
https://gowa.example.com/gowa/oauth/revoke
https://gowa.example.com/gowa/oauth/register
```

RFC 8414 and RFC 9728 use **path-insertion** well-known URLs, not `APP_BASE_PATH/.well-known/...` URLs. The reverse proxy must therefore route these root paths to GOWA:

```text
https://gowa.example.com/.well-known/oauth-authorization-server/gowa
https://gowa.example.com/.well-known/oauth-protected-resource/gowa/mcp
```

The MCP `401 Unauthorized` challenge includes the exact protected-resource metadata URL, so conforming clients do not have to guess it.

## Cloudflare / reverse proxies

The configured issuer and resource are the **public** URLs seen by the MCP client, not the container's internal address. For example, do not configure `http://gowa:3000` when the public endpoint is `https://gowa.example.com`.

If Cloudflare Access, an authentication proxy, or a bot challenge sits in front of GOWA, make sure it does not replace the OAuth/MCP responses with its own interactive login or challenge. Claude must be able to reach:

- the RFC well-known metadata paths;
- `<issuer>/oauth/register`;
- `<issuer>/oauth/authorize`;
- `<issuer>/oauth/token`;
- `<issuer>/oauth/revoke`;
- the canonical MCP resource itself.

TLS termination at the reverse proxy is fine; `MCP_OAUTH_ISSUER_URL` and `MCP_OAUTH_RESOURCE_URL` must still describe their externally reachable HTTPS forms.

The authorization form validates the same Basic Auth credentials as the rest of GOWA. Internet-facing deployments should apply per-IP failed-login rate limiting and logging at the reverse proxy for `<issuer>/oauth/authorize`, just as they should for the normal Basic Auth surface.

## Permissions and devices

Each OAuth grant carries explicit permission scopes. GOWA advertises them in `scopes_supported` and in the `scope` parameter of the MCP `401` challenge:

| Scope | Allows |
| --- | --- |
| `whatsapp:read` | Read chats, messages, contacts, groups, channels, schedules, connection status, and download media |
| `whatsapp:send` | Every `whatsapp_send` type (including scheduled sends), message reactions, poll votes, edits and private group invitations (`add_participants` with `send_invite` also needs `whatsapp:manage`) |
| `whatsapp:manage` | Chat settings (archive, pin, read, mute, disappearing timer, history requests), labels (create, edit, add to or remove from chats), message read/played/star/pin flags, group and channel management, push name, profile About, profile photo removal, presence subscription, and pausing, resuming, or cancelling schedules |
| `whatsapp:privacy` | Change the account's privacy settings (`whatsapp_user` `set_privacy`), such as who can see last seen and online status or add the account to groups. Reading them (`my_privacy`) needs only `whatsapp:read` |
| `whatsapp:delete` | Revoke or delete messages, leave groups, remove group members, delete labels |
| `whatsapp:delete_chat` | Delete a conversation across the account’s linked devices and remove its local history |
| `whatsapp:session` | Log in with a QR or pairing code, log out, reconnect |

Label deletion joins `whatsapp:delete`, so grants that already hold it can delete labels; label creation, edits and chat labels need `whatsapp:manage`.

Existing `whatsapp:manage` grants cannot change privacy settings. To allow it, authorize the client again and select **Change privacy**.

GOWA v10.5.0 adds `whatsapp:delete_chat`. Existing grants keep their original permissions. To allow chat deletion, authorize the client again and select **Delete chats**.

Authorization takes two steps. The first page asks only for an `APP_BASIC_AUTH` username and password. After verification, the consent page lists eligible devices and preselects permissions from the client's request. If it recognizes no permissions, it selects read, send and manage. The user must explicitly select `whatsapp:privacy`, `whatsapp:delete`, `whatsapp:delete_chat` and `whatsapp:session` even if requested. The user can clear unneeded permissions and must select at least one device or, when available, choose **All devices**. That option is off by default and covers current and future devices while they have no Device API key.

Device IDs appear only on the consent step, never to an unauthenticated visitor. The consent step does not resend the password: a single-use consent ticket, stored hashed in the OAuth database for 5 minutes, carries the sign-in and is bound to the request's client, redirect URI, PKCE challenge, and resource. An expired, reused, or mismatched ticket returns to the sign-in step. The token response returns the granted scope string; device limits appear as `device:<path-escaped id>` entries.

For a token with limited scopes:

- `tools/list` omits tools that have no permitted action. A listed tool still documents all its actions. A tool the token can only read with has `readOnlyHint: true`, so clients that ask before writes or deletes can call it without asking.
- A call to an action outside the grant returns a tool error naming the required scope, for example `insufficient scope: whatsapp_message revoke requires whatsapp:delete`. Re-authorize the client with that permission to use it.
- A call that resolves, through `device_id` or `X-Device-Id`, to a device outside the grant returns a tool error.

Basic Auth on `/mcp` keeps full tool access for devices without a Device API key. Grants issued before permission scopes existed carried the all-access `mcp` scope. GOWA revokes them when the OAuth store opens, so those clients must authorize again.

GOWA v9 ignores these scopes and treats any valid token as full access. Before downgrading a v10 server to v9, stop GOWA and revoke the grants in every OAuth store that v9 will use. When PostgreSQL shares a database with other GOWA features, clear only OAuth grants. Deleting the database would also remove WhatsApp sessions and application data.

## Revoking a grant

To disconnect one grant, send a form-encoded `POST` to the issuer's `/oauth/revoke` endpoint with `client_id` and `token`. Use either a current access token or a current refresh token. GOWA revokes every token from that authorization, including rotated tokens. Other grants stay active. The endpoint returns HTTP 200 even for an unknown token or one belonging to a different client, as described in [RFC 7009](https://www.rfc-editor.org/rfc/rfc7009#section-2.2).

## Security model

The implementation intentionally uses opaque tokens rather than JWTs:

- authorization codes, access tokens, and refresh tokens are generated with `crypto/rand`;
- only SHA-256 hashes are persisted;
- authorization codes are single-use and expire after 5 minutes. Replaying a consumed code with the correct client, redirect URI and PKCE verifier revokes the grant's token family ([RFC 6749](https://www.rfc-editor.org/rfc/rfc6749#section-4.1.2)).
- access tokens expire after 1 hour;
- refresh tokens rotate on each use;
- reusing a rotated refresh token revokes the whole token family;
- PKCE with `S256` is mandatory;
- redirect URIs must exactly match the URI registered by the client, except that native loopback-IP clients may change only the port used for their local callback;
- redirect URIs must use HTTPS, except `native` clients, which may use `http` with a loopback IP literal such as `http://127.0.0.1:PORT/callback` or `http://[::1]:PORT/callback`. For Claude Code compatibility, the exact hostname `localhost` is also accepted only with an explicit port; unlike loopback IP literals, a registered `localhost` redirect receives no dynamic-port exception and must match exactly during authorization;
- the OAuth `resource` value is bound to the canonical MCP resource at authorization and checked when access tokens are used; token requests may omit `resource`, in which case the resource bound to the code or refresh-token family is used, while a supplied value must match;
- successful authorization responses include RFC 9207 `iss` for authorization-server mix-up protection.

At REST startup, GOWA revokes pending consent tickets, authorization codes, access tokens, and refresh tokens for usernames absent from `APP_BASIC_AUTH`. This also applies when MCP or OAuth is disabled and the configured OAuth database already exists. An empty account list on a permitted REST-only startup revokes every account's grants. OAuth-enabled startup still requires a valid account configuration.

After GOWA observes a removal, adding the username again requires fresh authorization. During rolling updates, each instance checks grant subjects against its own account list. After the last instance using the old account list stops, start GOWA with the reduced list against each persistent OAuth database before restoring the username. This revokes any grants issued during the rollout. A removal and re-addition between startups leaves GOWA with no record of the change. If the stored grants cannot be reconciled, startup fails before the server accepts requests.

GOWA removes expired authorization codes and tokens during OAuth writes. It keeps a consumed code's hash after expiry while its family has a live token, so replay detection still works after rotation. It keeps a rotated refresh token hash for up to one more refresh-token lifetime (30 days) after expiry while that family has a live token. SQLite can reuse the freed pages. Shrinking the file itself still requires normal SQLite maintenance such as `VACUUM` while GOWA is stopped.

No OAuth token is accepted as authentication for the normal REST/UI routes. OAuth only extends the MCP authentication surface.

## Discovery checks

For a root deployment, an unauthenticated MCP request should return a Bearer challenge pointing at protected-resource metadata:

```bash
curl -i -X POST https://gowa.example.com/mcp
```

Metadata can then be inspected directly:

```bash
curl https://gowa.example.com/.well-known/oauth-protected-resource/mcp
curl https://gowa.example.com/.well-known/oauth-authorization-server
```

The authorization-server metadata advertises authorization-code and refresh-token grants, PKCE `S256`, the registration and revocation endpoints, and the permission scopes.
