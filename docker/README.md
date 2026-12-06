# docker/ — local development

Maintained fork of `filebrowser/filebrowser` (upstream archived 2026-09-01, last release v2.63.23).

Everything here is for running filebrowser on a developer machine. Production is deployed from
the **deployments** repository (`filebrowser/`), not from this folder.

| Folder | What | Start |
|---|---|---|
| `dev/` | The stack, in the production shape: one `filebrowser` container, built from `../Dockerfile.multistage` | `docker/dev/deploy.sh` |
| `alpine/`, `common/`, `s6/` | **Upstream image assets** (init, healthcheck, default settings) — baked in by the Dockerfiles. Do not move. | — |

`dev/` reads its settings and secrets in the same layout as the deployments repository's
`filebrowser/` folder:

```
dev/env/dev.env          non-secret settings — committed     (compose --env-file)
dev/secrets/dev/<name>   Compose secret files — untracked     (dev/secrets.sh)
dev/secrets.sh           creates the missing key (never overwrites)
```

First run on a machine: `docker/dev/secrets.sh`, then `docker/dev/deploy.sh`. Open
`http://127.0.0.1:8090`. On a fresh database the first boot prints a random admin password:
`docker logs filebrowser 2>&1 | grep -i password`. Only the dev environment lives here; other
environments are prepared in the deployments repository.

Data lives under `${DOCKER_VOLUME_PATH}/filebrowser/` (`~/docker/volumes/filebrowser/`):
`config/`, `database/` (Bolt DB + the last 5 pre-deploy backups) and `srv/` (the served files).

| Secret | Consumed by |
|---|---|
| `fb_remotes_key` (64 hex) | `FB_REMOTES_SECRET_KEY_FILE` and `FB_GIT_SECRET_KEY_FILE` — read natively from `/run/secrets` |

Replacing `fb_remotes_key` makes stored remote-server credentials and Git tokens undecryptable.
`secrets.sh` therefore copies an existing `config/remotes.key` instead of generating a new key.
Back it up together with `filebrowser.db`.

```bash
docker/dev/deploy.sh            # back up the DB (keep 5), build, recreate, wait healthy
docker/dev/secrets.sh           # create the key if missing (idempotent)
docker/dev/deploy.sh check      # secrets, compose — no changes
SKIP_BUILD=1 docker/dev/deploy.sh
docker/dev/deploy.sh down       # remove the container; data is kept
docker/dev/deploy.sh ps         # any other argument is passed to docker compose
```

## Images (Woodpecker)

Push / tag `v*` → `main-ci` runs tests → sonar → pushes `$REGISTRY_NAMESPACE/filebrowser:{latest,<version>}`
(amd64 + arm64): tag `v3.1.0` → `:v3.1.0`; `main` → `:sha-<7>`; other branches → `:<branch>-<7>`.
The deployments repository pins one of these tags in `filebrowser/env/production.env`.

## Single instance only

Settings, users and shares live in a BoltDB file with an exclusive lock, so you can't run two
replicas against it. For the same reason, `filebrowser config …` / `users …` only work while the
server is **stopped**:

```bash
docker/dev/deploy.sh stop filebrowser
docker/dev/deploy.sh run --rm --entrypoint filebrowser filebrowser \
  -d /database/filebrowser.db config set --minimumPasswordLength 12
docker/dev/deploy.sh start filebrowser
```

## Hardening defaults (dev and production)

- Command runner off (`FB_DISABLE_EXEC=true`). Upstream will never fix that class of bugs.
- Loopback-only bind; front it with the authenticating edge proxy.
- `read_only` rootfs, `cap_drop: ALL`, `no-new-privileges`, uid 1000, memory and pids limits.
- 1h token TTL, because JWTs can't be revoked.
- Don't use `auth.method=proxy` unless the port is reachable **only** through a proxy that
  overwrites the auth header (GHSA-xqp3-jq6g-x3qm).

Security backlog: [`docs/security/fork-remediation-plan.md`](../docs/security/fork-remediation-plan.md).
