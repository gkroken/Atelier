#!/usr/bin/env bash
# The atelier package's life on a stand-in Ubuntu 24.04 server booting systemd, with
# its own Docker, nftables and PostgreSQL (scripts/deb/Dockerfile; privileged, in its
# own network namespace, so the dev host's firewall and Docker are untouched).
#
#   scripts/deb-check.sh     # one line on success; failures and the log path otherwise
#
# Follows docs/install.md: install the package; what it changed (account, docker group,
# /etc/atelier, firewall on, Atelier enabled but waiting for its config); the database
# and atelier.yaml; the guide's config check; start, and the sign-in page served; an
# upgrade (restarted, config and secrets kept); remove (stopped, firewall table kept,
# config kept); install again (starts on the kept config); purge (config and table
# gone, the account and database kept). Builds two package versions with
# scripts/build-deb.sh, and the stand-in image once.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/deb.log
: >"$log"
image=atelier-check/deb-host:2
docker image inspect "$image" >/dev/null 2>&1 ||
  docker build --network host -t "$image" scripts/deb >>"$log" 2>&1 ||
  { echo "deb: FAILED building the stand-in image; see $log" >&2; exit 1; }

v1=0.1~check1
v2=0.1~check2
{ scripts/build-deb.sh "$v1" && scripts/build-deb.sh "$v2"; } >>"$log" 2>&1 ||
  { echo "deb: FAILED building the packages; see $log" >&2; exit 1; }

host=atelier-deb-host-$$
cfg=$(mktemp "${TMPDIR:-/tmp}/atelier-deb-yaml-XXXXXX")
cleanup() {
  docker exec "$host" journalctl --no-pager -u atelier -u atelier-firewall >.logs/deb-journal.log 2>&1 || true
  docker rm -f "$host" >/dev/null 2>&1
  rm -f "dist/atelier_${v1}_amd64.deb" "dist/atelier_${v2}_amd64.deb" "$cfg"
}
trap cleanup EXIT
docker run -d --name "$host" --privileged --cgroupns=private --tmpfs /run --tmpfs /run/lock \
  "$image" >>"$log" 2>&1 || { echo "deb: FAILED starting the stand-in; see $log" >&2; exit 1; }
on() { docker exec "$host" bash -c "$1"; }
for _ in $(seq 1 90); do
  on 'systemctl is-active --quiet docker && systemctl is-active --quiet postgresql' 2>/dev/null && break
  sleep 1
done

failed=0
check() { # name, command run in the stand-in
  if out=$(on "$2" 2>&1); then echo "ok $1" >>"$log"; else echo "FAIL $1: $(echo "$out" | tail -3 | tr '\n' ' ' | cut -c1-300)" >>"$log"; failed=1; fi
}
docker cp "dist/atelier_${v1}_amd64.deb" "$host:/root/" && docker cp "dist/atelier_${v2}_amd64.deb" "$host:/root/" ||
  { echo "deb: FAILED copying the packages; see $log" >&2; exit 1; }

# Install.
on "DEBIAN_FRONTEND=noninteractive apt-get install -y /root/atelier_${v1}_amd64.deb >/root/install.out 2>&1"
on "cat /root/install.out" >>"$log"
check "the package installs without the network" "dpkg -s atelier | grep -qx 'Version: $v1'"
check "its output says atelier joined the docker group" "grep -q 'added the atelier service account to the docker group' /root/install.out"
check "and says what to do next" "grep -q 'write /etc/atelier/atelier.yaml' /root/install.out"
check "atelier is a system account with no shell or home" "getent passwd atelier | grep -q ':/nonexistent:/usr/sbin/nologin$' && [ \$(id -u atelier) -lt 1000 ]"
check "in the docker group, and nothing else besides its own" "[ \"\$(id -nG atelier | tr ' ' '\n' | sort | tr '\n' ' ')\" = 'atelier docker ' ]"
check "/etc/atelier is root:atelier 0750" "[ \"\$(stat -c '%U:%G %a' /etc/atelier)\" = 'root:atelier 750' ]"
check "atelier.env exists, root-only" "[ \"\$(stat -c '%U:%G %a' /etc/atelier/atelier.env)\" = 'root:root 600' ]"
check "the guide and example config are there, minimized image or not" "[ -s /usr/share/atelier/install.md ] && [ -s /usr/share/atelier/atelier.example.yaml ] && [ -x /usr/share/atelier/verify-host.sh ] && [ -s /usr/share/doc/atelier/copyright ]"
check "the example config passes the check" "ATELIER_OIDC_CLIENT_SECRET=x atelier -config-check -config /usr/share/atelier/atelier.example.yaml"
check "the PAM service uses pam_sss" "grep -q '^auth *required pam_sss.so' /etc/pam.d/atelier"
check "the firewall is on" "systemctl is-active --quiet atelier-firewall && nft list table inet atelier >/dev/null"
check "with its check timer" "systemctl is-active --quiet atelier-firewall-check.timer"
check "Atelier is enabled but waits for its config" "systemctl is-enabled --quiet atelier && ! systemctl is-active --quiet atelier && ! systemctl is-failed --quiet atelier"

