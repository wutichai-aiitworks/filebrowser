#!/usr/bin/env bash
# Build from source and run the LOCAL DEV filebrowser (docker-compose.yaml in this folder).
# Mirrors production (deployments repo: filebrowser/): same container name, hardening and
# env/ + secrets/ layout. Data volumes are never bounced.
#
#   docker/dev/deploy.sh                 back up the Bolt DB, build, recreate, wait healthy
#   docker/dev/deploy.sh check           validate only: secrets, compose
#   docker/dev/deploy.sh down            stop and remove the container (data and server_zone kept)
#   docker/dev/deploy.sh <compose args>  pass-through, e.g.  ps | logs -f | config | stop
#
# Inputs (as the deployments repo):
#   env/dev.env            non-secret settings, committed      (compose --env-file)
#   secrets/dev/<name>     compose file secrets, untracked     (docker/dev/secrets.sh)
#
# Env:
#   SKIP_BUILD=1           reuse the image already built
#   FOLLOW_LOGS=1          tail the logs when done
set -euo pipefail
cd "$(dirname "$0")"

ENV_FILE="env/dev.env"
SECRETS_DIR="secrets/dev"
[[ -f "$ENV_FILE" ]] || { echo "ERROR: $ENV_FILE not found." >&2; exit 1; }
set -a
# shellcheck disable=SC1090
source "$ENV_FILE"
set +a

ACTION="${1:-up}"

log()  { printf '==> %s\n' "$*"; }
warn() { printf 'WARN: %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

# retry <attempts> <sleep-seconds> <command...>
retry() {
  local attempts="$1" pause="$2" n=1
  shift 2
  until "$@"; do
    (( n >= attempts )) && return 1
    warn "'$*' failed (attempt ${n}/${attempts}); retrying in ${pause}s..."
    sleep "${pause}"
    n=$((n + 1))
  done
}

compose() { docker compose --env-file "$ENV_FILE" "$@"; }

docker info >/dev/null 2>&1 || die "Docker is not running."
[[ -s "${SECRETS_DIR}/fb_remotes_key" ]] || die "${SECRETS_DIR}/fb_remotes_key missing — run docker/dev/secrets.sh."

case "${ACTION}" in
  up|check) ;;
  down)
    log "Stopping and removing filebrowser (data and server_zone are kept)..."
    compose --profile '*' down --remove-orphans
    echo "✓ filebrowser is down."
    exit 0 ;;
  *) compose "$@"; exit $? ;;
esac

compose config -q || die "docker-compose.yaml does not validate with env/dev.env (see above)."
if [[ "${ACTION}" == "check" ]]; then
  echo "✓ Checks passed."
  exit 0
fi

# ── Network and bind-mount targets ────────────────────────────────────────────
if ! docker network inspect server_zone >/dev/null 2>&1; then
  log "Creating external network server_zone..."
  docker network create server_zone >/dev/null
fi
ROOT="${DOCKER_VOLUME_PATH}/filebrowser"
mkdir -p "${ROOT}/config" "${ROOT}/database" "${FB_SRV_PATH}"
# Container runs as uid 1000; config/database must be writable by it. Linux bind mounts
# pass UIDs through; Docker Desktop (macOS) writes as the host user, where chowning to
# 1000 would make the dir unwritable — skip it there.
if [[ "$(uname -s)" == "Linux" ]]; then
  chown -R 1000:1000 "${ROOT}/config" "${ROOT}/database" 2>/dev/null \
    || sudo chown -R 1000:1000 "${ROOT}/config" "${ROOT}/database" || true
fi

# ── Build ─────────────────────────────────────────────────────────────────────
if [[ "${SKIP_BUILD:-0}" == "1" ]]; then
  log "SKIP_BUILD=1: reusing the existing image."
else
  FB_COMMIT_SHA="$(git -C ../.. rev-parse --short=7 HEAD 2>/dev/null || echo local)"
  # Shown in the UI: <tag> on a tag, otherwise <branch>_<short commit>.
  FB_VERSION="$(sh ../../scripts/version.sh)"
  export FB_COMMIT_SHA FB_VERSION
  # BuildKit re-checks base-image metadata on Docker Hub, so Hub hiccups can fail a build.
  log "Building filebrowser ${FB_VERSION}..."
  retry 3 10 compose build filebrowser \
    || die "compose build failed (Docker Hub unreachable? check VPN/network)."
fi

# ── Back up the Bolt DB before swapping binaries (schema migrations are one-way); keep 5 ──
DB="${ROOT}/database/filebrowser.db"
if [[ -f "$DB" ]]; then
  cp -p "$DB" "${DB}.$(date -u +%Y%m%dT%H%M%SZ).bak"
  ls -1t "${DB}".*.bak 2>/dev/null | tail -n +6 | xargs -r rm -f
fi

log "Recreating filebrowser..."
compose up -d --force-recreate --no-deps --wait --wait-timeout 90 filebrowser \
  || { docker logs --tail 80 "${PROJECT_NAME}"; die "filebrowser not healthy."; }

echo ""
echo "✓ filebrowser (dev): http://${FB_BIND:-127.0.0.1}:${FB_PORT:-8090}"
echo "  First boot prints a random admin password: docker logs ${PROJECT_NAME} 2>&1 | grep -i password"
compose ps
[[ "${FOLLOW_LOGS:-0}" == "1" ]] && compose logs -f --tail 50 filebrowser
exit 0
