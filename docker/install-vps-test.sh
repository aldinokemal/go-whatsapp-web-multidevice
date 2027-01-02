#!/bin/sh
# Run only in a disposable container, never on a host:
#   docker run --rm -v "$PWD/docker:/src:ro" ubuntu:24.04 sh /src/install-vps-test.sh
# Every command that would change the server is a fake that records its arguments.
# shellcheck disable=SC2016,SC2329 # Literal $ in passwords. check() calls helpers by name.
set -u
[ -f /.dockerenv ] && [ ! -e /opt/gowa ] || { echo "Use a disposable container" >&2; exit 1; }

bin=/tmp/bin
root=/opt/gowa
failed=0
mkdir -p "$bin"
PATH=$bin:$PATH
export PATH

fake() {
	cat >"$bin/$1"
	chmod 755 "$bin/$1"
}
fake docker <<'EOF'
#!/bin/sh
echo "docker $*" >>/tmp/calls
[ "$1 $2" != "compose version" ] || exec test -e /tmp/compose
[ "$1" != version ] || exec cat /tmp/engine
if [ -e /tmp/broken ] && echo "$*" | grep -q "$(cat /tmp/broken)"; then
	echo 'fail setup SETUP_CONFLICT'
	exit 1
fi
case " $* " in
*" setup "*)
	for arg; do case "$arg" in *:/work) dir=${arg%:/work} ;; esac; done
	[ -z "$(ls -A "$dir")" ] || { echo 'fail setup SETUP_CONFLICT'; exit 1; }
	echo 'APP_BASIC_AUTH=admin:generated-secret' >"$dir/.env"
	echo 'services:' >"$dir/compose.gowa.yaml"
	;;
esac
EOF
cp "$bin/docker" /tmp/docker
fake curl <<'EOF'
#!/bin/sh
echo "curl $*" >>/tmp/calls
case "$*" in
*get.docker.com*)
	while [ "$1" != -o ]; do shift; done
	cat /tmp/get-docker >"$2"
	;;
*/health)
	# /tmp/down names an address that does not answer.
	[ ! -e /tmp/down ] || ! echo "$*" | grep -q "$(cat /tmp/down)/health" || exit 7
	cat /tmp/healthy 2>/dev/null
	;;
*) exit 9 ;;
esac
EOF
fake ss <<'EOF'
#!/bin/sh
cat /tmp/listen
EOF
cp "$bin/ss" /tmp/ss
fake ip <<'EOF'
#!/bin/sh
echo "1.1.1.1 via 203.0.113.1 dev eth0 src $(cat /tmp/address) uid 0"
EOF
fake sleep <<'EOF'
#!/bin/sh
EOF

reset() {
	rm -rf "$root"
	: >/tmp/calls
	: >/tmp/listen
	echo 203.0.113.5 >/tmp/address
	touch /tmp/compose
	echo 29.1.0 >/tmp/engine
	echo 'ID=ubuntu' >/etc/os-release
	echo OK >/tmp/healthy
	echo 'cp /tmp/docker /tmp/bin/docker' >/tmp/get-docker
	rm -f /tmp/broken /tmp/down
	cp /tmp/docker "$bin/docker"
	cp /tmp/ss "$bin/ss"
}
install() {
	sh /src/install-vps.sh "$@" >/tmp/out 2>&1 </dev/null
	code=$?
}
check() {
	name=$1
	shift
	if "$@"; then echo "ok   $name"; else
		echo "FAIL $name"
		sed 's/^/     | /' /tmp/out
		failed=1
	fi
}
has() { grep -Fq -- "$2" "$1"; }
lacks() { ! grep -Fq -- "$2" "$1"; }
exits() { [ "$code" -eq "$1" ]; }
mode() { [ "$(stat -c %a "$2")" = "$1" ]; }
# A refused run must not touch the server.
untouched() { [ "$code" -eq 1 ] && [ ! -e "$root" ] && ! grep -q '^docker\|get.docker.com' /tmp/calls; }

