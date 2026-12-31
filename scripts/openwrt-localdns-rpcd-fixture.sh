#!/bin/sh
# OpenWrt CI rootfs only. All services and state below are disposable fixtures.
set -eu

die() { printf '%s\n' "$*" >&2; exit 1; }
[ -f /.dockerenv ] && [ -n "${FIXTURE_OUTSIDE_NETNS:-}" ] && [ -n "${FIXTURE_OUTSIDE_MNTNS:-}" ] || die 'requires an isolated Docker fixture'
netns=$(readlink /proc/self/ns/net)
mntns=$(readlink /proc/self/ns/mnt)
[ "$netns" != "$FIXTURE_OUTSIDE_NETNS" ] || die 'refuse host network namespace'
[ "$mntns" != "$FIXTURE_OUTSIDE_MNTNS" ] || die 'refuse host mount namespace'
[ "$(ls /sys/class/net)" = lo ] || die 'refuse non-loopback interfaces'
v4default=$(ip -4 route show default)
v6default=$(ip -6 route show default)
[ -z "$v4default" ] && [ -z "$v6default" ] || die 'refuse an external route'
[ -x /fixture/sailvia ] && [ -r /fixture/rpcd-config ] || die 'missing CI inputs'

service_pid= system_pid= http_pid= rpcd_pid= bus_pid=
cleanup() {
	rc=$?
	if [ "$rc" != 0 ]; then
		for log in /tmp/fixture-*.log; do [ ! -f "$log" ] || tail -n 30 "$log" >&2; done
	fi
	for pid in "$service_pid" "$http_pid" "$rpcd_pid" "$bus_pid" "$system_pid"; do
		[ -z "$pid" ] || kill "$pid" 2>/dev/null || :
	done
}
trap cleanup EXIT

mkdir -p /usr/libexec/rpcd /usr/libexec/sailvia /var/run/ubus /etc/sailvia /tmp/fixture-www
cp /fixture/sailvia /usr/libexec/sailvia/sailvia
cp /fixture/rpcd-plugin /usr/libexec/rpcd/sailvia
cp /fixture/acl.json /usr/share/rpcd/acl.d/luci-app-sailvia.json
cp /fixture/rpcd-config /etc/config/rpcd
# No route activation: retain a synthetic selected node and the core revision.
printf '%s\n' '{"PreferredNode":"Fixture Exit","Subscription":{"Nodes":[{"name":"Fixture Exit","type":"http","server":"proxy.fixture.test","port":15401}]},"Enabled":false,"Revision":18}' > /etc/sailvia/state.json
# Stand-in for the router's existing resolver, separate from Sailvia. Does not
# supply DHCP/RA on loopback; their stock config is checked for writes below.
/usr/sbin/dnsmasq --conf-file=/fixture/system-dns.conf --pid-file --keep-in-foreground > /tmp/fixture-system-dns.log 2>&1 &
system_pid=$!

nft add table inet localdns_fixture_sentinel
get() { printf '%s' "$1" | jsonfilter -e "$2"; }
expect() { [ "$(get "$1" "$2")" = "$3" ] || die "expected $2 = $3; response: $1"; }
wait_for() {
	for attempt in 1 2 3 4 5 6 7 8; do "$@" && return 0; sleep 1; done
	die "fixture readiness timed out: $*"
}

ubusd > /tmp/fixture-ubusd.log 2>&1 &
bus_pid=$!
wait_for test -S /var/run/ubus/ubus.sock
rpcd > /tmp/fixture-rpcd.log 2>&1 &
rpcd_pid=$!
uhttpd -f -p 127.0.0.1:18080 -h /tmp/fixture-www -u /ubus > /tmp/fixture-uhttpd.log 2>&1 &
http_pid=$!

start_service() {
	/usr/libexec/sailvia/sailvia serve >> /tmp/fixture-service.log 2>&1 &
	service_pid=$!
	wait_for test -S /var/run/sailvia/service.sock
	kill -0 "$service_pid"
}
start_service

