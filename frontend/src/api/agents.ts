import { useAuthStore } from "@/stores/auth";
import { approvalHeader } from "@/utils/agents";
import { createURL, fetchJSON, StatusError } from "./utils";

const base = "/api/agents";

const json = (method: ApiMethod, body?: unknown): ApiOpts => ({
  method,
  headers: { "Content-Type": "application/json" },
  body: body === undefined ? undefined : JSON.stringify(body),
});

export const status = () => fetchJSON<AgentsStatus>(`${base}/status`);
export const list = () => fetchJSON<AgentsList>(base);

export const issueToken = (
  name: string,
  expectedHost: string,
  ttlSecs: number,
  currentPassword: string
) =>
  fetchJSON<AgentIssued>(
    `${base}/tokens`,
    json("POST", { name, expectedHost, ttlSecs, currentPassword })
  );

export const cancelToken = (tokenId: string) =>
  fetchJSON<{ wasOutstanding: boolean }>(
    `${base}/tokens/${encodeURIComponent(tokenId)}`,
    json("DELETE")
  );

export const approve = (
  agentId: string,
  pin: string,
  currentPassword: string
) =>
  fetchJSON<AgentRecord>(
    `${base}/${encodeURIComponent(agentId)}/approve`,
    json("POST", { pin, currentPassword })
  );

export const revoke = (agentId: string, currentPassword: string) =>
  fetchJSON<{ agent: AgentRecord; wasConnected: boolean }>(
    `${base}/${encodeURIComponent(agentId)}/revoke`,
    json("POST", { currentPassword })
  );

/** P4: the agent replaces its key (needs the admin's password). */
export const rotateKey = (agentId: string, currentPassword: string) =>
  fetchJSON<AgentRotated>(
    `${base}/${encodeURIComponent(agentId)}/rotate`,
    json("POST", { currentPassword })
  );

/** P5: fbhub starts rotating its own key (needs the admin's password). */
export const hubRotateBegin = (currentPassword: string) =>
  fetchJSON<AgentHubRotation>(
    `${base}/hub/rotate`,
    json("POST", { currentPassword })
  );

/** P5: fbhub switches to its next key; force leaves unacked agents behind. */
export const hubRotateFinish = (currentPassword: string, force: boolean) =>
  fetchJSON<AgentHubRotation>(
    `${base}/hub/rotate/finish`,
    json("POST", { currentPassword, force })
  );

export const disconnect = (agentId: string) =>
  fetchJSON<{ wasConnected: boolean }>(
    `${base}/${encodeURIComponent(agentId)}/disconnect`,
    json("POST")
  );

// ── P2: read-only browsing ───────────────────────────────────────────────

const fsBase = (agentId: string) => `${base}/${encodeURIComponent(agentId)}/fs`;

export const listDir = (agentId: string, path: string) =>
  fetchJSON<AgentListing>(
    `${fsBase(agentId)}?path=${encodeURIComponent(path)}`
  );

export const stat = (agentId: string, path: string) =>
  fetchJSON<AgentEntry>(
    `${fsBase(agentId)}/stat?path=${encodeURIComponent(path)}`
  );

/**
 * The download URL. A plain GET authenticates with filebrowser's auth
 * cookie, so the browser streams the file to disk instead of to memory.
 */
export const downloadURL = (agentId: string, path: string) =>
  createURL(`api/agents/${agentId}/fs/download`, { path });

// ── P3: writes (only on the agent's "rw" roots; there is no delete) ──────

const post = (url: string, body: unknown) =>
  fetchJSON<AgentEntry>(url, json("POST", body));

export const mkdir = (agentId: string, path: string) =>
  post(`${fsBase(agentId)}/mkdir`, { path });

export const createFile = (agentId: string, path: string) =>
  post(`${fsBase(agentId)}/create`, { path });

/** P5: `approved` for roots that gate renames (or replacing a file). */
export const rename = (
  agentId: string,
  from: string,
  to: string,
  replace = false,
  approved?: AgentApproved
) => post(`${fsBase(agentId)}/rename`, { from, to, replace, ...approved });

export const chmod = (agentId: string, path: string, mode: number) =>
  post(`${fsBase(agentId)}/chmod`, { path, mode });

/** The HTTP status of a failed call (0 when unknown). */
export const statusOf = (e: unknown): number =>
  e instanceof StatusError ? (e.status ?? 0) : 0;

/**
 * Streams a file to the agent with upload progress. The agent writes it
 * atomically and, unless `replace`, refuses an existing file (409). P5:
 * `approved` approves replacing it on a root with overwrite = "passkey".
 */
export function upload(
  agentId: string,
  path: string,
  file: File,
  replace: boolean,
  onProgress?: (pct: number) => void,
  approved?: AgentApproved
): Promise<AgentEntry> {
  const url = createURL(`api/agents/${agentId}/fs/upload`, {
    path,
    replace: String(replace),
    mtime: String(file.lastModified || 0),
  });
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", url);
    xhr.setRequestHeader("X-Auth", useAuthStore().jwt);
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    if (approved)
      xhr.setRequestHeader("X-Agent-Approval", approvalHeader(approved));
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && onProgress) {
        onProgress(Math.round((e.loaded / e.total) * 100));
      }
    };
    xhr.onload = () => {
      if (xhr.status === 200) {
        resolve(JSON.parse(xhr.responseText) as AgentEntry);
      } else {
        reject(
          new StatusError(xhr.responseText || `${xhr.status}`, xhr.status)
        );
      }
    };
    xhr.onerror = () => reject(new StatusError("000 No connection", 0));
    xhr.send(file);
  });
}

// ── P5: passkey approvals (the agent verifies them) ─────────────────────

/** The agent's one-time challenge for one delete, overwrite or rename. */
export const approveBegin = (agentId: string, op: AgentApprovalOp) =>
  fetchJSON<AgentChallenge>(`${fsBase(agentId)}/approve`, json("POST", op));

export const deleteApproved = (
  agentId: string,
  path: string,
  recursive: boolean,
  approved: AgentApproved
) =>
  fetchJSON<{ approvedBy: string }>(
    `${fsBase(agentId)}/delete`,
    json("POST", { path, recursive, ...approved })
  );
