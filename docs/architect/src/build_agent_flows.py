#!/usr/bin/env python3
"""Builds docs/architect/filebrowser-agent-flows.html: one self-contained
page with swim-lane activity diagrams (inline SVG) for every API and core
function of filebrowser-agent / fbhub.

Source of truth: hyper/filebrowser-agent at the revision in REV. Re-run after
changing the flows:  python3 docs/architect/src/build_agent_flows.py
"""
import html
import pathlib
import textwrap

REV = "15643e9"
OUT = pathlib.Path(__file__).resolve().parent.parent / "filebrowser-agent-flows.html"

# ---------------------------------------------------------------- flow spec
# A step is (lane, kind, text, opts). kinds: start, act, dec, io, end, fail.
# opts: edge = label on the incoming arrow; no = refusal outcome of a decision.

OP, CTL, HUB, REG, AG, FS = "Operator", "Control API", "fbhub core", "Registry", "Agent", "Files"

FLOWS = []


def flow(group, fid, title, trigger, lanes, steps, sources, notes=()):
    FLOWS.append(dict(group=group, id=fid, title=title, trigger=trigger, lanes=lanes,
                      steps=steps, sources=sources, notes=notes))


# ---- core functions --------------------------------------------------------
flow("Core functions", "hub-startup", "fbhub startup (fbhub run)",
     "systemd starts fbhub. Everything is checked before a single agent or control connection is accepted.",
     ["systemd", "fbhub run", "Files"], [
         (0, "start", "ExecStart: fbhub run --config /etc/fbhub/hub.toml", {}),
         (1, "act", "read_config: regular file, at most 64 KiB", {"edge": "exec as user fbhub"}),
         (1, "dec", "Not writable by group or other?", {"no": "Refuse to start (FileError::Perms)"}),
         (1, "dec", "TOML parses with no unknown keys?", {"no": "Refuse: a typo cannot silently disable a check"}),
         (1, "dec", "listen concrete ip:port, allow non-empty and not /0, allow_uids set, ranges ok?",
          {"no": "Refuse (ConfigError)"}),
         (2, "io", "Load hub.key (PKCS#8 PEM)", {}),
         (2, "dec", "Key mode & 077 == 0 and exactly one PEM block?", {"no": "Refuse (KeyPerms / BadPem)"}),
         (2, "dec", "state.json absent, or 0600, at most 8 MiB, format 1, every ID matches its pin?",
          {"no": "Refuse (Registry Perms / Corrupt)"}),
         (1, "act", "Hub::new: TLS 1.3 server config, mTLS, both ALPNs, no tickets or 0-RTT; handshake semaphore", {}),
         (2, "dec", "Socket dir exists, mode & 027 == 0; path absent or a stale socket?",
          {"no": "Refuse (DirPerms / NotSocket); never deletes a file"}),
         (2, "io", "Bind control.sock, chmod 0660", {}),
         (1, "act", "Bind TCP on the WireGuard address", {}),
         (1, "act", "Serve agents + control API; record the advertised address", {}),
         (0, "act", "SIGTERM or Ctrl-C", {"edge": "signal"}),
         (1, "act", "close(): stop accept loops, close every session", {}),
         (2, "end", "Remove control.sock; exit 0", {}),
     ],
     ["crates/hub/src/main.rs:404-443", "crates/hub/src/config.rs:100-152", "crates/core/src/file.rs:23-40",
      "crates/core/src/identity.rs:164-180", "crates/hub/src/registry.rs:240-270", "crates/hub/src/control.rs:79-106"],
     ["Both sockets are bound before anything is served: a bad control socket must not leave agents connected to a hub filebrowser can't reach."])

flow("Core functions", "agent-run", "Agent run loop (filebrowser-agent run)",
     "systemd starts the agent after enrollment and approval. It never listens; it dials out and reconnects with backoff.",
     ["systemd", "Agent run loop", "Connection", "Files"], [
         (0, "start", "ExecStart: filebrowser-agent run", {}),
         (3, "io", "read_config agent.toml (root:root 0644)", {"edge": "user fbagent"}),
         (3, "dec", "Valid TOML, hub.address host:port, hub.pin parses?", {"no": "Exit 1 (ConfigError)"}),
         (3, "dec", "agent.key mode 0600 and valid?", {"no": "Exit 1 (KeyPerms)"}),
         (3, "dec", "P2: every [[roots]] path exists; not (inside) a system dir unless allow_dangerous_root; never containing the agent's key or config?",
          {"no": "Exit 1 (PolicyError)"}),
         (3, "io", "Open one cap-std Dir capability per root; record key/config dev+ino", {}),
         (1, "dec", "P4: Landlock restrict_self before any thread: roots via their handles, key dir, config ro, hub port only. Enforced, or best-effort allowed?",
          {"no": "Exit 1: [sandbox] landlock = required"}),
         (1, "act", "Agent::new: TLS client config pinned to hub.pin, ALPN fbagent/1, no SNI/resumption", {}),
         (2, "act", "connect_once: dial, pinned TLS, serve Agent service (see Connection flow)", {"edge": "loop"}),
         (1, "dec", "Session ended without SIGTERM?", {"no": "Exit 0 (Stopped::Cancelled)", "nofail": False}),
         (1, "dec", "Ended by hub Revoke?", {"no": "Backoff: jitter in [d/2, d], d = 1 s doubling to 300 s; reset after a session longer than 300 s; dial again", "nofail": False}),
         (3, "io", "Delete agent.key", {"edge": "Stopped::Revoked"}),
         (0, "end", "Exit 3: RestartPreventExitStatus=3 keeps it stopped", {}),
     ],
     ["crates/agent/src/main.rs:278-335", "crates/agent/src/files.rs:244-287", "crates/agent/src/sandbox.rs:45-63", "crates/agent/src/sandbox.rs:104-193", "crates/agent/src/config.rs:243-310", "crates/agent/src/agent.rs:196-237", "crates/agent/src/agent.rs:346-355",
      "deploy/filebrowser-agent.service"],
     ["systemd restarts the agent on failure; the only exit it must not restart is 3 (revoked)."])

flow("Core functions", "connection", "Connection gate: TCP to authenticated peer",
     "Every agent connection, session or enrollment, passes the same gate on the hub before anything else happens.",
     ["Agent", "fbhub accept loop", "TLS 1.3 (both verifiers)", "Registry"], [
         (0, "start", "Dial fbhub over WireGuard (10 s timeout)", {}),
         (1, "dec", "Source IP inside allow (v4-mapped v6 normalised)?",
          {"no": "Drop before any TLS byte", "edge": "TCP"}),
         (1, "dec", "Free handshake slot (default 32)?", {"no": "Drop (flood bound)"}),
         (2, "act", "TLS 1.3 handshake, 10 s timeout; TLS 1.2 is not compiled in", {}),
         (2, "dec", "Agent side: hub cert is one ed25519 key whose SPKI hash == pinned hub pin?",
          {"no": "Agent aborts: 'does not match pinned'"}),
         (2, "dec", "Hub side: exactly one ed25519 client certificate?", {"no": "Abort handshake"}),
         (3, "dec", "admits(pin): active key, or unknown key while a token is outstanding?",
          {"no": "Abort: 'not enrolled' (pending, revoked, or window closed)", "edge": "Authorizer"}),
         (2, "dec", "CertificateVerify signature valid under that key (possession)?",
          {"no": "Abort: certificate without its private key"}),
         (1, "dec", "ALPN negotiated is fbagent/1 or fbagent-enroll/1?", {"no": "Close (HubError::Alpn)"}),
         (1, "end", "fbagent/1 → Session open · fbagent-enroll/1 → Enrollment", {}),
     ],
     ["crates/hub/src/hub.rs:227-313", "crates/core/src/tls.rs:59-210", "crates/hub/src/registry.rs:369-378"],
     ["Both custom verifiers call verify_tls13_signature themselves (Ed25519 only); each side has a test presenting a real certificate without its key.",
      "No resumption, no tickets, no 0-RTT: every connection is a full handshake with fresh forward secrecy."])

flow("Core functions", "session-open", "Session open (ALPN fbagent/1)",
     "After the gate, an active agent becomes a Session the hub can call into. The hub is the HTTP/2 client on the agent's own connection.",
     ["fbhub core", "Registry", "Agent (HTTP/2 server)"], [
         (1, "dec", "is_active(pin)? (re-checked after the handshake)", {"no": "Close (NotEnrolled)"}),
         (0, "act", "HTTP/2 handshake as client over the TLS stream; caps: 1 MiB messages, 16 KiB headers", {}),
         (2, "act", "Hello(protocol_version = 1)", {"edge": "gRPC Hello"}),
         (2, "dec", "Agent speaks protocol 1?", {"no": "FAILED_PRECONDITION; hub closes"}),
         (0, "dec", "Answer within 10 s, version 1, agent_id == ID derived from TLS key?",
          {"no": "Close (Timeout / Protocol / Spoofed)", "edge": "HelloResponse"}),
         (0, "act", "register: insert into live map; an older session for this ID is closed", {}),
         (1, "dec", "Still active after insert? (races with Revoke)", {"no": "Close the new session"}),
         (0, "act", "Spawn heartbeat watcher; log 'agent connected'", {}),
         (0, "end", "Session live: client() usable until closed", {}),
     ],
     ["crates/hub/src/hub.rs:285-373", "crates/hub/src/hub.rs:425-481", "crates/hub/src/hub.rs:666-681",
      "crates/agent/src/service.rs:368-387"],
     ["Self-reported Hello fields (hostname, os, version) are display only; identity comes from the TLS key."])

flow("Core functions", "heartbeat", "Heartbeat and liveness",
     "fbhub calls Heartbeat once per session and watches the stream. A healthy agent never ends it.",
     ["fbhub watcher", "Agent"], [
         (0, "start", "watch_heartbeat(period = heartbeat_secs, clamped 1–60 s)", {}),
         (1, "act", "Heartbeat(interval_ms); agent clamps to 1–60 s", {"edge": "gRPC Heartbeat"}),
         (1, "dec", "Agent accepts the call?", {"no": "Hub closes the session: 'heartbeat refused'"}),
         (1, "act", "Send event at once, then one per tick: seq, time, live tasks", {}),
         (0, "dec", "Next event within 3 × period?", {"no": "Close: 'heartbeat silent'", "edge": "stream"}),
         (0, "dec", "Stream still open, no error?", {"no": "Close: 'stream ended' / 'failed'"}),
         (0, "act", "Store last_heartbeat_unix_ms; wait for next", {}),
         (0, "end", "Repeat until the session closes", {}),
     ],
     ["crates/hub/src/hub.rs:683-712", "crates/agent/src/service.rs:393-423"],
     ["HTTP/2 keepalive (15 s ping, 10 s timeout) on both ends is a second, transport-level liveness check."])

