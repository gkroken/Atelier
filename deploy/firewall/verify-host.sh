#!/usr/bin/env bash
# Live deny tests for Atelier's host firewall (ADR-0015) on a real host. Run as root,
# with Atelier's session network in place (it exists once Atelier has started a
# session):
#
#   sudo deploy/firewall/verify-host.sh <image>
#
# <image> is any IDE image already on the host (it needs bash and getent; every IDE
# image has them). Nothing is pulled. A probe "session" starts on the session network
# as Atelier starts one (no capabilities, an unprivileged user), and this checks every
# row of ADR-0015's table:
#
#   session -> a service on the host's 0.0.0.0   blocked
#   session -> a port published on the host       blocked
#   session -> link-local metadata                not open
#   session -> DNS                                works
#   session -> the internet                       reported (allowed, if the host has it)
#   Atelier's account -> session                  reaches it
#   another host account (nobody) -> session      blocked
#   atelier-firewall.service, its check timer     active
#
# Environment: ATELIER_USER (default atelier), NETWORK (atelier-sessions),
# BRIDGE (atelier0). Exits non-zero if any check fails.
set -uo pipefail

image=${1:?usage: verify-host.sh <image already on this host>}
user=${ATELIER_USER:-atelier}
network=${NETWORK:-atelier-sessions}
bridge=${BRIDGE:-atelier0}

die() { echo "verify-host: $*" >&2; exit 2; }
[[ $(id -u) == 0 ]] || die "run as root (it probes as other accounts)"
for c in docker nft python3 setpriv; do command -v "$c" >/dev/null || die "needs $c"; done
id "$user" >/dev/null 2>&1 || die "no account $user (set ATELIER_USER)"
nft list table inet atelier >/dev/null 2>&1 || die "the atelier nft table isn't loaded: systemctl start atelier-firewall"
ip link show "$bridge" >/dev/null 2>&1 || die "no interface $bridge: has Atelier made the session network yet?"
docker image inspect "$image" >/dev/null 2>&1 || die "image $image isn't on this host"

tag=atelier-fwcheck-$$
cleanup() {
  docker rm -f "$tag" "$tag-pub" >/dev/null 2>&1
  [[ -n ${listener:-} ]] && kill "$listener" 2>/dev/null
}
trap cleanup EXIT

port() { python3 -c 'import socket; s=socket.socket(); s.bind(("", 0)); print(s.getsockname()[1])'; }

# A service on the host's 0.0.0.0.
hostport=$(port)
python3 -c 'import socket,sys
s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("0.0.0.0", int(sys.argv[1]))); s.listen()
while True: s.accept()[0].close()' "$hostport" &
listener=$!

# A container on Docker's default bridge with a port published on the host.
pubport=$(port)
docker run -d --rm --name "$tag-pub" -p "$pubport:9" --entrypoint sleep "$image" 300 >/dev/null ||
  die "could not start the published-port container"

# The probe session, as Atelier starts one.
docker run -d --rm --name "$tag" --network "$network" --cap-drop ALL \
  --security-opt no-new-privileges --user 65534:65534 --entrypoint sleep "$image" 300 >/dev/null ||
  die "could not start the probe session on $network"
ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$tag")
gw=$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' "$network")
[[ -n $ip && -n $gw ]] || die "could not read the probe's address or the network's gateway"
sleep 1

fail=0
check() { # check <what> <want> <got>
  if [[ $3 == "$2" ]]; then echo "ok    $1: $3"; else echo "FAIL  $1: want $2, got $3"; fail=1; fi
}

# From the session: open, closed (refused or unreachable), or blocked (no answer).
from_session() {
  timeout 3 docker exec "$tag" bash -c "exec 3<>/dev/tcp/$1/$2" >/dev/null 2>&1
  case $? in 0) echo open ;; 124) echo blocked ;; *) echo closed ;; esac
}
# From the host as an account: the same, to a port nothing in the session listens on.
from_host_as() {
  setpriv --reuid="$1" --regid="$(id -g "$1")" --clear-groups python3 -c 'import socket,sys
c=socket.socket(); c.settimeout(3)
try: c.connect((sys.argv[1], 1)); print("open")
except socket.timeout: print("blocked")
except OSError: print("closed")' "$ip"
}

for unit in atelier-firewall.service atelier-firewall-check.timer; do
  check "$unit" active "$(systemctl is-active "$unit" 2>/dev/null)"
done
check "session -> host service on 0.0.0.0 (gateway $gw:$hostport)" blocked "$(from_session "$gw" "$hostport")"
check "session -> port published on the host ($gw:$pubport)" blocked "$(from_session "$gw" "$pubport")"
meta=$(from_session 169.254.169.254 80)
check "session -> link-local metadata (169.254.169.254)" "not open" "$([[ $meta == open ]] && echo open || echo "not open")"
if timeout 5 docker exec "$tag" getent hosts example.com >/dev/null 2>&1; then dns=works; else dns=fails; fi
check "session -> DNS (example.com)" works "$dns"
echo "info  session -> the internet (1.1.1.1:443): $(from_session 1.1.1.1 443) (allowed by Atelier; your network decides)"
check "$user -> session ($ip)" closed "$(from_host_as "$user")"
check "nobody -> session ($ip)" blocked "$(from_host_as nobody)"

[[ $fail == 0 ]] && echo "verify-host: all checks passed"
exit $fail
