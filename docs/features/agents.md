# Agents (filebrowser control plane ↔ filebrowser-agent)

Status: **P0–P5 implemented in `hyper/filebrowser-agent`**, all Rust: the agent, and the control-plane hub `fbhub` that runs next to filebrowser (protocol, pinning, reverse RPC, Hello, Heartbeat with liveness, local control API, enrollment with pending → approve → revoke, file access under a root-owned local policy: reads everywhere, writes on `rw` roots, no delete; Landlock self-sandbox, hardened units, key rotation, signed releases; P5: passkey-approved delete and optional passkey gates on overwrite and rename, verified on the agent, fbhub key rotation, a read-only local admin socket, CycloneDX SBOMs and a macOS package). filebrowser side implemented in this fork: the `agents` Go client of `fbhub.v1.Hub`, the admin API `/api/agents/*`, **Settings → Agents** and **Browse** (listing, download, and on `rw` roots upload, new folder, rename and chmod; delete with a passkey on `delete = "passkey"` roots, and overwrite or rename with a passkey on roots with `overwrite` / `rename = "passkey"`), approver passkey registration and hub key rotation · Owner: platform · Last updated 2026-11-30
Architecture: [deployment diagram](../architect/filebrowser-agent-deployment.html) · [API and core activity flows](../architect/filebrowser-agent-flows.html).
Agent repo: `hyper/filebrowser-agent` (Rust workspace: `core`, `agent`, `hub`). filebrowser talks to `fbhub` over a Unix socket (`proto/hub/v1/hub.proto`).

filebrowser becomes a **control plane (CP)**. A small `filebrowser-agent`
binary runs on each target server and exposes that server's files to the CP.
To the rest of filebrowser an agent is a third remote kind (`KindAgent`),
alongside `sftp` and `gdrive`, so the remote file manager, push/pull jobs,
health monitor and connectivity graph all work unchanged.

Design goal: **a full compromise of the CP (DB, process, admin session) must
not give an attacker more than each agent's locally configured file scope.**
It must never give shell access, and it must never reach outside that scope.

---

## 1. Decisions

Confirmed by the owner on 2026-11-26:
- **Network:** VPN / WireGuard only. No Cloudflare path for agents.
- **Root default:** `mode: ro`.
- **Delete:** not available in v1. **P5 ✔:** only on roots with `delete = "passkey"`, each delete approved by a WebAuthn assertion that the **agent** verifies against approver keys in its own agent.toml.
- **Overwrite and rename (2026-11-30, owner):** gated the same way on roots that opt in: `overwrite = "passkey"` (replacing an existing file, by upload or by rename onto it) and `rename = "passkey"` (every rename or move). Both default to `"allow"` (the P3 behaviour), so existing configs are unchanged.

A3 was revised during P0: yamux was dropped (see below). **A11 (2026-11-26, owner): everything in the agent repo is Rust**, the CP side included. Because filebrowser is Go and can't link Rust, the CP side became the `fbhub` sidecar process (A12). A9 (macOS tier) was settled in P5: a signed launchd package, reduced isolation.

| # | Decision | Proposal | Why |
|---|---|---|---|
| A1 | Connection direction | **Agent dials out** to the CP. Agents never listen. | Targets have no inbound port, so there is nothing to scan and nothing to exploit. This also works behind NAT. Only the CP needs one exposed port. |
| A2 | Transport | **TLS 1.3 only, mutual, with SPKI pinning both ways**: self-signed ed25519 certs and no CA. | It matches the existing SSH "scan & pin" model. There is no CA key to steal or misuse. Revocation is immediate (delete the pin) because the CP is the only peer. |
| A3 | RPC | **Reverse gRPC directly over the single TLS connection.** The agent runs the HTTP/2 *server* on the connection it dialled, and the CP is the HTTP/2 *client*. There is no yamux. | HTTP/2 already multiplexes streams and does flow control. In HTTP/2 only the client opens streams, and gRPC disables server push, so the protocol itself makes agent→CP calls impossible. It also means one less dependency. |
| A4 | Capability surface | **Exactly the `remote.Tree` operations. No exec, shell, process or network ops, ever.** | A compromised CP still can't run commands. Anything that needs exec (git, services) stays out of the agent. |
| A5 | Authority | **The agent's local policy file is the final authority.** The CP can't widen it remotely. | This is the main defence against a CP compromise. A root-owned file on each target decides roots, read/write and delete. |
| A6 | Path jail | `cap-std` capability directories (kernel `openat2 RESOLVE_BENEATH` on Linux) **plus** Landlock (`landlock` crate) **plus** systemd `ReadWritePaths`. | Three independent layers, each enforced by the kernel. No path-string jail is the last line. |
| A7 | Updates | **No remote self-update.** Packages are signed (minisign/cosign) and installed by the OS. The CP only *reports* version drift. | Remote update would turn a CP compromise into code execution on every server. |
| A8 | Who | Admin only (`withAdmin`) with `currentPassword` re-auth on every mutating fleet action. This is the same model as remotes and git. | Consistent with [remote-transfer.md](remote-transfer.md). |
| A9 | Platforms | Linux first (full hardening). macOS (e.g. goldmine) is a **reduced tier**: launchd and a dedicated user, but no Landlock or systemd sandbox. | Be explicit about where the guarantees are weaker. |
| A10 | Gating | Off by default: `FB_AGENTS_ENABLE=true`. Unset means no routes and no listener. | Same pattern as `FB_REMOTES_*` and `FB_GIT_*`. |
| A11 | Languages | **All Rust** (tokio, rustls/aws-lc-rs, tonic, hyper): the agent, `fbhub`, and the shared `fbagent-core` crate (identity + TLS policy for both ends). | Memory safety and no GC on every target and on the CP's network edge. Both ends share one implementation of pins and TLS policy, so they can't drift apart. |
| A12 | CP integration | **`fbhub` sidecar next to filebrowser.** It owns the agent listener and the CP key (`/var/lib/fbhub/hub.key`, user `fbhub`). filebrowser calls it over a local Unix socket (`fbhub.v1.Hub`). The kernel checks the caller's uid (`SO_PEERCRED`), the socket directory is closed to "other", and the socket mode is 0660. | Avoids cgo/FFI (`unsafe`, cross-compiling Rust inside the Go build). The TLS-facing code runs in its own unprivileged process. The CP private key isn't readable by the filebrowser process: a filebrowser compromise gets the control API, not the key. |

