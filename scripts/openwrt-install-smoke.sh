#!/bin/sh
set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
format=$1
action=${2:-all}
preview=${SAILVIA_E20C_PREVIEW:-0}
pkg=/sailvia-test
service=/usr/libexec/sailvia/sailvia
mkdir -p /var/lock /var/run /var/opkg-lists

network_config_snapshot() {
	for file in /etc/config/network /etc/config/firewall; do
		if [ -f "$file" ]; then
			sha256sum "$file"
		else
			printf 'absent %s\n' "$file"
		fi
	done
}

install_packages() {
	# Keep package maintainer actions within this disposable root. Start the
	# daemons explicitly below because the smoke-test root has no procd PID 1.
	export IPKG_INSTROOT=/
	case "$format" in
		ipk)
			if [ "$preview" = 1 ]; then
				opkg print-architecture | grep -E '^arch aarch64_cortex-a53 [0-9]+$'
				for name in libc luci-base rpcd rpcd-mod-luci ca-bundle firewall kernel; do
					opkg status "$name" | grep -E '^(Package|Version|Architecture|Status):'
				done
				if opkg list-installed | grep -E '^(firewall4|nftables|nftables-json) '; then
					echo 'The stock iStoreOS fixture must use fw3' >&2
					return 1
				fi
				network_config_snapshot > /tmp/sailvia-network-config
			else
				opkg update
			fi
			opkg install "$pkg"/sailvia_*.ipk "$pkg"/luci-app-sailvia_*.ipk
			opkg status sailvia > /tmp/sailvia-installed
			opkg status luci-app-sailvia >> /tmp/sailvia-installed
			cat /tmp/sailvia-installed
			[ "$(grep -c 'Status: install .* installed' /tmp/sailvia-installed)" -eq 2 ]
			;;
		apk)
			apk update
			apk add --allow-untrusted "$pkg"/sailvia-*.apk "$pkg"/luci-app-sailvia-*.apk
			apk info --exists sailvia luci-app-sailvia
			;;
		*) exit 2 ;;
	esac
	test -x /etc/init.d/sailvia
	test -x /usr/libexec/rpcd/sailvia
	test -f /usr/share/rpcd/acl.d/luci-app-sailvia.json
	test -f /usr/share/luci/menu.d/luci-app-sailvia.json
	test -f /www/luci-static/resources/view/sailvia/workspace.js
	for asset in widgets.js overview.js subscriptions.js rules.js connections.js settings.js icons.svg day.svg night.svg; do
		test -s "/www/luci-static/resources/sailvia/$asset"
	done
	/usr/libexec/sailvia/mihomo -v | grep 'v1.19.29'
	test ! -e /etc/sailvia/state.json
	echo 'PASS: both packages installed by the native package manager'
}

