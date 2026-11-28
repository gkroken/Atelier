#!/usr/bin/env bash
# A PostgreSQL for a development machine (deploy/config/atelier.dev.yaml points at it):
# postgres:16 in Docker on 127.0.0.1:5433 only, data in the volume atelier-dev-db so
# sessions survive restarts as on a server. Trust authentication: anyone on this
# machine can connect, so never put real data in it.
#
#   scripts/dev-db.sh          # start (or confirm it's running)
#   scripts/dev-db.sh stop     # stop; the data stays
#   scripts/dev-db.sh reset    # stop and delete the data
set -euo pipefail
name=atelier-dev-db
image=${ATELIER_DEV_POSTGRES_IMAGE:-postgres:16}
case ${1:-start} in
  stop) docker rm -f "$name" >/dev/null 2>&1 || true; echo "dev-db: stopped (data kept)" ;;
  reset) docker rm -f "$name" >/dev/null 2>&1 || true; docker volume rm -f "$name" >/dev/null; echo "dev-db: data deleted" ;;
  start)
    if [[ $(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null) == true ]]; then
      echo "dev-db: running on 127.0.0.1:5433"; exit 0
    fi
    docker rm -f "$name" >/dev/null 2>&1 || true
    docker run -d --name "$name" --restart unless-stopped -p 127.0.0.1:5433:5432 \
      -v "$name":/var/lib/postgresql/data -e POSTGRES_HOST_AUTH_METHOD=trust \
      -e POSTGRES_USER=atelier -e POSTGRES_DB=atelier "$image" >/dev/null
    for _ in $(seq 1 60); do
      docker exec "$name" pg_isready -q -h 127.0.0.1 -U atelier 2>/dev/null && { echo "dev-db: running on 127.0.0.1:5433"; exit 0; }
      sleep 0.5
    done
    echo "dev-db: started but not ready; docker logs $name" >&2; exit 1 ;;
  *) echo "usage: dev-db.sh [start|stop|reset]" >&2; exit 2 ;;
esac
