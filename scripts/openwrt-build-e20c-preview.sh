#!/usr/bin/env bash
set -euo pipefail

[[ $# == 2 ]] || { echo 'Usage: scripts/openwrt-build-e20c-preview.sh CACHE_DIR ARTIFACT_DIR'; exit 2; }
repo=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$1" "$2"
cache=$(cd "$1" && pwd)
out=$(cd "$2" && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

# The UI can be upgraded independently of the locked E20C service.
version='0.1.0~preview1-2'
ui_version='0.1.0~preview1-3'
arch=aarch64_cortex-a53
mihomo=mihomo-linux-arm64-v1.19.29.gz
builder=70c58da3670c1f3f983cacd2bda3c4335bb56173

download() {
	local file=$1 url=$2 hash=$3
	[[ -f "$cache/$file" ]] || curl -fsSL --retry 3 -o "$cache/$file" "$url"
	echo "$hash  $cache/$file" | sha256sum -c -
}
download ipkg-build "https://raw.githubusercontent.com/istoreos/istoreos/$builder/scripts/ipkg-build" \
	e71741d8cd61d93fca5a403093b8bc86667c80e0f1c1113e7f45c9ef7929934e
download "$mihomo" "https://github.com/MetaCubeX/mihomo/releases/download/v1.19.29/$mihomo" \
	9a868b5e4e0ad91d9d71e1b41b0cfce78aaba44360c30df74a723f8e3926a86c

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
		go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w -X main.buildMode=visual-preview" -o "$backend/usr/libexec/sailvia/sailvia" .
)
gzip -dc "$cache/$mihomo" > "$backend/usr/libexec/sailvia/mihomo"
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
Depends: ca-bundle, rpcd
Installed-Size: 0
Description: Sailvia visual preview for iStoreOS 22.03 on E20C. Traffic capture is locked.
CONTROL
cat > "$ui/CONTROL/control" <<CONTROL
Package: luci-app-sailvia
Version: $ui_version
Architecture: all
Section: luci
Priority: optional
Depends: luci-base, sailvia (= $version)
Installed-Size: 0
Description: LuCI Sailvia visual preview for iStoreOS 22.03 on E20C.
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
Visual preview. Traffic capture is locked in the service binary.
Firmware reference: https://fw.koolcenter.com/iStoreOS-22.03/e20c/version.latest
Package tool: https://github.com/istoreos/istoreos/blob/$builder/scripts/ipkg-build
Mihomo v1.19.29 source and license: https://github.com/MetaCubeX/mihomo/tree/v1.19.29
BUILD
