# Fork security remediation plan

**Baseline:** upstream `v2.63.23` (2026-07-27), the final release. Upstream archived on 2026-09-01.
**Source:** 62 published advisories at `github.com/filebrowser/filebrowser/security/advisories`, pulled 2026-11-13.
**Fork versioning:** `v2.63.23-fork.N`. The tag drives the image tag in `.woodpecker/main-ci.yml`.

## Status (2026-11-16)

Phases 0–3 and the JWT part of Phase 4 are done. They are uncommitted on `main`. `go test -race ./...` passes, govulncheck reports 0 reachable vulnerabilities, and `pnpm audit --prod` is clean.

| Item | Status | Fix | Regression test |
|---|---|---|---|
| Phase 0: Go toolchain | ✅ | `toolchain go1.26.11`. Bumped brotli 1.2.7, compress 1.20.2, x/net 0.60.0 and x/crypto 0.57.0 (x/crypto was not in this plan; govulncheck found it). `go` directive is now 1.26.0. | CI govulncheck gate |
| Phase 0: frontend | ✅ | dompurify, vue, vue-i18n, csv-parse 7, katex 0.18 (direct, because it's a peer dependency of marked-katex-extension). Range-scoped `pnpm.overrides` for xmldom, brace-expansion, lodash, nanoid, postcss, source-map-js and uuid. | CI `pnpm audit --audit-level=high` |
| Phase 0: CI | ✅ | govulncheck is blocking in `main-ci.yml` and `test.yml`. Added the pnpm audit step. Disabled the GitHub goreleaser `release` job. | |
| GHSA-c4fr | ✅ | 400 when POSTing to a directory. A failed upload removes the file non-recursively, and only when this request created it. | `upload_cleanup_test.go` |
| GHSA-39cx | ✅ | 403 before the WebSocket upgrade. 64 KiB read limit and a 30 s first-command deadline. `/api/command` is only routed when exec is enabled. | `commands_test.go` |
| GHSA-448h | ✅ | 5 MiB cap, checked on stat and enforced on read. At most 4 conversions run at once. | `subtitle_test.go` |
| GHSA-7w29 | ✅ | `files.WithAuthorizer`: `ScopedFs.within()` checks the rules against the **resolved** path. Bound per request in `withUser` and in public shares (`data.bindRules`). Also covers FollowExternalSymlinks. | `rules_symlink_test.go` |
| GHSA-8q5j | ✅ | `files.IsServable` stats the target, so a symlink to a FIFO is caught. Raw, public, archive walk, subtitle and share creation all refuse non-regular files. | `fifo_unix_test.go` |
| GHSA-r6pg / m8v4 | ✅ | `revokeShares` matches each link by its on-disk real path across every owner. It runs on delete, on rename (source and replaced destination) and on copy-over. A delete is refused if revocation fails. Also fixed `share.Storage.All` skipping entries. | `share_revoke_test.go` |
| GHSA-4r8p | ✅ | Per-upload `tryLock` from the size check through the write. A concurrent chunk gets 409. | `tus_concurrency_test.go` |
| JWT revocation (Phase 4) | ✅ | `User.SessionEpoch` is stamped in the token and must match. `Storage.Update` never accepts it from clients and bumps it on any password change. `POST /api/logout` revokes this token's `jti` (in memory); `?everywhere=true` bumps the epoch. A self password change returns a fresh token in `X-Auth-Token`. | `session_test.go` |
| Login throttling | ✅ (new) | Per username, case-insensitive: 5 free failures, then 30 s doubling up to 15 min, with 429 and `Retry-After`. Unknown names are throttled the same way. Failures are logged with the IP. | `session_test.go` |
| Security headers | ✅ (new) | CSP plus `frame-ancestors 'self'`, `base-uri` and `form-action`. Also XFO SAMEORIGIN, nosniff, Referrer-Policy, COOP and Permissions-Policy, plus HSTS over HTTPS or `X-Forwarded-Proto: https`. | `session_test.go` |
| Single-use refresh | ⏭ skipped | Revoking the old `jti` on renew would sign out a second tab that still holds it. Kept the 2 h expiry instead. | |
| Share fingerprint (defense in depth) | ⏭ open | Needs a share schema change. | |
| Exec `noexec` build tag, proxy `trustedProxies` | ⏭ open | Phase 4 design items. | |

Known limits: the `jti` denylist and login throttle are in memory, which is fine for a single instance. After a restart, an individually logged-out token works again until it expires; epoch revocations persist. Per-IP rate limiting belongs at the edge (gateway or Cloudflare).

## 1. Triage

| Bucket | Count | Status in fork |
|---|---|---|
| Fixed upstream at ≤ v2.63.23 | 47 | Already in the baseline. Nothing to do except keep regression tests. |
| **Published after the final release, unpatched** | **8** | **Phases 1–3 below** |
| Won't fix upstream (by design: exec runner, JWT, proxy header) | 7 | Phase 4: mitigate now, redesign later |
| Dependency / toolchain CVEs (govulncheck, pnpm audit) | 23 Go + 48 npm | Phase 0 |

### Unpatched advisories (affect ≤ 2.63.23)

| Pri | GHSA | Sev | Issue | Sink |
|---|---|---|---|---|
| P1 | GHSA-c4fr-5f24-4wrj | high | Upload failure-cleanup does a recursive `RemoveAll` on a directory, bypassing `Perm.Delete` and deny rules | `http/resource.go:183` |
| P1 | GHSA-448h-jr2h-3vhp | high | Subtitle conversion reads the whole file into memory (OOM) | `http/subtitle.go:56,62` |
| P1 | GHSA-39cx-23x9-5c8p | medium | Command WebSocket buffers an unbounded message before the permission check | `http/commands.go:51,64` |
| P2 | GHSA-7w29-q235-57m9 | medium | A symlink inside the scope aliases rule-denied paths (read and overwrite) | `files/scoped.go:96` + `http/data.go:48` |
| P2 | GHSA-8q5j-8wcr-8v2v | medium | Archive download / public download hangs forever on a FIFO (also anonymous via a share) | `http/raw.go:136-142`, `http/public.go` |
| P3 | GHSA-r6pg-pg54-rcr5 | low | Deleting another user's shared file leaves their public link alive | `http/resource.go:110`, `storage/bolt/share.go:94` |
| P3 | GHSA-m8v4-4w34-rrvf | low | Renaming a shared file leaves the public link alive (it later serves new content) | `http/resource.go:398` |
| P3 | GHSA-4r8p-gqj2-mwgm | low | Concurrent TUS PATCHes write past `Upload-Length` | `http/tus_handlers.go:237-291` |

### Won't-fix upstream (mitigated by deploy config, redesign in Phase 4)

GHSA-3q2w-42mv-cph4, GHSA-hc8f-m8g5-8362, GHSA-8c9q-7855-wfxq, GHSA-jvpw-637p-h3pw (exec runner / hooks) ·
GHSA-v7vv-5wj2-gfcj, GHSA-7xwp-2cpp-p8r7 (JWT not revocable) · GHSA-xqp3-jq6g-x3qm (proxy auth header forgery).

---

## 2. Phases

Each fix ships with a regression test named after the GHSA (e.g. `TestGHSA_c4fr_UploadToDirRejected`) that
reproduces the advisory's PoC. Upstream's tests for earlier GHSAs follow this pattern in `http/*_test.go`.

### Phase 0: toolchain and dependencies (≈0.5 day)

- **Go toolchain ≥ 1.26.11.** Covers 18 stdlib CVEs in `net/http`, `crypto/tls`, `crypto/x509`, `html/template`, `encoding/asn1` and `net/url`.
  Set `toolchain go1.26.11` in `go.mod`. CI images use `golang:1.26-bookworm` (floating patch).
- `go get github.com/andybalholm/brotli@v1.2.7 github.com/klauspost/compress@v1.20.2 golang.org/x/net@v0.60.0 && go mod tidy`
- Frontend: `pnpm up dompurify@^3.4.17 vue-i18n@^11.4.14 lodash@^4.18.1 postcss@^8.5.23 katex@^0.18.2 csv-parse@^7.0.2`,
  plus `pnpm.overrides` for the transitive ones (`@xmldom/xmldom>=0.8.15`, `nanoid>=3.3.18`, `source-map-js>=1.2.2`,
  `@vue/server-renderer>=3.5.42`, `@intlify/*>=11.4.14`). Re-run `pnpm audit --prod` until it's clean.
- **Flip the CI gate:** remove `|| true` after `govulncheck` in `.woodpecker/main-ci.yml` and `test.yml`. Add `pnpm audit --prod --audit-level=high`.
- Disable `.github/workflows/ci.yaml` → `release` job (goreleaser pushes to upstream Docker Hub names). Woodpecker is the release path now.

### Phase 1: high impact (≈1.5 days)

**GHSA-c4fr: upload cleanup deletes directories**
- In `resourcePostHandler`, after `NewFileInfo` succeeds: `if file.IsDir { return http.StatusBadRequest, nil }`. This matches `tusPostHandler`.
- Track `existed := err == nil`. On write failure, clean up **only if the file didn't exist before**, and use
  `Fs.Remove` (non-recursive), never `RemoveAll`.
- Test: POST `?override=true` at a directory that holds a rule-denied child returns 400, and the tree is intact.

**GHSA-448h: subtitle memory exhaustion**
- Reject when `file.Size > maxSubtitleBytes` (default 5 MiB) with 413, *before* opening.
- Wrap the reader in `io.LimitReader(fd, max+1)` on both branches, which guards against size races.
- Bound concurrency with a package-level semaphore (e.g. 4) so parallel requests can't multiply the cap.

**GHSA-39cx: command WebSocket unbounded read**
- Move the `!d.server.EnableExec || !d.user.Perm.Execute` check **before** `upgrader.Upgrade` and return HTTP 403.
- `conn.SetReadLimit(64 << 10)` immediately after the upgrade.
- In `http/http.go`, register `/api/command` only when `EnableExec` is true.

### Phase 2: access-control integrity (≈2–3 days)

**GHSA-7w29: symlink aliases bypass rules** (the architectural one)
- The root cause is that rules are evaluated on the lexical path while `ScopedFs` acts on the resolved path.
- Fix at the single chokepoint: give `ScopedFs` an optional `Authorize func(virtualPath string) bool`.
  In `within()`, after `EvalSymlinks` proves containment, convert the resolved path back to a scope-relative
  virtual path and call `Authorize`. Return `os.ErrPermission` on deny.
- Wire it where the user Fs is built (`users.User` → `ScopedFs`) with a closure over `data.CheckRules`.
  Every operation (raw, resource GET/PUT/POST/PATCH/DELETE, TUS, archive walk, public share) then gets coverage for free.
- Listings: hide entries whose resolved target is denied (`files/listing`).
- Tests: a read and a write through `/allowed/link → /denied` both fail, and a link to an allowed target still works.
  Include the Windows-separator and case-insensitive variants (see GHSA-fgm5).

**GHSA-8q5j: FIFO hangs**
- `getFiles` (`http/raw.go:136`): skip any entry where `!info.Mode().IsRegular()`. That covers FIFOs, sockets and devices.
- `publicDlHandler`: apply the same `files.IsNamedPipe` / non-regular guard as `rawHandler`.
- `sharePostHandler`: refuse to create a share for a non-regular, non-directory target.

### Phase 3: share lifecycle and TUS race (≈1.5 days)

**GHSA-r6pg + GHSA-m8v4: dangling public shares**
- Shares store `Path` *relative to the owner's scope*, so an owner-agnostic prefix delete would be wrong across
  users with different scopes. Add `Share.DeleteByRealPathPrefix(realPath string)`. It resolves each share's real
  path as `owner.Scope + link.Path` and deletes the matches. Keep the owner-filtered `DeleteWithPathPrefix` for
  the share-management API (the GHSA-5ww9 fix).
- Call it from `resourceDeleteHandler` (replacing the current call) and from `patchAction` on `rename`.
  Delete on rename, don't migrate: a rename should not silently move a public link.
- Defense in depth: store the target's inode / mtime fingerprint on the share and refuse to serve on a mismatch.
  This also closes any future path that recreates a file at the old location.

**GHSA-4r8p: concurrent TUS PATCH**
- Hold a per-upload lock across stat → offset check → write: a `sync.Map` of `*sync.Mutex` keyed by real path.
  When the Redis upload cache is on, use `SET NX PX` instead so multiple instances agree.
- After the write, re-stat. If `size > Upload-Length`, truncate back to the length and return 409.
- Fire `cache.Complete` and the `upload` hook only from the request that crosses the boundary exactly.

### Phase 4: won't-fix classes (design, ≈3–5 days, optional)

| Class | Mitigation already in deploy config | Proper fix |
|---|---|---|
| Exec runner / hooks | `FB_DISABLE_EXEC=true`; route unregistered after Phase 1 | Build tag `noexec` that compiles out `runner/`, `http/commands.go` and hook execution. Default the fork's image to it. |
| JWT not revocable | `FB_TOKEN_EXPIRATION_TIME=1h` | Add `users.User.SessionEpoch` (additive Bolt field). Put it in the JWT claims, compare it in `withUser`, and bump it on password change and "log out everywhere". Make refresh single-use with a short-lived used-jti set. |
| Proxy auth header forgery | Loopback bind; documented "proxy only behind a header-overwriting proxy" | `auth.proxy.trustedProxies` CIDR list. Ignore the header unless `RemoteAddr` matches. Refuse to start with `method=proxy` and an empty list. |

### Phase 5: ongoing maintenance

- Release flow: fix → `CHANGELOG.md` entry referencing the GHSA → tag `v2.63.23-fork.N` → Woodpecker builds and pushes → manual deploy.
- Watch: upstream advisories (still published after archive), `govulncheck` + `pnpm audit` on every CI run, and a monthly toolchain bump.
- Update `SECURITY.md` with the fork's reporting contact; upstream's no longer accepts reports.
- Keep the module path `github.com/filebrowser/filebrowser/v2` to keep diffs against upstream minimal.

## 3. Suggested order

`Phase 0` → `c4fr` → `39cx` → `448h` → `8q5j` → `7w29` → `r6pg`/`m8v4` → `4r8p` → Phase 4.
Roughly 7–9 engineering days for Phases 0–3.
