#!/usr/bin/env bash
set -euo pipefail

# This script is the *inner* entry point. Refuse to mutate anything without
# fresh mount, PID and network namespaces (created by CI's outer command).
for ns in net mnt pid; do
  key="SVCAP_OUTSIDE_${ns^^}"
  [[ -n ${!key:-} && $(readlink "/proc/self/ns/$ns") != "${!key}" ]] || exit 2
done
[[ $$ == 1 && $(ip -o link show | wc -l) == 1 && -z $(ip -4 route show table main) ]] || exit 2
ip link show dev lo >/dev/null
mount -t tmpfs -o mode=0755 tmpfs /run

case ${SVCAP_BACKEND:-} in
  fw3)
    tools=$(mktemp -d /run/legacy-tools.XXXXXX)
    for base in iptables ip6tables; do
      for action in '' -save -restore; do
        ln -s "$(command -v "$base-legacy$action")" "$tools/$base$action"
      done
    done
    export PATH="$tools:$PATH"
    # Ensure both empty filter tables exist for production's ownership dump.
    iptables -t filter -S >/dev/null
    ip6tables -t filter -S >/dev/null
    ;;
  fw4) nft list tables ;;
  *) exit 2 ;;
esac

# A second namespace owns the client, not a client on the router's loopback.
# No interface on the host, no bridge to the host, no default route on router.
unshare --net -- sleep 180 &
client=$!
trap 'kill "$client" 2>/dev/null || true; wait "$client" 2>/dev/null || true' EXIT
for ((i=0;i<100;i++)); do
  [[ $(readlink "/proc/$client/ns/net") != "$(readlink /proc/self/ns/net)" ]] && break
  sleep 0.02
done
[[ -n $(readlink "/proc/$client/ns/net") && $(readlink "/proc/$client/ns/net") != "$(readlink /proc/self/ns/net)" ]]
ip link set lo up
ip link add fixture-lan type veth peer name fixture-client
ip link set fixture-client netns "$client"
ip addr add 192.168.81.1/24 dev fixture-lan
ip link set fixture-lan up
nsenter --net="/proc/$client/ns/net" -- ip link set lo up
nsenter --net="/proc/$client/ns/net" -- ip addr add 192.168.81.2/24 dev fixture-client
nsenter --net="/proc/$client/ns/net" -- ip addr add 192.168.81.3/24 dev fixture-client
nsenter --net="/proc/$client/ns/net" -- ip link set fixture-client up
nsenter --net="/proc/$client/ns/net" -- ip route add default via 192.168.81.1
export SVCAP_CLIENT_PID=$client
"$1" -test.v -test.timeout=100s -test.run '^TestCapturedLocalDNSFlow$'
