# Source control (Git)

Admin-only Git on folders inside the filebrowser root. It covers status, diff, staging, commit and amend, history with a branch graph, blame, branches (create, switch, track a remote branch, merge, rebase, delete), stash, merge and rebase conflict resolution, and HTTPS fetch/pull/push with fine-grained access tokens.

It uses the real `git` CLI (bundled in the image) behind a hardened runner. Git runs code from repository config in many places (hooks, fsmonitor, filters, textconv, aliases, ssh commands, credential helpers). The design goal is that **even a hostile `.git` directory, or a stolen admin session, cannot execute code or leak a token**.

## Enabling

```env
FB_GIT_ENABLE=true
FB_GIT_ALLOW=github.com                    # hosts git may talk to (comma separated; *.corp.example allowed)
FB_GIT_SECRET_KEY_FILE=/config/remotes.key # seals access tokens; defaults to FB_REMOTES_SECRET_KEY_FILE
# FB_GIT_BINARY=/usr/bin/git               # optional
```

Like the remote-transfer settings, these come only from the environment. The API cannot widen them. Without a key file, public repositories still work; tokens can't be stored.

## Using it

- **Settings → Repositories.** You can:
  - Clone a repository: give a URL and a new or empty folder. The clone runs in the background.
  - Register an existing folder that has `.git`.
  - `git init` a folder.

  Here you also set the display name, pull strategy (merge / rebase / fast-forward only), commit author, origin URL and access token.
- **Access tokens.** Use a GitHub *fine-grained* personal access token limited to the needed repositories, with *Contents: read & write*. Creating, changing or deleting a token requires your filebrowser password.
- **Sidebar → Repositories**, or the branch chip in the file browser's breadcrumb bar, opens the Source Control page:
  - **Changes**: commit box (Ctrl/Cmd+Enter, amend, Commit & push); stage, unstage and discard per file or all; conflicts with *accept current/incoming*, *open in editor* and *mark resolved* (it refuses while conflict markers remain); and an Abort/Continue banner.
  - **History**: lane graph across all branches, or a single file's history; the commit detail shows the message, changed files and per-file diffs.
  - **Branches**: filter, create from any start point, switch (offers to stash when local changes are in the way), check out remote branches as tracking branches, merge into the current branch, rebase onto, delete (asks before force-deleting unmerged work).
  - **Stash**: push with a message, optionally including untracked files; view, apply, pop, drop.
  - **Header**: Fetch, Pull ↓n, Push ↑n. These run as background jobs, and their output is shown.
- **Unregistering** a repository never touches files on disk.

## Security model

