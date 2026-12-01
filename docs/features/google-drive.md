# Google Drive targets

Status: implemented · 2026-11-15

Admins can connect a Google Drive folder or shared drive as a **remote target**,
next to SFTP servers. A Drive target supports everything an SFTP server does:

- the remote file manager (**Sidebar → Remote servers**): browse, edit, upload,
  download, rename, delete;
- **Send to server…** (push: save local files to Drive) and **Pull from server…**
  (copy Drive files into filebrowser);
- health checks, **Check connectivity**, and the Connectivity graph.

## Scope decisions

| Decision | Choice |
|---|---|
| Credentials | **Service account** JSON key only. There is no OAuth consent flow and no redirect URI. |
| Who | **Admin only** (`withAdmin`), the same as the rest of Remote servers. |
| Shape | A target **kind** (`sftp` \| `gdrive`) behind the backend-neutral `remote.Tree` interface. |
| Native Docs/Sheets/Slides | **Exported on read** (docx / xlsx / pptx, drawings as png). They are read-only here. |
| Deletes | Items are moved to **Drive's trash**, where they can be recovered for 30 days. Push/pull stay copy-only. |

## Admin setup

1. **Google Cloud console:** create a project, or reuse one, and enable the **Google Drive API**.
2. **IAM → Service accounts:** create a service account. Under **Keys**, choose **Add key → JSON** and download the file.
3. **Give the service account access**, using its `client_email`:
   - **Shared drive (recommended):** add the service account as a member with the **Content manager** role.
   - **Folder in someone's My Drive:** share the folder with the service account as **Editor**. It is effectively read-only (see "Write access" below).
   - **Workspace with domain-wide delegation:** in the Admin console, grant the service account's client ID the scope `https://www.googleapis.com/auth/drive`, then set **Impersonate user** on the target. Files are then owned by that user.
4. **filebrowser:** set `FB_REMOTES_ENABLE=true` and `FB_REMOTES_GDRIVE=true`, plus the existing `FB_REMOTES_SECRET_KEY_FILE`. Then go to **Settings → Remote servers → Add server → Google Drive**: paste the folder URL or ID, upload the JSON key, and save. Your login password is required.
5. Run **Check connectivity**. It walks through **key → Google sign-in → Drive folder → base folder → write access**.

### Write access

A service account has **no storage quota of its own**, so it cannot own files
outside a shared drive. Uploading into a plain My Drive folder fails with
`storageQuotaExceeded`, even when the service account has Editor access. Use a
shared drive, or impersonate a Workspace user. The **write** diagnostic step
warns about this case.

## Security

| Control | Implementation |
|---|---|
| Off by default | `FB_REMOTES_GDRIVE=true` is required, on top of `FB_REMOTES_ENABLE`. Drive talks to the internet, outside `FB_REMOTES_ALLOW`, so it is a separate opt-in. When it is off, creating or using a Drive target fails with a clear error. |
| Egress pinning | Every request, including redirects and the resumable-upload session URL, is checked against a fixed host list: `www.googleapis.com`, `oauth2.googleapis.com` and `*.googleusercontent.com`. Only HTTPS is allowed, with TLS ≥ 1.2. Proxies are respected (`HTTPS_PROXY`). |
| Token endpoint | Fixed to `https://oauth2.googleapis.com/token`. The key file's `token_uri` is **ignored**, so a crafted key cannot send signed assertions anywhere else. |
| Key at rest | The JSON key is sealed with AES-256-GCM and bound to the target ID (same `Sealer` as SSH secrets). It is write-only: the API returns only `clientEmail`. |
| Key validation | The key must be ≤ 16 KB, `type: service_account`, have a `*.gserviceaccount.com` email and contain an RSA private key. |
| Re-authentication | Create, update and delete require `currentPassword`. A target's kind cannot be changed. |
| Scope | `https://www.googleapis.com/auth/drive`. This is limited in practice to what the service account was shared, because it has no files of its own. |
| Query safety | `driveRoot` must match `^[A-Za-z0-9_-]{10,128}$`. Every other ID comes from Drive itself, so nothing user-supplied reaches the Drive query string unquoted. |
| Path jail | Same as SFTP: paths are cleaned under `basePath`, and the parent is resolved before every operation. Drive **shortcuts** are reported as symlinks, so they are never followed. A path that goes through a shortcut is rejected. |
| Atomic writes | Uploads use Drive's resumable protocol. The file appears, or is updated in place with its Drive ID kept, only when the final chunk is accepted. An aborted or over-limit upload leaves nothing behind. |
| Audit | The same `remote-fs …`, `remote-transfer …` and `remote-target …` log lines as SFTP. Target audits record `driveRoot`, the service account and the subject. |

