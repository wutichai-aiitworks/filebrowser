# Remote transfer (SFTP push / pull)

Status: Phase 0–2 implemented (transfers, SSH key profiles, health monitor + connectivity graph); Phase 3 next · Owner: platform · Last updated 2026-11-14

Admins register remote SFTP servers and copy files between filebrowser and
those servers in either direction. A connectivity view shows every server
and its live health.

## Scope decisions

| Decision | Choice |
|---|---|
| Who | **Admin only.** Every endpoint is behind `withAdmin`. |
| Direction | **Push** (local → remote) and **pull** (remote → local). |
| Semantics | **Copy only.** The source is never deleted or modified. |
| Mirroring | Never propagates deletes. A sync only adds or updates files. |

## Threat model

The fork still has unfixed advisories and non-revocable JWTs
(`docs/security/fork-remediation-plan.md`). Stored SSH credentials make
filebrowser a jump host, so a stolen admin session must not equal shell access
to every remote. The controls below are mandatory, not optional hardening.

| Control | Implementation |
|---|---|
| Off by default | `FB_REMOTES_ENABLE=true` is required. With it unset, the routes are not registered at all. |
| Destination allowlist | `FB_REMOTES_ALLOW` holds a comma-separated list of CIDRs, `host` or `host:port` entries. It comes from the environment only and can't be edited from the UI or API. The hostname is resolved, **every** resolved IP is checked, and the connection dials the checked IP, so DNS rebinding can't redirect it. |
| Secrets at rest | AES-256-GCM. The key is read from `FB_REMOTES_SECRET_KEY_FILE` (32 raw bytes, or 64 hex / 44 base64 characters). The AAD binds each ciphertext to its target ID and field, so blobs can't be swapped. A copy of the Bolt DB alone can't decrypt anything. |
| Write-only secrets | The API never returns a private key, passphrase or password. Responses only report `hasSecret` and the public key. |
| Re-authentication | Creating, updating, deleting or pinning a target requires `currentPassword`, checked against the admin's own hash. |
| Host key pinning | Pinning takes two steps. `scan` performs a handshake that **aborts before authentication** and returns the SHA-256 fingerprint. The admin compares it and calls `pin`. Every later connection is rejected on a mismatch. `InsecureIgnoreHostKey` is never used. |
| Remote path jail | Every remote path is `path.Clean`-ed under the target's `basePath`, and anything that escapes it is rejected. |
| Local path safety | Local paths go through the admin's scoped filesystem and `d.Check` rules. Symlinks are skipped on both sides (`Lstat`), which closes the GHSA-7w29 class of bugs. |
| Atomic writes | Each file is written to `<name>.fbpart-<rand>` and renamed when complete. On the remote side the rename uses `posix-rename@openssh.com` when available. |
| Audit | Every job start and end is logged as `remote-transfer` with the admin, target, direction, file count, bytes and result. |
| Recommended remote setup | A dedicated account with `ForceCommand internal-sftp` and `ChrootDirectory`, so a leaked key gives SFTP access only. |

## Configuration

```env
FB_REMOTES_ENABLE=true
FB_REMOTES_ALLOW=10.10.102.0/24,app01.internal:22
FB_REMOTES_SECRET_KEY_FILE=/run/secrets/fb_remotes_key   # openssl rand -hex 32 > fb_remotes_key
FB_REMOTES_MAX_CONCURRENT=2                              # concurrent jobs (default 2)
FB_REMOTES_HEALTH_INTERVAL=60s                           # background health checks; 0 = off, 10s–24h
```

## SSH key profiles

Keys are first-class objects (`remote.KeyProfile`): create (generate ed25519
or import PEM/OpenSSH, optionally passphrase-protected), rename, **rotate**,
delete. A server uses `authType: "profile"` + `keyProfileId`; rotating a
profile re-keys every server using it at once (the UI warns that the new
public key must be installed on each). Deleting a profile still in use is
refused with the list of servers. Profile ciphertexts use their own AEAD
field names, so a profile blob can never be opened as a server's (or vice
versa) even with equal IDs. Servers created before profiles existed keep
working as `authType: "key"` (embedded key, shown as legacy) and can be
switched to a profile from the edit form.

| Method | Path | Notes |
|---|---|---|
| GET | `/keys` | Profiles with `usedBy` (server IDs); never secrets |
| POST | `/keys` | `name, generate \| privateKey + passphrase, currentPassword` |
| PUT | `/keys/{id}` | Rename; with key material = rotate (refused while a server using it is transferring) |
| DELETE | `/keys/{id}` | `currentPassword`; 409 while in use |

## Health monitor & connectivity