reset
install
check 'address: succeeds' exits 0
check 'address: serves the IP over HTTPS' has $root/Caddyfile 'https://203.0.113.5 {'
check 'address: asks for a short-lived certificate' has $root/Caddyfile 'profile shortlived'
check 'address: proxies the loopback port' has $root/Caddyfile 'reverse_proxy 127.0.0.1:3000'
check 'address: keeps the generated login' [ ! -s $root/admin.env ]
check 'address: shows the dashboard' has /tmp/out 'https://203.0.113.5'
check 'address: explains how to read the password' has /tmp/out "$root/app/.env"
check 'address: never prints the password' lacks /tmp/out generated-secret
check 'address: restarts after a reboot' has $root/compose.vps.yaml 'restart: unless-stopped'
check 'address: Caddy has no admin API' has $root/Caddyfile 'admin off'
check 'address: failed requests stay out of the logs' has $root/Caddyfile 'exclude http.log http.handlers'
check 'address: ignores an outbound proxy' has /tmp/calls "--noproxy *"
check 'address: uses its own Compose project' lacks /tmp/calls '-p gowa '
check 'address: private folder' mode 700 $root
check 'address: private project' mode 700 $root/app
check 'address: setup has no network' has /tmp/calls '--network none'
check 'address: checks the address itself' lacks /tmp/calls '--resolve'
check 'address: GOWA trusts HTTPS from Caddy' has $root/compose.vps.yaml 'APP_TRUSTED_PROXIES: 10.0.0.0/8,172.16.0.0/12,192.168.0.0/16'

reset
install --domain WA.example.com
check 'domain: succeeds' exits 0
check 'domain: serves it in lowercase' has $root/Caddyfile 'https://wa.example.com {'
check 'domain: uses the standard certificate' lacks $root/Caddyfile shortlived

reset
install --admin-user boss@example.com --admin-password 'p#a$s";w@rd'
check 'login: succeeds' exits 0
check 'login: stored literally' [ "$(cat $root/admin.env)" = "APP_BASIC_AUTH='boss@example.com:p#a\$s\";w@rd'" ]
check 'login: private file' mode 600 $root/admin.env
check 'login: never printed' lacks /tmp/out 'p#a$s'
check 'login: not passed to Docker' lacks /tmp/calls 'p#a$s'

for password in 'a,bcdefgh' "a'bcdefgh" 'a\bcdefgh' 'a bcdefgh' short 'pässwörd1' 'abcdefgh
ijkl'; do
	reset
	install --admin-password "$password"
	check "password refused: $password" untouched
done
for user in 'a:b' 'a,b' "a'b" ''; do
	reset
	install --admin-user "$user" --admin-password abcdefgh
	check "user refused: $user" untouched
done
reset
install --admin-user boss
check 'user without a password refused' untouched

for domain in 'x;reboot' -bad.com 203.0.113.5 localhost 'https://wa.example.com' '' 'wa.example.com
evil'; do
	reset
	install --domain "$domain"
	check "domain refused: $domain" untouched
done
for options in --domain --unknown '--admin-password --domain' '--domain --admin-user boss'; do
	reset
	# shellcheck disable=SC2086 # Split into separate options.
	install $options
	check "incomplete or unknown option refused: $options" untouched
done

for port in 80 443 3000; do
	reset
	echo "tcp LISTEN 0 511 0.0.0.0:$port 0.0.0.0:*" >/tmp/listen
	install
	check "port $port in use refused" untouched
	check "port $port named" has /tmp/out "$port"
done
reset
echo 'tcp LISTEN 0 511 0.0.0.0:8080 0.0.0.0:*' >/tmp/listen
install
check 'port 8080 is not port 80' exits 0
reset
echo 'udp UNCONN 0 0 0.0.0.0:443 0.0.0.0:*' >/tmp/listen
install
check 'UDP port 443 in use refused' untouched
reset
rm "$bin/ss"
install
check 'unknown port state refused' untouched
check 'unknown port state explained' has /tmp/out iproute2

for address in 10.0.0.4 172.20.0.2 192.168.1.9 100.64.0.7 ''; do
	reset
	echo "$address" >/tmp/address
	install
	check "private address refused: $address" untouched
	check "private address asks for a domain: $address" has /tmp/out --domain
done
reset
echo 10.0.0.4 >/tmp/address
install --domain wa.example.com
check 'private address works with a domain' exits 0

