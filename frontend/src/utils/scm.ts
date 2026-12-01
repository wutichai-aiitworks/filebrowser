import { ref } from "vue";
import { scm as api } from "@/api";
import { errorMessage } from "@/api/remotes";

// Shared, cached source-control feature status (admin only).
const status = ref<ScmStatusInfo | null>(null);
let pending: Promise<ScmStatusInfo | null> | null = null;

export function useScmStatus() {
  const load = async (force = false) => {
    if (status.value && !force) return status.value;
    if (!pending || force) {
      pending = api
        .status()
        .then((s) => (status.value = s))
        .catch(() => (status.value = null))
        .finally(() => (pending = null));
    }
    return pending;
  };
  return { status, load };
}

export { errorMessage };

/** Splits "a/b/c.txt" into name "c.txt" and dir "a/b". */
export function splitPath(p: string) {
  const i = p.lastIndexOf("/");
  return i < 0
    ? { name: p, dir: "" }
    : { name: p.slice(i + 1), dir: p.slice(0, i) };
}

export const shortSha = (s: string) => s.slice(0, 7);

export function relTime(unix: number, locale?: string) {
  if (!unix) return "";
  const diff = unix - Date.now() / 1000;
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  const abs = Math.abs(diff);
  if (abs < 60) return rtf.format(Math.round(diff), "second");
  if (abs < 3600) return rtf.format(Math.round(diff / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), "hour");
  if (abs < 86400 * 30) return rtf.format(Math.round(diff / 86400), "day");
  if (abs < 86400 * 365)
    return rtf.format(Math.round(diff / (86400 * 30)), "month");
  return rtf.format(Math.round(diff / (86400 * 365)), "year");
}

export const fullDate = (unix: number) =>
  unix
    ? new Date(unix * 1000).toLocaleString(undefined, {
        dateStyle: "medium",
        timeStyle: "short",
      })
    : "";
