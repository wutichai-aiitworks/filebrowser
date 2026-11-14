import { fetchJSON, fetchURL, StatusError } from "./utils";

const base = "/api/remotes";

const json = (method: ApiMethod, body?: unknown): ApiOpts => ({
  method,
  headers: { "Content-Type": "application/json" },
  body: body === undefined ? undefined : JSON.stringify(body),
});

/** Extracts the server's {"error": "..."} message from a failed request. */
export function errorMessage(e: unknown): string {
  if (e instanceof StatusError) {
    try {
      const parsed = JSON.parse(e.message);
      if (parsed && typeof parsed.error === "string") return parsed.error;
    } catch {
      /* not JSON */
    }
    return e.message.replace(/^\d{3}\s+/, "");
  }
  return e instanceof Error ? e.message : String(e);
}

export const status = () => fetchJSON<RemoteStatus>(`${base}/status`);
export const list = () => fetchJSON<RemoteTarget[]>(base);

export const create = (input: RemoteTargetInput) =>
  fetchJSON<RemoteTarget>(base, json("POST", input));

export const update = (id: number, input: RemoteTargetInput) =>
  fetchJSON<RemoteTarget>(`${base}/${id}`, json("PUT", input));

export async function remove(id: number, currentPassword: string) {
  await fetchURL(`${base}/${id}`, json("DELETE", { currentPassword }));
}

export const scan = (id: number) =>
  fetchJSON<RemoteScan>(`${base}/${id}/scan`, json("POST"));

export const pin = (id: number, fingerprint: string, currentPassword: string) =>
  fetchJSON<RemoteTarget>(
    `${base}/${id}/pin`,
    json("POST", { fingerprint, currentPassword })
  );

export const test = (id: number) =>
  fetchJSON<RemoteTestResult>(`${base}/${id}/test`, json("POST"));

export const browse = (id: number, path: string) =>
  fetchJSON<RemoteListing>(
    `${base}/${id}/browse?path=${encodeURIComponent(path)}`
  );

export const push = (
  id: number,
  sources: string[],
  destination: string,
  conflict: RemoteConflict
) =>
  fetchJSON<RemoteJob>(
    `${base}/${id}/push`,
    json("POST", { sources, destination, conflict })
  );

export const pull = (
  id: number,
  sources: string[],
  destination: string,
  conflict: RemoteConflict
) =>
  fetchJSON<RemoteJob>(
    `${base}/${id}/pull`,
    json("POST", { sources, destination, conflict })
  );

export const jobs = () => fetchJSON<RemoteJob[]>(`${base}/jobs`);

export async function cancelJob(id: string) {
  await fetchURL(`${base}/jobs/${id}`, { method: "DELETE" });
}

// ───── SSH key profiles ─────

export const keys = () => fetchJSON<RemoteKeyProfile[]>(`${base}/keys`);

export const createKey = (input: RemoteKeyInput) =>
  fetchJSON<RemoteKeyProfile>(`${base}/keys`, json("POST", input));

export const updateKey = (id: number, input: RemoteKeyInput) =>
  fetchJSON<RemoteKeyProfile>(`${base}/keys/${id}`, json("PUT", input));

export async function removeKey(id: number, currentPassword: string) {
  await fetchURL(`${base}/keys/${id}`, json("DELETE", { currentPassword }));
}

// ───── health ─────

export const health = () => fetchJSON<RemoteHealthResponse>(`${base}/health`);

export const checkAll = () =>
  fetchJSON<RemoteHealthResponse>(`${base}/health`, json("POST"));

export const diagnose = (id: number) =>
  fetchJSON<RemoteDiagnosis>(`${base}/${id}/diagnose`, json("POST"));
