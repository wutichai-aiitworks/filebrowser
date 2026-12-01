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
  const quoted = enrollment.replaceAll("'", "'\\''");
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
