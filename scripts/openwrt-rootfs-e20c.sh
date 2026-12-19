#!/usr/bin/env bash
set -euo pipefail

[[ $# == 2 ]] || { echo 'Usage: scripts/openwrt-rootfs-e20c.sh CACHE_DIR ROOT_DIR'; exit 2; }
cache=$1
root=$2
mkdir -p "$cache"
image=istoreos-22.03.7-2025051615-e20c-squashfs.img.gz
digest=3da09ece95c7934c5b60fe3a16e2fdc8f7580f8fd23369c6d062bb5203cf5cdb
if [[ ! -f "$cache/$image" ]]; then
	for host in fw20.koolcenter.com fw.koolcenter.com; do
		if curl -fsSL --retry 2 --connect-timeout 15 --max-time 600 \
			"https://$host/iStoreOS-22.03/e20c/$image" -o "$cache/$image.part"; then
			mv "$cache/$image.part" "$cache/$image"
			break
		fi
	done
fi
echo "$digest  $cache/$image" | sha256sum -c -
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
# The hash-pinned vendor gzip has an appended footer. gzip reports warning
# status 2 after extracting the complete image, which is checked again below.
gzip -dc "$cache/$image" > "$tmp" || [[ $? == 2 ]]
offset=$(python3 - "$tmp" <<'PY'
import mmap
import struct
import sys

with open(sys.argv[1], 'rb') as image, mmap.mmap(image.fileno(), 0, access=mmap.ACCESS_READ) as data:
    offset = data.find(b'hsqs')
    while offset >= 0:
        if offset % 512 == 0 and offset + 96 <= len(data):
            _, inodes, _, block_size, _, _, block_log, _, _, major, minor = \
                struct.unpack_from('<IIIIIHHHHHH', data, offset)
            size = struct.unpack_from('<Q', data, offset + 40)[0]
            if inodes and major == 4 and minor == 0 and 12 <= block_log <= 20 \
                    and block_size == 1 << block_log and 96 < size <= len(data) - offset:
                print(offset)
                break
        offset = data.find(b'hsqs', offset + 4)
    else:
        raise SystemExit('No aligned SquashFS v4 root filesystem found')
PY
)
# The container supplies its device nodes.
unsquashfs -no-xattrs -processors 2 -offset "$offset" -d "$root" -excludes "$tmp" dev/console
grep -q "^DISTRIB_RELEASE='22.03.7'" "$root/etc/openwrt_release"
grep -q "^DISTRIB_TARGET='rockchip/rk35xx'" "$root/etc/openwrt_release"
grep -q "^DISTRIB_ARCH='aarch64_cortex-a53'" "$root/etc/openwrt_release"
cat "$root/etc/openwrt_release"
# Docker supplies its own resolver file in the isolated container.
rm -f "$root/etc/resolv.conf"
: > "$root/etc/resolv.conf"
