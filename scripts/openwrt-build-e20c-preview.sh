#!/usr/bin/env bash
set -euo pipefail

[[ $# == 2 || ( $# == 3 && $3 == --fw3-trial ) ]] || {
	echo 'Usage: scripts/openwrt-build-e20c-preview.sh CACHE_DIR ARTIFACT_DIR [--fw3-trial]'
	exit 2
}
repo=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$1" "$2"
cache=$(cd "$1" && pwd)
out=$(cd "$2" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

# Default and CI builds remain locked; a live trial is a distinct package pair.
version='0.1.0~preview1-6'
mode=visual-preview
depends='ca-bundle, rpcd'
description='Locked preview with native subscriptions and routing rules. Traffic capture is unavailable.'
if [[ ${3:-} == --fw3-trial ]]; then
	version='0.1.0~trial1-8'
	mode=full
	depends+=', firewall, ip-full, iptables-zz-legacy, ip6tables-zz-legacy, iptables-mod-extra, iptables-mod-conntrack-extra, iptables-mod-tproxy, conntrack'
	description='Experimental fw3 backend. Starts disabled. Select one IPv4 device; router-local capture is separately opt-in.'
fi
ui_version=$version
if compgen -G "$out/*.ipk" >/dev/null; then
	echo 'Use an empty output directory for each E20C build.' >&2
	exit 1
fi
arch=aarch64_cortex-a53
mihomo=mihomo-linux-arm64-v1.19.29.gz
builder=70c58da3670c1f3f983cacd2bda3c4335bb56173

download() {
	local file=$1 url=$2 hash=$3 tmp
	if [[ -f "$cache/$file" ]] && printf '%s  %s\n' "$hash" "$cache/$file" | sha256sum -c -; then
		return 0
	fi
	rm -f "$cache/$file"
	tmp=$(mktemp "$cache/.$file.XXXXXXXX")
	if curl -fsSL --retry 3 -o "$tmp" "$url" &&
		printf '%s  %s\n' "$hash" "$tmp" | sha256sum -c - &&
		mv -f "$tmp" "$cache/$file"; then
		return 0
	fi
	rm -f "$tmp"
	return 1
}
download ipkg-build "https://raw.githubusercontent.com/istoreos/istoreos/$builder/scripts/ipkg-build" \
	e71741d8cd61d93fca5a403093b8bc86667c80e0f1c1113e7f45c9ef7929934e
protocol_rules=off
if [[ $mode == full ]]; then
	protocol_rules=on
	download mihomo-v1.19.29-src.tar.gz 'https://codeload.github.com/MetaCubeX/mihomo/tar.gz/refs/tags/v1.19.29' \
		1db1cd49c233b67701b596fbd8a963f418ebeca4cb497f38a0e7cd706ea4c630
else
	download "$mihomo" "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.29/$mihomo" \
		9a868b5e4e0ad91d9d71e1b41b0cfce78aaba44360c30df74a723f8e3926a86c
fi

backend=$stage/sailvia
ui=$stage/luci-app-sailvia
mkdir -p "$backend/CONTROL" "$ui/CONTROL" "$ui/www" "$backend/usr/libexec/sailvia" "$backend/usr/share/licenses/sailvia"
cp -a "$repo/apps/openwrt/sailvia/files/etc" "$backend/"
cp -a "$repo/apps/openwrt/sailvia/files/usr/." "$backend/usr/"
install -m0644 "$repo/apps/openwrt/sailvia/files/mihomo.LICENSE" "$backend/usr/share/licenses/sailvia/"
cp -a "$repo/apps/openwrt/luci-app-sailvia/htdocs/luci-static" "$ui/www/"
cp -a "$repo/apps/openwrt/luci-app-sailvia/root/usr" "$ui/"

(
	cd "$repo/apps/openwrt/sailvia/src"
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOARM64=v8.0 \
		go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w -X main.buildMode=$mode -X main.firewallBackend=fw3 -X main.sniffProtocolRules=$protocol_rules" -o "$backend/usr/libexec/sailvia/sailvia" .
)
if [[ $protocol_rules == on ]]; then
	mkdir "$stage/mihomo-src"
	tar -xzf "$cache/mihomo-v1.19.29-src.tar.gz" -C "$stage/mihomo-src" --strip-components=1
	(
		cd "$stage/mihomo-src"
		git apply --unidiff-zero "$repo/apps/openwrt/sailvia/core-patches/sniff-protocol.patch"
		go test -mod=readonly -tags with_gvisor ./rules/common ./component/sniffer
		CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOARM64=v8.0 \
			go build -mod=readonly -tags with_gvisor -trimpath -buildvcs=false \
			-ldflags='-s -w -X github.com/metacubex/mihomo/constant.Version=v1.19.29-sailvia.1' \
			-o "$backend/usr/libexec/sailvia/mihomo" .
	)
else
	gzip -dc "$cache/$mihomo" > "$backend/usr/libexec/sailvia/mihomo"
fi
chmod 0755 "$backend/usr/libexec/sailvia/mihomo"
for binary in "$backend/usr/libexec/sailvia/"*; do
	LC_ALL=C readelf -h "$binary" | grep -Eq 'Machine:[[:space:]]+AArch64'
	if LC_ALL=C readelf -l "$binary" | grep -q 'INTERP'; then
		echo "$binary requires a dynamic loader" >&2
		exit 1
	fi
done

cat > "$backend/CONTROL/control" <<CONTROL
Package: sailvia
Version: $version
Architecture: $arch
Section: net
Priority: optional
Depends: $depends
Installed-Size: 0
Description: Sailvia for iStoreOS 22.03 on E20C. $description
CONTROL
cat > "$ui/CONTROL/control" <<CONTROL
Package: luci-app-sailvia
Version: $ui_version
Architecture: all
Section: luci
Priority: optional
Depends: luci-base, sailvia (= $version)
Installed-Size: 0
Description: LuCI Sailvia for iStoreOS 22.03 on E20C. $description
CONTROL
for package in "$backend" "$ui"; do
	cat > "$package/CONTROL/postinst" <<'POSTINST'
#!/bin/sh
[ -s "${IPKG_INSTROOT}/lib/functions.sh" ] || exit 0
. "${IPKG_INSTROOT}/lib/functions.sh"
default_postinst "$0" "$@"
POSTINST
	cat > "$package/CONTROL/prerm" <<'PRERM'
#!/bin/sh
[ -s "${IPKG_INSTROOT}/lib/functions.sh" ] || exit 0
. "${IPKG_INSTROOT}/lib/functions.sh"
default_prerm "$0" "$@"
PRERM
	chmod 0755 "$package/CONTROL/postinst" "$package/CONTROL/prerm"
done
if [[ $mode == full ]]; then
	cat > "$backend/CONTROL/prerm-pkg" <<'CLEAN'
#!/bin/sh
if [ -z "$IPKG_INSTROOT" ]; then
	/etc/init.d/sailvia stop
	/usr/libexec/sailvia/sailvia cleanup || return 1
fi
CLEAN
	chmod 0755 "$backend/CONTROL/prerm-pkg"
fi
cat > "$backend/CONTROL/postinst-pkg" <<'RPCD'
#!/bin/sh
[ -n "$IPKG_INSTROOT" ] || /etc/init.d/rpcd reload
exit 0
RPCD
cat > "$ui/CONTROL/postinst-pkg" <<'LUCI'
#!/bin/sh
[ -n "$IPKG_INSTROOT" ] || rm -f /tmp/luci-indexcache /tmp/luci-indexcache.*
exit 0
LUCI
chmod 0755 "$backend/CONTROL/postinst-pkg" "$ui/CONTROL/postinst-pkg"

export SOURCE_DATE_EPOCH=$(git -C "$repo" log -1 --format=%ct)
for package in "$backend" "$ui"; do
	TAR='tar --owner=0 --group=0 --numeric-owner' sh "$cache/ipkg-build" "$package" "$out"
done
(
	cd "$out"
	sha256sum "sailvia_${version}_$arch.ipk" "luci-app-sailvia_${ui_version}_all.ipk" > SHA256SUMS
	sha256sum -c SHA256SUMS
)
cat > "$out/BUILD.txt" <<BUILD
Radxa E20C (rockchip/rk35xx), iStoreOS 22.03.7-2025051615
opkg: $arch and all
Service version: $version
LuCI version: $ui_version
$description
Firmware reference: https://fw.koolcenter.com/iStoreOS-22.03/e20c/version.latest
Package tool: https://github.com/istoreos/istoreos/blob/$builder/scripts/ipkg-build
Mihomo v1.19.29 source and license: https://github.com/MetaCubeX/mihomo/tree/v1.19.29
BUILD
