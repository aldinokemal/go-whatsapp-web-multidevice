# Web dashboard

The dashboard is a separate project, [aldinokemal/gowa-ui](https://github.com/aldinokemal/gowa-ui), released as one
self-contained file, `gowa-ui.html`. The server downloads the latest release at startup and checks for updates every
three hours. It verifies the SHA-256 digest, caches the file under `storages/ui/` and serves it at `/` behind Basic Auth.

| Setting                  | Default              | Purpose                                                             |
|--------------------------|----------------------|---------------------------------------------------------------------|
| `APP_UI_ENABLED`         | `true`               | Serve the dashboard at `/`; `false` returns a JSON banner (API-only) |
| `APP_UI_AUTO_UPDATE`     | `true`               | Download/refresh from GitHub; disable for air-gapped deployments     |
| `APP_UI_REPO`            | `aldinokemal/gowa-ui` | Repository the updater follows. It always uses the latest release and does not pin a version |
| `APP_UI_ASSET_NAME`      | `gowa-ui.html`       | Release asset filename to download                                   |
| `APP_UI_UPDATE_INTERVAL` | `3h`                 | How often to check `releases/latest`                                 |
| `APP_UI_GITHUB_TOKEN`    | (empty)              | Optional token to raise the GitHub API rate limit                    |
| `APP_UI_ASSET_SHA256`    | (empty)              | Supply-chain pin: refuse any dashboard whose SHA-256 differs         |

## Pin a build

The release digest proves that the download matches what GitHub advertises. It does not prove who published it.
If you audit a specific build, you can:

- Set `APP_UI_ASSET_SHA256` to its digest. This is the only setting that pins an exact build. Each release includes a `.sha256` file.
- Point `APP_UI_REPO` at a fork you control. The updater still follows that repository's latest release.
- Seed the cache yourself and turn off automatic updates, as described below.

## Servers without internet access

Save a downloaded `gowa-ui.html` as `storages/ui/index.html` and set `APP_UI_AUTO_UPDATE=false`.

You can also host the dashboard on any static server and enter this server's URL when it loads. See the
[gowa-ui README](https://github.com/aldinokemal/gowa-ui#how-to-use-it) for the settings your GOWA server needs.
