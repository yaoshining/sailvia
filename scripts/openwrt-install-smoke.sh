#!/bin/sh
set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
format=$1
action=${2:-all}
pkg=/sailvia-test
service=/usr/libexec/sailvia/sailvia
mkdir -p /var/lock /var/run /var/opkg-lists

install_packages() {
	# Keep package maintainer actions within this disposable root. Start the
	# daemons explicitly below because the smoke-test root has no procd PID 1.
	export IPKG_INSTROOT=/
	case "$format" in
		ipk)
			opkg update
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
	test -f /www/luci-static/resources/view/sailvia/app.js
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
	trap '[ -z "$service_pid" ] || kill "$service_pid" 2>/dev/null || :;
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
	status=$(ubus call sailvia status '{}')
	[ "$(printf '%s' "$status" | jsonfilter -e '@.ok')" = true ]
	[ "$(printf '%s' "$status" | jsonfilter -e '@.data.enabled')" = false ]
	[ "$(printf '%s' "$status" | jsonfilter -e '@.data.running')" = false ]
	[ ! -S /var/run/sailvia/mihomo.sock ]
	guest='{"ubus_rpc_session":"00000000000000000000000000000000","scope":"ubus","object":"sailvia","function":"apply"}'
	[ "$(ubus call session access "$guest" | jsonfilter -e '@.access')" = false ]
	echo 'PASS: rpcd registered Sailvia, default capture is disabled, guest cannot apply'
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
	test ! -e /www/luci-static/resources/view/sailvia/app.js
	test ! -e /usr/share/rpcd/acl.d/luci-app-sailvia.json
	echo 'PASS: both packages and their LuCI and service payloads removed'
}

case "$action" in
	all) install_packages; runtime; remove_packages ;;
	install) install_packages ;;
	runtime) runtime ;;
	remove) remove_packages ;;
	*) exit 2 ;;
esac
