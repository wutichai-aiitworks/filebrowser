type ScmPullMode = "merge" | "rebase" | "ff-only";
type ScmState = "" | "merging" | "rebasing" | "cherry-picking" | "reverting";
type ScmJobStatus = "running" | "done" | "failed" | "conflict";

interface ScmStatusInfo {
  enabled: boolean;
  allow: string[];
  tokens: boolean;
  gitVersion: string;
  configError?: string;
}

interface ScmRepo {
  id: number;
  name: string;
  path: string;
  scopePath: string;
  tokenId: number;
  authorName: string;
  authorEmail: string;
  pullMode: ScmPullMode;
  busy: string;
  createdAt: string;
  updatedAt: string;
}

interface ScmRepoInput {
  name?: string;
  path?: string;
  mode?: "attach" | "init" | "clone";
  remoteUrl?: string;
  tokenId?: number;
  authorName?: string;
  authorEmail?: string;
  pullMode?: ScmPullMode;
}

interface ScmChange {
  path: string;
  origPath?: string;
  code: string;
}

interface ScmWorkingStatus {
  branch: string;
  detached: boolean;
  head: string;
  initial: boolean;
  upstream: string;
  ahead: number;
  behind: number;
  staged: ScmChange[];
  unstaged: ScmChange[];
  untracked: ScmChange[];
  conflicted: ScmChange[];
  state: ScmState;
  stashes: number;
  truncated: boolean;
  remoteUrl: string;
}

interface ScmDiff {
  path: string;
  patch: string;
  binary: boolean;
  truncated: boolean;
  note?: string;
}

interface ScmCommit {
  sha: string;
  parents: string[];
  author: string;
  email: string;
  date: number;
  refs: string[];
  subject: string;
}

interface ScmCommitDetail extends ScmCommit {
  committer: string;
  committerEmail: string;
  commitDate: number;
  body: string;
  files: ScmChange[];
}

interface ScmBranch {
  name: string;
  sha: string;
  upstream?: string;
  ahead: number;
  behind: number;
  gone: boolean;
  current: boolean;
  date: number;
  subject: string;
  remote: boolean;
}

interface ScmStash {
  index: number;
  message: string;
  date: number;
  sha: string;
}

interface ScmBlame {
  path: string;
  lines: { sha: string; line: number; text: string }[];
  commits: Record<string, { author: string; date: number; summary: string }>;
}

interface ScmJob {
  id: string;
  repoId: number;
  op: string;
  status: ScmJobStatus;
  output: string;
  error?: string;
  actor: string;
  startedAt: string;
  endedAt?: string;
}

interface ScmToken {
  id: number;
  name: string;
  host: string;
  username: string;
  hint: string;
  usedBy: number[];
  createdAt: string;
  updatedAt: string;
}

interface ScmTokenInput {
  name?: string;
  host?: string;
  username?: string;
  token?: string;
  currentPassword: string;
}

interface ScmLookup {
  repo: ScmRepo | null;
  branch?: string;
  detached?: boolean;
  changes?: number;
  ahead?: number;
  behind?: number;
  state?: ScmState;
  error?: string;
}
