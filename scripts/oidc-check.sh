#!/usr/bin/env bash
# OIDC sign-in against a real provider: Keycloak in Docker standing in for the site's
# identity provider (the work server's will be Entra ID or the like), set up as
# docs/install.md tells a site admin to. Atelier runs in the smoke test's stand-in
# server (scripts/smoke/host.sh: real accounts alice and bob, PAM's account stage),
# trusting Keycloak's certificate from a throwaway CA. Chromium signs in through
# Keycloak (scripts/oidc/flows.py).
#
#   scripts/oidc-check.sh     # one line on success; failures and the log path otherwise
#
# Checks: alice signs in through Keycloak and lands on her dashboard; carol, a
# Keycloak user with no account on the host, is refused, and so is a wrong password at
# Keycloak; password sign-in still works beside it. Skips without the images or
# Playwright. About a minute, most of it Keycloak starting.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/oidc.log
: >"$log"
kc_image=quay.io/keycloak/keycloak:26.0
for img in ubuntu:24.04 postgres:16 "$kc_image"; do
  docker image inspect "$img" >/dev/null 2>&1 || { echo "oidc: skipped (image $img not on this host)"; exit 0; }
done
python3 -c 'import playwright' 2>/dev/null || { echo "oidc: skipped (needs Playwright for Python)"; exit 0; }

run=$$
host=atelier-oidc-host-$run
pg=atelier-oidc-pg-$run
kc=atelier-oidc-kc-$run
work=$(mktemp -d "${TMPDIR:-/tmp}/atelier-oidc-XXXXXX")
homes=$work/home
mkdir -p "$homes"
chmod 755 "$work" "$homes"
password=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')
secret=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')
kcadmin=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')

cleanup() {
  docker logs "$host" 2>&1 | grep -v -e "$password" -e "$secret" -e password >.logs/oidc-atelier.log || true
  docker logs "$kc" 2>&1 | grep -v -e "$password" -e "$secret" -e "$kcadmin" | tail -200 >.logs/oidc-keycloak.log || true
  docker rm -f "$host" "$pg" "$kc" >/dev/null 2>&1
  docker run --rm -v "$work:/w" ubuntu:24.04 rm -rf /w/home >/dev/null 2>&1
  rm -rf -- "$work"
}
trap cleanup EXIT

port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
webport=$(port); dbport=$(port); kcport=$(port); kchttp=$(port); kcmgmt=$(port)
issuer=https://localhost:$kcport/realms/main

# A throwaway CA and a certificate for localhost, for Keycloak's https. Atelier trusts
# the CA through SSL_CERT_FILE, as a site trusts its internal CA (images/ca for the
# session images; the host's trust store for Atelier itself).
{
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=Atelier check CA" \
    -keyout "$work/ca.key" -out "$work/ca.pem"
  openssl req -newkey rsa:2048 -nodes -subj "/CN=localhost" -keyout "$work/kc.key" -out "$work/kc.csr"
  printf 'subjectAltName=DNS:localhost\n' >"$work/san.ext"
  openssl x509 -req -in "$work/kc.csr" -CA "$work/ca.pem" -CAkey "$work/ca.key" -CAcreateserial \
    -days 1 -extfile "$work/san.ext" -out "$work/kc.pem"
  chmod 644 "$work/kc.key" "$work/kc.pem" "$work/ca.pem"
} >>"$log" 2>&1 || { echo "oidc: FAILED making certificates; see $log" >&2; exit 1; }

{
  docker run -d --rm --name "$pg" -p "127.0.0.1:$dbport:5432" \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_USER=atelier postgres:16 -c fsync=off
  docker run -d --name "$kc" --network host -v "$work:/certs:ro" \
    -e KC_BOOTSTRAP_ADMIN_USERNAME=admin -e KC_BOOTSTRAP_ADMIN_PASSWORD="$kcadmin" \
    "$kc_image" start-dev --https-port="$kcport" --http-port="$kchttp" --http-management-port="$kcmgmt" \
    --https-certificate-file=/certs/kc.pem --https-certificate-key-file=/certs/kc.key \
    --hostname="https://localhost:$kcport" --hostname-backchannel-dynamic=false
  for _ in $(seq 1 60); do docker exec "$pg" pg_isready -q -h 127.0.0.1 -U atelier && break; sleep 0.5; done
  go build -o "$work/atelier" ./cmd/atelier
} >>"$log" 2>&1 || { echo "oidc: FAILED setting up; see $log" >&2; exit 1; }