flow("Core functions", "registry-save", "Registry mutation and persistence",
     "Every change to state.json (issue, cancel, redeem, approve, revoke) goes through one function.",
     ["Caller", "Registry", "Files"], [
         (0, "start", "mutate(f): lock the registry", {}),
         (1, "act", "Copy the state; prune expired tokens (redeem's burn step looks first)", {}),
         (1, "dec", "f(copy) succeeds?", {"no": "Return the error; memory and disk unchanged"}),
         (2, "io", "Write state.tmp with create_new, mode 0600; fsync", {}),
         (2, "io", "rename over state.json; fsync the directory", {}),
         (2, "dec", "All writes succeeded?", {"no": "Return Io error; memory unchanged"}),
         (1, "act", "Commit the copy to memory", {}),
         (0, "end", "Return result", {}),
     ],
     ["crates/hub/src/registry.rs:278-337"],
     ["Memory never runs ahead of disk: a failed write leaves the old state (test failed_save_leaves_memory_unchanged)."])

flow("Core functions", "keys-config", "Keys and config files",
     "keygen / fingerprint / status on both binaries, and the checks every daemon applies to its own files.",
     ["Operator", "CLI", "Files"], [
         (0, "start", "keygen --key PATH", {}),
         (1, "act", "Generate ed25519 from the system CSPRNG (aws-lc-rs)", {}),
         (2, "dec", "Path does not exist yet? (create_new)", {"no": "Refuse: never overwrites a key"}),
         (2, "io", "Write PKCS#8 PEM, mode 0600, fsync", {}),
         (1, "act", "Print pin sha256:… and agent ID base32(sha256(SPKI))[:26]", {}),
         (0, "act", "fingerprint / status later", {}),
         (2, "dec", "Key not readable by group/other, one PEM block?", {"no": "Refuse (KeyPerms / BadPem)"}),
         (1, "end", "Print identity (status adds hub address + pin)", {}),
     ],
     ["crates/core/src/identity.rs:144-180", "crates/agent/src/main.rs:115-150", "crates/hub/src/main.rs:122-196"])

# ---- control API (fbhub.v1.Hub) -------------------------------------------
CTLLANES = ["filebrowser / fbhub CLI", "Control socket", "fbhub core", "Registry"]
GATE = [
    (0, "start", "Connect to /run/fbhub/control.sock", {}),
    (1, "dec", "Kernel peer uid in control.allow_uids?", {"no": "Drop before any HTTP/2 byte", "edge": "unix socket"}),
    (1, "act", "HTTP/2 server: 8 streams, 16 KiB headers, 1 MiB messages", {}),
]