reset
echo 'ID=fedora' >/etc/os-release
install
check 'other systems refused' untouched
reset
setpriv --reuid=65534 --clear-groups sh /src/install-vps.sh >/tmp/out 2>&1 </dev/null
code=$?
check 'other users refused' untouched

reset
rm "$bin/docker"
install
check 'installs Docker when it is missing' exits 0
check 'downloads Docker over HTTPS only' has /tmp/calls '--proto =https'
reset
rm /tmp/compose
install
check 'Docker without Compose refused' exits 1
check 'Docker without Compose changes nothing' [ ! -e $root ]
for engine in 27.5.1 ''; do
	reset
	echo "$engine" >/tmp/engine
	install
	check "Docker Engine refused: $engine" exits 1
	check "Docker Engine changes nothing: $engine" [ ! -e $root ]
done

# Later runs keep the data and the login.
reset
install
before=$(cat $root/app/.env $root/app/compose.gowa.yaml $root/admin.env | cksum)
: >/tmp/calls
echo 'tcp LISTEN 0 511 *:443 *:*' >/tmp/listen
install --domain wa.example.com
check 'rerun: succeeds while its own Caddy listens' exits 0
check 'rerun: changes the address' has $root/Caddyfile 'https://wa.example.com {'
check 'rerun: keeps the project and login' [ "$before" = "$(cat $root/app/.env $root/app/compose.gowa.yaml $root/admin.env | cksum)" ]
check 'rerun: does not set up again' lacks /tmp/calls ' setup '
install
check 'rerun: keeps the domain without options' has $root/Caddyfile 'https://wa.example.com {'
before=$(cat $root/admin.env $root/Caddyfile | cksum)
install --admin-password abcdefgh
check 'rerun: refuses to replace the login' exits 1
check 'rerun: leaves the files alone' [ "$before" = "$(cat $root/admin.env $root/Caddyfile | cksum)" ]

reset
install
echo 203.0.113.77 >/tmp/address
install
check 'rerun: follows a new server address' has $root/Caddyfile 'https://203.0.113.77 {'

reset
rm /tmp/healthy
install --domain wa.example.com
check 'unreachable: fails' exits 1
check 'unreachable: points to the logs' has /tmp/out 'logs caddy'
check 'unreachable: never offers plain HTTP' lacks /tmp/out 'http://'
echo OK >/tmp/healthy
install --domain wa.example.com
check 'unreachable: the same command continues' exits 0

reset
rm /tmp/healthy
install --domain wa.example.com --admin-user boss --admin-password 'p#a$s";w@rd'
check 'unreachable with a login: fails' exits 1
echo OK >/tmp/healthy
install --domain wa.example.com --admin-user boss --admin-password 'p#a$s";w@rd'
check 'unreachable with a login: the same command continues' exits 0
install --domain wa.example.com --admin-user boss --admin-password another-password
check 'unreachable with a login: another password is refused' exits 1

# A new domain that does not work yet must not take the current address offline.
reset
install
echo new.example.com >/tmp/down
install --domain new.example.com
check 'new domain fails: stops' exits 1
check 'new domain fails: keeps the current address' has $root/Caddyfile 'https://203.0.113.5 {'
check 'new domain fails: serves it again' [ "$(grep -c 'force-recreate caddy' /tmp/calls)" -eq 3 ]
check 'new domain fails: says so' has /tmp/out 'keeps using https://203.0.113.5'
rm /tmp/down
install --domain new.example.com
check 'new domain works later' has $root/Caddyfile 'https://new.example.com {'
echo other.example.com >/tmp/down
: >/tmp/calls
install --domain other.example.com
check 'another new domain fails: names the current one' has /tmp/out 'keeps using https://new.example.com'
check 'another new domain fails: checks this server' has /tmp/calls '--resolve new.example.com:443:127.0.0.1'
rm /tmp/healthy
install --domain other.example.com
check 'both addresses fail: stops' exits 1
check 'both addresses fail: does not call the current one active' lacks /tmp/out 'keeps using'
check 'both addresses fail: points to the logs' has /tmp/out 'logs caddy'

for step in 'up -d gowa' caddy; do
	reset
	install
	echo "$step" >/tmp/broken
	install --domain new.example.com
	check "new domain, $step fails: stops" [ "$code" -ne 0 ]
	check "new domain, $step fails: keeps the current address" has $root/Caddyfile 'https://203.0.113.5 {'