| Threat | Control |
|---|---|
| Hooks planted in `.git/hooks` | `-c core.hooksPath=/dev/null` on every call; `--no-verify` on commit, merge, pull and push. |
| Code execution through repository config (`core.fsmonitor`, `core.sshCommand`, `filter.*`, `diff.*.textconv`, `merge.*.driver`, `alias.*`, `include*`, `credential.*`, `gpg.program`, `remote.*.uploadpack`, `core.worktree`, `url.*.insteadOf`, `http.*`, …) | **Guard** (`scm/guard.go`): before any operation, `git config --local --no-includes --list` is checked against a small allow-list. Any other key refuses the repository (HTTP 409, naming the keys). The command-line `-c` overrides neutralize these keys even when the guard is bypassed (covered by a test). |
| System or global config | `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `HOME`/`XDG_CONFIG_HOME` set to a private temp folder; the environment is built from scratch (only `PATH`, proxy and CA variables are passed through). |
| Repository discovery escaping the folder | `GIT_DIR` and `GIT_WORK_TREE` are set explicitly, plus `GIT_CEILING_DIRECTORIES`. A `.git` *file* (gitdir pointer) or a symlinked `.git` is refused. The folder is symlink-resolved and must stay inside the server root. |
| Option injection through branch names, refs and paths | Branch names must match `[A-Za-z0-9._/+-]`, must not start with `-`, and pass `git check-ref-format`; commit ids must be hex. Paths are jailed (`..` cleaned, `.git/…` rejected) and passed after `--`. `GIT_LITERAL_PATHSPECS=1` disables pathspec magic. Commit messages go through stdin. Only a fixed set of subcommands can run. |
| Exfiltration or SSRF through remotes | `https://` only, default port, no credentials, query or fragment in the URL, host in `FB_GIT_ALLOW`. Set as `protocol.allow=never` + `protocol.https.allow=always` + `http.followRedirects=false`, with `GIT_PROTOCOL_FROM_USER=0`. No SSH client is installed in the image. |
| Token leakage | Tokens are sealed with AES-256-GCM, with the AAD bound to the token's record id and a distinct field name, and are never returned by the API (only a `gith…abcd` hint). For a network operation, git's `GIT_ASKPASS` is the filebrowser binary itself, which answers the prompt from an environment variable set only on that one git child process. The token never appears in argv, a URL, a credential helper or a file (tested). A token is only offered to its own host. |
| Planting hooks or config through the file manager | The `.git` folder of every registered repository is denied in the file API for all users, admins included (`scm/protect.go`, consulted by `CheckRules`). The check is lexical; the guard and `-c` overrides are the backstop. |
| Destructive operations | Discard requires `confirm: true` and only deletes files that `git status` reports as untracked. Force push is not offered. Deleting an unmerged branch needs an explicit force. Abort asks first. Every mutation is written to the log as `scm <op> repo=… actor=…`. |
| Concurrency | Per-repository lock: a second mutating operation gets HTTP 409 with the name of the running one. Network operations hold the lock while their job runs. |

Known limitations:
- No SSH remotes, submodule updates, LFS filters, or signing. These are refused by design.
- Repositories that have `filter.lfs.*` in their local config are refused until it is removed.

## API (admin only, `/api/scm`)

**Status**
- `GET /status`

**Repositories and tokens**
- `GET` and `POST /repos`
- `PUT` and `DELETE /repos/{id}`
- `GET /lookup?path=`
- `GET`, `POST /tokens`; `PUT`, `DELETE /tokens/{id}` (re-auth)

**Per repository**, all under `/repos/{id}/`:
- Working tree: `status`, `diff?path=&staged=1&untracked=1`, `stage`, `unstage`, `discard`, `commit`
- History: `log?all=1&path=`, `commits/{sha}`, `commits/{sha}/diff?path=`, `blame?path=`
- Branches: `branches` (GET/POST), `branches/delete`, `switch`, `merge` (`rebase: true` for rebase)
- Conflicts: `resolve`, `sequence` (`continue` | `abort`)
- Stash: `stash` (GET/POST), `stash/{n}`, `stash/{n}/{apply|pop|drop}`
- Network: `fetch`, `pull`, `push` (return a job), `jobs`

**Jobs**
- `GET` and `DELETE /jobs/{job}`

## Tests

- `scm/scm_test.go`:
  - Planted hooks don't run.
  - 15 dangerous config keys are refused.
  - fsmonitor is neutralized even without the guard.
  - `.git` files and symlinks are refused.
  - URL policy.
  - Ref, path and pathspec injection.
  - Token sealing.
  - An **end-to-end** run against `git http-backend` over TLS with Basic auth: clone (refused without a token, and with a wrong-host token), commit, push `-u`, a non-fast-forward push rejected, fetch with ahead/behind, a pull conflict resolved, continue, ff-only pull, tracking branches, branch delete and force-delete, stash with untracked files, history graph, show, commit diff, blame, discard, and **no token in argv or on disk**.
- `http/scm_test.go`:
  - Disabled mode serves status only.
  - Admin-only access.
  - The repository flow, including the `.git` deny through `/api/resources`.
  - Remote URL policy.
  - An unsafe repository gets 409.
  - Unregister keeps files.
  - Token CRUD with re-auth and no secret in responses.
