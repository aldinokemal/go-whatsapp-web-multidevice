## Test an isolated webhook receiver

Use a dedicated test workflow with customer notifications and other production actions disabled. Supply one HTTP(S) URL through `GOWA_TEST_WEBHOOK_URL` and a separate private signing key through `GOWA_TEST_WEBHOOK_SECRET` in the process environment. Configure the same test key at the receiver. Avoid credentials in URLs and use HTTPS outside an isolated network. A Docker service hostname works on a shared network.

Preview the configuration without making a request.

```sh
whatsapp test webhook --json
```

Only after explicit approval, send one synthetic `gowa.test` POST with the [usual webhook signatures](webhook-payload.md).

```sh
whatsapp test webhook --json --send
```

The CLI ignores production settings, proxies and redirects. It never retries. `WEBHOOK_ACCEPTED` means the receiver returned HTTP 2xx. Verify the workflow result separately. For `WEBHOOK_REJECTED` or `WEBHOOK_UNREACHABLE`, inspect the receiver before trying again. The five-second timeout can expire after the workflow has already acted.