runtime() {
	mkdir -p /var/run/ubus
	ubusd > /tmp/sailvia-ubusd.log 2>&1 &
	ubus_pid=$!
	rpcd_pid=
	service_pid=
	trap 'rc=$?;
		if [ "$rc" -ne 0 ]; then
			cat /tmp/sailvia-ubusd.log /tmp/sailvia-rpcd.log /tmp/sailvia-service.log >&2 || :;
		fi;
		[ -z "$service_pid" ] || kill "$service_pid" 2>/dev/null || :;
		[ -z "$rpcd_pid" ] || kill "$rpcd_pid" 2>/dev/null || :;
		kill "$ubus_pid" 2>/dev/null || :' EXIT
	for n in 1 2 3 4 5; do
		[ ! -S /var/run/ubus/ubus.sock ] || break
		sleep 1
	done
	rpcd > /tmp/sailvia-rpcd.log 2>&1 &
	rpcd_pid=$!
	"$service" serve > /tmp/sailvia-service.log 2>&1 &
	service_pid=$!
	for n in 1 2 3 4 5; do
		if [ -S /var/run/sailvia/service.sock ] && ubus list sailvia | grep -qx sailvia; then
			break
		fi
		sleep 1
	done
	status=$(ubus call sailvia status)
	[ "$(printf '%s' "$status" | jsonfilter -e '@.ok')" = true ]
	[ "$(printf '%s' "$status" | jsonfilter -e '@.data.enabled')" = false ]
	[ "$(printf '%s' "$status" | jsonfilter -e '@.data.running')" = false ]
	[ ! -S /var/run/sailvia/mihomo.sock ]
	if [ "$preview" = 1 ]; then
		[ "$(printf '%s' "$status" | jsonfilter -e '@.data.captureAvailable')" = false ]
		session_envelope='{"ubus_rpc_session":"00000000000000000000000000000000"}'
		[ "$(ubus call sailvia status "$session_envelope" | jsonfilter -e '@.ok')" = true ]
		plugin=/usr/libexec/rpcd/sailvia
		[ "$(printf '%s' "$session_envelope" | "$plugin" call status | jsonfilter -e '@.ok')" = true ]
		unknown='{"ubus_rpc_session":"00000000000000000000000000000000","extra":true}'
		[ "$(printf '%s' "$unknown" | "$plugin" call status | jsonfilter -e '@.error')" = '请求格式无效' ]
		apply=$(ubus call sailvia apply '{"revision":0,"settings":{"device":"192.0.2.28","default":"direct","rules":[],"selected":""}}')
		[ "$(printf '%s' "$apply" | jsonfilter -e '@.ok')" = false ]
		printf '%s' "$apply" | jsonfilter -e '@.error' | grep '流量接管已锁定'
		check=$(ubus call sailvia preview '{"ubus_rpc_session":"00000000000000000000000000000000","revision":0,"settings":{"device":"192.0.2.28","default":"direct","rules":[],"selected":""}}')
		[ "$(printf '%s' "$check" | jsonfilter -e '@.ok')" = true ]
		[ "$(printf '%s' "$check" | jsonfilter -e '@.data.proposed.device')" = 192.0.2.28 ]
		echo 'PASS: stock rpcd accepts the LuCI session envelope and keeps strict application parameters'
		[ ! -S /var/run/sailvia/mihomo.sock ]
		test ! -e /etc/sailvia/state.json
		test -f /www/luci-static/resources/luci.js
		grep -q 'hasViewPermission' /www/luci-static/resources/luci.js
		grep -q 'sailvia/workspace' /usr/share/luci/menu.d/luci-app-sailvia.json
		echo 'PASS: E20C preview rejects apply through native rpcd, creates no active state and starts no core'
	fi
	for method in apply saveDraft editFeed removeFeed inspect refresh import; do
		guest=$(printf '{"ubus_rpc_session":"00000000000000000000000000000000","scope":"ubus","object":"sailvia","function":"%s"}' "$method")
		[ "$(ubus call session access "$guest" | jsonfilter -e '@.access')" = false ]
	done
	echo 'PASS: rpcd registered Sailvia, capture disabled, guest cannot apply or edit subscriptions and rules'
	kill "$service_pid"
	wait "$service_pid" || :
	service_pid=
}

remove_packages() {
	export IPKG_INSTROOT=/
	case "$format" in
		ipk)
			opkg remove luci-app-sailvia sailvia
			! opkg list-installed | grep -E '^(luci-app-sailvia|sailvia) '
			;;
		apk)
			apk del luci-app-sailvia sailvia
			! apk info --exists sailvia
			! apk info --exists luci-app-sailvia
			;;
	esac
	test ! -e "$service"
	test ! -e /etc/init.d/sailvia
	test ! -e /usr/libexec/rpcd/sailvia
	test ! -e /www/luci-static/resources/view/sailvia/workspace.js
	test ! -e /usr/share/rpcd/acl.d/luci-app-sailvia.json
	if [ "$preview" = 1 ]; then
		network_config_snapshot > /tmp/sailvia-network-config-after
		cmp /tmp/sailvia-network-config /tmp/sailvia-network-config-after
		echo 'PASS: network and firewall configuration preserved'
	fi
	echo 'PASS: both packages and their LuCI and service payloads removed'
}

case "$action" in
	all) install_packages; runtime; remove_packages ;;
	install) install_packages ;;
	runtime) runtime ;;
	remove) remove_packages ;;
	*) exit 2 ;;
esac
