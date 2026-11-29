#!/usr/bin/env bash
# Sign-in through pam_sss, and accounts and groups through SSSD, as docs/install.md
# sets up an AD-joined host. An OpenLDAP container stands in for AD (SSSD's
# id_provider is ldap here, ad there); Atelier runs in a stand-in server
# (scripts/sssd/host.sh) as its own non-root account with no access to /etc/shadow,
# which is the case ADR-0017 relies on.
#
#   scripts/sssd-check.sh     # one line on success; failures and the log path otherwise
#
# Checks: password sign-in, wrong password and unknown name refused, SSSD groups
# deciding admin and profiles, and a session running as the SSSD account ID with only
# that home mounted. Skips without the images. Builds scripts/sssd/Dockerfile once.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/sssd.log
: >"$log"
ldap_image=osixia/openldap:1.5.0
host_image=atelier-check/sssd-host:1
for img in postgres:16 "$ldap_image" codercom/code-server:4.145.2; do
  docker image inspect "$img" >/dev/null 2>&1 || { echo "sssd: skipped (image $img not on this host)"; exit 0; }
done
docker image inspect "$host_image" >/dev/null 2>&1 ||
  docker build --network host -t "$host_image" scripts/sssd >>"$log" 2>&1 ||
  { echo "sssd: FAILED building the stand-in image; see $log" >&2; exit 1; }

run=$$
host=atelier-sssd-host-$run
pg=atelier-sssd-pg-$run
ldap=atelier-sssd-ldap-$run
work=$(mktemp -d "${TMPDIR:-/tmp}/atelier-sssd-XXXXXX")
homes=$work/home
mkdir -p "$homes"
chmod 755 "$work" "$homes"
password=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
ldapadmin=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
ldapread=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')

cleanup() {
  docker logs "$host" 2>&1 | grep -v -e "$password" -e "$ldapread" -e password >.logs/sssd-atelier.log || true
  for id in $(grep -o 'msg="session started" session=[a-z0-9]*' .logs/sssd-atelier.log | sed 's/.*session=//' | sort -u); do
    for c in $(docker ps -aq --filter "label=atelier.session=$id"); do docker rm -f "$c" >/dev/null 2>&1; done
  done
  docker rm -f "$host" "$pg" "$ldap" >/dev/null 2>&1
  docker run --rm -v "$work:/w" ubuntu:24.04 rm -rf /w/home >/dev/null 2>&1
  rm -rf -- "$work"
}
trap cleanup EXIT

port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
webport=$(port); dbport=$(port); ldapport=$(port); ldapsport=$(port)
{
  docker run -d --rm --name "$pg" -p "127.0.0.1:$dbport:5432" \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_USER=atelier postgres:16 -c fsync=off
  docker run -d --rm --name "$ldap" -p "127.0.0.1:$ldapport:389" -p "127.0.0.1:$ldapsport:636" \
    -e LDAP_ORGANISATION=Example -e LDAP_DOMAIN=example.org -e LDAP_ADMIN_PASSWORD="$ldapadmin" \
    -e LDAP_READONLY_USER=true -e LDAP_READONLY_USER_USERNAME=readonly \
    -e LDAP_READONLY_USER_PASSWORD="$ldapread" -e LDAP_TLS=false "$ldap_image"
  for _ in $(seq 1 60); do docker exec "$pg" pg_isready -q -h 127.0.0.1 -U atelier && break; sleep 0.5; done
  go build -o "$work/atelier" ./cmd/atelier
  sed "s|HOMES|$homes|" scripts/sssd/seed.ldif >"$work/seed.ldif"
} >>"$log" 2>&1 || { echo "sssd: FAILED setting up; see $log" >&2; exit 1; }
seeded=
for _ in $(seq 1 60); do
  docker exec -i "$ldap" ldapadd -x -H ldap://127.0.0.1 -D cn=admin,dc=example,dc=org -w "$ldapadmin" <"$work/seed.ldif" >>"$log" 2>&1 && { seeded=1; break; }
  sleep 1
done
[ -n "$seeded" ] || { echo "sssd: FAILED seeding LDAP; see $log" >&2; exit 1; }
for u in alice bob; do
  docker exec "$ldap" ldappasswd -x -H ldap://127.0.0.1 -D cn=admin,dc=example,dc=org -w "$ldapadmin" \
    -s "$password" "uid=$u,ou=people,dc=example,dc=org" >>"$log" 2>&1 ||
    { echo "sssd: FAILED setting passwords; see $log" >&2; exit 1; }
done

cat >"$work/atelier.yaml" <<YAML
server:
  listen: 127.0.0.1:$webport
  mainHost: localhost:$webport
  sessionsHost: sessions.localhost:$webport
auth:
  pam: {service: atelier}
database:
  url: postgres://atelier@127.0.0.1:$dbport/atelier?sslmode=disable
admin:
  groups: [atelier-admins]
limits:
  sessions: 2
  profiles:
    - {name: small, title: Small, cpus: 1, memory: 2GiB, everyone: true}
    - {name: large, title: Large, cpus: 2, memory: 4GiB, groups: [atelier-power]}
images:
  - {name: vscode, title: VS Code, reference: "codercom/code-server:4.145.2", ides: [code-server]}
YAML
cp scripts/sssd/host.sh "$work/host.sh"
docker run -d --name "$host" --network host \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$work:/check:ro" -v "$homes:$homes" \
  -e CHECK_HOMES="$homes" -e CHECK_LDAP_PORT="$ldapport" -e CHECK_LDAP_BIND_PW="$ldapread" -e CHECK_DOCKER_GID="$(stat -c %g /var/run/docker.sock)" \
  "$host_image" /check/host.sh >>"$log" 2>&1 || { echo "sssd: FAILED starting the stand-in; see $log" >&2; exit 1; }
up=
for _ in $(seq 1 60); do
  curl -s -o /dev/null "http://127.0.0.1:$webport/" -H "Host: localhost:$webport" && { up=1; break; }
  sleep 0.5
done
[ -n "$up" ] || { echo "sssd: FAILED: Atelier didn't start; see .logs/sssd-atelier.log" >&2; exit 1; }

CHECK_PASSWORD="$password" CHECK_HOMES="$homes" python3 scripts/sssd/flows.py "$webport" >>"$log" 2>&1
status=$?
checks=$(grep -c '^ok ' "$log")
if [ $status -ne 0 ]; then
  grep -E '^(FAIL|Traceback|[A-Za-z.]+Error)' "$log" | cut -c1-300 >&2
  echo "sssd: FAILED; full log: $log, Atelier's: .logs/sssd-atelier.log" >&2
  exit 1
fi
echo "sssd: ok — $checks checks, SSSD $(docker exec "$host" sssd --version 2>/dev/null)"
