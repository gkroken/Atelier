#!/usr/bin/env bash
# The v1 smoke test (WORKPLAN #8): the Definition of Done end to end, for two users,
# with the deny cases. Atelier runs in a stand-in server (scripts/smoke/host.sh): an
# ubuntu:24.04 container on the host's network, with real accounts alice and bob,
# PAM sign-in and the host's Docker. Sessions are real code-server and JupyterLab
# containers. Playwright's Chromium drives both users (scripts/smoke/flows.py).
#
# Prints one line on success; failures and the log path otherwise. Needs Docker, the
# images below on the host, and Playwright for Python with Chromium.
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p .logs
log=.logs/smoke.log
: >"$log"
for img in ubuntu:24.04 postgres:16 codercom/code-server:4.145.2 quay.io/jupyter/minimal-notebook:lab-4.6.5; do
  docker image inspect "$img" >/dev/null 2>&1 || { echo "smoke: skipped (image $img not on this host)"; exit 0; }
done
python3 -c 'import playwright' 2>/dev/null || { echo "smoke: skipped (needs Playwright for Python)"; exit 0; }

run=$$
host=atelier-smoke-host-$run
pg=atelier-smoke-pg-$run
work=$(mktemp -d "${TMPDIR:-/tmp}/atelier-smoke-XXXXXX")
homes=$work/home
mkdir -p "$homes"
chmod 755 "$work" "$homes" # the stand-in's atelier account reads the binary and the homes
password=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')

cleanup() {
  docker logs "$host" 2>&1 | grep -v -e "$password" -e password >"$work/atelier.log" || true
  cp "$work/atelier.log" .logs/smoke-atelier.log 2>/dev/null || true
  # Only this run's sessions: never another Atelier's.
  for id in $(grep -o 'msg="session started" session=[a-z0-9]*' "$work/atelier.log" | sed 's/.*session=//' | sort -u); do
    for c in $(docker ps -aq --filter "label=atelier.session=$id"); do docker rm -f "$c" >/dev/null 2>&1; done
  done
  docker rm -f "$host" "$pg" >/dev/null 2>&1
  # The homes belong to the stand-in's accounts; remove them as root in a container.
  docker run --rm -v "$work:/w" ubuntu:24.04 rm -rf /w/home >/dev/null 2>&1
  rm -rf -- "$work"
}
trap cleanup EXIT

port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }
webport=$(port); dbport=$(port)
{
  docker run -d --rm --name "$pg" -p "127.0.0.1:$dbport:5432" \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_USER=atelier postgres:16 -c fsync=off
  for _ in $(seq 1 60); do docker exec "$pg" pg_isready -q -h 127.0.0.1 -U atelier && break; sleep 0.5; done
  go build -o "$work/atelier" ./cmd/atelier
} >>"$log" 2>&1 || { echo "smoke: FAILED setting up; see $log" >&2; exit 1; }
cp scripts/smoke/host.sh "$work/host.sh"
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
  sessions: 1
  groupSessions:
    - {group: power, sessions: 4}
  profiles:
    - {name: small, title: Small, cpus: 1, memory: 2GiB, everyone: true}
    - {name: large, title: Large, cpus: 2, memory: 4GiB, groups: [power]}
images:
  - {name: vscode, title: VS Code, reference: "codercom/code-server:4.145.2", ides: [code-server]}
  - {name: jupyter, title: Jupyter, reference: "quay.io/jupyter/minimal-notebook:lab-4.6.5", ides: [jupyterlab]}
YAML
docker run -d --name "$host" --network host \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$work:/smoke:ro" -v "$homes:$homes" \
  -e SMOKE_HOMES="$homes" -e SMOKE_PASSWORD="$password" -e SMOKE_DOCKER_GID="$(stat -c %g /var/run/docker.sock)" \
  ubuntu:24.04 /smoke/host.sh >>"$log" 2>&1 || { echo "smoke: FAILED starting the stand-in; see $log" >&2; exit 1; }
up=
for _ in $(seq 1 60); do
  curl -s -o /dev/null "http://127.0.0.1:$webport/" -H "Host: localhost:$webport" && { up=1; break; }
  sleep 0.5
done
[ -n "$up" ] || { echo "smoke: FAILED: Atelier didn't start; see .logs/smoke-atelier.log" >&2; exit 1; }

SMOKE_PASSWORD="$password" python3 scripts/smoke/flows.py "$webport" "$homes" >>"$log" 2>&1
status=$?
checks=$(grep -c '^ok ' "$log")
if [ $status -ne 0 ]; then
  grep '^FAIL ' "$log" | cut -c1-300 >&2
  echo "smoke: FAILED; full log: $log, Atelier's: .logs/smoke-atelier.log" >&2
  exit 1
fi
echo "smoke: ok — $checks checks, two users"
