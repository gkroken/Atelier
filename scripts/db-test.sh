#!/usr/bin/env bash
# Runs the PostgreSQL tests (internal/db by default; anything that reads
# ATELIER_TEST_DATABASE_URL) against a throwaway PostgreSQL 16 in Docker: on
# 127.0.0.1 only, data in memory, removed afterwards. With ATELIER_TEST_DATABASE_URL
# already set, uses that server instead. Prints one line, like scripts/test.sh.
set -uo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root" || exit 2
image=${ATELIER_TEST_POSTGRES_IMAGE:-postgres:16}
# Arguments, if any, replace the default packages: go test flags and packages, e.g.
#   ATELIER_DOCKER_LIVE=1 scripts/db-test.sh -run TestLiveRestart ./internal/launcher/
pkgs=(./internal/db/...)
(($#)) && pkgs=("$@")

if [[ -z ${ATELIER_TEST_DATABASE_URL:-} ]]; then
  if ! docker image inspect "$image" >/dev/null 2>&1; then
    echo "db: skipped (no Docker, or no $image image here; this never pulls)"
    exit 0
  fi
  name=atelier-dbtest-$$
  trap 'docker rm -f "$name" >/dev/null 2>&1' EXIT
  docker run -d --rm --name "$name" -p 127.0.0.1::5432 --tmpfs /var/lib/postgresql/data \
    -e POSTGRES_HOST_AUTH_METHOD=trust "$image" -c fsync=off >/dev/null || { echo "db: FAILED — could not start $image"; exit 1; }
  port=$(docker port "$name" 5432/tcp | head -1 | sed 's/.*://')
  for _ in $(seq 1 60); do
    docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres 2>/dev/null && break
    sleep 0.5
  done
  export ATELIER_TEST_DATABASE_URL="postgres://postgres@127.0.0.1:$port/postgres?sslmode=disable"
fi

TEST_LABEL=db scripts/test.sh -count=1 "${pkgs[@]}"  # not exec: the trap removes the container
