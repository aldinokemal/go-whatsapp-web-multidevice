#!/bin/sh
set -e

# Only REST needs writable mounts. Ask the CLI to parse non-default
# invocations so flag values like "--os rest" cannot trigger a chown.
if [ "$#" -ne 1 ] || [ "$1" != rest ]; then
	if ! su-exec gowauser /app/whatsapp __docker-rest "$@"; then
		exec su-exec gowauser /app/whatsapp "$@"
	fi
fi

# Bind mounts are often root-owned on the host; the app runs as gowauser and SQLite
# needs write access (DB + WAL). Fix ownership at start (requires container root).
for d in /app/storages /app/statics /app/statics/qrcode /app/statics/senditems /app/statics/media; do
	[ -d "$d" ] || mkdir -p "$d"
	chown -R gowauser:gowa "$d" 2>/dev/null || true
done

# An empty Compose env_file value must not hide the bundled executable.
export WHATSAPP_VOIP_PLUGIN_PATH="${WHATSAPP_VOIP_PLUGIN_PATH:-/opt/gowa-voip/worker}"
exec su-exec gowauser /app/whatsapp "$@"