http_rpc() {
	request=$(printf '{"jsonrpc":"2.0","id":1,"method":"call","params":["%s","%s","%s",%s]}' "$1" "$2" "$3" "$4")
	uclient-fetch -q --timeout=5 --header='Content-Type: application/json' --post-data="$request" -O - http://127.0.0.1:18080/ubus
}
anon=00000000000000000000000000000000
login() {
	reply=$(http_rpc "$anon" session login "{\"username\":\"$1\",\"password\":\"${FIXTURE_PASSWORD:?}\"}") || return 1
	id=$(get "$reply" '@.result[1].ubus_rpc_session')
	[ "${#id}" = 32 ] && [ "$id" != "$anon" ] && printf '%s\n' "$id"
}
wait_for sh -c 'ubus list sailvia | grep -qx sailvia'
# Start only the real authenticated HTTP gateway, not the general LuCI stack.
http_ready() { http_rpc "$anon" sailvia localDNSList '{}' >/dev/null 2>&1; }
wait_for http_ready
reader=$(login fixture-reader)
writer=$(login fixture-writer)
call() { http_rpc "$writer" sailvia "$1" "$2"; }

state=/etc/sailvia/local-dns.json
view=$(call localDNSList '{}')
expect "$view" '@.result[1].ok' true
expect "$view" '@.result[1].data.enabled' false
expect "$view" '@.result[1].data.running' false
expect "$view" '@.result[1].data.revision' 0
[ ! -e "$state" ] && [ -z "$(ls -A /var/run/sailvia/local-dns)" ] || die 'default-off started a resolver or created state'
[ "$(ls -ld /var/run/sailvia/service.sock | awk '{print $1}')" = srw------- ] &&
	[ "$(ls -ld /var/run/sailvia | awk '{print $1}')" = drwx------ ] || die 'management socket is not private'
expect "$(http_rpc "$reader" sailvia status '{}')" '@.result[1].data.preferredNode' 'Fixture Exit'

initial='{"change":{"revision":0,"enabled":true,"records":[{"name":"Svc.Fixture.Test.","ipv4":"192.0.2.10","enabled":true}]}}'
for sid in "$anon" "$reader"; do
	for method in localDNSList localDNSProbe localDNSImportPreview localDNSReplay; do
		expect "$(http_rpc "$sid" sailvia "$method" '{}')" '@.error.code' -32002
	done
	expect "$(http_rpc "$sid" sailvia localDNSApply "$initial")" '@.error.code' -32002
done
[ ! -e "$state" ] || die 'denied requests reached the mutation'
echo 'PASS: real uhttpd/rpcd enforces anonymous and read-only denial; default-off starts no resolver'

sys_answers() { nslookup router.fixture.test 127.0.0.1 2>/dev/null | grep -q '192\.0\.2\.81'; }
wait_for sys_answers
# Match across both restarts and CRUD, not only on static source review.
sha256sum /etc/config/dhcp /etc/config/firewall /etc/sailvia/state.json > /tmp/fixture-baseline-files
nft -j list ruleset > /tmp/fixture-baseline-nft
ip -4 rule show > /tmp/fixture-baseline-rules
ip -4 route show table all > /tmp/fixture-baseline-routes
system_start=$(awk '{ print $22 }' "/proc/$system_pid/stat")

probe() {
	for transport in tcp udp; do
		reply=$(call localDNSProbe "{\"check\":{\"name\":\"$1\",\"kind\":\"$2\",\"transport\":\"$transport\"}}")
		expect "$reply" '@.result[1].ok' true
		expect "$reply" '@.result[1].data.code' "$3"
		if [ "$#" = 4 ]; then expect "$reply" '@.result[1].data.ipv4' "$4"; fi
	done
}
resolver_pid() {
	for comm in /proc/[0-9]*/comm; do
		if [ "$(cat "$comm" 2>/dev/null || :)" = dnsmasq ]; then
			p=${comm%/comm}
			if [ "$(awk '/^PPid:/{print $2}' "$p/status" 2>/dev/null || :)" = "$service_pid" ]; then
				printf '%s\n' "${p##*/}"
				return 0
			fi
		fi
	done
	return 1
}
listener_check() {
	hex=$(printf '%04X' "$1")
	for proto in tcp udp; do
		case "$proto" in tcp) socket_state=0A ;; udp) socket_state=07 ;; esac
		awk -v port="$hex" -v state="$socket_state" 'NR > 1 && $4 == state && $2 ~ (":" port "$") { if ($2 == "0100007F:" port) ok++; else bad++ } END {exit (ok == 1 && !bad ? 0 : 1)}' "/proc/net/$proto"
		if [ -e "/proc/net/${proto}6" ]; then
			awk -v port="$hex" -v state="$socket_state" '$4 == state && $2 ~ (":" port "$") { bad = 1 } END { exit bad }' "/proc/net/${proto}6"
		fi
	done
}