# Keycloak: the realm, the client and the users, as docs/install.md describes.
kcadm() { docker exec "$kc" /opt/keycloak/bin/kcadm.sh "$@"; }
up=
for _ in $(seq 1 120); do
  kcadm config credentials --server "http://localhost:$kchttp" --realm master --user admin --password "$kcadmin" >/dev/null 2>&1 && { up=1; break; }
  sleep 1
done
[ -n "$up" ] || { echo "oidc: FAILED: Keycloak didn't start; see .logs/oidc-keycloak.log" >&2; exit 1; }
{
  kcadm create realms -s realm=main -s enabled=true
  # A confidential client with the standard (authorization code) flow only, and the
  # one redirect URI Atelier uses: https://<mainHost>/signin/oidc/callback (http here,
  # as this Atelier serves plain http on loopback).
  kcadm create clients -r main -s clientId=atelier -s enabled=true -s protocol=openid-connect \
    -s publicClient=false -s secret="$secret" -s standardFlowEnabled=true \
    -s directAccessGrantsEnabled=false -s implicitFlowEnabled=false -s serviceAccountsEnabled=false \
    -s "redirectUris=[\"http://localhost:$webport/signin/oidc/callback\"]" \
    -s 'attributes={"pkce.code.challenge.method":"S256"}'
  for u in alice carol; do
    kcadm create users -r main -s username=$u -s enabled=true -s emailVerified=true \
      -s email=$u@example.org -s firstName=$u -s lastName=Check
    kcadm set-password -r main --username $u --new-password "$password"
  done
} >>"$log" 2>&1 || { echo "oidc: FAILED configuring Keycloak; see $log" >&2; exit 1; }

cp scripts/smoke/host.sh "$work/host.sh"
cat >"$work/atelier.yaml" <<YAML
server:
  listen: 127.0.0.1:$webport
  mainHost: localhost:$webport
  sessionsHost: sessions.localhost:$webport
auth:
  pam: {service: atelier}
  oidc:
    issuer: $issuer
    clientId: atelier
    clientSecret: \${ATELIER_OIDC_CLIENT_SECRET}
    usernameClaim: preferred_username
    displayName: Keycloak
database:
  url: postgres://atelier@127.0.0.1:$dbport/atelier?sslmode=disable
YAML
docker run -d --name "$host" --network host \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$work:/smoke:ro" -v "$homes:$homes" \
  -e SMOKE_HOMES="$homes" -e SMOKE_PASSWORD="$password" -e SMOKE_DOCKER_GID="$(stat -c %g /var/run/docker.sock)" \
  -e ATELIER_OIDC_CLIENT_SECRET="$secret" -e SSL_CERT_FILE=/smoke/ca.pem \
  ubuntu:24.04 /smoke/host.sh >>"$log" 2>&1 || { echo "oidc: FAILED starting the stand-in; see $log" >&2; exit 1; }
up=
for _ in $(seq 1 60); do
  curl -s -o /dev/null "http://127.0.0.1:$webport/" -H "Host: localhost:$webport" && { up=1; break; }
  sleep 0.5
done
[ -n "$up" ] || { echo "oidc: FAILED: Atelier didn't start; see .logs/oidc-atelier.log" >&2; exit 1; }

OIDC_PASSWORD="$password" python3 scripts/oidc/flows.py "$webport" >>"$log" 2>&1
status=$?
checks=$(grep -c '^ok ' "$log")
if [ $status -ne 0 ]; then
  grep -E '^(FAIL|Traceback|[A-Za-z.]+Error)' "$log" | cut -c1-300 >&2
  echo "oidc: FAILED; full log: $log, Atelier's: .logs/oidc-atelier.log, Keycloak's: .logs/oidc-keycloak.log" >&2
  exit 1
fi
echo "oidc: ok — $checks checks, Keycloak $(docker exec "$kc" sh -c 'ls /opt/keycloak/lib/lib/main | grep -o "keycloak-core-[0-9.]*" | head -1' 2>/dev/null | sed 's/keycloak-core-//; s/\.$//')"
