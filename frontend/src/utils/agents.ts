/** Pure helpers for the Agents settings page (unit-tested). */

/** A heartbeat older than this marks a connected agent as stale. */
export const STALE_AFTER_MS = 60_000;

export type AgentHealth = "ok" | "warn" | "danger" | "idle";

/**
 * Liveness of an agent for the status dot: active + connected with a
 * recent heartbeat is ok; connected but silent is warn; active but offline
 * is danger; pending/revoked are idle.
 */
export function agentHealth(a: AgentRecord, now: number): AgentHealth {
  if (a.state !== "active") return "idle";
  if (!a.connected || !a.session) return "danger";
  const last = a.session.lastHeartbeatUnixMs || a.session.connectedUnixMs;
  return now - last > STALE_AFTER_MS ? "warn" : "ok";
}

const PIN_RE = /^sha256:[A-Za-z0-9+/]{43}$/;

/**
 * Normalises what an admin pasted from the target's terminal: surrounding
 * whitespace, and a leading "fingerprint:" label copied with the line.
 * Returns "" when the result is not a pin.
 */
export function normalizePin(input: string): string {
  let s = input.trim();
  s = s.replace(/^fingerprint:\s*/i, "");
  return PIN_RE.test(s) ? s : "";
}

/** "12s", "5m", "3h", "2d" — compact age for dense cards. */
export function compactDuration(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h`;
  return `${Math.floor(h / 24)}d`;
}

/** mm:ss until `expires`, or "" once expired. */
export function countdown(expiresUnixMs: number, now: number): string {
  const left = Math.ceil((expiresUnixMs - now) / 1000);
  if (left <= 0) return "";
  const m = Math.floor(left / 60);
  const s = left % 60;
  return `${m}:${s.toString().padStart(2, "0")}`;
}

/** The command an admin runs on the target, as root. */
export function enrollCommand(enrollment: string): string {
  // The string is base32/base64url/base64 plus `.:@[]` and never a quote,
  // but escape anyway so the shell always sees exactly one argument.
  const quoted = enrollment.replaceAll("'", String.raw`'\''`);
  return "sudo filebrowser-agent enroll '" + quoted + "'";
}

/** Agents grouped for the page, each group sorted by name. */
export function groupAgents(list: AgentRecord[]) {
  const by = (s: AgentState) =>
    list
      .filter((a) => a.state === s)
      .sort((a, b) => a.name.localeCompare(b.name));
  return {
    pending: by("pending"),
    active: by("active"),
    revoked: by("revoked"),
  };
}

/** Name rule shared with fbhub (1–64 of [A-Za-z0-9._-]). */
export const validAgentName = (s: string) => /^[A-Za-z0-9._-]{1,64}$/.test(s);

/** Optional expected host rule shared with fbhub. */
export const validExpectedHost = (s: string) =>
  /^[A-Za-z0-9.-]{0,253}$/.test(s);

// ── P2: browsing an agent's exported roots ──────────────────────────────

/** One breadcrumb: its label and the agent path it opens. */
export interface Crumb {
  label: string;
  path: string;
}

/**
 * Breadcrumbs for an agent path: "/" (the roots) first, then one per
 * component. Paths come from the server and are already clean.
 */
export function crumbs(path: string): Crumb[] {
  const out: Crumb[] = [{ label: "/", path: "/" }];
  let acc = "";
  for (const part of path.split("/").filter(Boolean)) {
    acc += "/" + part;
    out.push({ label: part, path: acc });
  }
  return out;
}

/** The parent of an agent path ("/" stays "/"). */
export function parentPath(path: string): string {
  const i = path.lastIndexOf("/");
  return i <= 0 ? "/" : path.slice(0, i);
}

/**
 * Mirrors the server's path grammar closely enough to refuse a pasted or
 * edited path before a request: "/" or "/<root>/…" with no empty, "." or
 * ".." component and no control characters.
 */
export function validAgentPath(p: string): boolean {
  if (p === "/") return true;
  if (!p.startsWith("/") || p.length > 4096) return false;
  if (/[\u0000-\u001f\u007f-\u009f]/.test(p)) return false;
  const parts = p.slice(1).split("/");
  if (parts.some((c) => c === "" || c === "." || c === "..")) return false;
  return /^[A-Za-z0-9._-]{1,64}$/.test(parts[0]);
}

/** "rwxr-xr-x" for permission bits, prefixed by the kind ("d", "l", "-", "?"). */
export function permString(mode: number, kind: AgentFileKind): string {
  const k = { dir: "d", symlink: "l", file: "-", other: "?" }[kind] ?? "?";
  let s = "";
  for (let shift = 6; shift >= 0; shift -= 3) {
    const b = (mode >> shift) & 7;
    s += (b & 4 ? "r" : "-") + (b & 2 ? "w" : "-") + (b & 1 ? "x" : "-");
  }
  return k + s;
}

/** Bytes per second as "50 MiB/s"; 0 means no cap. */
export function bandwidth(bps: number): string {
  if (!bps) return "∞";
  const units = ["B", "KiB", "MiB", "GiB"];
  let v = bps;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  return `${Number.isInteger(v) ? v : v.toFixed(1)} ${units[u]}/s`;
}

// ── P3: writes ─────────────────────────────────────────────────────────

/** The root name of an agent path ("" for "/"). */
export function rootName(path: string): string {
  return path.split("/")[1] ?? "";
}

/**
 * A single file or folder name the agent will accept: not empty, "." or
 * "..", no "/" or control characters, at most 255 bytes of UTF-8.
 */
export function validEntryName(n: string): boolean {
  if (!n || n === "." || n === ".." || n.includes("/")) return false;
  if (/[\u0000-\u001f\u007f-\u009f]/.test(n)) return false;
  return new TextEncoder().encode(n).length <= 255;
}

/** Three octal digits, 000-777 (no setuid, setgid or sticky bits). */
export function validMode(m: string): boolean {
  return /^[0-7]{3}$/.test(m);
}

// ── P4: isolation ──────────────────────────────────────────────────────

/** What the isolation badge shows; null when the agent reported nothing. */
export interface Isolation {
  ok: boolean;
  detail: string;
}

/**
 * An agent is fully isolated when Landlock confines it; anything else
 * ("none: …", missing) is reduced isolation: the path jail only.
 */
export function isolation(p?: AgentPolicy): Isolation | null {
  if (!p) return null;
  const detail = p.isolation || "not reported";
  return { ok: detail.startsWith("landlock"), detail };
}

// ── P5: passkeys ───────────────────────────────────────────────────────

/** `s` without trailing "=" padding (no regex: linear on any input). */
function unpad(s: string): string {
  let end = s.length;
  while (end > 0 && s[end - 1] === "=") end--;
  return s.slice(0, end);
}

/** Standard (padded) base64, as agent.toml's public_key wants. */
export function b64std(bytes: ArrayBuffer | Uint8Array): string {
  const u = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let s = "";
  for (const b of u) s += String.fromCodePoint(b);
  return btoa(s);
}

/** Unpadded base64url of bytes. */
export function b64url(bytes: ArrayBuffer | Uint8Array): string {
  return unpad(b64std(bytes).replaceAll("+", "-").replaceAll("/", "_"));
}

/** Bytes of (padded or unpadded) base64url. */
/** P5: the X-Agent-Approval header of an upload: base64url of the JSON. */
export const approvalHeader = (a: AgentApproved): string =>
  b64url(new TextEncoder().encode(JSON.stringify(a)));

export function fromB64url(s: string): Uint8Array<ArrayBuffer> {
  const std = unpad(s).replaceAll("-", "+").replaceAll("_", "/");
  const bin = atob(std + "=".repeat((4 - (std.length % 4)) % 4));
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.codePointAt(i) ?? 0;
  return out;
}

/** A TOML-safe basic string (names come from filebrowser usernames). */
function tomlStr(s: string): string {
  return JSON.stringify(s.replace(/[\u0000-\u001f\u007f]/g, ""));
}

/**
 * The `[[approvers]]` entry root pastes into agent.toml for a passkey
 * registered on this page.
 */
export function approverSnippet(a: {
  name: string;
  credentialId: string;
  publicKey: string;
  rpId: string;
  origin: string;
}): string {
  return [
    "[[approvers]]",
    `name = ${tomlStr(a.name)}`,
    `credential_id = ${tomlStr(a.credentialId)}`,
    `public_key = ${tomlStr(a.publicKey)}`,
    `rp_id = ${tomlStr(a.rpId)}`,
    `origins = [${tomlStr(a.origin)}]`,
  ].join("\n");
}

/** The credentials of a challenge this page's passkeys can answer. */
export function credentialsFor(
  allow: AgentAllowedCredential[],
  host: string
): AgentAllowedCredential[] {
  return allow.filter((a) => a.rpId === host || host.endsWith("." + a.rpId));
}

const INTENT_KEYS = new Set([
  "op",
  "agent",
  "path",
  "recursive",
  "from",
  "to",
  "replace",
  "object",
  "replaces",
  "entries",
  "tree",
  "nonce",
  "expires",
]);

/** The intent lines `op` must carry (besides the agent's object binding). */
function intentWant(
  op: AgentApprovalOp,
  agentId: string,
  ch: AgentChallenge
): Record<string, string> {
  const want: Record<string, string> = {
    op: op.op,
    agent: agentId,
    nonce: ch.nonce,
    expires: String(ch.expiresUnixMs),
  };
  if (op.op === "delete") {
    want.path = op.path;
    want.recursive = String(op.recursive);
  } else if (op.op === "overwrite") {
    want.path = op.path;
  } else {
    want.from = op.from;
    want.to = op.to;
    want.replace = String(op.replace);
  }
  return want;
}

/** Parses intent lines; null on a duplicate, unknown or malformed line. */
function intentLines(intent: string): Map<string, string> | null {
  const lines = intent.slice(0, -1).split("\n");
  if (lines[0] !== "fbagent-approve/2" || !intent.endsWith("\n")) return null;
  const got = new Map<string, string>();
  for (const l of lines.slice(1)) {
    const i = l.indexOf("=");
    const k = l.slice(0, i);
    if (i < 0 || got.has(k) || !INTENT_KEYS.has(k)) return null;
    got.set(k, l.slice(i + 1));
  }
  return got;
}

/**
 * B1: whether `ch` is a challenge for exactly `op` on `agentId`: its
 * challenge is SHA-256 of its intent, and the intent names that agent,
 * operation and arguments (with this nonce and expiry). Checked before
 * anyone signs, so a relay can't swap in another operation's challenge.
 */
export async function challengeIsFor(
  ch: AgentChallenge,
  op: AgentApprovalOp,
  agentId: string
): Promise<boolean> {
  const intent = ch.intent ?? "";
  if (intent.length > 8192) return false;
  const sum = new Uint8Array(
    await crypto.subtle.digest("SHA-256", new TextEncoder().encode(intent))
  );
  if (b64url(sum) !== ch.challenge) return false;
  const got = intentLines(intent);
  if (!got) return false;
  const want = intentWant(op, agentId, ch);
  for (const k of ["path", "recursive", "from", "to", "replace"]) {
    if (!(k in want) && got.has(k)) return false;
  }
  return Object.entries(want).every(([k, v]) => got.get(k) === v);
}
