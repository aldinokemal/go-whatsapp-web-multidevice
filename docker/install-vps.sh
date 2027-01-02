#!/bin/sh
# Install GOWA with HTTPS on a new Ubuntu or Debian server. Run as root:
#   sh install-vps.sh [--domain NAME] [--admin-user USER] [--admin-password PASSWORD]
# Without a domain, the dashboard uses the server's public IPv4 address.
# Run it again to continue a failed installation or to change the domain.
set -eu

root=/opt/gowa
image=ghcr.io/aldinokemal/go-whatsapp-web-multidevice:latest

fail() {
	echo "$*" >&2
	exit 1
}

# Count bytes outside the set, because command substitution drops newlines.
only() {
	[ "$(printf %s "$1" | LC_ALL=C tr -d "$2" | wc -c)" -eq 0 ]
}

check_domain() {
	{ only "$1" 'a-z0-9.-' && [ "${#1}" -le 253 ] &&
		echo "$1" | grep -Eq '^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$'; } ||
		fail 'Use a domain such as wa.example.com, without https:// or a path.'
}

check_login() {
	{ [ -n "$1" ] && only "$1" 'A-Za-z0-9._@+-'; } ||
		fail 'The admin user can contain only letters, numbers and . _ @ + -'
	# GOWA separates accounts with commas. Quotes and backslashes would change the stored value.
	case $2 in
	*[,\'\\]*) fail 'The admin password cannot contain a comma, single quote or backslash.' ;;
	esac
	{ [ "${#2}" -ge 8 ] && only "$2" '!-~'; } ||
		fail 'Use an admin password of at least 8 characters, without spaces or accents.'
}

public_address() {
	found=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
	case $found in
	'' | 10.* | 127.* | 169.254.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].* | \
		100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*)
		fail 'This server has no public IPv4 address of its own. Use --domain NAME.'
		;;
	esac
	echo "$found"
}

check_ports() {
	# Caddy also uses UDP port 443 for HTTP/3.
	used=$(ss -lntuH | awk '{print $5}')
	for port in 80 443 3000; do
		if echo "$used" | grep -q ":$port\$"; then
			fail "Port $port is already in use. Stop that service or use another server."
		fi
	done
}

install_docker() {
	echo 'Installing Docker...'
	script=$(mktemp)
	curl -fsSL --proto '=https' -o "$script" https://get.docker.com
	sh "$script" </dev/null
	rm -f "$script"
}

write_caddyfile() {
	{
		# Failed requests would log WebSocket credentials, which are part of the URL.
		printf '{\n\tadmin off\n\tlog {\n\t\texclude http.log http.handlers\n\t}\n}\n'
		echo "https://$1 {"
		# Let's Encrypt issues certificates for IP addresses only with this profile.
		case $1 in
		*[a-z]*) ;;
		*) printf '\ttls {\n\t\tissuer acme {\n\t\t\tprofile shortlived\n\t\t}\n\t}\n' ;;
		esac
		printf '\treverse_proxy 127.0.0.1:3000\n}\n'
	} >"$root/Caddyfile"
}

write_compose() {
	cat >"$root/compose.vps.yaml" <<-EOF
		services:
		  gowa:
		    restart: unless-stopped
		    env_file:
		      - $root/admin.env
		    # Caddy's requests arrive from Docker's own network. Port 3000 stays on loopback.
		    environment:
		      APP_TRUSTED_PROXIES: 10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
		  caddy:
		    image: caddy:2.11-alpine
		    restart: unless-stopped
		    network_mode: host
		    volumes:
		      - $root/Caddyfile:/etc/caddy/Caddyfile:ro
		      - caddy_data:/data
		volumes:
		  caddy_data:
	EOF
}

compose() {
	docker compose -p gowa-vps -f "$root/app/compose.gowa.yaml" -f "$root/compose.vps.yaml" "$@" </dev/null
}

serve() {
	write_caddyfile "$1" && compose up -d --no-deps --force-recreate caddy
}

wait_ready() {
	# A domain can still point to another server, so connect to this one.
	case $1 in
	*[a-z]*) set -- --resolve "$1:443:127.0.0.1" "https://$1/health" ;;
	*) set -- "https://$1/health" ;;
	esac
	tries=0
	until [ "$(curl -fsS --noproxy '*' --max-time 5 "$@" 2>/dev/null)" = OK ]; do
		tries=$((tries + 1))
		[ "$tries" -lt 60 ] || return 1
		sleep 2
	done
}