A background monitor probes every **pinned** server each
`FB_REMOTES_HEALTH_INTERVAL` (4 in parallel, 15 s timeout each): full
connect + auth + `stat(basePath)`. Unpinned servers are never contacted.
States: `ok`, `slow` (> 750 ms), `down`, `auth`, `hostkey`, `blocked`,
`unverified`, `pending`. Results are in memory; `GET /health` returns them,
`POST /health` runs a sweep now, and `POST /{id}/test` refreshes one.

`POST /{id}/diagnose` runs a step-by-step check and records the resulting
health: **resolve** (allowlist + DNS) → **tcp** → **handshake** (host key vs
pin) → **auth** → **sftp** → **basepath**. It stops at the first failure and
marks later steps `skipped`. On an unpinned server it stops after the
handshake (reporting the fingerprint) and never offers credentials. An
unpinned server that fails before authentication shows `down`/`blocked`
instead of `unverified`. The UI exposes it as **Check connectivity** on each
server card and per row on the Connectivity page.

Settings → **Connectivity** draws this filebrowser as the hub, key profiles on
an inner ring and servers on the outer ring grouped by key, edges coloured by
state with latency, and an animated edge while a transfer runs. A table
below lists state, error, latency and last check per server.

## Data model (Bolt / storm)

```
remote.Target
  ID, Name, Host, Port, Username
  AuthType        "key" | "password"
  SecretBox       sealed private key PEM or password          (never serialised to JSON)
  PassphraseBox   sealed PEM passphrase, optional             (never serialised to JSON)
  PublicKey       authorized_keys line (key auth)
  HostKey         pinned "SHA256:…" fingerprint, "" = unpinned
  BasePath        remote jail root, default "/"
  CreatedAt, UpdatedAt
```

Jobs live in memory: the 200 most recent are kept, plus the audit log line.
Persisting job history is a Phase 2 item.

## API (all admin, all under `/api/remotes`)

| Method | Path | Body / query | Notes |
|---|---|---|---|
| GET | `/status` | | `{enabled, allow, maxConcurrent}`. Always registered, so the UI can hide the feature. |
| GET | `` | | Lists targets (no secrets). |
| POST | `` | `name, host, port, username, authType, generateKey \| privateKey + passphrase \| password, basePath, currentPassword` | |
| PUT | `/{id}` | same fields; a secret is replaced only if it's sent | Changing the host, port or key material clears the pin. |
| DELETE | `/{id}` | `currentPassword` | |
| POST | `/{id}/scan` | | Returns `{fingerprint, algorithm}`. No authentication is attempted. |
| POST | `/{id}/pin` | `fingerprint, currentPassword` | |
| POST | `/{id}/test` | | Full connect: `{ok, latencyMs, basePathExists, error}`. |
| GET | `/{id}/browse` | `?path=` | Lists a remote directory, relative to `basePath`. |
| POST | `/{id}/push` | `sources[], remotePath, conflict` | Returns a job. |
| POST | `/{id}/pull` | `sources[], localPath, conflict` | Returns a job. |
| GET | `/jobs` | | Recent jobs. |
| DELETE | `/jobs/{jobId}` | | Cancels a job. |
| GET | `/health` | | Latest probe per target (Phase 2). |

`conflict` is one of `skip` (the default), `overwrite`, `rename` or `newer`.
`newer` overwrites only when the source mtime is later, which gives a
non-destructive one-way mirror.

## UI

- **Settings → Remote servers:** add, edit and delete targets. Key choices are
  *Generate key* (the default; shows the `authorized_keys` line), *Upload .pem /
  paste* or *Password*. Each target has a **Scan & pin** flow that shows the
  fingerprint for confirmation, and a **Test** button.
- **Files:** "Send to server…" on selected items, and "Pull from server…" in a
  folder, which opens a remote browser. Both use the existing prompt pattern.
- **Transfers panel:** job progress, polled for now and moved to SSE in Phase 2.
- **Connectivity (Phase 2):** an SVG graph with this node at the centre and
  targets around it. Edge colour shows health (ok / slow / down / host key
  mismatch) and edges are labelled with latency.

## Phases

| Phase | Scope |
|---|---|
| 0 | Env config, allowlist, secret sealing, host-key verifier, path jail, tests |
| 1 | Target CRUD, key generation, scan/pin/test, browse, push/pull jobs, admin UI |
| 2 | ✅ SSH key profiles, health monitor, connectivity graph. Still open: persisted job history, SSE push |
| 3 | Scheduled / on-upload rules, "newer" mirror rules, include/exclude filters, resume, bandwidth cap |
| 4 | ✅ Backend-neutral `remote.Tree` + Google Drive targets (docs/features/google-drive.md). Next: S3 / MinIO as another `Tree` |
