#!/usr/bin/env bash
# Tests deploy/firewall/atelier.nft without root: in a user and network namespace, a
# made-up host gets the session bridge, a session, another container with a port
# published on the host, an outside network (the internet, the LAN, a metadata
# address) and a service on the host's 0.0.0.0. Each path in ADR-0015's table is
# probed with the ruleset loaded. Docker itself isn't involved: deploy/firewall/
# verify-host.sh tests a real host. RULES=<file> tests another ruleset.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
rules=${RULES:-$root/deploy/firewall/atelier.nft}
load=$root/deploy/firewall/atelier-firewall-load

if [[ ${1:-} != inner ]]; then
  if ! command -v nft >/dev/null || ! unshare -rn true 2>/dev/null; then
    echo "firewall: skipped (needs nft and unprivileged user namespaces)"
    exit 0
  fi
  exec unshare -rn bash "$0" inner
fi

# ---- inside: we are root of a user namespace, in a fresh network namespace ----
pids=()
trap 'kill "${pids[@]}" 2>/dev/null || true' EXIT

# netns <var>: a new network namespace, held open by a sleeping process; <var> gets its pid.
netns() { unshare -n sleep 300 >/dev/null 2>&1 & pids+=($!); printf -v "$1" %s $!; }
at() { local pid=$1; shift; nsenter -t "$pid" -n "$@"; }

# listen <port> [pid]: accept and close connections, in a namespace or here.
listen() {
  local cmd=(python3 -c 'import socket,sys
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("0.0.0.0", int(sys.argv[1]))); s.listen()
while True: s.accept()[0].close()' "$1")
  # nsenter itself in the background (not the at function, which would background a
  # subshell), so the pid is python's and the exit trap stops it.
  if [[ -n ${2:-} ]]; then nsenter -t "$2" -n "${cmd[@]}" & else "${cmd[@]}" & fi
  pids+=($!)
}

# probe <host> <port> [pid]: prints open, refused, blocked (no answer), or unreachable.
probe() {
  local cmd=(python3 -c 'import socket,sys
c=socket.socket(); c.settimeout(1)
try: c.connect((sys.argv[1], int(sys.argv[2]))); print("open")
except ConnectionRefusedError: print("refused")
except socket.timeout: print("blocked")
except OSError: print("unreachable")' "$1" "$2")
  if [[ -n ${3:-} ]]; then at "$3" "${cmd[@]}"; else "${cmd[@]}"; fi
}

# veth <pid> <host-if> <addr/len> <gateway> [bridge]: a namespace's eth0, wired to here.
veth() {
  ip link add "$2" type veth peer name eth0 netns "$1"
  if [[ -n ${5:-} ]]; then ip link set "$2" master "$5"; else ip addr add "$4/24" dev "$2"; fi
  ip link set "$2" up
  at "$1" ip addr add "$3" dev eth0
  at "$1" ip link set eth0 up
  at "$1" ip link set lo up
  at "$1" ip route add default via "$4"
}

ip link set lo up
echo 1 > /proc/sys/net/ipv4/ip_forward

ip link add atelier0 type bridge && ip addr add 10.99.0.1/24 dev atelier0 && ip link set atelier0 up
ip link add docker0 type bridge && ip addr add 10.97.0.1/24 dev docker0 && ip link set docker0 up
netns session; netns other; netns outside
sleep 0.2
veth "$session" s0 10.99.0.2/24 10.99.0.1 atelier0
veth "$other" c0 10.97.0.2/24 10.97.0.1 docker0
veth "$outside" o0 10.98.0.2/24 10.98.0.1
at "$outside" ip addr add 169.254.169.254/32 dev lo
ip route add 169.254.169.254/32 via 10.98.0.2

# What Docker would add: a port published on the host, and masquerading to the outside.
docker_like() {
  nft -f - <<'NAT'
table ip docker-like {
  chain prerouting { type nat hook prerouting priority dstnat; fib daddr type local tcp dport 8080 dnat to 10.97.0.2:80; }
  chain postrouting { type nat hook postrouting priority srcnat; oifname "o0" masquerade; }
}
NAT
}
docker_like

listen 8787 "$session"      # the IDE
listen 80 "$other"          # a container behind the published port
listen 80 "$outside"        # the internet, and 169.254.169.254
listen 5432                 # a host service on 0.0.0.0
sleep 0.5

fail=0
expect() { # expect <want> <what> <probe args...>
  local want=$1 what=$2 got; shift 2
  got=$(probe "$@")
  if [[ $got != "$want" ]]; then echo "firewall: $what: want $want, got $got"; fail=1; fi
}

# Without the ruleset every path is open: the made-up host works.
expect open "no rules: host -> session" 10.99.0.2 8787
expect open "no rules: session -> host" 10.99.0.1 5432 "$session"
expect open "no rules: session -> published port" 10.99.0.1 8080 "$session"
expect open "no rules: outside -> session" 10.99.0.2 8787 "$outside"
expect open "no rules: session -> link-local" 169.254.169.254 80 "$session"
at "$outside" ip route add 10.99.0.0/24 via 10.98.0.1
[[ $fail == 0 ]] || { echo "firewall: the test's own network is broken"; exit 1; }

# The Atelier account is uid 0 here (the only one a user namespace maps).
# Loaded as the units load it: atelier-firewall-load, with the settings in the environment.
export ATELIER_FIREWALL_RULES=$rules SESSION_BRIDGE=atelier0 ATELIER_USER=0
"$load"
"$load" # reloading is safe
expect open "Atelier -> session" 10.99.0.2 8787
expect blocked "session -> host service on 0.0.0.0 (gateway address)" 10.99.0.1 5432 "$session"
expect blocked "session -> host service on 0.0.0.0 (another host address)" 10.98.0.1 5432 "$session"
expect blocked "session -> port published on the host" 10.99.0.1 8080 "$session"
expect blocked "session -> link-local metadata" 169.254.169.254 80 "$session"
expect open "session -> the internet" 10.98.0.2 80 "$session"
expect blocked "outside (the LAN) -> session" 10.99.0.2 8787 "$outside"
expect blocked "another container -> session" 10.99.0.2 8787 "$other"
expect open "outside -> published port (no session involved: untouched)" 10.98.0.1 8080 "$outside"

# Another account: the same rules naming a uid that isn't ours.
ATELIER_USER=4242 "$load"
expect blocked "another host account -> session" 10.99.0.2 8787

# A whole-ruleset flush (nftables.service's reload starts with "flush ruleset", and so
# can a hand-run nft) removes the table: the deny paths open (atelier-b9b3757-F1)...
nft flush ruleset
docker_like
expect open "after a ruleset flush, before the check: session -> host" 10.99.0.1 5432 "$session"
# ...until the check timer's command puts it back.
msg=$("$load" --if-missing 2>&1)
[[ $msg == *"was gone"* ]] || { echo "firewall: the check didn't say it reloaded: $msg"; fail=1; }
expect blocked "after the check: session -> host" 10.99.0.1 5432 "$session"
expect blocked "after the check: session -> published port" 10.99.0.1 8080 "$session"
expect open "after the check: Atelier -> session" 10.99.0.2 8787
# With the table there, the check does nothing and says nothing.
before=$(nft list table inet atelier)
msg=$("$load" --if-missing 2>&1)
[[ -z $msg && $(nft list table inet atelier) == "$before" ]] || { echo "firewall: the check touched a loaded table: $msg"; fail=1; }

[[ $fail == 0 ]] && echo "firewall: ok"
exit $fail
