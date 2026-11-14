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
