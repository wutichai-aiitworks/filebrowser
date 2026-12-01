type RemoteAuthType = "profile" | "password" | "key" | "serviceAccount";
type RemoteKind = "sftp" | "gdrive";
type RemoteConflict = "skip" | "overwrite" | "rename" | "newer";
type RemoteJobStatus = "queued" | "running" | "done" | "failed" | "cancelled";

interface RemoteStatus {
  enabled: boolean;
  /** Google Drive targets are enabled (FB_REMOTES_GDRIVE). */
  drive?: boolean;
  allow: string[];
  maxConcurrent: number;
  configError?: string;
}

interface RemoteTarget {
  id: number;
  name: string;
  kind: RemoteKind;
  host: string;
  port: number;
  username: string;
  authType: RemoteAuthType;
  keyProfileId: number;
  hasSecret: boolean;
  publicKey: string;
  hostKey: string;
  /** Ready to connect: a pinned host key (SFTP) or a stored key (Drive). */
  pinned: boolean;
  basePath: string;
  /** Drive only: folder / shared-drive ID used as "/". */
  driveRoot?: string;
  /** Drive only: the service account to share the folder with. */
  clientEmail?: string;
  /** Drive only: Workspace user impersonated via domain-wide delegation. */
  subject?: string;
  createdAt: string;
  updatedAt: string;
}

interface RemoteTargetInput {
  name: string;
  kind?: RemoteKind;
  driveRoot?: string;
  subject?: string;
  /** Drive: service-account JSON key text (write-only). */
  serviceAccount?: string;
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
  /** Native Google doc, converted to this format on download. */
  export?: string;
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

interface RemoteFsEntry {
  name: string;
  path: string;
  isDir: boolean;
  symlink: boolean;
  size: number;
  mode: string;
  modTime: string;
  etag: string;
  /** Native Google doc: read-only, downloaded as this format. */
  export?: string;
}

interface RemoteFsListing {
  entry: RemoteFsEntry;
  items: RemoteFsEntry[];
  truncated: boolean;
  basePath: string;
}

interface RemoteFsContent {
  entry: RemoteFsEntry;
  content: string;
}
