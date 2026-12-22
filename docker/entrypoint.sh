#!/bin/sh
set -e

# Put the subcommand first to avoid modifying mounted data. For flags first,
# use --entrypoint /app/whatsapp --user gowauser instead.
case "$1" in
	doctor|setup|init|test) exec su-exec gowauser /app/whatsapp "$@" ;;
esac

# Bind mounts are often root-owned on the host; the app runs as gowauser and SQLite
# needs write access (DB + WAL). Fix ownership at start (requires container root).
for d in /app/storages /app/statics /app/statics/qrcode /app/statics/senditems /app/statics/media; do
	[ -d "$d" ] || mkdir -p "$d"
	chown -R gowauser:gowa "$d" 2>/dev/null || true
done

# An empty Compose env_file value must not hide the bundled executable.
export WHATSAPP_VOIP_PLUGIN_PATH="${WHATSAPP_VOIP_PLUGIN_PATH:-/opt/gowa-voip/worker}"
exec su-exec gowauser /app/whatsapp "$@"