flow("Control API (fbhub.v1.Hub)", "ctl-status", "Hub.Status",
     "Shows the hub pin agents must be configured with, the version and the live session count.",
     CTLLANES, GATE + [
         (2, "act", "Read pin, VERSION, live session count", {"edge": "Status()"}),
         (0, "end", "StatusResponse{hub_pin, version, sessions}", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:239-245"])

flow("Control API (fbhub.v1.Hub)", "ctl-list-agents", "Hub.ListAgents",
     "Every live, authenticated session (not the registry: see ListEnrollments).",
     CTLLANES, GATE + [
         (2, "act", "Snapshot live sessions, sorted by agent ID", {"edge": "ListAgents()"}),
         (2, "act", "Per session: ID, pin, remote, Hello facts (display only), connected, last heartbeat", {}),
         (0, "end", "ListAgentsResponse{agents}", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:247-269", "crates/hub/src/hub.rs:483-493"])

flow("Control API (fbhub.v1.Hub)", "ctl-disconnect", "Hub.Disconnect",
     "Drops a live session without changing the registry, so an active agent reconnects after its backoff.",
     CTLLANES, GATE + [
         (2, "dec", "Live session for agent_id?", {"no": "was_connected = false", "edge": "Disconnect(id)"}),
         (2, "act", "session.close(): cancel the connection task", {}),
         (0, "end", "was_connected = true", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:271-279", "crates/hub/src/hub.rs:495-498"])

flow("Control API (fbhub.v1.Hub)", "ctl-issue-token", "Hub.IssueToken",
     "Creates the one-time enrollment string. It is returned once and never stored; the hub keeps only the secret's SHA-256.",
     CTLLANES, GATE + [
         (2, "dec", "ttl_secs 0 (= 900) or 1–900?", {"no": "INVALID_ARGUMENT", "edge": "IssueToken(name, host, ttl)"}),
         (2, "dec", "Agent listener serving (address known)?", {"no": "UNAVAILABLE"}),
         (3, "dec", "name 1–64 of [A-Za-z0-9._-], host ≤ 253 of [A-Za-z0-9.-]?", {"no": "INVALID_ARGUMENT"}),
         (3, "dec", "Fewer than 32 live tokens?", {"no": "RESOURCE_EXHAUSTED"}),
         (3, "dec", "Name unused by a non-revoked agent or a live token?", {"no": "ALREADY_EXISTS"}),
         (3, "act", "id = 10 random bytes (base32); secret = 32 random bytes (zeroized)", {}),
         (3, "io", "Store {id, sha256(secret), name, host, expiry}; persist", {}),
         (2, "act", "Format fbe1.<id>.<secret>.<hub pin>@<listen addr>; log at warn", {}),
         (0, "end", "IssueTokenResponse{token_id, enrollment, expires} (shown once)", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:281-299", "crates/hub/src/hub.rs:509-526", "crates/hub/src/registry.rs:388-430"],
     ["While any token is outstanding, unknown keys may complete the TLS handshake, and nothing more than enroll."])

flow("Control API (fbhub.v1.Hub)", "ctl-cancel-token", "Hub.CancelToken",
     "Burns a token before use, for example when the string was shown to the wrong person.",
     CTLLANES, GATE + [
         (3, "act", "Prune expired; remove token with this id; persist", {"edge": "CancelToken(id)"}),
         (0, "end", "was_outstanding (true if it was removed); logged at warn", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:301-313", "crates/hub/src/registry.rs:432-439"])

flow("Control API (fbhub.v1.Hub)", "ctl-list-enrollments", "Hub.ListEnrollments",
     "The registry view: every agent in any state plus outstanding tokens, never their secrets.",
     CTLLANES, GATE + [
         (3, "act", "Agents sorted by name then ID: state, pin, hosts, enrolled_from, timestamps", {"edge": "ListEnrollments()"}),
         (2, "act", "connected = a live session exists for the ID", {}),
         (3, "act", "Live tokens sorted by expiry: id, name, expected host, issued, expires", {}),
         (0, "end", "ListEnrollmentsResponse{agents, tokens}", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:315-337", "crates/hub/src/registry.rs:624-650"])

flow("Control API (fbhub.v1.Hub)", "ctl-approve", "Hub.Approve",
     "Activates a pending agent. The admin must type the fingerprint shown on the target, so the out-of-band comparison can't be skipped.",
     CTLLANES, GATE + [
         (1, "dec", "pin parses as sha256:… ?", {"no": "INVALID_ARGUMENT", "edge": "Approve(id, pin)"}),
         (3, "dec", "Agent record exists?", {"no": "NOT_FOUND"}),
         (3, "dec", "State is pending?", {"no": "FAILED_PRECONDITION (active / revoked)"}),
         (3, "dec", "Stored pin == given pin (constant time)?", {"no": "FAILED_PRECONDITION: compare again"}),
         (3, "io", "state = active, approved_unix_ms = now; persist", {}),
         (2, "act", "Log 'agent approved' at warn", {}),
         (0, "end", "ApproveResponse{agent}; the agent's next reconnect gets a session", {"edge": "reply"}),
     ], ["crates/hub/src/control.rs:339-350", "crates/hub/src/registry.rs:516-536"])

flow("Control API (fbhub.v1.Hub)", "ctl-revoke", "Hub.Revoke (with Agent.Revoke)",
     "Ends an agent for good: the key is refused from now on, and a live agent is told, deletes its key and stops.",
     ["filebrowser / CLI", "fbhub core", "Registry", "Agent"], [
         (0, "start", "Revoke(agent_id) over the uid-checked socket", {}),
         (2, "dec", "Record exists and not already revoked?", {"no": "NOT_FOUND / FAILED_PRECONDITION", "edge": "revoke"}),
         (2, "io", "state = revoked, revoked_unix_ms; persist", {}),
         (1, "dec", "Live session for the ID?", {"no": "was_connected = false (key already refused in TLS)"}),
         (3, "act", "Agent.Revoke: session mode? emit Revoked event; answer OK", {"edge": "gRPC Revoke (10 s)"}),
         (1, "act", "Close the session (even if not acknowledged)", {"edge": "reply"}),
         (0, "act", "RevokeResponse{agent, was_connected = true}", {"edge": "reply"}),
         (3, "act", "Connection closed (or 2 s grace over): run() returns Stopped::Revoked", {"edge": "meanwhile, on the target"}),
         (3, "end", "Delete agent.key; exit 3 (systemd does not restart it)", {}),
     ], ["crates/hub/src/hub.rs:537-554", "crates/hub/src/registry.rs:538-622", "crates/agent/src/service.rs:465-472",
         "crates/agent/src/main.rs:318-332"],
     ["register() re-checks is_active after inserting a session, so a handshake racing with Revoke cannot keep a session.",
      "A revoked key stays in the registry: it can't use the enrollment window and can't enroll again."])

# ---- agent protocol + enrollment -----------------------------------------
flow("Agent protocol (fbagent.v1.Agent)", "enroll", "Enrollment: filebrowser-agent enroll + Agent.Enroll / EnrollResult",
     "On the target, as root, with the string from IssueToken. The agent pins the hub before sending anything; the hub burns the token on the first attempt.",
     ["Target (root CLI)", "Agent (enroll mode)", "fbhub core", "Registry"], [
         (0, "start", "filebrowser-agent enroll 'fbe1…'", {}),
         (0, "dec", "String parses: fbe1, 16-char id, 32-byte secret, pin, host:port?", {"no": "Exit 1 (EnrollError); nothing written"}),
         (0, "dec", "agent.toml does not exist yet?", {"no": "Exit 1: already configured"}),
         (0, "act", "Load existing agent.key, or generate one (0600); build agent.toml text and validate it", {}),
         (1, "act", "Dial token address; TLS pinned to token's hub pin, ALPN fbagent-enroll/1", {"edge": "Agent::enrolling"}),
         (2, "dec", "Connection gate passes? (unknown key needs an open window)", {"no": "Refused in TLS; token not spent", "edge": "connect"}),
         (2, "dec", "Hello: version 1 and ID == key? (before the token is asked for)", {"no": "Close; token not spent"}),
         (1, "act", "Enroll(): hand out the token once; a 2nd call is refused", {"edge": "gRPC Enroll"}),
         (3, "io", "Burn: remove the token by id and persist, before any check", {"edge": "redeem"}),
         (3, "dec", "Token existed and not expired?", {"no": "Refuse: 'invalid or already used' / 'expired'"}),
         (3, "dec", "sha256(secret) == stored hash (constant time)?", {"no": "Refuse: 'invalid or already used'"}),
         (3, "dec", "Expected host empty, or equals reported hostname?", {"no": "Refuse: host mismatch"}),
         (3, "dec", "Key unknown, name free, < 10 000 agents?", {"no": "Refuse: already enrolled / name taken"}),
         (3, "io", "Record agent as PENDING (pin, name, hosts, source); persist", {}),
         (1, "act", "EnrollResult{accepted, agent_id, reason}", {"edge": "gRPC EnrollResult"}),
         (2, "act", "Close; no session is ever created on this ALPN", {}),
         (0, "dec", "Accepted and agent_id == own ID?", {"no": "Exit 1: refused / WrongId; no config", "edge": "result"}),
         (0, "io", "Write agent.toml (create_new, 0644)", {}),
         (0, "end", "Print agent ID + fingerprint: PENDING approval", {}),
     ], ["crates/agent/src/main.rs:214-276", "crates/agent/src/agent.rs:252-277", "crates/hub/src/hub.rs:375-419",
         "crates/hub/src/registry.rs:442-514", "crates/agent/src/service.rs:425-463"],
     ["Every refusal reason is sent to the agent, but never whether a token ID exists.",
      "The whole attempt is bounded by 30 s; there are no retries, because the token is single-use.",
      "The agent still never calls the hub: Enroll and EnrollResult are hub-initiated calls it answers."])

flow("Agent protocol (fbagent.v1.Agent)", "agent-hello", "Agent.Hello",
     "Called by the hub on every new connection (session and enrollment).",
     ["fbhub", "Agent service"], [
         (0, "start", "HelloRequest{protocol_version: 1}", {}),
         (1, "dec", "protocol_version == 1?", {"no": "FAILED_PRECONDITION: unsupported version", "edge": "gRPC"}),
         (1, "act", "Report ID (from own key), version, os, arch, hostname, wall clock", {}),
         (0, "dec", "agent_id == ID of the TLS key? version 1?", {"no": "Hub closes (Spoofed / Protocol)", "edge": "reply"}),
         (0, "end", "Hello facts kept for display only", {}),
     ], ["crates/agent/src/service.rs:368-387", "crates/hub/src/hub.rs:666-681"])

flow("Agent protocol (fbagent.v1.Agent)", "agent-modes", "Agent RPCs by connection mode",
     "The agent service refuses calls that don't belong to the connection's mode. Every call is initiated by the hub.",
     ["fbhub", "Agent service", "Agent loop"], [
         (0, "start", "Hub calls Enroll / EnrollResult / Revoke", {}),
         (1, "dec", "Enroll: in enroll mode and token not yet handed out?", {"no": "FAILED_PRECONDITION", "edge": "gRPC"}),
         (1, "dec", "EnrollResult: in enroll mode and token already handed out?", {"no": "FAILED_PRECONDITION"}),
         (1, "dec", "Revoke: in session mode (not enrolling)?", {"no": "FAILED_PRECONDITION"}),
         (2, "act", "Emit event (EnrollResult / Revoked) to the connection loop", {}),
         (2, "end", "Keep serving 2 s so the answer reaches the hub, then end", {}),
     ], ["crates/agent/src/service.rs:425-472", "crates/agent/src/agent.rs:279-342"])

# ---- filebrowser integration (this fork) ------------------------------------
FBL = ["Browser (Settings → Agents)", "filebrowser http/agents.go", "agents Go client", "fbhub"]

flow("filebrowser integration (this fork)", "fb-approve", "Admin action through filebrowser (Approve shown)",
     "Every change in the Agents page takes this path. Issue token and Revoke are identical apart from the call; Cancel token and Disconnect skip the password step.",
     FBL, [
         (0, "start", "Admin pastes the fingerprint printed on the target, clicks Approve, enters their filebrowser password", {}),
         (1, "dec", "Route exists? (FB_AGENTS_ENABLE=true and a valid FB_AGENTS_SOCKET at startup)",
          {"no": "404: only /api/agents/status is registered", "edge": "POST /api/agents/{id}/approve"}),
         (1, "dec", "Valid session and the user is an admin?", {"no": "401 / 403"}),
         (1, "dec", "ID matches [a-z2-7]{26}; body ≤ 16 KiB with known fields only?", {"no": "404 / 400"}),
         (1, "dec", "pin is sha256: + 43 characters (a pasted 'fingerprint:' line is accepted)?", {"no": "400: paste the fingerprint"}),
         (1, "dec", "currentPassword correct (password auth only)?", {"no": "403; fbhub is never called"}),
         (2, "act", "Approve(id, pin) over the Unix socket; 10 s timeout (Revoke 25 s)", {"edge": "Hub interface"}),
         (3, "dec", "Kernel peer uid in control.allow_uids?", {"no": "Dropped → 502 with the allow_uids hint", "edge": "gRPC/h2"}),
         (3, "dec", "Agent pending and pin equal (constant time)?", {"no": "FAILED_PRECONDITION → 409 'compare it again'"}),
         (3, "io", "state = active; persist state.json", {}),
         (1, "act", "Audit: agents: admin=… approved agent …; JSON reply, Cache-Control: no-store", {"edge": "reply"}),
         (0, "end", "Toast; the card turns Online when the agent next reconnects", {"edge": "200"}),
     ], ["fork: http/agents.go", "fork: agents/client.go", "crates/hub/src/control.rs:339-350", "crates/hub/src/registry.rs:516-536"],
     ["Error codes: InvalidArgument → 400, NotFound → 404, AlreadyExists / FailedPrecondition → 409, ResourceExhausted → 429, Unavailable / timeout → 502.",
      "The approve call is refused before fbhub sees it if the password is wrong (test TestAgentsSensitiveActionsNeedPassword checks fbhub received no call)."])

flow("filebrowser integration (this fork)", "fb-refresh", "Agents page refresh",
     "On open and every 5 s while the tab is visible, the page rebuilds its view from three hub calls.",
     FBL, [
         (0, "start", "Poll tick (skipped while hidden or busy)", {}),
         (1, "act", "GET /api/agents (admin only)", {"edge": "HTTPS"}),
         (2, "act", "Status() → hub pin, version, session count", {"edge": "gRPC"}),
         (2, "act", "ListEnrollments() → every agent + outstanding tokens", {}),
         (2, "act", "ListAgents() → live sessions with heartbeat times", {}),
         (1, "act", "Merge sessions into records by agent ID", {"edge": "replies"}),
         (1, "dec", "Agent pending?", {"no": "Pin included (active / revoked)", "nofail": False}),
         (1, "act", "Drop the pin from the record: the admin must paste it", {}),
         (0, "act", "Group pending / active / revoked; health dot: heartbeat < 60 s ok, older warn, no session offline", {"edge": "JSON"}),
         (0, "end", "Countdowns tick each second; the one-time command is cleared on expiry, Done or leaving the page", {}),
     ], ["fork: http/agents.go", "fork: frontend/src/views/settings/Agents.vue", "fork: frontend/src/utils/agents.ts"],
     ["If fbhub is unreachable, the page shows the hint and a Retry button instead of stale data."])

# ---- file access (P2) -------------------------------------------------------
FAL = ["Browser (Browse page)", "filebrowser (http + agents client)", "fbhub (forwarder)", "Agent service", "Agent jail (cap-std)"]

flow("File access (P2)", "agent-jail", "Path resolution inside a root",
     "Every file RPC on the agent resolves its path this way before touching a file. Nothing is opened during resolution.",
     ["Agent service", "Path grammar", "Resolver", "cap-std Dir (kernel)"], [
         (0, "start", "Stat / Lstat / RealPath / ReadDir / Open with a virtual path", {}),
         (1, "dec", "'/' or '/<root>/…', path.Clean-stable, no control chars, ≤4096 B, names ≤255 B?",
          {"no": "INVALID_ARGUMENT", "edge": "parse"}),
         (1, "dec", "Root name listed in the local policy?", {"no": "NOT_FOUND"}),
         (1, "dec", "Requested path not matched by a deny glob?", {"no": "PERMISSION_DENIED"}),
         (2, "act", "Per component: '..' pops (never above the root); lstat through the capability", {"edge": "components"}),
         (3, "dec", "Inside the root? (openat2 RESOLVE_BENEATH on Linux, O_NOFOLLOW walk elsewhere)",
          {"no": "PERMISSION_DENIED: outside the root"}),
         (2, "dec", "Symlink? ≤40 links, relative target only?", {"no": "Not a link: keep the component", "nofail": False}),
         (2, "act", "readlink (cap-std refuses absolute targets); push the target's components", {}),
         (1, "dec", "Resolved path not matched by a deny glob?", {"no": "PERMISSION_DENIED (a symlink can't route around a rule)"}),
         (0, "end", "Operate on the resolved path, last component not followed", {}),
     ], ["crates/core/src/path.rs:66-98", "crates/agent/src/files.rs:549-581", "crates/agent/src/files.rs:585-598"],
     ["Dir::canonicalize is not used: without O_PATH it opens the final component, which blocks on a FIFO (found by the escape suite).",
      "A local writer inside a root can race intermediate components; the capability keeps the race inside the same root."])

flow("File access (P2)", "fb-browse", "Browse a directory (ReadDir)",
     "Opening Browse on an online agent, or clicking a directory or breadcrumb.",
     FAL, [
         (0, "start", "Admin opens /settings/agents/{id}/browse?path=…", {}),
         (1, "dec", "Admin session; agents enabled; agent ID [a-z2-7]{26}?", {"no": "401 / 403 / 404", "edge": "GET /api/agents/{id}/fs"}),
         (1, "dec", "Path passes the agent grammar?", {"no": "400; fbhub is never called"}),
         (1, "act", "ReadDir with x-fb-user + x-fb-req metadata (2 min bound)", {}),
         (2, "dec", "Peer uid allowed; agent ID valid and connected; path grammar?",
          {"no": "502 (uid / offline) or 400", "edge": "gRPC, Unix socket"}),
         (3, "dec", "Session connection with a free max_streams slot?", {"no": "429 (busy) / 409 (enrolling)", "edge": "h2 stream on the agent's connection"}),
         (4, "act", "Resolve inside the root (Path resolution flow)", {}),
         (4, "act", "Read entries (lstat); skip unsafe names (counted) and denied ones (silent); batches of 512, cap 100 000", {}),
         (2, "act", "Re-validate every entry (name, kind, size); drop + count bad ones; cap 100 000; agent-op audit", {"edge": "stream"}),
         (1, "act", "Validate again; sort dirs first then by name; audit op=list", {"edge": "stream"}),
         (0, "end", "Table with breadcrumbs; symlinks are resolved with stat when clicked", {"edge": "JSON"}),
     ], ["fork: http/agents_fs.go", "fork: agents/files.go", "crates/hub/src/files.rs:207-231", "crates/hub/src/files.rs:393-447",
         "crates/agent/src/service.rs:157-176", "crates/agent/src/service.rs:501-538", "crates/agent/src/files.rs:420-492"],
     ["Agent refusals keep their code with a sanitised message: PERMISSION_DENIED → 403, NOT_FOUND → 404, FAILED_PRECONDITION → 409, RESOURCE_EXHAUSTED → 429.",
      "The policy card on the roots page shows what the agent reported in Hello: roots, limits and deny globs. Display only."])

flow("File access (P2)", "fb-download", "Download a file (Open)",
     "Clicking a file or its download button. The page first calls stat, so a refusal shows as a toast rather than a broken download.",
     FAL, [
         (0, "start", "GET …/fs/download?path=… (auth cookie; the browser streams to disk)", {}),
         (1, "dec", "Admin; path grammar; not '/'?", {"no": "401 / 403 / 400", "edge": "HTTPS"}),
         (2, "dec", "Agent connected; path grammar?", {"no": "502 / 400", "edge": "Open"}),
         (4, "act", "Resolve inside the root; deny globs on both paths", {"edge": "h2 stream"}),
         (4, "dec", "Regular file (opened O_NONBLOCK, last component not followed)?", {"no": "409: not a regular file"}),
         (4, "dec", "Not the agent's key or config (device + inode)?", {"no": "403: refused by the agent policy"}),
         (3, "act", "info, then ≤256 KiB chunks paced to max_bandwidth_bps, then trailer {bytes, sha256}; each send within rpc_timeout", {}),
         (2, "dec", "Info first with the requested name; chunks ≤256 KiB and within the announced length; count and SHA-256 recomputed?",
          {"no": "DATA_LOSS ends the stream", "edge": "stream"}),
         (1, "dec", "Client checks again: count, SHA-256, and the file did not change length mid-read?",
          {"no": "Connection aborted: no complete file is ever saved", "edge": "stream"}),
         (1, "act", "octet-stream attachment, nosniff, CSP sandbox, no-store, Content-Length; audit op=download bytes=…", {}),
         (0, "end", "File saved; filebrowser, fbhub and the agent each log it under one request ID", {"edge": "200"}),
     ], ["fork: http/agents_fs.go", "fork: agents/files.go", "crates/hub/src/files.rs:468-565",
         "crates/agent/src/service.rs:545-609", "crates/agent/src/files.rs:496-527"],
     ["Content from another host is never rendered by filebrowser: downloads only, no preview, in v1."])

# ---- writes (P3) -------------------------------------------------------------
flow("Writes (P3)", "agent-put", "Atomic upload on the agent (Put)",
     "Every upload ends here. Only roots marked mode = \"rw\" in the local policy accept it; there is no delete RPC at all.",
     ["fbhub", "Agent service", "Write jail", "Parent directory (capability)"], [
         (0, "start", "Put stream: header {path, replace, limit, mtime}", {}),
         (1, "dec", "Session connection with a free max_streams slot?", {"no": "FAILED_PRECONDITION / RESOURCE_EXHAUSTED", "edge": "client stream"}),
         (2, "dec", "Path grammar; root listed and mode = rw; not / or the root itself?", {"no": "INVALID_ARGUMENT / PERMISSION_DENIED"}),
         (2, "act", "Resolve the parent inside the root; deny globs on requested and resolved target", {}),
         (3, "act", "Open the parent as its own capability; every later step names one component", {}),
         (3, "dec", "Target absent, or replace and it is a file (not the agent's key or config)?", {"no": "ALREADY_EXISTS / FAILED_PRECONDITION / PERMISSION_DENIED"}),
         (3, "io", "Create .fbagent-put-<random> exclusively, mode 0600", {}),
         (1, "dec", "Each chunk ≤256 KiB and the total within min(limit, max_file_bytes)?", {"no": "OUT_OF_RANGE; temp file removed"}),
         (1, "dec", "Trailer arrived and its byte count + SHA-256 match the data?", {"no": "DATA_LOSS / CANCELLED; temp file removed"}),
         (3, "act", "Set mode (old file's or 0644) and mtime; fsync", {}),
         (3, "dec", "renameat2 RENAME_NOREPLACE (macOS RENAME_EXCL) unless replace?", {"no": "ALREADY_EXISTS (a file appeared); temp removed"}),
         (0, "end", "FileInfo of the new file; agent-op audit line", {"edge": "reply"}),
     ], ["crates/agent/src/service.rs:611-648", "crates/agent/src/write.rs:88-102", "crates/agent/src/write.rs:112-153", "crates/agent/src/write.rs:326-369"],
     ["Rename and MkdirAll use the same parent-handle pattern; Rename stays in one root and only replaces a file; Chmod needs chmod = true and takes 0-0777 only.",
      "A live parent-swap race test (a directory swapped for a symlink out of the root during 1500 uploads) never wrote outside the root."])

flow("Writes (P3)", "fb-upload", "Upload from the Browse page",
     "Upload, New folder, Rename and Permissions appear only inside roots the agent reports as rw.",
     ["Browser (Browse page)", "filebrowser (http + agents client)", "fbhub (forwarder)", "Agent"], [
         (0, "start", "Admin picks files; XHR POST …/fs/upload?path=…&replace=false&mtime=… with X-Auth", {}),
         (1, "dec", "Admin; path /<root>/…; mtime valid? (POST needs the header, so no CSRF)", {"no": "401 / 403 / 400", "edge": "HTTPS"}),
         (1, "act", "Stream the body in 256 KiB chunks, hashing; trailer {bytes, sha256}", {}),
         (2, "dec", "Agent connected; reported policy says rw and the size fits max_file_bytes?", {"no": "502 / 403 / 413", "edge": "client stream"}),
         (2, "dec", "Chunks ≤256 KiB, total within the cap, recomputed trailer matches?", {"no": "DATA_LOSS: trailer withheld, agent discards"}),
         (3, "act", "Atomic upload (see Put flow)", {"edge": "forwarded stream"}),
         (1, "dec", "Answer valid (same name, known kind)?", {"no": "502: answer rejected", "edge": "FileInfo"}),
         (0, "dec", "409: the file exists. Admin confirms Replace?", {"no": "Skipped; nothing changed", "edge": "JSON"}),
         (0, "end", "Retried with replace=true; listing refreshes; audited in filebrowser, fbhub and the agent", {}),
     ], ["fork: http/agents_write.go", "fork: agents/write.go", "crates/hub/src/write.rs:31-54", "crates/hub/src/write.rs:200-291"],
     ["Delete is a separate, passkey-approved flow (P5); agents.Tree.Remove still returns ErrNoDelete."])

# ---- hardening (P4) ----------------------------------------------------------
flow("Hardening (P4)", "key-rotation", "Agent key rotation (Rotate key / fbhub rotate)",
     "An admin rotates a connected agent's key. Each step is persisted before the next, so either side can go offline at any point.",
     ["Admin (filebrowser or CLI)", "fbhub", "Registry (state.json)", "Agent"], [
         (0, "start", "Rotate key; filebrowser asks for the admin's password first", {}),
         (1, "dec", "Agent active and connected?", {"no": "UNAVAILABLE: rotation needs a live session", "edge": "RotateKey"}),
         (3, "act", "Rotate: write agent.key.next (0600) beside the key, or return the pending one", {"edge": "reverse gRPC"}),
         (1, "dec", "Next pin well-formed and not the current key?", {"no": "Refused; nothing recorded", "edge": "next pin"}),
         (2, "io", "begin_rotation: record next_pin (both keys admitted); persist", {}),
         (3, "dec", "RotateCommit(next pin): pending key present and matching?", {"no": "Abandoned: next_pin cleared, old key stays valid", "edge": "commit"}),
         (3, "act", "Rename agent.key.next over agent.key; fsync; drop the session", {}),
         (3, "act", "Reload the key; reconnect at once with the new key (pinned TLS)", {}),
         (1, "act", "Handshake with the next key is admitted; Hello ID = new key's ID", {"edge": "TLS 1.3"}),
         (2, "io", "complete_rotation: new key and ID; old key retired (refused forever); persist", {}),
         (0, "end", "Card shows the new ID; audit in filebrowser and fbhub", {"edge": "completed"}),
     ], ["crates/hub/src/hub.rs:560-614", "crates/hub/src/registry.rs:588-608", "crates/agent/src/service.rs:691-732", "crates/agent/src/agent.rs:178-191"],
     ["Offline after begin_rotation: on reconnect with the old key, fbhub resumes the commit (or abandons it if the agent lost the next key).",
      "Crash after the rename: the agent starts with the new key, which completes the rotation on its first connection.",
      "A retired key is refused even while an enrollment window is open, so it can't come back as a new agent."])

flow("Hardening (P4)", "release", "Signed release: build, verify, install",
     "How an agent or hub binary reaches a server. The trust anchor is an allowed-signers file you install out of band.",
     ["Maintainer (offline key)", "Download", "Target server (root)"], [
         (0, "start", "scripts/package.sh: static musl build; tarball with bin/, units, examples, install.sh, SHA256SUMS", {}),
         (0, "act", "ssh-keygen -Y sign (ed25519, namespace filebrowser-agent-release) → .tar.gz.sig", {}),
         (1, "io", "tarball + .sig published", {"edge": "release"}),
         (2, "dec", "verify-release.sh: signature valid for this exact file under the local allowed-signers?", {"no": "Stop: tampered, wrong signer or foreign signature", "edge": "before extracting"}),
         (2, "dec", "install.sh: internal SHA256SUMS matches every extracted file?", {"no": "Stop: partial or altered extraction"}),
         (2, "act", "Users, binaries root:root 0755, units and examples; edited files kept (writes .new); nothing started", {}),
         (2, "end", "Enroll, add roots, enable the unit", {}),
     ], ["scripts/package.sh", "deploy/verify-release.sh", "deploy/install.sh"],
     ["scripts/linux-check.sh package proves each refusal and the install in a clean container."])

# ---- P5 ----------------------------------------------------------------------
flow("P5", "passkey-delete", "Passkey-approved delete",
     "Only on roots with delete = \"passkey\" in agent.toml. The agent verifies the approval and binds it to what it found (the file, or a directory's whole tree); filebrowser and the browser check the challenge names the chosen delete, so fbhub can't swap it.",
     ["Browser (Browse page + passkey)", "filebrowser (http + agents client)", "fbhub (forwarder)", "Agent"], [
         (0, "start", "Admin clicks Delete on an entry of a delete = passkey root", {}),
         (1, "dec", "Admin; path valid?", {"no": "401 / 403 / 400", "edge": "POST …/fs/approve {op: delete}"}),
         (2, "dec", "Agent connected and its reported policy allows delete on this root?", {"no": "502 / 403", "edge": "BeginApproval(delete)"}),
         (3, "act", "Single-use nonce (2 min, ≤32 pending); intent: agent, op, path, recursive, object (dev, ino, type, size, ctime), entries + tree digest, nonce, expiry; challenge = SHA-256(intent)", {"edge": "reverse gRPC"}),
         (2, "dec", "Answer well-formed; SHA-256(intent) = challenge?", {"no": "502: answer rejected", "edge": "intent + challenge"}),
         (1, "dec", "Intent names exactly this agent, delete, path and recursion (B1)?", {"no": "Refused before signing"}),
         (0, "dec", "Same check in the browser; then navigator.credentials.get: user touches the passkey", {"no": "Not signed; nothing changed", "edge": "JSON"}),
         (1, "act", "Forward the assertion unchanged", {"edge": "POST …/fs/delete"}),
         (3, "dec", "Nonce unspent and unexpired, for this path and recursion?", {"no": "PERMISSION_DENIED; nothing deleted", "edge": "Delete"}),
         (3, "dec", "Listed approver; clientData type, challenge, origin, not cross-origin; RP ID hash; UP + UV; ES256/Ed25519 signature?", {"no": "PERMISSION_DENIED; nothing deleted"}),
         (3, "dec", "Re-walk: nothing denied, protected or over 100 000 entries, and object + tree unchanged since approved (B4)?", {"no": "Refused whole; nothing removed"}),
         (3, "act", "Remove (links as links); audit names the approver", {}),
         (0, "end", "Listing refreshes; audited in filebrowser, fbhub and the agent", {"edge": "removed count + approver"}),
     ], ["crates/agent/src/approve.rs:194-465", "crates/agent/src/write.rs:481-595", "crates/agent/src/service.rs:816-906", "crates/hub/src/write.rs:345-382", "fork: agents/approve.go (checkIntent)", "fork: frontend/src/utils/agents.ts (challengeIsFor)"],
     ["Approver passkeys are registered on Settings → Agents; root pastes the [[approvers]] snippet into agent.toml.",
      "A forged or replayed approval is 403, and nothing is deleted (Playwright with Chromium's virtual authenticator).",
      "Not covered: a compromised filebrowser serves the JavaScript that shows the operation, so it could ask the passkey to sign another."])

flow("P5", "passkey-overwrite-rename", "Passkey-gated overwrite and rename",
     "Only on roots with overwrite = \"passkey\" (replacing an existing file, by upload or by rename onto it) or rename = \"passkey\" (every rename). Both default to \"allow\". The agent verifies the approval for exactly that operation.",
     ["Browser (Browse page + passkey)", "filebrowser (http + agents client)", "fbhub (forwarder)", "Agent"], [
         (0, "start", "Upload over an existing file (409, admin confirms) on an overwrite = passkey root, or Rename on a rename = passkey root", {}),
         (1, "dec", "Admin; op, paths valid (rename within one root)?", {"no": "401 / 403 / 400", "edge": "POST …/fs/approve {op: overwrite | rename}"}),
         (2, "dec", "Agent connected; reported policy gates this op on this root?", {"no": "502 / 400 (not gated)", "edge": "BeginApproval"}),
         (3, "dec", "Gated and allowed: a file to replace (overwrite), source present, not protected?", {"no": "No challenge issued", "edge": "reverse gRPC"}),
         (3, "act", "Single-use nonce; intent: agent, op, path | from, to, replace, object (+ replaces), nonce, expiry; challenge = SHA-256(intent)", {}),
         (1, "dec", "SHA-256(intent) = challenge and the intent names exactly this op (B1)?", {"no": "Refused before signing", "edge": "intent + challenge"}),
         (0, "act", "Browser repeats the check; navigator.credentials.get (cancel → nothing changed)", {"edge": "challenge"}),
         (1, "act", "Upload: X-Agent-Approval header (base64url JSON); rename: nonce + approval in the body", {"edge": "POST …/fs/upload · …/fs/rename"}),
         (2, "dec", "Rename on a rename = passkey root carries an approval?", {"no": "PERMISSION_DENIED before any agent round trip", "edge": "Put header · Rename"}),
         (3, "dec", "Assertion verifies for exactly this op (nonce, every argument, approver, origin, RP, UP + UV, signature)?", {"no": "PERMISSION_DENIED; file untouched"}),
         (3, "dec", "Source / replaced file still the approved object, now and at the final rename (B4)?", {"no": "PERMISSION_DENIED: changed since it was approved"}),
         (3, "dec", "No approval on a gated root: replace downgraded to RENAME_NOREPLACE; target exists?", {"no": "Created, never clobbers a file that appears meanwhile"}),
         (3, "act", "Replace / rename; audit line names the approver", {}),
         (0, "end", "Listing refreshes; audited in filebrowser, fbhub and the agent", {"edge": "FileInfo"}),
     ], ["crates/agent/src/write.rs:164-424", "crates/agent/src/service.rs:370-400", "crates/hub/src/write.rs:126-382", "fork: agents/approve.go", "fork: frontend/src/views/settings/AgentFiles.vue"],
     ["agents.Tree (transfers) never carries an approval, so a gated overwrite or rename fails there as denied.",
      "An overwrite approval binds the target file, not the new content.",
      "Real binaries from Go (TestRealFbhub, P-256 assertions signed in Go) and Playwright with the virtual authenticator."])

flow("P5", "hub-rotation", "fbhub key rotation (fbhub rotate-hub --rotation-key)",
     "fbhub replaces its own key without re-enrolling agents. Every new key needs an offline rotation key's signature that agents check against agent.toml; agents never trust a retired hub key again.",
     ["Admin (root, fbhub CLI)", "fbhub", "Registry (state.json)", "Agent"], [
         (0, "start", "fbhub rotate-hub begin --rotation-key PATH (peer uid in admin_uids)", {}),
         (1, "act", "Generate the next key; write hub.key.next (0600), or reuse the pending one; return the statement", {"edge": "BeginHubRotation"}),
         (2, "io", "hub_rotation_begin: next_pin, acked = []", {}),
         (0, "act", "CLI signs fbagent-hubkey/1 + pin with the offline rotation key", {"edge": "BeginHubRotation(authorization)"}),
         (1, "dec", "Signed by a key in hub.toml rotation_keys, for this next key?", {"no": "Refused; nothing announced"}),
         (2, "io", "hub_rotation_authorize: authorization stored", {}),
         (3, "dec", "TrustHubKey(next, authorization): signer listed in agent.toml rotation_keys?", {"no": "PERMISSION_DENIED; nothing recorded", "edge": "live sessions + on connect"}),
         (2, "io", "hub_rotation_ack(agent)", {}),
         (0, "dec", "Finish: authorized, and every active agent acked (or force)?", {"no": "409 naming what is missing", "edge": "FinishHubRotation"}),
         (1, "act", "Check hub.key.next is that key; rename over hub.key; fsync; swap the TLS identity", {}),
         (2, "io", "hub_rotation_finish: old pin retired; exclusive_due = every active agent", {}),
         (3, "act", "TrustHubKey(new, exclusive, authorization): every other key retired, never dropped", {"edge": "connected agents"}),
         (3, "act", "Reconnect against the new key (trusted pins only)", {"edge": "TLS 1.3"}),
         (0, "end", "Hub pin updated in Settings → Agents; set hub.pin in agent.toml for new enrollments", {}),
     ], ["crates/hub/src/hub.rs:104-121", "crates/hub/src/hub.rs:718-868", "crates/hub/src/registry.rs:665-787", "crates/core/src/hubkey.rs:20-57", "crates/agent/src/hubpins.rs:84-120", "crates/agent/src/service.rs:908-939"],
     ["An agent offline at the finish but acked trusts both keys; on reconnect it gets the exclusive announcement (exclusive_due).",
      "Restart: a pending rotation resumes; a finish that crashed after the rename is completed; one whose next key vanished is abandoned.",
      "A forced finish strands unacked agents: they still trust only the old key and must re-enroll."])

# ---------------------------------------------------------------- rendering
LANE_W, BOX_W, PAD_X = 200, 178, 10
HEAD_H, GAP, LINE_H = 40, 30, 15
CH = 6.3  # average px per char at 12px


def wrap(text, width_px, ch=CH):
    return textwrap.wrap(text, max(8, int(width_px / ch))) or [""]


def esc(s):
    return html.escape(s, quote=True)


def render_flow(f):
    lanes = f["lanes"]
    n = len(lanes)
    width = n * LANE_W + 2 * PAD_X
    cx = lambda lane: PAD_X + lane * LANE_W + LANE_W / 2
    rows = []
    y = HEAD_H + 18
    for lane, kind, text, opts in f["steps"]:
        inner = BOX_W - (44 if kind == "dec" else 20)
        lines = wrap(text, inner)
        h = max(38, len(lines) * LINE_H + 18)
        if kind == "dec":
            h += 8
        no_lines = wrap(opts["no"], BOX_W - 18, 6.0) if "no" in opts else []
        if no_lines:
            h = max(h, len(no_lines) * 14 + 16)
        rows.append(dict(lane=lane, kind=kind, lines=lines, opts=opts, y=y, h=h, no_lines=no_lines))
        y += h + GAP
    height = y - GAP + 20
    out = [f'<svg class="flow" viewBox="0 0 {width} {height}" role="img" aria-label="{esc(f["title"])} activity diagram" '
           f'style="width:{width}px;max-width:100%;min-width:{min(width, 600)}px;margin:0 auto">']
    mid_ = f["id"]
    out.append(f'<defs><marker id="ah-{mid_}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
               '<path d="M0 0L10 5L0 10z" class="ahd"/></marker>'
               f'<marker id="ahf-{mid_}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">'
               '<path d="M0 0L10 5L0 10z" class="ahf"/></marker></defs>')
    for i, name in enumerate(lanes):
        x = PAD_X + i * LANE_W
        out.append(f'<rect class="lane{i % 2}" x="{x}" y="0" width="{LANE_W}" height="{height}"/>')
        out.append(f'<text class="lanet" x="{x + LANE_W / 2}" y="25" text-anchor="middle">{esc(name)}</text>')
    out.append(f'<line class="laneh" x1="{PAD_X}" y1="{HEAD_H}" x2="{width - PAD_X}" y2="{HEAD_H}"/>')

    # arrows between consecutive steps
    for a, b in zip(rows, rows[1:]):
        x1, y1 = cx(a["lane"]), a["y"] + a["h"]
        x2, y2 = cx(b["lane"]), b["y"]
        mid = y1 + GAP / 2
        label = b["opts"].get("edge")
        if a["kind"] == "dec" and not label:
            label = "yes"
        if x1 == x2:
            out.append(f'<path class="edge" d="M{x1} {y1}V{y2}" marker-end="url(#ah-{mid_})"/>')
            if label:
                out.append(f'<text class="el" x="{x1 + 6}" y="{mid + 4}">{esc(label)}</text>')
        else:
            out.append(f'<path class="edge" d="M{x1} {y1}V{mid}H{x2}V{y2}" marker-end="url(#ah-{mid_})"/>')
            if label:
                lx = (x1 + x2) / 2
                out.append(f'<text class="el" x="{lx}" y="{mid - 4}" text-anchor="middle">{esc(label)}</text>')

    for r in rows:
        x0 = cx(r["lane"]) - BOX_W / 2
        yy, h, kind = r["y"], r["h"], r["kind"]
        if kind == "dec":
            k = 16
            pts = f"{x0 + k},{yy} {x0 + BOX_W - k},{yy} {x0 + BOX_W},{yy + h / 2} {x0 + BOX_W - k},{yy + h} {x0 + k},{yy + h} {x0},{yy + h / 2}"
            out.append(f'<polygon class="n dec" points="{pts}"/>')
        else:
            rx = h / 2 if kind in ("start", "end") else (4 if kind == "io" else 9)
            out.append(f'<rect class="n {kind}" x="{x0}" y="{yy}" width="{BOX_W}" height="{h}" rx="{rx}"/>')
            if kind == "io":
                out.append(f'<rect class="iob" x="{x0}" y="{yy}" width="5" height="{h}"/>')
        ty = yy + h / 2 - (len(r["lines"]) - 1) * LINE_H / 2 + 4
        out.append(f'<text class="nt" x="{cx(r["lane"])}" y="{ty}" text-anchor="middle">' +
                   "".join(f'<tspan x="{cx(r["lane"])}" dy="{0 if i == 0 else LINE_H}">{esc(l)}</tspan>'
                           for i, l in enumerate(r["lines"])) + "</text>")
        if r["no_lines"]:
            side = 1 if r["lane"] < n - 1 else -1
            fx = cx(r["lane"] + side) - BOX_W / 2
            fh = len(r["no_lines"]) * 14 + 12
            fy = yy + h / 2 - fh / 2
            sx = x0 + (BOX_W if side == 1 else 0)
            ex = fx if side == 1 else fx + BOX_W
            cont = r["opts"].get("nofail") is False
            cls = "cont" if cont else "fail"
            out.append(f'<path class="edge {cls}e" d="M{sx} {yy + h / 2}H{ex}" marker-end="url(#{"ah" if cont else "ahf"}-{mid_})"/>')
            out.append(f'<text class="el {cls}l" x="{(sx + ex) / 2}" y="{yy + h / 2 - 5}" text-anchor="middle">no</text>')
            out.append(f'<rect class="n {cls}" x="{fx}" y="{fy}" width="{BOX_W}" height="{fh}" rx="{fh / 2 if not cont else 6}"/>')
            tx = fx + BOX_W / 2
            out.append(f'<text class="ft" x="{tx}" y="{fy + 18}" text-anchor="middle">' +
                       "".join(f'<tspan x="{tx}" dy="{0 if i == 0 else 14}">{esc(l)}</tspan>'
                               for i, l in enumerate(r["no_lines"])) + "</text>")
    out.append("</svg>")
    return "\n".join(out)


STATE_SVG = """<svg class="flow" viewBox="0 0 760 210" role="img" aria-label="Agent record state machine" style="width:760px;max-width:100%;min-width:560px;margin:0 auto">
<defs><marker id="ahs" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L10 5L0 10z" class="ahd"/></marker></defs>
<rect class="n start" x="10" y="80" width="120" height="44" rx="22"/><text class="nt" x="70" y="99" text-anchor="middle"><tspan x="70">token issued</tspan><tspan x="70" dy="14">(no record yet)</tspan></text>
<rect class="n act" x="230" y="80" width="120" height="44" rx="9"/><text class="nt" x="290" y="106" text-anchor="middle">pending</text>
<rect class="n end" x="450" y="80" width="120" height="44" rx="9"/><text class="nt" x="510" y="106" text-anchor="middle">active</text>
<rect class="n fail" x="630" y="80" width="120" height="44" rx="9"/><text class="ft" x="690" y="106" text-anchor="middle">revoked (final)</text>
<path class="edge" d="M130 102H228" marker-end="url(#ahs)"/><text class="el" x="179" y="96" text-anchor="middle">redeem ok</text>
<path class="edge" d="M350 102H448" marker-end="url(#ahs)"/><text class="el" x="399" y="96" text-anchor="middle">Approve(id, pin)</text>
<path class="edge" d="M570 102H628" marker-end="url(#ahs)"/><text class="el" x="599" y="96" text-anchor="middle">Revoke</text>
<path class="edge" d="M290 124V170H690V126" marker-end="url(#ahs)"/><text class="el" x="490" y="164" text-anchor="middle">Revoke while pending</text>
<rect class="n fail" x="230" y="8" width="340" height="34" rx="17"/><text class="ft" x="400" y="29" text-anchor="middle">refused: token burned, no record created</text>
<path class="edge faile" d="M70 80V25H228" marker-end="url(#ahs)"/><text class="el faill" x="150" y="19" text-anchor="middle">any refusal</text>
</svg>"""

AGENT_RPCS = [
    ("Hello", "every new connection", "protocol version, agent ID (checked against the TLS key), version, os, arch, hostname, clock", "P0"),
    ("Heartbeat", "once per session", "server stream: one event per 1–60 s; silence for 3 intervals closes the session", "P0"),
    ("Enroll", "enrollment connection only", "returns token id + 32-byte secret, at most once", "P1"),
    ("EnrollResult", "enrollment connection only", "accepted, recorded agent ID, refusal reason", "P1"),
    ("Revoke", "session connection only", "agent deletes its key and exits 3", "P1"),
    ("Stat · Lstat · RealPath", "session connection, a free slot", "one FileInfo / resolved virtual path; jailed, deny-checked", "P2"),
    ("ReadDir", "session connection, a free slot", "server stream: batches of 512 (lstat), cap 100 000, unsafe names skipped", "P2"),
    ("Open", "session connection, a free slot", "server stream: info, ≤256 KiB chunks (paced), trailer with byte count + SHA-256", "P2"),
    ("Put", "session connection, rw root", "client stream: header, ≤256 KiB chunks, trailer {bytes, sha256}; temp + fsync + RENAME_NOREPLACE; P5: header carries the overwrite approval", "P3"),
    ("Rotate · RotateCommit", "session connection", "next key beside the current one (idempotent); commit renames it over the key and reconnects", "P4"),
    ("CreateExcl · MkdirAll · Rename · Chmod", "session connection, rw root", "through an opened parent directory; Chmod only with chmod = true (0-0777)", "P3"),
    ("BeginApproval · Delete", "session connection; delete / overwrite / rename = passkey root", "single-use nonce + challenge for one op; Delete, Put and Rename carry the assertion, verified on the agent first", "P5"),
    ("TrustHubKey", "session connection (pinned to a trusted hub key) + an offline rotation key's authorization listed in agent.toml", "records fbhub's next key, or makes it exclusive (retires all others); a retired key is refused", "P5"),
]
HUB_RPCS = [
    ("Status", "hub pin, version, live sessions", "—", "P0"),
    ("ListAgents", "live sessions with Hello facts and last heartbeat", "—", "P0"),
    ("Disconnect", "closes a session; an active agent reconnects", "—", "P0"),
    ("IssueToken", "one-time fbe1 string (shown once)", "INVALID_ARGUMENT, ALREADY_EXISTS, RESOURCE_EXHAUSTED, UNAVAILABLE", "P1"),
    ("CancelToken", "burns an outstanding token", "—", "P1"),
    ("ListEnrollments", "all agents (any state) + outstanding tokens, no secrets", "—", "P1"),
    ("Approve", "pending → active; needs the compared fingerprint", "INVALID_ARGUMENT, NOT_FOUND, FAILED_PRECONDITION", "P1"),
    ("Revoke", "→ revoked; live agent told, key deleted", "NOT_FOUND, FAILED_PRECONDITION", "P1"),
    ("Stat · Lstat · RealPath", "forwarded to one agent; answer re-validated", "INVALID_ARGUMENT, UNAVAILABLE, + agent's NOT_FOUND / PERMISSION_DENIED / FAILED_PRECONDITION / RESOURCE_EXHAUSTED, DATA_LOSS", "P2"),
    ("ReadDir", "forwarded stream; entries re-validated, capped", "as above", "P2"),
    ("Open", "forwarded stream; length + SHA-256 recomputed", "as above; DATA_LOSS on any mismatch", "P2"),
    ("Put", "stream relayed; cap and SHA-256 re-checked before the trailer is forwarded", "+ ALREADY_EXISTS, OUT_OF_RANGE, DATA_LOSS", "P3"),
    ("RotateKey", "rotates a connected agent's key; ID follows the key", "UNAVAILABLE (offline), FAILED_PRECONDITION (not active / abandoned)", "P4"),
    ("CreateExcl · MkdirAll · Rename · Chmod", "forwarded after the reported policy allows it (rw, chmod)", "+ ALREADY_EXISTS, PERMISSION_DENIED", "P3"),
    ("BeginApproval · Delete", "forwarded when the reported policy gates the op; challenge re-validated; approvals relayed untouched", "INVALID_ARGUMENT (not gated), PERMISSION_DENIED (approval refused or missing), + agent errors", "P5"),
    ("BeginHubRotation · FinishHubRotation", "next hub key announced; finish swaps keys and retires the old one", "FAILED_PRECONDITION (agents not acked, unless force; no rotation)", "P5"),
]
INVARIANTS = [
    ("The agent can never call the hub", "The agent is the HTTP/2 server on its own connection; its binary has no gRPC client code", "hub.rs agent_cannot_call_hub"),
    ("Both ends prove key possession", "Custom verifiers call verify_tls13_signature (Ed25519 only)", "rejects_cp_cert_without_its_key · rejects_agent_cert_without_its_key (mutation-checked)"),
    ("Unknown keys are refused in TLS by default", "admits() opens only while a token is outstanding, and only for unknown keys", "closed_window_and_forged_tokens (mutation-checked)"),
    ("Tokens are single use", "Burned and persisted before any check; constant-time hash compare", "tokens_are_single_use_and_burned_on_failure (mutation-checked), reused_token_is_refused"),
    ("Expired / wrong host / wrong source refused", "TTL ≤ 15 min; expected host; pre-TLS source filter keeps the token", "expired_token_is_refused · wrong_host_is_refused · wrong_source_is_refused_before_tls_and_keeps_the_token"),
    ("A human compares fingerprints", "Approve requires the pin printed on the target", "enroll_pending_approve_session_revoke · enrollment_over_the_control_api"),
    ("Revoke is immediate and final", "Registry first, then Revoke RPC and close; register re-checks; key deleted, exit 3", "binaries_enroll_approve_session_revoke (real processes)"),
    ("Self-reported data is never trusted", "Hello ID must equal the TLS key ID; spoofed Hello never spends a token", "hub_verifies_hello · hostile_enrollment_attempts"),
    ("Only filebrowser reaches the control API", "Kernel peer uid, closed dir, socket 0660, never deletes a non-socket", "refuses_uid_not_allowed · bind_refusals · TestRealFbhub (uid not allowed → 502 hint)"),
    ("Only a re-authenticated admin changes agents", "withAdmin + currentPassword before fbhub is called (issue, approve, revoke)", "TestAgentsAdminOnly · TestAgentsSensitiveActionsNeedPassword"),
    ("The UI can't skip the fingerprint comparison", "GET /api/agents withholds a pending agent's pin; approve needs the pasted one", "TestAgentsListWithholdsPendingFingerprint (mutation-checked) · Playwright walkthrough"),
    ("No path leaves an exported root", "Grammar on all three hops; a cap-std capability per root; non-opening resolver (no absolute targets, no .. above the root)", "files.rs escape suite: symlinks_out_of_the_root_fail_closed · symlink_swap_race_never_escapes · grammar_violations_never_touch_the_filesystem; path_fuzz (proptest)"),
    ("Deny rules can't be routed around", "Deny globs on the requested and the resolved path; denied entries hidden", "deny_globs_apply_to_requested_and_resolved_paths (mutation-checked) · TestRealFbhub · Playwright"),
    ("The agent never serves its own key", "Roots containing key/config refused at start; Open refuses them by device + inode", "special_files_and_the_agent_key_are_refused (mutation-checked) · dangerous_and_self_exporting_roots_are_refused"),
    ("A hostile agent can't feed the CP bad data", "fbhub re-validates names, kinds, RealPath root, counts, chunk sizes and the SHA-256 trailer; filebrowser re-checks", "hub_rejects_hostile_file_answers (mutation-checked) · TestClientRejectsHostileFileAnswers"),
    ("No cut or altered file is saved as complete", "Integrity failure after the headers aborts the HTTP connection", "TestAgentsFSDownloadAbortsOnMidStreamFailure"),
    ("Writes only where the policy allows; delete only with a passkey", "mode = rw roots only (checked by fbhub and the agent); delete only on delete = passkey roots, approved per delete; overwrite / rename approved per op where gated", "read_only_roots_top_and_roots_themselves_refuse_writes · TestRealFbhub (ro root refused, ErrNoDelete) · Playwright"),
    ("A write can't land outside its root", "Parent resolved and opened as a capability; one component per syscall", "symlinks_and_deny_globs_never_redirect_a_write · parent_swap_race_never_writes_outside"),
    ("No upload is half-written or silently overwrites", "Temp file, verified trailer, fsync, RENAME_NOREPLACE; temp removed on any failure", "put_never_overwrites_by_accident · bad_trailers_sizes_and_abandoned_uploads_leave_nothing (both mutation-checked) · writes_over_the_control_api (fbhub check mutation-checked)"),
    ("The kernel confines the agent even if its code is wrong", "Landlock from the jail's handles; hub port only; required mode fails closed", "sandbox.rs landlock_confines_the_agent_to_its_roots_key_config_and_hub (mutation-checked, Linux) · systemd smoke test"),
    ("The shipped units are hardened and actually run", "systemd-analyze ≤ 1.5; both daemons boot under the units with Landlock required", "scripts/linux-check.sh units · systemd"),
    ("A rotated-out key never comes back", "Retired pins are known and refused, even during enrollment", "rotation_switches_keys_and_retires_the_old_one (mutation-checked) · TestRealFbhub"),
    ("Only signed releases install", "SSH signature against an out-of-band allowed-signers file, checked before extraction; manifest on install", "scripts/ci/package-test.sh"),
    ("No secrets at rest on the hub", "state.json holds pins + token hashes; 0600; validated on load", "persists_and_reloads · open_refuses_unsafe_or_corrupt_files"),
    ("Only a person's passkey approves a delete, or a gated overwrite or rename", "The agent verifies the WebAuthn assertion against approvers in its own agent.toml; single-use nonce bound to the agent, the op and every argument", "approve.rs verification suite (mutation-checked) · approvals_bind_the_operation_and_its_arguments (mutation-checked) · passkey_approvals_over_the_control_api · TestRealFbhub · Playwright (forged 403)"),
    ("A gated root never clobbers without an approval", "Unapproved replace downgraded to RENAME_NOREPLACE, so a file that appears mid-upload is refused atomically", "gates.rs an_unapproved_upload_never_replaces_a_file_that_appears (mutation-checked) · overwrite_needs_an_approval_new_files_dont"),
    ("A retired hub key is never trusted again", "Exclusive announcement retires every other key, agent.toml pin included; trust() refuses retired pins", "rotation_then_exclusive_retires_the_old_keys · hub_rotate.rs (4 tests) · Playwright hub rotation"),
]

CSS = """
:root{--bg:#f6f7f9;--panel:#fff;--ink:#16202c;--mute:#5b6675;--line:#d9dee5;--accent:#0f766e;
--lane0:#f8fafc;--lane1:#eef2f6;--edge:#5b6675;--start:#dbeafe;--startb:#3b82f6;--act:#ffffff;--actb:#94a3b8;
--dec:#fef3c7;--decb:#d97706;--io:#ede9fe;--iob:#7c3aed;--end:#dcfce7;--endb:#16a34a;--fail:#fee2e2;--failb:#dc2626;
--cont:#f1f5f9;--code:#eef2f6}
@media (prefers-color-scheme:dark){:root:not([data-theme="light"]){--bg:#0d1117;--panel:#151b23;--ink:#e6edf3;--mute:#9aa6b2;--line:#2d3640;
--accent:#2dd4bf;--lane0:#11171e;--lane1:#161d25;--edge:#8b98a5;--start:#172554;--startb:#60a5fa;--act:#1b232c;--actb:#4b5867;
--dec:#3a2a08;--decb:#f59e0b;--io:#2a1f47;--iob:#a78bfa;--end:#0f2e1c;--endb:#22c55e;--fail:#3b1212;--failb:#f87171;--cont:#1b232c;--code:#1b232c}}
:root[data-theme="dark"]{--bg:#0d1117;--panel:#151b23;--ink:#e6edf3;--mute:#9aa6b2;--line:#2d3640;
--accent:#2dd4bf;--lane0:#11171e;--lane1:#161d25;--edge:#8b98a5;--start:#172554;--startb:#60a5fa;--act:#1b232c;--actb:#4b5867;
--dec:#3a2a08;--decb:#f59e0b;--io:#2a1f47;--iob:#a78bfa;--end:#0f2e1c;--endb:#22c55e;--fail:#3b1212;--failb:#f87171;--cont:#1b232c;--code:#1b232c}
*{box-sizing:border-box}html{scroll-behavior:smooth}
body{margin:0;background:var(--bg);color:var(--ink);font:15px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif}
.wrap{display:grid;grid-template-columns:250px minmax(0,1fr);gap:28px;max-width:1360px;margin:0 auto;padding:24px 16px 64px}
nav{position:sticky;top:16px;align-self:start;max-height:calc(100vh - 32px);overflow:auto;font-size:13px}
nav a{display:block;color:var(--mute);text-decoration:none;padding:3px 8px;border-radius:6px}nav a:hover{background:var(--panel);color:var(--ink)}
nav .g{margin:14px 0 4px;font-weight:600;color:var(--ink);font-size:12px;text-transform:uppercase;letter-spacing:.04em}
header h1{margin:0 0 6px;font-size:28px;line-height:1.2}header p{margin:0;color:var(--mute)}
section{background:var(--panel);border:1px solid var(--line);border-radius:12px;padding:20px 22px;margin:18px 0}
h2{margin:0 0 10px;font-size:20px}h3{margin:0 0 6px;font-size:17px}
.trig{color:var(--mute);margin:0 0 12px}.src{font-size:12.5px;color:var(--mute);margin-top:10px}
code,.mono{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12.5px;background:var(--code);padding:1px 5px;border-radius:4px}
.scroll{overflow-x:auto;border:1px solid var(--line);border-radius:10px;background:var(--lane0)}
svg.flow{display:block;width:100%;height:auto}
.lane0{fill:var(--lane0)}.lane1{fill:var(--lane1)}.laneh{stroke:var(--line)}
.lanet{font:600 12.5px -apple-system,Segoe UI,sans-serif;fill:var(--ink)}
.edge{fill:none;stroke:var(--edge);stroke-width:1.4}.ahd{fill:var(--edge)}.ahf{fill:var(--failb)}
.faile{stroke:var(--failb);stroke-dasharray:4 3}.conte{stroke-dasharray:4 3}
.el{font:11px -apple-system,Segoe UI,sans-serif;fill:var(--mute)}.faill{fill:var(--failb)}
.n{stroke-width:1.4}.n.start{fill:var(--start);stroke:var(--startb)}.n.act{fill:var(--act);stroke:var(--actb)}
.n.dec{fill:var(--dec);stroke:var(--decb)}.n.io{fill:var(--io);stroke:var(--iob)}.iob{fill:var(--iob)}
.n.end{fill:var(--end);stroke:var(--endb)}.n.fail{fill:var(--fail);stroke:var(--failb)}.n.cont{fill:var(--cont);stroke:var(--actb);stroke-dasharray:4 3}
.nt{font:12px -apple-system,Segoe UI,sans-serif;fill:var(--ink)}.ft{font:11px -apple-system,Segoe UI,sans-serif;fill:var(--ink)}
table{width:100%;border-collapse:collapse;font-size:13.5px}th,td{text-align:left;padding:7px 8px;border-bottom:1px solid var(--line);vertical-align:top}
th{font-size:12px;text-transform:uppercase;letter-spacing:.03em;color:var(--mute)}
.legend{display:flex;flex-wrap:wrap;gap:10px 18px;font-size:13px;color:var(--mute)}
.sw{display:inline-block;width:22px;height:13px;border-radius:4px;vertical-align:-2px;margin-right:6px;border:1.4px solid}
.frame{width:100%;height:820px;border:1px solid var(--line);border-radius:10px;background:var(--panel)}
ul{margin:6px 0 0 18px;padding:0}li{margin:2px 0}
.tbar{position:fixed;top:12px;right:16px;z-index:5}.tbar button{background:var(--panel);color:var(--ink);border:1px solid var(--line);border-radius:8px;padding:5px 10px;cursor:pointer;font-size:13px}
@media (max-width:900px){.wrap{grid-template-columns:1fr}nav{position:static;max-height:none}.frame{height:520px}}
"""


def page():
    groups = []
    for f in FLOWS:
        if f["group"] not in groups:
            groups.append(f["group"])
    nav = ['<a href="#overview">Overview</a>', '<a href="#deployment">Deployment diagram</a>',
           '<a href="#apis">API catalogue</a>', '<a href="#legend">How to read the flows</a>']
    for g in groups:
        nav.append(f'<div class="g">{esc(g)}</div>')
        nav += [f'<a href="#{f["id"]}">{esc(f["title"])}</a>' for f in FLOWS if f["group"] == g]
    nav += ['<div class="g">Reference</div>', '<a href="#states">Agent states</a>', '<a href="#invariants">Security invariants ↔ tests</a>']

    body = []
    body.append(f"""<header><h1>filebrowser-agent · API &amp; core activity flows</h1>
<p>fbhub (control-plane hub, Rust) · filebrowser-agent (Rust) · filebrowser (Go control plane) — phase P1, source revision <span class="mono">{REV}</span>, 2026-11-27</p></header>""")
    body.append("""<section id="overview"><h2>Overview</h2>
<p>filebrowser reaches files on remote servers without SSH. Each target runs <b>filebrowser-agent</b>, which dials
<b>fbhub</b> over WireGuard with mutually pinned TLS 1.3, then serves <span class="mono">fbagent.v1.Agent</span> as the HTTP/2
<i>server</i> on that connection, so only fbhub can open calls. filebrowser (Go) never links Rust code: it talks to fbhub through
the local, uid-checked control API <span class="mono">fbhub.v1.Hub</span> on a Unix socket.</p>
<table><tr><th>Unit</th><th>Runs as</th><th>Listens</th><th>Owns</th></tr>
<tr><td>filebrowser (Go)</td><td>its own user, member of <span class="mono">fbhub-ctl</span></td><td>HTTPS UI</td><td>users, <b>Settings → Agents</b>, admin API <span class="mono">/api/agents/*</span>, <span class="mono">currentPassword</span> re-auth, <b>Browse</b> (read-only listing + download via <span class="mono">/api/agents/{id}/fs</span>); reaches fbhub with the <span class="mono">agents</span> Go client (<span class="mono">FB_AGENTS_ENABLE</span>, <span class="mono">FB_AGENTS_SOCKET</span>)</td></tr>
<tr><td>fbhub</td><td><span class="mono">fbhub</span> (systemd hardened)</td><td>WireGuard <span class="mono">10.8.0.1:8443</span> + <span class="mono">/run/fbhub/control.sock</span></td><td><span class="mono">hub.key</span>, <span class="mono">state.json</span> in <span class="mono">/var/lib/fbhub</span> (0700)</td></tr>
<tr><td>filebrowser-agent</td><td><span class="mono">fbagent</span> (systemd hardened)</td><td>nothing (outbound only)</td><td><span class="mono">agent.key</span> (0600); reads root-owned <span class="mono">agent.toml</span>, which lists the exported <span class="mono">[[roots]]</span> (one cap-std capability each), limits and deny globs</td></tr>
</table></section>""")
    body.append("""<section id="deployment"><h2>Deployment diagram</h2>
<p class="trig">Code-backed (every component cites source at the pinned revision). Open it on its own for zoom, focus and source links:
<a href="filebrowser-agent-deployment.html">filebrowser-agent-deployment.html</a>.</p>
<iframe class="frame" src="filebrowser-agent-deployment.html" title="filebrowser-agent deployment diagram" loading="lazy"></iframe></section>""")

    rows_a = "".join(f"<tr><td class='mono'>{esc(a)}</td><td>{esc(b)}</td><td>{esc(c)}</td><td>{esc(d)}</td></tr>" for a, b, c, d in AGENT_RPCS)
    rows_h = "".join(f"<tr><td class='mono'>{esc(a)}</td><td>{esc(b)}</td><td>{esc(c)}</td><td>{esc(d)}</td></tr>" for a, b, c, d in HUB_RPCS)
    body.append(f"""<section id="apis"><h2>API catalogue</h2>
<h3>fbagent.v1.Agent — served by the agent, called only by fbhub</h3>
<table><tr><th>RPC</th><th>When</th><th>What</th><th>Phase</th></tr>{rows_a}</table>
<h3 style="margin-top:16px">fbhub.v1.Hub — local control API, called by filebrowser and the fbhub CLI</h3>
<table><tr><th>RPC</th><th>What</th><th>Error codes</th><th>Phase</th></tr>{rows_h}</table>
<p class="src">Contracts: <span class="mono">proto/agent/v1/agent.proto</span>, <span class="mono">proto/hub/v1/hub.proto</span>. Transport caps on both: 1 MiB messages, 16 KiB headers, 8 concurrent streams.</p></section>""")
    body.append("""<section id="legend"><h2>How to read the flows</h2>
<div class="legend"><span><i class="sw" style="background:var(--start);border-color:var(--startb)"></i>start / trigger</span>
<span><i class="sw" style="background:var(--act);border-color:var(--actb)"></i>action</span>
<span><i class="sw" style="background:var(--dec);border-color:var(--decb)"></i>check (yes continues down)</span>
<span><i class="sw" style="background:var(--io);border-color:var(--iob)"></i>persistent read / write</span>
<span><i class="sw" style="background:var(--end);border-color:var(--endb)"></i>successful end</span>
<span><i class="sw" style="background:var(--fail);border-color:var(--failb)"></i>refusal (the "no" outcome)</span></div>
<p class="trig" style="margin-top:8px">Columns are swim lanes (who does the step). Labels on arrows name the call or event that crosses lanes.
Every control API flow starts with the same socket gate (peer uid check). Source references point into <span class="mono">hyper/filebrowser-agent</span>; those marked <span class="mono">fork:</span> are in this filebrowser repository.</p></section>""")
    for g in groups:
        for f in [x for x in FLOWS if x["group"] == g]:
            notes = "".join(f"<li>{esc(n)}</li>" for n in f["notes"])
            body.append(f"""<section id="{f['id']}"><h2>{esc(f['title'])}</h2><p class="trig">{esc(f['trigger'])}</p>
<div class="scroll">{render_flow(f)}</div>{f'<ul>{notes}</ul>' if notes else ''}
<p class="src">Source: {' · '.join(f'<span class="mono">{esc(s)}</span>' for s in f['sources'])}</p></section>""")
    body.append(f"""<section id="states"><h2>Agent record states</h2><p class="trig">Stored in <span class="mono">state.json</span>. Only <b>active</b> keys get sessions; <b>revoked</b> is final and the key can never enroll again.</p>
<div class="scroll">{STATE_SVG}</div></section>""")
    inv = "".join(f"<tr><td>{esc(a)}</td><td>{esc(b)}</td><td class='mono'>{esc(c)}</td></tr>" for a, b, c in INVARIANTS)
    body.append(f"""<section id="invariants"><h2>Security invariants ↔ tests</h2>
<table><tr><th>Invariant</th><th>How it is enforced</th><th>Test(s)</th></tr>{inv}</table>
<p class="src">Agent repo: 79 tests (core + agent + hub) incl. 2 binary-to-binary e2e tests; 94.3% line coverage; SonarQube gate OK at {REV}. filebrowser side: Go client + handler tests, <span class="mono">TestRealFbhub</span> against the real binaries, vitest helpers, a Playwright walkthrough of the whole lifecycle, and a local Sonar gate on the change.</p></section>""")

    return f"""<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>filebrowser-agent Flows</title><style>{CSS}</style></head><body>
<div class="tbar"><button id="tt" type="button" aria-label="Toggle theme">◐ theme</button></div>
<div class="wrap"><nav>{''.join(nav)}</nav><main>{''.join(body)}</main></div>
<script>(function(){{var r=document.documentElement,b=document.getElementById('tt');try{{var t=localStorage.getItem('fbflows-theme');if(t)r.setAttribute('data-theme',t)}}catch(e){{}}
b.onclick=function(){{var d=r.getAttribute('data-theme')||(matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light');var n=d==='dark'?'light':'dark';r.setAttribute('data-theme',n);try{{localStorage.setItem('fbflows-theme',n)}}catch(e){{}}}}}})();</script>
</body></html>"""


OUT.write_text(page(), encoding="utf-8")
print(f"wrote {OUT} ({OUT.stat().st_size // 1024} KiB, {len(FLOWS)} flows)")