---

## 2. Architecture

```
  Browser ──HTTPS──▶ filebrowser (UI/API :8080)
                         │  remote.Tree (KindAgent)
                         ▼
                         │  fbhub.v1.Hub over /run/fbhub/control.sock (uid-checked)
                         ▼
                    fbhub (Rust, user fbhub) ── listener hub.toml `listen` (10.8.0.1:8443)
                         ▲  mTLS 1.3 + SPKI pin, reverse gRPC (fbhub = HTTP/2 client)
          outbound only  │
   ┌─────────────────────┼──────────────────────┐
   │ app01               │ dbserver             │ mycar ...
   │ filebrowser-agent   │ filebrowser-agent    │
   │  user fbagent       │                      │
   │  policy.toml (root) │                      │
   │  cap-std ⊂ Landlock ⊂ systemd sandbox      │
   └────────────────────────────────────────────┘
```

- **fbhub (CP side).** This is a separate Rust process from the agent repo (`crates/hub`). It runs the dedicated TLS listener and keeps a registry of `agentID → Session` (one gRPC client per agent connection). It closes a session whose heartbeat ends or stays silent for 3 intervals. Its listener settings (`listen`, `allow`, `max_handshakes`) live in root-owned `/etc/fbhub/hub.toml`.
- **filebrowser side (implemented).** Package `agents/` holds the gRPC client generated from a byte-identical copy of `proto/hub/v1/hub.proto` (`agents/proto`, `go generate ./agents`). `http/agents.go` serves the admin API below, and `frontend/src/views/settings/Agents.vue` is the **Settings → Agents** page. P2 (implemented) adds per-agent file RPCs to `fbhub.v1.Hub`; fbhub forwards each one to exactly that agent's session. `agents/files.go` is the client side, `agents.Tree` adapts one agent to the method set of `remote.Tree` (read-only: every write returns `ErrReadOnly`), `http/agents_fs.go` serves `/api/agents/{id}/fs`, and `frontend/src/views/settings/AgentFiles.vue` is the **Browse** page. Wiring agents into the remote file manager and transfers (`Config.Open` gaining `if t.Kind == KindAgent { … agents.NewTree(…) }`) lands with that feature. filebrowser itself needs only `FB_AGENTS_ENABLE` and `FB_AGENTS_SOCKET`.
- **Separate port.** The agent listener never shares the UI port, middleware or cookies. It speaks only mTLS and has no HTTP routes.
- **Network path (decided).** Agents reach the CP **only over VPN / WireGuard**. fbhub's `listen` is the WireGuard interface address (e.g. `10.8.0.1:8443`); `0.0.0.0`/`::` are refused at config load. `allow` is the WireGuard peer subnet (`/0` refused), and connections from anywhere else are closed before TLS. WireGuard adds a second, independent layer of mutual authentication and encryption (Noise IK) beneath the pinned TLS.

---

## 3. Identity and enrollment

Each side's identity is an **ed25519 key generated on that host. Private keys never leave it.** The agent ID is `base32(sha256(SPKI))[:26]`, so identity and key can't drift apart.

### 3.1 Enrollment (mutual, out-of-band verified)

1. An admin creates an agent in the UI with a name, an expected hostname and `currentPassword`. The CP returns a **one-time enrollment string**, shown once:
   `fbe1.<tokenID>.<secret>.<cpPin>@<cp-host>:8443`
   - `secret`: 256-bit random. The CP stores only `sha256(secret)`. It has a **15-minute TTL** and is **single use**, and it is burned on the first attempt whether that attempt succeeds or not.
   - `cpPin`: the SHA-256 of the CP's SPKI. The agent pins the CP **before** it sends anything, so a MITM during enrollment gets nothing.
2. On the target, as root: `filebrowser-agent enroll '<string>'`. The agent loads or generates its key (file mode 0600; chown fbagent afterwards), connects with ALPN `fbagent-enroll/1` and verifies `cpPin` in the handshake. **The agent still never calls the hub:** after `Hello`, fbhub calls `Agent.Enroll` and the agent answers with the token (once per connection). fbhub answers with `Agent.EnrollResult`, and the agent writes `agent.toml` only when accepted. An enrollment connection never yields a session.
   - **Closed window by default.** The TLS gate admits an *unknown* key only while at least one token is outstanding. With none outstanding, strangers are refused in the handshake exactly as in P0. Known keys (pending or revoked) never use the window.
3. The CP checks the token (source IP inside fbhub `allow` before TLS; then the token is burned and persisted **before** any other check; TTL; constant-time hash compare; optional expected hostname; key not already known) and records the agent as **`pending`** with its SPKI fingerprint. The registry is `/var/lib/fbhub/state.json` (fbhub-owned, 0600, atomic writes, public pins and token hashes only).
4. **Human confirmation.** The agent prints its fingerprint on the target's terminal. The admin compares it in the UI and clicks **Approve** (with `currentPassword` again). Only then is the agent `active`. This mirrors SSH `scan → pin`. A leaked enrollment token alone therefore can't add a rogue agent unnoticed.

### 3.2 Steady state

