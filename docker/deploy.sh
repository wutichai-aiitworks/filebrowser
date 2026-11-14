#!/usr/bin/env bash
# Build and (re)start the local filebrowser stack. Data volumes are never bounced.
#   ./deploy.sh                 build from ../Dockerfile.multistage and recreate
#   FOLLOW_LOGS=0 ./deploy.sh   do not tail logs at the end
# filebrowser:local is a local tag — never pulled from Docker Hub.
set -euo pipefail
cd "$(dirname "$0")"
[ -f .env ] || { echo "ERROR: docker/.env missing — cp .env.example .env" >&2; exit 1; }
export COMPOSE_ENV_FILES=".env"

set -a
# shellcheck disable=SC1091
source ./.env
set +a

ROOT="${DOCKER_VOLUMES_ROOT:-./data}"
mkdir -p "${ROOT}/filebrowser/config" "${ROOT}/filebrowser/database" "${FB_SRV_PATH:-./data/srv}"
# Container runs as uid 1000; config/database must be writable by it.
# Linux bind mounts pass UIDs through, so the host dir must be owned by 1000.
# Docker Desktop (macOS) proxies bind mounts via VirtioFS and writes as the
# *host* user — chowning to 1000 there makes the dir unwritable. Skip it.
if [ "$(uname -s)" = "Linux" ]; then
  chown -R 1000:1000 "${ROOT}/filebrowser" 2>/dev/null || sudo chown -R 1000:1000 "${ROOT}/filebrowser" || true
fi

FB_COMMIT_SHA="$(git -C .. rev-parse --short=7 HEAD 2>/dev/null || echo local)"
# Shown in the UI: <tag> on a tag, otherwise <branch>_<short commit>.
FB_VERSION="$(sh ../scripts/version.sh)"
export FB_COMMIT_SHA FB_VERSION
echo "Building filebrowser ${FB_VERSION}"

# Back up the Bolt DB before swapping binaries (schema migrations are one-way).
DB="${ROOT}/filebrowser/database/filebrowser.db"
if [ -f "${DB}" ]; then
  cp -p "${DB}" "${DB}.$(date -u +%Y%m%dT%H%M%SZ).bak"
  ls -1t "${DB}".*.bak 2>/dev/null | tail -n +6 | xargs -r rm -f
fi

# BuildKit re-checks base-image metadata against Docker Hub even when cached,
# so a Hub timeout can fail the build. Retry before giving up.
built=0
for attempt in 1 2 3; do
  if docker compose build filebrowser; then
    built=1
    break
  fi
  echo "WARN: docker compose build failed (attempt ${attempt}/3); retrying in 10s..." >&2
  sleep 10
done
if [ "${built}" -ne 1 ]; then
  echo "ERROR: build failed 3 times (likely Docker Hub unreachable). Check VPN/network, then re-run." >&2
  exit 1
fi

docker compose up -d --force-recreate --no-deps filebrowser

state=starting
for _ in $(seq 1 30); do
  state="$(docker inspect -f '{{.State.Health.Status}}' filebrowser 2>/dev/null || echo starting)"
  [ "${state}" = "healthy" ] && break
  sleep 2
done
[ "${state}" = "healthy" ] || { echo "ERROR: filebrowser not healthy" >&2; docker logs --tail 80 filebrowser; exit 1; }

echo "filebrowser (local): http://${FB_BIND:-127.0.0.1}:${FB_PORT:-8090}"
echo "First boot prints a random admin password: docker logs filebrowser 2>&1 | grep -i password"
docker compose ps
if [ "${FOLLOW_LOGS:-1}" = 1 ]; then docker compose logs -f --tail 50 filebrowser; fi