view=$(call localDNSApply "$initial")
expect "$view" '@.result[1].ok' true
expect "$view" '@.result[1].data.revision' 1
pid=$(resolver_pid)
[ "$(awk '/^Uid:/{print $2 ":" $3}' "/proc/$pid/status")" = 65534:65534 ] || die 'owned resolver must run unprivileged'
[ "$(awk '/^Gid:/{print $2 ":" $3}' "/proc/$pid/status")" = 65534:65534 ] || die 'owned resolver group must be unprivileged'
listener_check 15385
probe SVC.FIXTURE.TEST. A NOERROR 192.0.2.10
probe child.svc.fixture.test A REFUSED
for typ in AAAA HTTPS SVCB; do probe svc.fixture.test "$typ" NODATA; done

changed='{"change":{"revision":1,"enabled":true,"records":[{"name":"svc.fixture.test","ipv4":"192.0.2.11","enabled":true},{"name":"second.fixture.test","ipv4":"192.0.2.12","enabled":true}]}}'
view=$(call localDNSApply "$changed")
expect "$view" '@.result[1].ok' true
expect "$view" '@.result[1].data.revision' 2
listener_check 15386
probe svc.fixture.test A NOERROR 192.0.2.11
probe second.fixture.test A NOERROR 192.0.2.12

# SIGKILL prevents Go cleanup; the Linux parent-death guard must retire the
# worker started as nobody. Docker --init reaps the orphan from this fixture.
worker=$(resolver_pid)
stop_parent=$service_pid
kill -KILL "$stop_parent"
wait "$stop_parent" 2>/dev/null || :
service_pid=
worker_gone() { [ ! -d "/proc/$worker" ]; }
wait_for worker_gone
[ "$(awk '{ print $22 }' "/proc/$system_pid/stat")" = "$system_start" ] || die 'existing system resolver changed'
rm -f /var/run/sailvia/service.sock
start_service
replayed() {
	reply=$(call localDNSList '{}') || return 1
	[ "$(get "$reply" '@.result[1].data.running')" = true ] && [ "$(get "$reply" '@.result[1].data.revision')" = 2 ]
}
wait_for replayed
probe svc.fixture.test A NOERROR 192.0.2.11
probe second.fixture.test A NOERROR 192.0.2.12

remove='{"change":{"revision":2,"enabled":true,"records":[{"name":"second.fixture.test","ipv4":"192.0.2.12","enabled":true}]}}'
expect "$(call localDNSApply "$remove")" '@.result[1].ok' true
probe svc.fixture.test A REFUSED
probe second.fixture.test A NOERROR 192.0.2.12
stop='{"change":{"revision":3,"enabled":false,"records":[{"name":"second.fixture.test","ipv4":"192.0.2.12","enabled":true}]}}'
view=$(call localDNSApply "$stop")
expect "$view" '@.result[1].ok' true
expect "$view" '@.result[1].data.running' false
expect "$view" '@.result[1].data.records[0].name' second.fixture.test
if resolver_pid; then die 'owned resolver still running'; fi

sha256sum -c /tmp/fixture-baseline-files
[ "$(nft -j list ruleset)" = "$(cat /tmp/fixture-baseline-nft)" ] || die 'firewall rules changed'
[ "$(ip -4 rule show)" = "$(cat /tmp/fixture-baseline-rules)" ] || die 'policy rules changed'
[ "$(ip -4 route show table all)" = "$(cat /tmp/fixture-baseline-routes)" ] || die 'routes changed'
[ "$(awk '{ print $22 }' "/proc/$system_pid/stat")" = "$system_start" ] && sys_answers || die 'existing system DNS changed'
expect "$(call status '{}')" '@.result[1].data.preferredNode' 'Fixture Exit'
[ ! -S /var/run/sailvia/mihomo.sock ] || die 'Mihomo was started'
echo 'PASS: root daemon runs unprivileged loopback dnsmasq; exact CRUD, crash/replay and independent disable preserve original DNS, config and routing'
