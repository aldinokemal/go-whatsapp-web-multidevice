#!/bin/sh
# Run with a local candidate only. Never start the generated Compose service.
set -eu
image=${1:?usage: sh docker/cli-smoke.sh LOCAL_IMAGE}
docker image inspect "$image" >/dev/null
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/gowa-cli.XXXXXXXX")
storages=
statics=
server=
cleanup() {
	status=$?
	if [ -n "$server" ]; then docker rm -f "$server" >/dev/null || status=1; fi
	if [ -n "$storages" ]; then docker volume rm "$storages" >/dev/null || status=1; fi
	if [ -n "$statics" ]; then docker volume rm "$statics" >/dev/null || status=1; fi
	rm -rf "$work" || status=1
	exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

run() {
	docker run --pull=never --rm --network none "$@"
}

version=$(run --user gowauser --entrypoint /app/whatsapp "$image" version)
[ "$(run --user gowauser --entrypoint /usr/local/bin/gowa "$image" version)" = "$version" ]
case "${image##*:}" in
	v[0-9]*)
		[ "${image##*:}" = "v$version" ] || { echo "Image tag and binary version differ" >&2; exit 1; }
		;;
esac

# Bootstrap with the host identity. Keep credentials out of argv and logs.
mkdir "$work/project"
cd "$work/project"
bootstrap() {
	run --user "$(id -u):$(id -g)" --entrypoint /app/whatsapp \
		-v "$(pwd -P):/work" -w /work "$image" setup --json --target compose "$@"
}

echo "Checking Compose preview, apply and replay"
report=$(bootstrap)
echo "$report" | grep -q '"code":"SETUP_READY"'
[ -z "$(ls -A)" ]
report=$(bootstrap --apply)
echo "$report" | grep -q '"code":"SETUP_CREATED"'
[ "$(ls -A | wc -l)" -eq 2 ]
for file in .env compose.gowa.yaml; do
	[ -r "$file" ]
	ls -ldn "$file" | awk -v uid="$(id -u)" '$1 != "-rw-------" || $3 != uid {exit 1}'
done
grep -Fqx "    image: ghcr.io/aldinokemal/go-whatsapp-web-multidevice:v$version" compose.gowa.yaml
before=$(cksum .env compose.gowa.yaml)
report=$(bootstrap --apply)
echo "$report" | grep -q '"code":"UNCHANGED"'
[ "$before" = "$(cksum .env compose.gowa.yaml)" ]
docker compose -f compose.gowa.yaml config --quiet

# Explicit mounts work on engines that ignore --volumes-from. Docker allocates
# fresh volume names so host ownership emulation cannot hide container chowns.
storages=$(docker volume create)
statics=$(docker volume create)
with_volumes() {
	access=$1
	shift
	docker run --pull=never --network none -v "$storages:/app/storages:$access" \
		-v "$statics:/app/statics:$access" "$@"
}
with_volumes rw --rm --entrypoint sh "$image" -ec '
	for d in /app/storages /app/statics; do
		echo untouched > "$d/sentinel"
		chmod 0640 "$d/sentinel"
	done'
snapshot() {
	with_volumes ro --rm --entrypoint sh "$image" -ec '
		for d in /app/storages /app/statics; do
			[ "$(ls -A "$d")" = sentinel ]
			stat -c "%n %u %g %a" "$d" "$d/sentinel"
			cksum "$d/sentinel"
		done'
}

echo "Checking Doctor on read-only and writable volumes"
before=$(snapshot)
for mode in ro rw; do
	report=$(with_volumes "$mode" --rm --env-file .env "$image" doctor --json)
	echo "$report" | grep -q '"next_action":"verify_server"'
	report=$(with_volumes "$mode" --rm --env-file .env "$image" --port 3000 doctor --json)
	echo "$report" | grep -q '"next_action":"verify_server"'
	report=$(with_volumes "$mode" --rm --env-file .env "$image" --os rest doctor --json)
	echo "$report" | grep -q '"next_action":"verify_server"'
	[ "$before" = "$(snapshot)" ]
done

echo "Checking default REST startup and ownership repair"
server=$(with_volumes rw -d \
	--env-file .env -e APP_UI_ENABLED=false -e APP_UI_AUTO_UPDATE=false "$image")
tries=0
until docker exec --user gowauser "$server" wget -q -T 1 -O /dev/null http://127.0.0.1:3000/health; do
	tries=$((tries + 1))
	[ "$tries" -lt 30 ] && [ "$(docker inspect -f '{{.State.Running}}' "$server")" = true ] || exit 1
	sleep 1
done
docker exec --user gowauser "$server" sh -ec '
	owner="$(id -u):$(id -g)"
	for path in /proc/1 /app/storages/sentinel /app/statics/sentinel /app/statics/qrcode /app/statics/senditems /app/statics/media; do
		[ "$(stat -c "%u:%g" "$path")" = "$owner" ]
	done'
echo "CLI smoke passed"