## How Drive maps onto paths

Drive addresses files by ID and allows duplicate names, so `driveTree`
presents it as a path tree:

- **Names:** `/` and `\` become `_`, and control characters are dropped.
- **Duplicates:** within one folder, the oldest item keeps its name. Later items become `name (~abc123).ext`, using their ID prefix. Lookups apply the same rule, so every item stays addressable.
- **Native files:** a Sheet called `Budget` is listed as `Budget.xlsx`, marked `export: "xlsx"`. Opening it downloads the export. Writing to it fails with 409 `ErrReadOnly`. Renaming it keeps the Drive name without the extension. Forms, Sites and similar files are listed but cannot be read.
- **Listing cache:** listings are cached for 15 s per folder, and every mutation made through filebrowser invalidates the cache. A folder holds at most 20 000 items.
- **ETag:** `mtime-size`, as for SFTP, so the editor's 412 conflict check works unchanged.
- **Retries:** rate limits (429, or 403 `rateLimitExceeded`) and 5xx responses on idempotent calls are retried with jittered backoff. A failed upload chunk is resumed from the offset Drive confirms.

## Configuration

```env
FB_REMOTES_ENABLE=true
FB_REMOTES_SECRET_KEY_FILE=/run/secrets/fb_remotes_key
FB_REMOTES_GDRIVE=true
FB_REMOTES_ALLOW=            # may be empty for a Drive-only deployment (denies all SSH)
```

## API changes

Everything stays under `/api/remotes` and is admin only.

| Change | Detail |
|---|---|
| `GET /status` | Adds `drive: bool`. |
| Target create/update | New fields: `kind` (`"sftp"` \| `"gdrive"`), `driveRoot`, `subject`, `serviceAccount` (JSON text, write-only). For Drive, `host`, `port`, `username` and `authType` are ignored. |
| Target view | Adds `kind`, `driveRoot`, `clientEmail` and `subject`. `pinned` now means **ready to connect**: a pinned host key for SFTP, a stored key for Drive. |
| `POST /{id}/scan`, `/pin` | Return 400 for Drive targets. |
| File and browse entries | Add `export` for native Google files. Raw downloads of exports have no `Content-Length`. |
| Diagnose steps for Drive | `credential`, `token`, `root`, `basepath`, `write`. |

## Code map

| File | Role |
|---|---|
| `remote/tree.go` | The `Tree` interface, the `SFTPTree` adapter, `Config.Open` (dispatches on kind) and `TreeRemover`. |
| `remote/gdrive.go` | Service-account parsing, the host-guarded client, `driveTree` and resumable upload. |
| `remote/fs.go`, `transfer.go`, `pool.go`, `health.go` | Now run against `Tree`, so every backend shares the jail, conflict policies and pooling. |
| `remote/gdrive_test.go` | An in-memory fake of Drive v3, covering naming, natives, shortcuts, chunked upload with mid-chunk failure, push/pull, the host guard and diagnose. |
| `http/remotes_drive_test.go` | Target lifecycle: env gate, admin-only, re-auth, no secret leaks, immutable kind. |

## Not done yet

- Persisted job history and SSE progress, shared with SFTP (Phase 2 of remote transfer).
- Per-user grants. Drive targets are admin-only by decision.
- Editing native Google docs in place. Export a copy, edit it and push it back under a new name.
- An S3/MinIO kind. It can now be added as another `Tree` implementation.