- Every connection is a TLS 1.3 handshake where **both sides check the peer SPKI against their pin** in `VerifyPeerCertificate`. Cert chains and expiry are ignored, because pins are the trust.
- Cipher suites are Go's TLS 1.3 defaults. There is no renegotiation, and no session tickets, so every connection does a full handshake and gets forward secrecy each time.
- **Key rotation** runs every 30 days and on demand. The peer generates a new key and sends `Rotate{newSPKI}` over the current authenticated channel, signed by the *old* key. The other side stores the new pin and keeps the old one for 10 minutes only. CP key rotation pushes the new CP pin to all connected agents first. Agents that are offline need re-enrollment, which is acceptable and visible in the UI.
- **Revocation.** An admin deletes the agent and the CP drops the pin. Its live session is closed at once, and the agent is told `Revoked`. The agent then deletes its key and stops reconnecting.

**Property:** the CP database holds only *public* pins and no secrets for agents. A stolen Bolt DB can't be used to impersonate the CP to agents or an agent to the CP. That is an improvement over stored SSH keys.

---

## 4. Agent-side policy (the real security boundary)

`/etc/filebrowser-agent/agent.toml` is owned by `root:root`, mode 0644. The agent runs as `fbagent`, so it **can't modify** this file, and nothing in the protocol can change it.

```toml
key = "/var/lib/filebrowser-agent/agent.key"

[hub]
pin = "sha256:…"               # written by enroll; root-only edit after
address = "10.8.0.1:8443"      # WireGuard address of the CP

[[roots]]                      # exported trees; CP sees them as /<name>/…
name = "logs"
path = "/var/log/app"          # mode omitted → "ro" (the default)

[[roots]]
name = "www"
path = "/srv/www"
mode = "rw"                    # "ro" (default) | "rw"; rw must be explicit
chmod = false
max_file_bytes = 2147483648
# v1: no delete. Remove/RemoveDir/RemoveAll do not exist in the v1
# protocol at all, so no setting can enable them.

[limits]
max_streams = 8                # concurrent RPCs
max_bandwidth_bps = 52428800   # 50 MB/s shared
rpc_timeout_secs = 120

[deny]                         # extra glob blocks, applied after roots
globs = ["**/.ssh/**", "**/*.pem", "**/.env*"]
```

TOML replaced YAML because `serde_yaml` is unmaintained, while `toml` is
maintained and supports `deny_unknown_fields`. Unknown keys are errors, so
a typo can't silently disable a restriction. P0 parsed the `key` and `[hub]`
sections; P2 added `roots`, `limits` and `deny` (implemented as above, with
`allow_dangerous_root` per root); P3 added `chmod` (opt-in, needs `mode = "rw"`)
and `max_file_bytes` (default 2 GiB) per root. A writable root must also be in
the systemd unit's `ReadWritePaths=`, since `ProtectSystem=strict` keeps the
filesystem read-only otherwise. Defaults: `max_streams = 4` (1-7: one HTTP/2 stream stays free for
the heartbeat), `max_bandwidth_bps = 52428800`, `rpc_timeout_secs = 120`.
`filebrowser-agent enroll` writes no roots, so enrolling exports nothing, and
a `[deny]` block for `.ssh`, `*.pem`, `*.key` and `.env*`.

- The agent reports its effective policy (roots, modes, limits) to the CP, which **displays** it. The CP enforces the same limits again on its side, but it can never extend them.
- A refused op returns `PERMISSION_DENIED` with the policy rule that refused it, and it is audited on **both** sides.
- If a root's `path` resolves to (or contains) `/`, `/etc`, `/root`, `/home`, `/usr`, `/var`, `/boot`, `/proc`, `/sys`, `/dev`, `/run` and similar system directories, the agent refuses to start unless `allow_dangerous_root = true` is set. A root that contains the agent's own key or config is refused **always**, and `Open` also refuses those two files by device and inode, so a hard link can't export them.

---

## 5. Protocol

### 5.1 Service (agent serves, CP calls)

```proto
service Agent {
  rpc Hello(HelloRequest) returns (HelloResponse);                    // P0 ✔ version, os, clock; P2 ✔ + effective policy
  rpc Heartbeat(HeartbeatRequest) returns (stream HeartbeatEvent);    // P0 ✔ CP-called liveness stream
  rpc Stat(PathRequest) returns (FileInfo);         // P2 ✔, + Lstat, RealPath
  rpc ReadDir(PathRequest) returns (stream DirChunk); // P2 ✔ batches of 512, capped 100k
  rpc Open(OpenRequest) returns (stream OpenChunk); // P2 ✔ info, ≤256 KiB chunks, sha256 trailer
  rpc Put(stream PutMsg) returns (FileInfo);        // P3 ✔ header{path,replace,limit,mtime}, ≤256 KiB chunks, trailer{bytes,sha256}
  rpc CreateExcl / MkdirAll / Rename / Chmod        // P3 ✔; no Remove* in v1
  rpc Enroll / EnrollResult / Revoke               // P1 ✔ (hub calls, agent answers)
  rpc Rotate / RotateCommit                         // P4 ✔ agent key rotation (crash-safe)
}
// fbhub serves nothing to agents, and the agent binary has no gRPC client
// code. Liveness (Heartbeat) and revocation are calls fbhub makes and the
// agent answers. The agent can NEVER invoke anything on the CP; the P0 test
// agent_cannot_call_hub proves it.
```

The method set matches `remote.Tree` one to one, minus the delete methods in v1, so `AgentTree` is a thin adapter. `FS.Delete` on an agent target returns "not supported" until P5. The existing semantics carry over: `Lstat` never follows links, `Put` is atomic (temp file + `renameat2(RENAME_NOREPLACE)` when `replace=false`), and `RealPath` resolves every component.

### 5.2 Rules on both ends