# Configure, as the guide says.
on "cd / && runuser -u postgres -- createuser atelier && runuser -u postgres -- createdb -O atelier atelier" >>"$log" 2>&1
cat >"$cfg" <<'YAML'
server:
  listen: 127.0.0.1:8080
  mainHost: localhost:8080
  sessionsHost: sessions.localhost:8080
auth:
  pam: {service: atelier}
  oidc:
    issuer: https://login.example.org/realms/main
    clientId: atelier
    clientSecret: ${ATELIER_OIDC_CLIENT_SECRET}
database:
  url: postgres:///atelier?host=/var/run/postgresql
YAML
docker cp "$cfg" "$host:/etc/atelier/atelier.yaml" >>"$log" 2>&1
on "chown root:atelier /etc/atelier/atelier.yaml && chmod 0640 /etc/atelier/atelier.yaml"
on "printf \"ATELIER_OIDC_CLIENT_SECRET='not a real; secret \\\$x'\\n\" >/etc/atelier/atelier.env"
guide_check=$(sed -n '/^sudo sh -c/,/atelier.yaml.$/p' docs/install.md | sed 's/^sudo //')
[ -n "$guide_check" ] || { echo "FAIL the guide's config check command wasn't found" >>"$log"; failed=1; }
check "the guide's config check passes" "$guide_check | grep -q 'config ok'"
check "Atelier starts" "systemctl start atelier && systemctl is-active --quiet atelier"
check "and serves the sign-in page" "for i in \$(seq 1 120); do curl -sf -H 'Host: localhost:8080' http://127.0.0.1:8080/signin | grep -q 'Sign in with single sign-on' && exit 0; sleep 1; done; exit 1"
check "as the atelier account" "[ \"\$(ps -o user= -p \$(systemctl show -p MainPID --value atelier))\" = atelier ]"
check "and the atelier account can reach Docker (the docker group works)" "runuser -u atelier -- docker info -f '{{.ServerVersion}}' >/dev/null"

# Upgrade.
pid1=$(on "systemctl show -p MainPID --value atelier")
fw1=$(on "systemctl show -p ActiveEnterTimestampMonotonic --value atelier-firewall")
on "DEBIAN_FRONTEND=noninteractive apt-get install -y /root/atelier_${v2}_amd64.deb" >>"$log" 2>&1
check "an upgrade installs" "dpkg -s atelier | grep -qx 'Version: $v2'"
check "and restarts Atelier" "systemctl is-active --quiet atelier && [ \"\$(systemctl show -p MainPID --value atelier)\" != '$pid1' ]"
check "without stopping the firewall (reloaded in place, never left open)" "systemctl is-active --quiet atelier-firewall && [ \"\$(systemctl show -p ActiveEnterTimestampMonotonic --value atelier-firewall)\" = '$fw1' ] && nft list table inet atelier >/dev/null"
check "keeping atelier.yaml and atelier.env" "grep -q 'localhost:8080' /etc/atelier/atelier.yaml && grep -q 'not a real' /etc/atelier/atelier.env"

# Remove, then install again, then purge.
on "DEBIAN_FRONTEND=noninteractive apt-get remove -y atelier" >>"$log" 2>&1
check "remove stops Atelier" "! systemctl is-active --quiet atelier && [ ! -e /usr/bin/atelier ]"
check "but leaves the firewall table loaded" "nft list table inet atelier >/dev/null"
check "and the config in place" "[ -e /etc/atelier/atelier.yaml ] && [ -e /etc/atelier/atelier.nft ]"
on "DEBIAN_FRONTEND=noninteractive apt-get install -y /root/atelier_${v2}_amd64.deb" >>"$log" 2>&1
check "installing again starts it on the kept config" "systemctl is-active --quiet atelier && systemctl is-active --quiet atelier-firewall"
on "DEBIAN_FRONTEND=noninteractive apt-get purge -y atelier" >>"$log" 2>&1
check "purge removes /etc/atelier and the firewall table" "[ ! -e /etc/atelier ] && ! nft list table inet atelier >/dev/null 2>&1 && [ ! -e /etc/pam.d/atelier ]"
check "and keeps the account and the database" "getent passwd atelier >/dev/null && runuser -u postgres -- psql -lqt | grep -q '^ *atelier '"
check "nothing of the package is left" "! dpkg -s atelier >/dev/null 2>&1 && [ ! -e /usr/lib/systemd/system/atelier.service ]"

checks=$(grep -c '^ok ' "$log")
if [ $failed -ne 0 ]; then
  grep '^FAIL ' "$log" >&2
  echo "deb: FAILED; full log: $log, the journal: .logs/deb-journal.log" >&2
  exit 1
fi
echo "deb: ok — $checks checks, install, upgrade, remove, reinstall, purge on Ubuntu 24.04"
