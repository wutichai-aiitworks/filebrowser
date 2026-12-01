import { ref } from "vue";
import { remotes as api } from "@/api";

/**
 * Cached /api/remotes/status for admins. The feature is env-gated on the
 * server, so the UI only shows remote actions when it reports enabled.
 */
const status = ref<RemoteStatus | null>(null);
let inflight: Promise<RemoteStatus | null> | null = null;

export function useRemotesStatus() {
  const load = (force = false) => {
    if (status.value && !force) return Promise.resolve(status.value);
    if (!inflight) {
      inflight = api
        .status()
        .then((s) => (status.value = s))
        .catch(() => (status.value = null))
        .finally(() => (inflight = null));
    }
    return inflight;
  };
  return { status, load };
}

export function formatBytes(n: number): string {
  if (!n) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(
    Math.floor(Math.log(n) / Math.log(1024)),
    units.length - 1
  );
  return `${(n / Math.pow(1024, i)).toFixed(i ? 1 : 0)} ${units[i]}`;
}

/** Material icon for a target's backend. */
export function targetIcon(tg?: Pick<RemoteTarget, "kind"> | null): string {
  return tg?.kind === "gdrive" ? "add_to_drive" : "dns";
}

/** One-line address: user@host:port for SFTP, the service account for Drive. */
export function targetAddress(
  tg?: Pick<
    RemoteTarget,
    "kind" | "username" | "host" | "port" | "clientEmail" | "subject"
  > | null,
  withPort = true
): string {
  if (!tg) return "";
  if (tg.kind === "gdrive") {
    return `Google Drive · ${tg.subject || tg.clientEmail || ""}`;
  }
  return `${tg.username}@${tg.host}${withPort ? `:${tg.port}` : ""}`;
}

/**
 * Extracts a Drive folder / shared-drive ID from a pasted URL such as
 * https://drive.google.com/drive/folders/<id> or …/u/0/folders/<id>?usp=…
 * Anything else is returned trimmed, for the server to validate.
 */
export function driveIdFromInput(input: string): string {
  const s = input.trim();
  const m =
    s.match(/\/folders\/([A-Za-z0-9_-]{10,128})/) ??
    s.match(/[?&]id=([A-Za-z0-9_-]{10,128})/);
  return m ? m[1] : s;
}