| Rule | Detail |
|---|---|
| Message caps | gRPC `MaxRecvMsgSize` is 1 MiB, and chunks are at most 256 KiB. Directory listings stream and are capped. Paths are at most 4096 bytes and names at most 255 bytes. |
| Path grammar | A path must be valid UTF-8, contain no NUL, start with `/<rootName>/` and survive `path.Clean` unchanged. Anything else is rejected before it touches the filesystem. |
| Integrity | `Put` carries a whole-file SHA-256 in its header. The agent verifies it before the rename. `Open` ends with a trailer that the CP verifies. |
| Deadlines | Every RPC has a deadline. Idle streams time out. Heartbeats run every 15 s, and the session is dropped after 3 are missed. |
| Request IDs | The CP sends a `x-fb-req` ULID, the admin username and the job ID as metadata. Both sides' audit logs carry them, so a single request can be traced end to end. |
| **CP distrusts agent output** | A compromised agent must not be able to attack the CP. Returned names are re-validated (no `/`, no `..`, length caps). Sizes and counts are capped. Responses are never interpreted as paths on the CP side without going through the existing local scoped FS. |

Replay protection comes from TLS: each connection does a fresh full handshake, and there is no 0-RTT.

---

## 6. Agent hardening (Linux)

**Process**
- Rust, `#![forbid(unsafe_code)]`, release profile with `panic = "abort"` (never continue in an unknown state; systemd restarts it) and overflow checks. rustls is built **without TLS 1.2**, and `cargo-deny` bans `ring`, OpenSSL and native-tls. Static musl build, `cargo-deny` advisories. P4 ✔: `scripts/package.sh` signs each release tarball with an offline SSH ed25519 key (`ssh-keygen -Y sign`, namespace `filebrowser-agent-release`); targets verify it with `deploy/verify-release.sh` against an allowed-signers file installed out of band, **before** extraction; `install.sh` then checks the tarball's internal manifest and never overwrites edited units or configs. Not done yet: a `cargo-cyclonedx` SBOM.
- Runs as the dedicated `fbagent` user with no shell (`/usr/sbin/nologin`) and no sudo.
- Read access is granted with group membership or ACLs on the exported roots only, never by running as root.

**Filesystem jail, three layers**
1. A `cap_std::fs::Dir` per root, opened at start. Every op is relative to that capability, and on Linux the kernel refuses `..` and symlink escapes (`openat2` with `RESOLVE_BENEATH`). This fixes the userland TOCTOU class that `remote/fs.go` defends against today.
2. **Landlock** (P4 ✔) applied before the runtime starts, so every thread inherits it. Rules are built from the jail's own directory handles: read-only roots `ReadFile|ReadDir`; `rw` roots add `WriteFile|Truncate|MakeReg|MakeDir|RemoveFile|RemoveDir|Refer` (rename needs the remove rights; the protocol still has no delete); the key directory (rotation, delete on revoke); the config read-only; resolver files read-only; TCP connect to the hub's port only and no bind (ABI ≥ 4); signal/abstract-socket scoping (ABI ≥ 6). `[sandbox] landlock = "required"` refuses to start without it, `best-effort` (default) runs and reports *reduced isolation* to the hub, `off` disables it. The isolation is shown on each agent card in filebrowser.
3. **systemd unit** (shipped):

```ini
[Service]
User=fbagent
Group=fbagent
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ProtectHome=yes          # override with ReadOnlyPaths if a root is under /home
ReadWritePaths=/srv/www  # generated from policy rw roots
ReadOnlyPaths=/var/log/app /etc/filebrowser-agent
StateDirectory=filebrowser-agent   # key + local audit log
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictNamespaces=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RestrictRealtime=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources @mount @module @raw-io @reboot @swap @cpu-emulation @debug @obsolete
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
IPAddressDeny=any
IPAddressAllow=<CP address>/32       # egress only to the CP
UMask=0077
LimitNOFILE=4096
MemoryMax=256M
TasksMax=64
```

Result (P4 ✔): `systemd-analyze security --offline` scores the agent unit **1.2** (1.1 until P5 added `AF_UNIX` for the admin socket) and the hub unit **1.2** (both "OK"), gated at ≤ 1.5 by `scripts/linux-check.sh units` (a Linux container instead of a CI VM). `scripts/linux-check.sh systemd` boots systemd as PID 1, installs both daemons with the shipped units and `landlock = "required"`, and drives a read and a write: this caught that systemd 252's `@system-service` lacks the `landlock_*` syscalls, which made the kernel look Landlock-less, so the agent unit allows them explicitly. Deliberate deviations from the list above: `PrivateUsers=` is off (it would remap filebrowser's uid in fbhub's peer-uid check, and can break group-based access to roots); `MemoryMax`/`TasksMax` are 256M/64 (agent) and 512M/128 (hub).

**Network**
- The agent opens no listening sockets. The only egress is to the CP (`IPAddressAllow`). Reconnects use jittered exponential backoff (1 s → 5 min).
- A local admin socket (`/run/filebrowser-agent/ctl.sock`, P5 ✔) answers a **read-only** JSON status (connected since, last error, isolation, roots, trusted hub keys) to root and the agent's user only (peer credentials, 0600); `filebrowser-agent status` shows it. It is bound before the Landlock sandbox. `fingerprint` stays a CLI command that reads the key; `reload-policy` was dropped: a policy change is a restart, so the sandbox is always rebuilt from the new policy.