done

# An interrupted setup leaves files that block the next one.
reset
install
rm $root/app/compose.gowa.yaml
touch $root/app/.gowa-setup-LEFTOVER
install
check 'partial setup: the same command continues' exits 0
check 'partial setup: is complete' [ -e $root/app/compose.gowa.yaml ]
rm $root/app/compose.gowa.yaml
mkdir $root/app/storages
before=$(cksum <$root/app/.env)
install
check 'missing project file with data: stops' [ "$code" -ne 0 ]
check 'missing project file with data: keeps the login' [ "$before" = "$(cksum <$root/app/.env)" ]
install --admin-password abcdefgh
check 'missing project file with data: refuses another login' [ "$code" -ne 0 ]
check 'missing project file with data: does not store it' [ ! -s $root/admin.env ]

reset
echo pull >/tmp/broken
install --admin-user boss --admin-password abcdefgh
rm /tmp/broken
install
check 'retry without options keeps the chosen login' [ "$(cat $root/admin.env)" = "APP_BASIC_AUTH='boss:abcdefgh'" ]

reset
(
	flock 9
	install
	echo "$code" >/tmp/code
) 9>/run/gowa-install.lock
code=$(cat /tmp/code)
check 'overlapping run refused' untouched

# A domain can still point to another server that answers every request.
reset
echo 'Domain for sale' >/tmp/healthy
install --domain wa.example.com
check 'another server: is not reported as ready' exits 1
check 'another server: checks this server' has /tmp/calls '--resolve wa.example.com:443:127.0.0.1'

# Unexpected failures explain what to do next.
again='Installation did not finish. Wait a few minutes, then run the same command again.'
reset
rm "$bin/docker"
echo 'echo "E: Could not get lock"; exit 100' >/tmp/get-docker
install
check 'Docker install fails: stops' [ "$code" -ne 0 ]
check 'Docker install fails: says what to do' has /tmp/out "$again"
for step in pull setup 'up -d gowa' caddy; do
	reset
	echo "$step" >/tmp/broken
	install --domain wa.example.com --admin-password abcdefgh
	check "$step fails: stops" [ "$code" -ne 0 ]
	case $step in
	caddy) check 'caddy fails: says what to do' has /tmp/out 'Then run this script again.' ;;
	*) check "$step fails: says what to do" has /tmp/out "$again" ;;
	esac
	[ "$step" != setup ] || check 'setup fails: shows its report' has /tmp/out SETUP_CONFLICT
	rm /tmp/broken
	install --domain wa.example.com --admin-password abcdefgh
	check "$step fails: the same command continues" exits 0
done
reset
install --domain 'x;reboot'
check 'refused input is not called unfinished' lacks /tmp/out "$again"

# Hosting panels keep this output, so a mistyped option must not reveal the password.
for options in '--admin-password=abcdefgh' '--admin-user --admin-password abcdefgh'; do
	reset
	# shellcheck disable=SC2086 # Split into separate options.
	install $options
	check "mistyped option refused: $options" untouched
	check "mistyped option stays private: $options" lacks /tmp/out abcdefgh
done

# A download that stops halfway must not run anything.
reset
total=$(wc -l </src/install-vps.sh)
for lines in $((total / 2)) $((total * 3 / 4)) $((total - 1)); do
	head -n "$lines" /src/install-vps.sh >/tmp/partial.sh
	sh /tmp/partial.sh >/tmp/out 2>&1 </dev/null
	check "cut after $lines lines runs nothing" [ ! -s /tmp/calls ]
done

# Cut inside the last line as well.
size=$(wc -c </src/install-vps.sh)
for missing in 1 2 3 4 5 6 7 8 9 10 11 12; do
	head -c $((size - missing)) /src/install-vps.sh >/tmp/partial.sh
	: >/tmp/calls
	sh /tmp/partial.sh --domain wa.example.com >/tmp/out 2>&1 </dev/null
	check "cut $missing bytes early keeps the options or runs nothing" sh -c '[ ! -s /tmp/calls ] || grep -q wa.example.com /opt/gowa/Caddyfile'
	rm -rf "$root"
done

[ "$failed" -eq 0 ] && echo 'All installer checks passed'
exit "$failed"
