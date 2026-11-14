type RemoteAuthType = "profile" | "password" | "key";
type RemoteConflict = "skip" | "overwrite" | "rename" | "newer";
type RemoteJobStatus = "queued" | "running" | "done" | "failed" | "cancelled";

interface RemoteStatus {
  enabled: boolean;
  allow: string[];
  maxConcurrent: number;
  configError?: string;
}

interface RemoteTarget {
  id: number;
  name: string;
  host: string;
  port: number;
  username: string;
  authType: RemoteAuthType;
  keyProfileId: number;
  hasSecret: boolean;
  publicKey: string;
  hostKey: string;
  pinned: boolean;
  basePath: string;
  createdAt: string;
  updatedAt: string;
}

interface RemoteTargetInput {
  name: string;
  host: string;
  port: number;
  username: string;
  authType: RemoteAuthType;
  keyProfileId?: number;
  basePath: string;
  generateKey?: boolean;
  privateKey?: string;
  passphrase?: string;
  password?: string;
  currentPassword?: string;
}

interface RemoteScan {
  fingerprint: string;
  algorithm: string;
  address: string;
  pinned: string;
  matches: boolean;
}

interface RemoteTestResult {
  ok: boolean;
  state?: RemoteHealthState;
  latencyMs: number;
  basePathExists?: boolean;
  hostKeyMismatch?: boolean;
  error?: string;
}

interface RemoteEntry {
  name: string;
  path: string;
  isDir: boolean;
  symlink: boolean;
  size: number;
  modTime: string;
}

interface RemoteListing {
  path: string;
  basePath: string;
  items: RemoteEntry[];
  truncated: boolean;
}

interface RemoteJobIssue {
  path: string;
  reason: string;
  failed: boolean;
}

interface RemoteJob {
  id: string;
  targetId: number;
  targetName: string;
  direction: "push" | "pull";
  actor: string;
  sources: string[];
  destination: string;
  conflict: RemoteConflict;
  status: RemoteJobStatus;
  filesDone: number;
  filesSkipped: number;
  filesFailed: number;
  bytes: number;
  currentPath: string;
  error?: string;
  issues: RemoteJobIssue[];
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
}

interface RemoteKeyProfile {
  id: number;
  name: string;
  publicKey: string;
  fingerprint: string;
  algorithm: string;
  generated: boolean;
  usedBy: number[];
  createdAt: string;
  updatedAt: string;
  rotatedAt: string;
}

interface RemoteKeyInput {
  name: string;
  generate?: boolean;
  privateKey?: string;
  passphrase?: string;
  currentPassword?: string;
}

type RemoteHealthState =
  | "ok"
  | "slow"
  | "down"
  | "auth"
  | "hostkey"
  | "blocked"
  | "unverified"
  | "pending";

interface RemoteHealth {
  targetId: number;
  state: RemoteHealthState;
  latencyMs: number;
  basePathExists: boolean;
  error?: string;
  checkedAt?: string;
}

interface RemoteHealthResponse {
  intervalSeconds: number;
  items: RemoteHealth[];
}

type RemoteStepStatus = "ok" | "warn" | "fail" | "skipped";

interface RemoteDiagStep {
  name: "resolve" | "tcp" | "handshake" | "auth" | "sftp" | "basepath";
  status: RemoteStepStatus;
  detail: string;
  ms: number;
}

interface RemoteDiagnosis {
  targetId: number;
  steps: RemoteDiagStep[];
  health: RemoteHealth;
}
