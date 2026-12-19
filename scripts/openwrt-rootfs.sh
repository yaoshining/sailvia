#!/usr/bin/env bash
set -euo pipefail
[[ $# == 2 ]] || { echo 'Usage: scripts/openwrt-rootfs.sh ipk|apk ROOT_DIRECTORY'; exit 2; }
case "$1" in
	ipk) version=24.10.6; digest=ab7b22ca04916aac77ca883ac3312bcfaf5b0aeeedc432e3fed1b799bf476559 ;;
	apk) version=25.12.0; digest=7c92eef202ce72af69376c4e5182e1e17ed335c21c3fe61be6a79b8da7d876a5 ;;
	*) exit 2 ;;
esac
root=$2
mkdir -p "$root"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
file=openwrt-$version-x86-64-generic-ext4-rootfs.img.gz
curl -fsSL --retry 3 "https://downloads.openwrt.org/releases/$version/targets/x86/64/$file" -o "$tmp/root.img.gz"
echo "$digest  $tmp/root.img.gz" | sha256sum -c -
gzip -d "$tmp/root.img.gz"
debugfs -R "rdump / $root" "$tmp/root.img"
test -x "$root/bin/busybox"

# Docker supplies DNS configuration for its own network namespace.
rm -f "$root/etc/resolv.conf"
: > "$root/etc/resolv.conf"