main() {
	domain=
	user=
	password=
	while [ $# -gt 0 ]; do
		case $1 in
		--domain | --admin-user | --admin-password)
			case ${2:-} in '' | --*) fail "$1 needs a value." ;; esac
			;;
		*) fail 'Unknown option. Use --domain NAME, --admin-user USER or --admin-password PASSWORD.' ;;
		esac
		case $1 in
		--domain) domain=$(printf %s "$2" | tr '[:upper:]' '[:lower:]') ;;
		--admin-user) user=$2 ;;
		--admin-password) password=$2 ;;
		esac
		shift 2
	done
	[ -z "$domain" ] || check_domain "$domain"
	[ -z "$user" ] || [ -n "$password" ] || fail '--admin-user needs --admin-password.'
	[ -z "$password" ] || check_login "${user:-admin}" "$password"

	[ "$(id -u)" -eq 0 ] || fail 'Run this script as root.'
	id=$(sed -n 's/^ID=//p' /etc/os-release)
	case $id in ubuntu | debian) ;; *) fail 'This script supports Ubuntu and Debian only.' ;; esac

	{ command -v ip && command -v ss; } >/dev/null || fail 'Install the iproute2 package first.'
	exec 9>/run/gowa-install.lock
	flock -n 9 || fail 'Another installation is still running.'

	installed=
	[ ! -e "$root/app/.env" ] || [ ! -e "$root/app/compose.gowa.yaml" ] || installed=1
	login=
	[ -z "$password" ] || login="APP_BASIC_AUTH='${user:-admin}:$password'"
	if [ -n "$installed" ] || [ -e "$root/app/storages" ]; then
		[ -z "$login" ] || [ "$login" = "$(cat "$root/admin.env")" ] ||
			fail 'GOWA is already installed. Its admin login was not changed.'
	fi
	# Without options, a later run keeps the domain. An IP address may have changed.
	current=
	[ ! -e "$root/Caddyfile" ] || current=$(sed -n 's|^https://\(.*\) {$|\1|p' "$root/Caddyfile")
	case $current in *[a-z]*) domain=${domain:-$current} ;; esac
	address=$domain
	[ -n "$address" ] || address=$(public_address)
	[ -e "$root/compose.vps.yaml" ] || check_ports
	if command -v docker >/dev/null; then
		docker compose version >/dev/null 2>&1 || fail 'Docker is installed without Compose v2. Install the Docker Compose plugin first.'
		engine=$(docker version --format '{{.Server.Version}}' 2>/dev/null) || engine=
		engine=${engine%%.*}
		[ "${engine:-0}" -ge 28 ] || fail 'Docker 28 or later must be running. Older versions can expose GOWA without HTTPS.'
	fi

	# A new server can still be installing updates, which blocks apt for a few minutes.
	trap '[ $? -eq 0 ] || echo "Installation did not finish. Wait a few minutes, then run the same command again." >&2' EXIT
	command -v docker >/dev/null || install_docker

	umask 077
	mkdir -p "$root/app"
	chmod 700 "$root" "$root/app"
	if [ -z "$installed" ]; then
		: >>"$root/admin.env"
		[ -z "$login" ] || printf '%s\n' "$login" >"$root/admin.env"
		# An interrupted setup can leave files that block the next one. GOWA creates its storage on the first start.
		[ -e "$root/app/storages" ] || rm -f "$root/app/.env" "$root/app"/.gowa-setup-*
		docker pull "$image" </dev/null
		# Setup reports failures on stdout.
		report=$(docker run --rm --network none --user 0:0 -v "$root/app:/work" -w /work \
			--entrypoint /app/whatsapp "$image" setup --target compose --apply </dev/null) || {
			echo "$report" >&2
			exit 1
		}
	fi
	write_compose
	compose up -d gowa

	echo "Waiting for https://$address ..."
	{ serve "$address" && wait_ready "$address"; } || {
		trap - EXIT
		if [ -n "$domain" ] && [ -n "$current" ] && [ "$current" != "$domain" ]; then
			if serve "$current" && wait_ready "$current"; then
				fail "https://$domain is not reachable yet, so this server keeps using https://$current.
Check that the domain points to this server. Then run this script with --domain again."
			fi
			fail "https://$domain is not reachable yet, and https://$current does not answer either.
To see why, run: docker compose -p gowa-vps logs caddy gowa"
		fi
		fail "GOWA is installed, but https://$address is not reachable yet.
Check that the address points to this server and that ports 80 and 443 are open. Then run this script again.
To see why, run: docker compose -p gowa-vps logs caddy gowa"
	}

	echo "GOWA is ready: https://$address"
	if [ -s "$root/admin.env" ]; then
		echo 'Sign in with the admin user and password you chose.'
	else
		echo 'Sign in as admin. To show the password, run:'
		echo "  sed -n 's/^APP_BASIC_AUTH=admin://p' $root/app/.env"
	fi
}

# The braces keep a download that stops inside this line from running without its options.
{ main "$@"; }
