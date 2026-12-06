#!/usr/bin/env bash
# Create Docker Compose secrets for the dev environment:
#   secrets/dev/<name>   (names match `secrets:` in docker-compose.yaml — and production's)
#
#   docker/dev/secrets.sh     create missing files only (never overwrites)
#
#   fb_remotes_key   AES-256-GCM key (64 hex) sealing remote-server credentials and
#                    Git tokens in the Bolt DB. Replacing it makes every stored
#                    remote/Git secret undecryptable — so when the config volume
#                    already has remotes.key (the earlier layout), THAT key is copied.
#
# Permissions: directory 0700, files 0644 (bind-mounted as-is; the container is uid 1000)
# — as in the deployments repo.
set -euo pipefail
cd "$(dirname "$0")"
DIR="secrets/dev"

ENV_FILE="env/dev.env"
[[ -f "$ENV_FILE" ]] || { echo "ERROR: $ENV_FILE not found." >&2; exit 1; }
set -a
# shellcheck disable=SC1090
source "$ENV_FILE"
set +a

mkdir -p "$DIR"
chmod 700 secrets "$DIR"

f="${DIR}/fb_remotes_key"
old="${DOCKER_VOLUME_PATH}/filebrowser/config/remotes.key"
if [[ -s "$f" ]]; then
  echo "keep     $f"
elif [[ -s "$old" ]]; then
  (umask 077; cp "$old" "$f"); echo "copied   $f  (from ${old})"
else
  (umask 077; openssl rand -hex 32 > "$f"); echo "created  $f"
fi
chmod 644 "$f"
echo "Secrets ready in ${DIR}/ (values not printed). Back up fb_remotes_key with the Bolt DB."
