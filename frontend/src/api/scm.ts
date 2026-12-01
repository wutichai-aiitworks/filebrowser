import { fetchJSON, fetchURL } from "./utils";

// Source control API (admin only). See docs/features/source-control.md.

const base = "/api/scm";
const repo = (id: number) => `${base}/repos/${id}`;
const q = encodeURIComponent;

const json = (method: ApiMethod, body?: unknown): ApiOpts => ({
  method,
  headers: { "Content-Type": "application/json" },
  body: body === undefined ? undefined : JSON.stringify(body),
});

async function send(url: string, method: ApiMethod, body?: unknown) {
  await fetchURL(url, json(method, body));
}

export const status = () => fetchJSON<ScmStatusInfo>(`${base}/status`);

// ── repositories ─────────────────────────────────────────────
export const repos = () => fetchJSON<ScmRepo[]>(`${base}/repos`);
export const createRepo = (input: ScmRepoInput) =>
  fetchJSON<{ repo: ScmRepo; job?: ScmJob }>(
    `${base}/repos`,
    json("POST", input)
  );
export const updateRepo = (id: number, input: ScmRepoInput) =>
  fetchJSON<ScmRepo>(repo(id), json("PUT", input));
export const removeRepo = (id: number) => send(repo(id), "DELETE");
export const lookup = (path: string) =>
  fetchJSON<ScmLookup>(`${base}/lookup?path=${q(path)}`);

// ── working tree ─────────────────────────────────────────────
export const workingStatus = (id: number) =>
  fetchJSON<{ repo: ScmRepo; status: ScmWorkingStatus }>(`${repo(id)}/status`);

export const diff = (
  id: number,
  path: string,
  opts: { staged?: boolean; untracked?: boolean; orig?: string } = {}
) =>
  fetchJSON<ScmDiff>(
    `${repo(id)}/diff?path=${q(path)}` +
      (opts.staged ? "&staged=1" : "") +
      (opts.untracked ? "&untracked=1" : "") +
      (opts.orig ? `&orig=${q(opts.orig)}` : "")
  );

export const stage = (id: number, paths: string[], all = false) =>
  send(`${repo(id)}/stage`, "POST", { paths, all });
export const unstage = (id: number, paths: string[], all = false) =>
  send(`${repo(id)}/unstage`, "POST", { paths, all });
export const discard = (id: number, paths: string[]) =>
  fetchJSON<{ discarded: number }>(
    `${repo(id)}/discard`,
    json("POST", { paths, confirm: true })
  );
export const commit = (
  id: number,
  message: string,
  opts: { amend?: boolean; stageAll?: boolean } = {}
) =>
  fetchJSON<{ sha: string }>(
    `${repo(id)}/commit`,
    json("POST", { message, ...opts })
  );

// ── history ──────────────────────────────────────────────────
export const log = (
  id: number,
  opts: { skip?: number; limit?: number; all?: boolean; path?: string } = {}
) =>
  fetchJSON<{ commits: ScmCommit[]; more: boolean }>(
    `${repo(id)}/log?skip=${opts.skip ?? 0}&limit=${opts.limit ?? 100}` +
      (opts.all ? "&all=1" : "") +
      (opts.path ? `&path=${q(opts.path)}` : "")
  );
export const show = (id: number, sha: string) =>
  fetchJSON<ScmCommitDetail>(`${repo(id)}/commits/${sha}`);
export const commitDiff = (id: number, sha: string, path: string) =>
  fetchJSON<ScmDiff>(`${repo(id)}/commits/${sha}/diff?path=${q(path)}`);
export const blame = (id: number, path: string) =>
  fetchJSON<ScmBlame>(`${repo(id)}/blame?path=${q(path)}`);

// ── branches ─────────────────────────────────────────────────
export const branches = (id: number) =>
  fetchJSON<ScmBranch[]>(`${repo(id)}/branches`);
export const createBranch = (
  id: number,
  name: string,
  start = "",
  checkout = true
) => send(`${repo(id)}/branches`, "POST", { name, start, switch: checkout });
export const deleteBranch = (id: number, name: string, force = false) =>
  send(`${repo(id)}/branches/delete`, "POST", { name, force });
export const switchBranch = (id: number, name: string, stash = false) =>
  send(`${repo(id)}/switch`, "POST", { name, stash });
export const merge = (id: number, name: string, rebase = false) =>
  fetchJSON<{ conflict: boolean }>(
    `${repo(id)}/merge`,
    json("POST", { name, rebase })
  );

// ── conflicts ────────────────────────────────────────────────
export const resolve = (
  id: number,
  path: string,
  take: "ours" | "theirs" | "mark",
  force = false
) => send(`${repo(id)}/resolve`, "POST", { path, take, force });
export const sequence = (id: number, action: "continue" | "abort") =>
  send(`${repo(id)}/sequence`, "POST", { action });

// ── stash ────────────────────────────────────────────────────
export const stashes = (id: number) =>
  fetchJSON<ScmStash[]>(`${repo(id)}/stash`);
export const stashPush = (id: number, message: string, untracked = true) =>
  send(`${repo(id)}/stash`, "POST", { message, untracked });
export const stashShow = (id: number, n: number) =>
  fetchJSON<ScmDiff>(`${repo(id)}/stash/${n}`);
export const stashAction = (
  id: number,
  n: number,
  action: "apply" | "pop" | "drop"
) => send(`${repo(id)}/stash/${n}/${action}`, "POST");

// ── network jobs ─────────────────────────────────────────────
export const network = (id: number, op: "fetch" | "pull" | "push") =>
  fetchJSON<ScmJob>(`${repo(id)}/${op}`, json("POST"));
export const job = (jobId: string) =>
  fetchJSON<ScmJob>(`${base}/jobs/${jobId}`);
export const cancelJob = (jobId: string) =>
  send(`${base}/jobs/${jobId}`, "DELETE");

/** Polls a job until it finishes. */
export async function waitJob(
  jobId: string,
  onTick?: (j: ScmJob) => void
): Promise<ScmJob> {
  for (;;) {
    const j = await job(jobId);
    onTick?.(j);
    if (j.status !== "running") return j;
    await new Promise((r) => setTimeout(r, 900));
  }
}

// ── tokens ───────────────────────────────────────────────────
export const tokens = () => fetchJSON<ScmToken[]>(`${base}/tokens`);
export const createToken = (input: ScmTokenInput) =>
  fetchJSON<ScmToken>(`${base}/tokens`, json("POST", input));
export const updateToken = (id: number, input: ScmTokenInput) =>
  fetchJSON<ScmToken>(`${base}/tokens/${id}`, json("PUT", input));
export const removeToken = (id: number, currentPassword: string) =>
  send(`${base}/tokens/${id}`, "DELETE", { currentPassword });
