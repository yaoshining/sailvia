#!/usr/bin/env bash
set -euo pipefail
usage() { printf '%s\n' 'Usage: scripts/openwrt-build.sh ipk|apk SDK_DIR ARTIFACT_DIR'; }
[[ $# == 3 ]] || { usage; exit 2; }
format=$1
repo=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$2" "$3"
sdk=$(cd "$2" && pwd)
out=$(cd "$3" && pwd)

case "$format" in
	ipk)
		version=24.10.6
		archive=openwrt-sdk-24.10.6-x86-64_gcc-13.3.0_musl.Linux-x86_64.tar.zst
		digest=9e398ea7efc098e4a986f97efff595e32d08c615fe356bcb3d885d7ad3a39ac0
		;;
	apk)
		version=25.12.0
		archive=openwrt-sdk-25.12.0-x86-64_gcc-14.3.0_musl.Linux-x86_64.tar.zst
		digest=9f371906ce6d2f95418f69fac06df58bf9df0ffc4abed6206c30f1b547fcfc12
		;;
	*) usage; exit 2 ;;
esac

cd "$sdk"
if [[ ! -e feeds.conf.default ]]; then
	# Large SDK downloads can lose an HTTP/2 stream late in CI. Resume only
	# from the same official URL; a pinned digest still gates extraction.
	url="https://downloads.openwrt.org/releases/$version/targets/x86/64/$archive"
	partial="$archive.part"
	# Retain partial bytes across short server disconnects, but reserve at
	# least 20 minutes of the one-hour CI job for the actual package tests.
	deadline=$((SECONDS + 2400))
	downloaded=false
	for ((attempt=1; attempt<=10; attempt++)); do
		remaining=$((deadline - SECONDS))
		(( remaining > 0 )) || break
		budget=$((remaining < 600 ? remaining : 600))
		if curl --http1.1 --fail --location --connect-timeout 20 --max-time "$budget" \
			--continue-at - --output "$partial" "$url"; then
			downloaded=true
			break
		fi
		(( attempt == 10 || SECONDS >= deadline )) || sleep 2
	done
	if [[ $downloaded != true ]]; then
		echo "SDK download failed within the bounded retry budget" >&2
		exit 1
	fi
	echo "$digest  $partial" | sha256sum -c -
	mv "$partial" "$archive"
	tar --zstd -xf "$archive" --strip-components=1
	rm "$archive"
fi

mkdir -p package/sailvia package/luci-app-sailvia
rsync -a --delete "$repo/apps/openwrt/sailvia/" package/sailvia/
rsync -a --delete "$repo/apps/openwrt/luci-app-sailvia/" package/luci-app-sailvia/
sed -n -E '/ (base|packages|luci) /{
	s|https://git.openwrt.org/openwrt/openwrt.git|https://github.com/openwrt/openwrt.git|;
	s|https://git.openwrt.org/feed/packages.git|https://github.com/openwrt/packages.git|;
	s|https://git.openwrt.org/project/luci.git|https://github.com/openwrt/luci.git|;
	s|src-git-full base|src-git base|; p;
}' feeds.conf.default > feeds.conf

for feed in base packages luci; do
	[[ -s feeds/$feed.index ]] || ./scripts/feeds update "$feed"
done
./scripts/feeds install -f ca-bundle firewall4 ip-full conntrack rpcd luci-base
cat > .config <<'CONFIG'
CONFIG_TARGET_x86=y
CONFIG_TARGET_x86_64=y
CONFIG_PACKAGE_sailvia=m
CONFIG_PACKAGE_luci-app-sailvia=m
# CONFIG_ALL_KMODS is not set
# CONFIG_ALL_NONSHARED is not set
# CONFIG_ALL is not set
CONFIG
make defconfig
grep -qx 'CONFIG_PACKAGE_sailvia=m' .config
grep -qx 'CONFIG_PACKAGE_luci-app-sailvia=m' .config
# Both payloads are self-contained at build time. The SDK still emits the
# package dependencies for the native manager to resolve at installation.
for pkg in sailvia luci-app-sailvia; do
	make -C "package/$pkg" TOPDIR="$sdk" compile V=s SAILVIA_GO="$(command -v go)"
done

for pkg in sailvia luci-app-sailvia; do
	# The LuCI package can ship independently of the service.
	pkg_version=$(awk -F ':=' '/^PKG_VERSION:=/ { print $2 }' "package/$pkg/Makefile")
	release=$(awk -F ':=' '/^PKG_RELEASE:=/ { print $2 }' "package/$pkg/Makefile")
	[[ -n "$pkg_version" && -n "$release" ]] || { echo "Missing version for $pkg" >&2; exit 1; }
	case "$format" in
		ipk) pattern="${pkg}_${pkg_version}-r${release}_*.$format" ;;
		apk) pattern="${pkg}-${pkg_version}-r${release}.$format" ;;
	esac
	mapfile -t matches < <(find bin/packages -type f -name "$pattern")
	[[ ${#matches[@]} == 1 ]] || { printf 'Expected one %s, got %d\n' "$pattern" "${#matches[@]}"; exit 1; }
	cp "${matches[0]}" "$out/"
done
(cd "$out" && sha256sum ./*."$format" > SHA256SUMS)
printf 'OpenWrt %s x86/64 (%s), Mihomo v1.19.29\n' "$version" "$format" > "$out/BUILD.txt"
printf '%s\n' 'Mihomo source and license: https://github.com/MetaCubeX/mihomo/tree/v1.19.29' >> "$out/BUILD.txt"
ls -lh "$out"
