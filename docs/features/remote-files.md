# Remote file manager

Status: implemented (Phase 1 of the source-control / remote-files plan) · 2026-11-14

Admins can browse, create, edit, rename, delete, upload and download files on
any **pinned** remote server, from **Sidebar → Remote servers**. Push/pull
transfers (docs/features/remote-transfer.md) stay copy-only; this is the
interactive editor for a server's base folder.

## Security

| Control | Implementation |
|---|---|
| Who | Admin only (`withAdmin`); the feature follows `FB_REMOTES_ENABLE` / `FB_REMOTES_ALLOW`. |
| Host identity | Only servers with a pinned host key; every session goes through `Config.Connect` (pin, allowlist, key profile). |
| Path jail | Lexical (`JailPath`, `..` cannot climb) **and** server-side: the parent is resolved with SFTP `realpath` and must stay under the resolved base, so a symlinked folder inside the base cannot lead outside it. |
| Symlinks | Never followed as the final component: read/write refuse, delete removes the link only. |
| Base folder | Cannot be written, renamed or deleted. |
| Lost updates | Saves carry an ETag (`mtime-size`); if the file changed on the server, the API returns 412 and the editor offers *Reload* or *Overwrite*. |
| Atomic writes | Saves and uploads stream to `.<name>.fbpart-<rand>` then rename. |
| Delete | Requires `confirm: true`; recursive with a 20 000-entry / depth-64 cap; audited. |
| Limits | Editor ≤ 10 MB text (binary refused); upload ≤ 4 GiB, streamed (never buffered). |
| Audit | Every mutation logs `remote-fs <op> target=… path=… actor=…`. |

## Sessions

`remote.Pool` keeps one SFTP session per server (2-minute idle timeout). A
session is reused only while host, port, user, pinned key, auth type, sealed
secret and key-profile rotation are unchanged; it is evicted when the server is
updated, re-pinned, deleted or its key is rotated. A dead pooled connection is
replaced and the request retried once (never for uploads, whose stream cannot
be replayed).

## API (`/api/remotes/{id}/fs`, admin only)

| Method | Path | Body / query |
|---|---|---|
| GET | `/fs` | `?path=` → `{entry, items, truncated, basePath}`; `&raw=1` downloads |
| GET | `/fs/content` | `?path=` → `{entry, content}` (text ≤ 10 MB) |
| PUT | `/fs/content` | `{path, content, etag, force}` → 412 on conflict |
| POST | `/fs/mkdir` | `{path}` |
| POST | `/fs/file` | `{path}` (create empty, 409 if it exists) |
| POST | `/fs/upload` | multipart `file`; `?dir=&overwrite=1` |
| PATCH | `/fs/rename` | `{from, to, overwrite}` |
| DELETE | `/fs` | `{path, confirm: true}` → `{deleted}` |

## Editor

Both the local and remote editors now bundle Ace's language modes and themes
as same-origin chunks (`src/utils/ace.ts`). Previously they were fetched from
cdn.jsdelivr.net, which the server's CSP blocks, so syntax highlighting never
loaded. Snippets and validation workers are not bundled.
