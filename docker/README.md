# filebrowser — Docker

Maintained fork of `filebrowser/filebrowser` (upstream archived 2026-09-01, last release v2.63.23).

| Path | Purpose |
|------|---------|
| `docker/alpine/`, `docker/common/`, `docker/s6/` | **Upstream image assets** (init, healthcheck, default settings) — baked in by the Dockerfiles. Do not move. |
| `docker/docker-compose.yaml` + `deploy.sh` | Local stack, built from `../Dockerfile.multistage` |
| `../docker-compose.yml` | Production compose, copied to `/opt/docker/filebrowser/` by `.woodpecker/deploy.yml` |
| `../Dockerfile.multistage` | Self-contained multi-arch build (frontend → Go → busybox runtime) used by CI |

## Local

```bash
cd docker
cp .env.example .env     # set FB_SRV_PATH to the directory you want to serve
./deploy.sh
docker logs filebrowser 2>&1 | grep -i password   # first-boot random admin password
```

Open `http://127.0.0.1:8090`.

## Production (Woodpecker)

1. Push / tag `v*` → `main-ci` runs tests → sonar → pushes `$REGISTRY_NAMESPACE/filebrowser:{latest,<version>}` (amd64 + arm64).
   - tag `v2.63.23-fork.1` → `:v2.63.23-fork.1`; `main` → `:sha-<7>`; other branches → `:<branch>-<7>`
2. Host (once): create `/opt/docker/filebrowser/.env` from `.env.example` with
   `DOCKER_VOLUMES_ROOT=/opt/docker/volumes` and a real `FB_SRV_PATH`.
   `docker network create server_zone` if it doesn't exist.
3. Woodpecker UI → **Run pipeline** → `SERVER_VERSION=<tag>`. The pipeline backs up
   `filebrowser.db` (keeps 5), recreates the container, and waits for `healthy`.

Repo must be **Trusted** in Woodpecker (deploy mounts the docker socket and `/opt/docker`).
Secrets: `DOCKERHUB_USERNAME`, `DOCKERHUB_TOKEN`, `REGISTRY_NAMESPACE`, `SONAR_TOKEN`, `DISCORD_WEBHOOK`.

## Single instance only

Settings, users and shares live in a BoltDB file with an exclusive lock, so you can't run two
replicas against it. For the same reason, `filebrowser config …` / `users …` only work while the
server is **stopped**:

```bash
docker compose stop filebrowser
docker compose run --rm --entrypoint filebrowser filebrowser \
  -d /database/filebrowser.db config set --minimumPasswordLength 12
docker compose start filebrowser
```

## Hardening defaults (both compose files)

- Command runner off (`FB_DISABLE_EXEC=true`). Upstream will never fix that class of bugs.
- Loopback-only bind; front it with the authenticating edge proxy.
- `read_only` rootfs, `cap_drop: ALL`, `no-new-privileges`, uid 1000, memory and pids limits.
- 1h token TTL, because JWTs can't be revoked.
- Don't use `auth.method=proxy` unless the port is reachable **only** through a proxy that
  overwrites the auth header (GHSA-xqp3-jq6g-x3qm).

Security backlog: [`docs/security/fork-remediation-plan.md`](../docs/security/fork-remediation-plan.md).