**macOS tier (A9, P5 ✔)**: `scripts/package-macos.sh` builds a signed tarball (agent, launchd job, `install-macos.sh`, SBOM). Hidden `_fbagent` user, `/usr/local/{etc,var}/filebrowser-agent`, `cap-std` jail only. launchd keeps the job alive only while the key file exists, so a revoked agent stays stopped (systemd's `RestartPreventExitStatus=3`). No pf rule is shipped: egress filtering is left to the host firewall. The UI marks the agent **"reduced isolation"**.

---

## 7. CP-side controls

| Control | Implementation |
|---|---|
| Off by default | `FB_AGENTS_ENABLE=true`. Without it no listener runs and no routes are registered. |
| Listener | Owned by fbhub (`hub.toml` `listen`, a VPN address), separate from the UI process and port. The `allow` source CIDR filter runs before TLS, and concurrent handshakes are capped (`max_handshakes`, P0). P4 ✔: a per-IP handshake limit (`handshakes_per_ip_per_min`, default 10) runs before any TLS byte. |
| CP key | Owned by fbhub (`/var/lib/fbhub/hub.key`, ed25519 PEM, 0600, user `fbhub`). filebrowser never reads it and it is **never** in the Bolt DB. |
| filebrowser config | `FB_AGENTS_ENABLE=true`, `FB_AGENTS_SOCKET` (default `/run/fbhub/control.sock`, must be a clean absolute path). Misconfiguration logs `agents disabled: …` and leaves only `/api/agents/status`. filebrowser's uid must be in fbhub's `control.allow_uids`, and filebrowser must be in the socket directory's group (`fbhub-ctl`). In Docker, bind-mount `/run/fbhub` and run filebrowser with that uid/gid. |
| Admin API | All routes are admin-only (`withAdmin`), JSON bodies are capped at 16 KiB with unknown fields refused, and responses are `Cache-Control: no-store`. `GET /api/agents/status` (always registered), `GET /api/agents`, `POST /api/agents/tokens`, `DELETE /api/agents/tokens/{token}`, `POST /api/agents/{id}/approve`, `POST /api/agents/{id}/revoke`, `POST /api/agents/{id}/disconnect`. IDs are route-validated (`[a-z2-7]{26}` / `{16}`). Hub errors map to 400 / 404 / 409 / 429 / 502 with fbhub's operator-safe message. |
| File access (P2) | Admin-only `GET /api/agents/{id}/fs?path=` (listing: dirs first, then by name), `…/fs/stat?path=` and `…/fs/download?path=`. The path is checked against the agent grammar before fbhub is called (400 otherwise). Downloads are `application/octet-stream` attachments with `nosniff`, `Content-Security-Policy: default-src 'none'; sandbox` and `no-store`; a stream that fails after the headers aborts the connection, so a browser can't save a cut or altered file as complete. The client re-validates every name and `RealPath`, and re-checks the trailer's count and SHA-256 (and that the file didn't change size mid-read) on top of fbhub's checks. Errors: 403 for a policy refusal, 404, 409 for not-a-file/not-a-dir, 429 when the agent is at `max_streams`, 502 for an offline agent or a rejected answer. |
| Fingerprint comparison | `GET /api/agents` **withholds a pending agent's pin**. The admin pastes the fingerprint printed on the target (`filebrowser-agent enroll` / `status`), and fbhub compares it in constant time, so the out-of-band check can't be skipped by copying from the page. |
| Data model | fbhub's registry (`state.json`) is the source of truth: per agent `agent_id`, `pin`, `name`, `state`, enrollment facts, and (P4) `next_pin` during a rotation, `rotated_unix_ms`, `retired_pins` (refused forever, even with an enrollment window open). An agent's ID follows its key, so it changes on rotation; the record keeps its name and history. filebrowser stores nothing about agents. |
| Re-auth | Issue token, approve and revoke require `currentPassword` (password auth only), checked before fbhub is called. Cancel-token and disconnect don't: they reduce exposure or are recoverable. Rotate key (P4) does: it changes which key the hub trusts. |
| Mutating ops (P3) | Only on roots the agent's local policy marks `mode = "rw"`; fbhub also refuses writes to roots the agent reported as read-only before any round trip. Admin-only `POST /api/agents/{id}/fs/upload?path=&replace=&mtime=` (raw body, streamed, no buffering), `…/fs/mkdir`, `…/fs/create`, `…/fs/rename` (one root), `…/fs/chmod` (0-0777, only with `chmod = true`). POSTs authenticate by the `X-Auth` header only (never the cookie), so they can't be forged cross-site. Uploads are atomic and verified end to end (client hash → fbhub recompute → agent recompute before rename); without `replace` an existing file is 409, and the UI asks before replacing. **Passkey approvals** (P5): `POST …/fs/approve` with `{"op":"delete","path","recursive"}`, `{"op":"overwrite","path"}` or `{"op":"rename","from","to","replace"}` returns the agent's one-time challenge (refused for an operation the root forbids or doesn't gate); the browser signs it with a registered passkey and the operation carries the assertion: `POST …/fs/delete` and `…/fs/rename` in the JSON body (`nonce`, `approval`), `…/fs/upload` in the `X-Agent-Approval` header (base64url JSON, since the body is the file). The agent verifies it (a forged, replayed or other-operation approval is 403) and the audit line names the approver. **Delete** exists only on roots with `delete = "passkey"`; on `overwrite = "passkey"` roots an upload over an existing file (or a rename onto one) without an approval is 403 and the UI asks for the passkey after the replace confirmation; on `rename = "passkey"` roots every rename asks for it. `agents.Tree` (transfers) never carries an approval: `Remove/RemoveDir` return `ErrNoDelete`, and a gated overwrite or rename fails as denied. Errors: 409 exists, 413 over `max_file_bytes`, 403 read-only root or policy. |
| fbhub key (P5) | Admin-only, re-auth: `POST /api/agents/hub/rotate` (begin: next key announced to agents) and `POST /api/agents/hub/rotate/finish` (`force` strands agents that haven't recorded it; otherwise 409 naming them). Settings → Agents shows the next pin and the agents still to record it. |
| Session limits | Per-agent concurrent RPC cap (min of CP setting and agent policy). Global bandwidth cap. Transfers reuse `FB_REMOTES_MAX_CONCURRENT`. |
| Audit | filebrowser logs `agents: admin=<user> <action> …` for issue, cancel, approve (and refused approvals), revoke and disconnect; fbhub logs enrollment, approve and revoke at `warn`. P2: every file op logs `agents: admin=… op=list|stat|download agent=… path=… req=… result=… bytes=…` in filebrowser and one `agent-op` JSON line (op, path, user, req, result, n) in fbhub **and** on the agent. The request ID travels as `x-fb-req` metadata, so one click is traceable across all three logs (OpenObserve). |
| Health / graph | Agents feed the existing monitor (`ok`, `slow`, `down`, `pending`, `revoked`, plus a new `outdated` state). A connection that is live means no polling is needed: heartbeat RTT becomes latency. |

---

## 8. Threat model

| Threat | Result with this design |
|---|---|
| Stolen admin session / XSS on CP | Attacker gets file ops **within agent policy only**. Fleet changes (issue, approve, revoke, rotate) are refused by fbhub unless filebrowser's uid is in `admin_uids` (default: root only); if it is, re-auth still blocks them. No exec. Audit on both ends. XSS can still drive a passkey ceremony for an operation other than the one shown (see the residual risks). |
| Full CP host compromise (DB + process + key) | Attacker can do any op the agent policies allow, and nothing outside them. Can't widen policies, run commands, update agents, or reach paths outside roots (kernel-enforced). This is the residual risk that `mode: ro` / `delete: false` defaults exist to cap. |
| Bolt DB copy exfiltrated | Contains public pins only. Nothing usable. |
| filebrowser process compromised (not root) | Gets the fbhub control API as a non-admin uid (B3): file ops within agent policy, status and enrollments, but no token, approval, revoke or key rotation, and no pending agent's fingerprint. It can't read the CP key (owned by `fbhub`, mode 0600), can't change `hub.toml`, and can't impersonate the hub to agents. It **can** serve JavaScript that shows one operation and has the approver's passkey sign another (B2): passkey gates don't hold against a compromised filebrowser. With filebrowser's uid in `admin_uids` it can also enroll a rogue agent or revoke the fleet. |
| fbhub process compromised (`fbhub` user) | Holds the hub key and the registry, so it can do any file op agents allow and revoke or disconnect agents. It **can't** approve a gated operation: filebrowser and the browser check every challenge names the operation the person chose (B1), and the agent binds the approval to the object found and re-checks it before acting (B4). It **can't** make agents trust another hub key without an authorization by an offline rotation key listed in agent.toml (B5), and a session under a revoked or retired key is closed and refused (B7). |
| Local user on the CP host | Can't reach the control socket: the directory is closed to "other", and fbhub drops any uid not in `allow_uids` (kernel peer credentials) before reading a byte. |
| Network MITM (incl. during enrollment) | Fails, because both pins are verified before data flows and the CP pin is inside the enrollment string. |
| Leaked enrollment string | 15 min TTL, single use, IP allowlist. Even if used, the agent stays `pending` until an admin approves after comparing fingerprints. |
| Compromised target host / agent | Can lie about its own files (it owns them anyway). Can't call the CP (no agent→CP RPCs). Malformed responses are capped and validated. Revoke drops it. |
| Path traversal / symlink race on agent | P3 writes resolve the parent, open it as its own capability and name one component, so a swap can't redirect them (live parent-swap race tested). P2: the path grammar on all three hops, then a `cap-std` capability per root (`openat2 RESOLVE_BENEATH` on Linux) with the agent's own non-opening symlink resolver; tested by the escape suite including a live swap race. P4 adds Landlock and systemd `ReadWritePaths`. |
| Malicious update pushed from CP | Impossible by design (A7). |
| DoS of CP listener | Pre-TLS CIDR filter, handshake rate limit, max sessions = enrolled agents. |

**Residual risks (accept or mitigate later):**
- A CP compromise still exposes everything agents allow. **P5 ✔ for delete, and for overwrite and rename where gated:** the browser's WebAuthn signs `SHA-256(intent)` where the intent (`fbagent-approve/2`) names the agent, the operation and every argument (path and recursion; path; from, to and replace), the object found there (device, inode, type, size, ctime; a rename's replaced file; entry count and tree digest of a recursive delete), a single-use nonce and the expiry, and the agent verifies it against approver keys in its own agent.toml (user present + verified, RP ID hash, origin, ES256/Ed25519). **B1 (2026-12-01):** the agent returns the intent with the challenge; filebrowser (Go) and the browser refuse to sign unless SHA-256(intent) is the challenge and the intent names exactly the chosen agent, operation and arguments, so fbhub can't swap in another operation's challenge. **B4:** just before acting the agent re-checks the object (and tree) under the opened parent; a file renamed into the approved name, a changed file or anything added under an approved directory fails with "changed since it was approved". On a gated root an unapproved replace is downgraded to no-replace (`RENAME_NOREPLACE`), so a file that appears mid-upload is never clobbered. **Not covered:** (1) **a compromised filebrowser (B2):** WebAuthn has no trusted display, so JavaScript served by filebrowser can show one operation and request a signature for another; closing that needs approvals on a separate origin or a local approver tool. (2) New files (upload, create, mkdir) and chmod are gated only by `mode = "rw"` (and `chmod = true`), as are overwrite and rename on roots that leave them `"allow"` (the default). (3) An overwrite approval binds the target file, not the new content. (4) A local user racing the object between the agent's final check and the syscall (microseconds; same root). Keep roots `ro` unless writes are needed.
- fbhub's own key can be rotated (P5 ✔): agents record the next key over the pinned session, the finish retires the old one on every agent (the agent.toml pin included), and a retired key is never trusted again (never dropped from the list; B5). **B5 (2026-12-01):** every announcement needs an authorization by an offline rotation key whose pin agent.toml lists (`[hub] rotation_keys`, written at enrollment from hub.toml); without rotation keys an agent refuses hub key rotation entirely. Rotation is root-only: `fbhub rotation-keygen`, then `fbhub rotate-hub begin --rotation-key PATH`.
- **B3 (2026-12-01):** fbhub's control API has two levels. `allow_uids` (filebrowser) may read and use files; `admin_uids` (default `[0]`) may also issue tokens, approve, revoke and rotate. By default those actions move from the Settings → Agents UI to the `fbhub` CLI as root; listing filebrowser's uid in `admin_uids` brings them back to the UI at the cost of B3's protection.
- On macOS (A9) the jail is `cap-std` only (no Landlock or systemd sandbox).
- Deny globs are checked on the requested and the resolved path, but a local user who can write inside a root can race intermediate components between resolution and the operation. The capability still confines the race to the same root; deny globs are a policy convenience, not the jail (P4's Landlock doesn't change this; keep secrets out of exported roots).

---

## 9. Phases

| Phase | Scope | Exit criteria |
|---|---|---|
| **P0** Protocol skeleton ✔ 2026-11-26 | proto, reverse gRPC over one TLS conn, mTLS + pin both ways, pre-TLS source filter, handshake cap, Hello ID check, heartbeat with liveness, CLI `keygen`/`fingerprint`/`run` on both binaries, `fbhub` control API (`Status`/`ListAgents`/`Disconnect`) + CLI `status`/`agents`/`disconnect` | Done, all Rust. 53 tests, 94.7% lines. Two forged-possession tests (one per end) were confirmed to fail without the check. 2 e2e tests run the real `fbhub` and `filebrowser-agent` binaries as processes. clippy `-D warnings`, cargo-deny clean, Sonar gate OK. Covers wrong pin on each side, a cert without its key on each side, unenrolled agent, source not allowed, missing/ECDSA cert, missing/wrong ALPN, spoofed ID / bad protocol / empty Hello, agent→hub call, refused/silent heartbeat, reconnect, disconnect, control uid/dir/path refusals, SIGINT/SIGTERM. TLS 1.2 isn't compiled in on either end. |
| **P1** Enrollment ✔ 2026-11-27 | token issue/burn, pending → approve, revoke, CLI `enroll`/`fingerprint`/`status`; control API `IssueToken`/`CancelToken`/`ListEnrollments`/`Approve`/`Revoke`; persistent registry replaces the static pin list; agent deletes its key and exits 3 on revoke | Done (commit 78ed153). 79 tests, 94.3% lines, Sonar gate OK. Expired, reused, forged, wrong-host and wrong-source tokens refused; closed window refuses strangers in TLS; spoofed Hello never spends a token; revoke kills the live session (binary e2e). Mutation-checked: removing the secret compare or opening the window fails tests. |
| **UI** filebrowser client + Settings → Agents ✔ 2026-11-28 | Go client (`agents/`), admin API (`http/agents.go`), Agents page (add/issue with one-time command and countdown, outstanding tokens, pending approval by pasted fingerprint, live status with heartbeat, disconnect, revoke, revoked history) | Go: config, client (in-process fake hub over a real Unix socket, every RPC and error code), handlers (admin-only, re-auth, input, pin withholding — mutation-checked), and `TestRealFbhub` against the real Rust binaries (`FBHUB_BIN`/`FBAGENT_BIN`). Frontend helper tests (vitest). Playwright walkthrough against real filebrowser + fbhub + agent: issue → enroll → wrong pin refused → approve → online → revoke (agent exit 3, key deleted); no overflow at 390 px. Local Sonar gate OK on the change (91.9% Go coverage, 0 bugs/vulns). |
| **P2** Read-only Tree ✔ 2026-11-29 | `Stat/Lstat/RealPath/ReadDir/Open`, `cap-std`, policy loader (`[[roots]]`/`[limits]`/`[deny]`), deny globs, fbhub forwarding with answer validation, Go client + `agents.Tree`, `/api/agents/{id}/fs`, **Browse** page | Done. Agent repo: 107 tests, 93.7% lines, Sonar gate OK. Escape suite fails closed on `..`, absolute paths, symlinks out (file + dir), a live symlink swap race (5000 reads, 0 escapes), NUL/control chars, non-UTF-8 and 255+ byte names, FIFOs (found and fixed: `Dir::canonicalize` blocked on a FIFO on macOS, replaced by a non-opening resolver), hard links to the key, deny via symlink, dangerous roots. Path grammar fuzzed with proptest (4 properties × 20 000 cases). Hostile-agent tests: bad/wrong names, `RealPath` into another root, bad hash, extra data, missing trailer, non-file, out-of-order, oversized chunk → `DATA_LOSS`. Mutation-checked: removing the resolved-path deny check, the key inode check, the hub's hash check or its name check each fails a test. Go: client against hostile fake hub, `Tree`, handlers (admin-only, grammar before hub, error mapping, download headers, abort on mid-stream failure) and `TestRealFbhub` browsing + a 700 KB hashed download through the real binaries. Playwright walkthrough on real filebrowser + fbhub + agent: enroll → approve → export a root → Browse → `.pem` hidden → symlink out refused → symlink in followed → 600 KB download byte-identical → traversal 400 / escape 403 → 0 px overflow at 390 px. |
| **P3** Write Tree ✔ 2026-11-29 | `Put` (SHA-256 trailer, temp + fsync + `RENAME_NOREPLACE`), `CreateExcl`, `MkdirAll`, `Rename`, opt-in `Chmod`; **no delete** (decision: deferred to P5); fbhub stream re-check; Go client + `agents.Tree` writes; upload/mkdir/create/rename/chmod routes; Browse write UI | Done. Agent repo: 117 tests, 93.3% lines, Sonar gate OK. Write suite: read-only roots, symlinked parents and targets pointing out, deny globs, size caps, bad trailers, abandoned uploads, a no-replace race, rename/chmod rules, and a live parent-swap race (1500 uploads + mkdirs): nothing written outside, no temp file left. Mutation-checked: `RENAME_NOREPLACE`, the agent's and fbhub's trailer checks. Control-socket end to end with a real agent. Go: client stream framing and refusals, `Tree` writes and error mapping (`os.ErrExist`, `ErrTooLarge`, `ErrNoDelete`), handlers, and `TestRealFbhub` writing through the real binaries (rw root with chmod and a 1000-byte cap; ro root refused). Playwright on the real stack: no write controls on a ro root; new folder; upload; replace only after confirming; 413 over the cap; rename with name validation; chmod 600; API 403/400/409 refusals; no temp files; 0 px overflow at 390 px. **Exit criterion adjusted:** the remote FS and transfer suites live in uncommitted work (`remote/tree.go`), so instead of running them against an agent, `agents.Tree` is exercised against the real binaries; run those suites once `remote.Tree` lands. |
| **P4** Hardening ✔ 2026-11-29 | Landlock, hardened systemd units with an exposure gate, per-IP handshake limit, agent key rotation, signed packages | Done. Agent repo: 126 tests + the Linux gates, 92.1% lines, Sonar gate OK. **Landlock** suite on Linux (ABI 8): outside files, `/etc/passwd` and listing `/` refused; ro roots unwritable, rw roots writable; config read-only; key dir writable; only the hub's port connectable; bind refused (mutation-checked: giving ro roots write rights fails it). **Units:** exposure 1.1 / 1.2 (≤ 1.5 gate); both daemons run under the shipped units with systemd as PID 1, Landlock required, serving a read and a write, no restarts. **Rotation:** completes and retires the old key; offline mid-rotation resumes on reconnect; crash right after commit reconnects with the new key; a lost next key abandons it (old key kept); offline agents refused; retired keys refused even with an enrollment window open (mutation-checked); P1–P3 state files still load; through the real binaries from Go (`TestRealFbhub`) and in the browser (Rotate key behind the password; ID and key file change; Browse works after). **Signed releases:** genuine tarball verifies; tampered, wrong-signer and foreign signatures refused; `install.sh` installs users/binaries/units, is idempotent, keeps edits as `.new`, refuses an altered extraction. **Not done:** fbhub's own (CP) key rotation, the `cargo-cyclonedx` SBOM, the agent's local admin socket (`ctl.sock`); amd64 packages are supported by the script but only arm64 was built and tested here. |
| **P5** ✔ 2026-11-29 (overwrite/rename gates 2026-11-30) | Passkey step-up for delete (then delete) and, per root, for overwrite and rename; fbhub (CP) key rotation, agent local admin socket, SBOM, macOS package | Done. **Overwrite/rename gates (2026-11-30):** one `BeginApproval` (delete / overwrite / rename) replaces `BeginDelete`; approvals bind every argument (unit test: overwrite-as-delete, other file, other destination, replace flipped, rename-as-overwrite all `Mismatch`); file-op suite for both gates incl. the mid-upload race (unapproved replace never clobbers a file that appears; approved one does); control-socket end to end; Go client, handlers and `TestRealFbhub` signing real P-256 assertions in Go against the real binaries (unapproved overwrite and rename 403, approval for another file or destination 403, replay 403, approved ones applied, no challenge for an ungated root); Playwright with the virtual authenticator: badge "Passkey for: delete, overwrite, rename", upload over a file approved and replaced, rename approved, forged/unapproved API calls 403 with files untouched, no passkey → nothing changed and a plain "approval was cancelled" message. Agent repo: 146 tests + the Linux gates and the macOS package gate, 91.5% lines, Sonar gate OK (0 bugs, vulnerabilities, smells or hotspots). **Passkey delete:** agent-side verification suite (forged, replayed, expired, wrong path/recursion, wrong origin/RP, UP/UV missing, unknown credential, bad signature; ES256 and Ed25519), mutation-checked; recursive delete refused whole if anything inside is denied or protected; control API end to end; Go client and handlers; Playwright with Chromium's virtual authenticator: no delete on ro roots, file and folder deleted with the admin's passkey, forged approval 403, nothing deleted without it. **Hub key rotation:** 4 integration tests on the real agent library (offline agent blocks the finish until it connects; forced finish strands it; an acked agent offline at the finish is told on return; restart resumes / completes / abandons); Playwright on the real stack: begin, agents record the key, finish, agent reconnects trusting only the new key, browse works, fbhub restart. **ctl.sock:** live check on the real binaries (not running / connected / hub down with last error), 0600, peer-uid check. **SBOM:** CycloneDX 1.5 per binary in the signed tarball, checked by the package gate (agent SBOM lists `landlock`, macOS one doesn't). **macOS:** package gate builds, verifies (tampered refused), checks manifest, Mach-O binary, `plutil -lint`, `sh -n`; the root installer is not executed by the gate. |

CI: agent repo `scripts/check.sh` (fmt, clippy `-D warnings`, llvm-cov tests incl. binary e2e,
cargo-deny, SonarQube); fork: `go test -race`, `govulncheck`, SonarQube for the
fbhub client. This follows the Woodpecker layout already used by the fork.

---

## 10. Open questions for the owner

1. ~~Exposure path~~. Decided: VPN / WireGuard only.
2. ~~Root default~~. Decided: `ro`.
3. ~~Delete in v1~~. Decided: no. Deferred to P5 with passkey step-up.
4. Is the macOS reduced tier acceptable for goldmine, or should goldmine keep using SFTP? (open)
