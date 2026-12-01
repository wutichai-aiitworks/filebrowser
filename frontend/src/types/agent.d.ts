/** fbhub (filebrowser-agent control-plane hub), as seen by the admin UI. */
type AgentState = "pending" | "active" | "revoked" | "unknown";

interface AgentHubStatus {
  hubPin: string;
  version: string;
  sessions: number;
  /** P5: set while fbhub rotates its key. */
  nextHubPin?: string;
  /** Active agents that haven't recorded nextHubPin yet (names). */
  unackedAgents?: string[];
}

/** P5: an fbhub key rotation step. */
interface AgentHubRotation {
  hubPin: string;
  nextHubPin?: string;
  unackedAgents: string[];
  /** B5: whether a rotation key authorized the next key (begin). */
  authorized?: boolean;
  /** B5: what the rotation key signs. */
  statement?: string;
}

interface AgentsStatus {
  enabled: boolean;
  socket?: string;
  configError?: string;
  hub?: AgentHubStatus;
  hubError?: string;
}

/** A live session. Hello facts are self-reported: display only. */
interface AgentSession {
  agentId: string;
  pin: string;
  remoteAddr: string;
  agentVersion: string;
  os: string;
  arch: string;
  hostname: string;
  connectedUnixMs: number;
  lastHeartbeatUnixMs: number;
  /** Exported roots and limits, as the agent reported them. */
  policy?: AgentPolicy;
}

interface AgentRecord {
  agentId: string;
  /** Withheld while pending: the admin pastes the one shown on the target. */
  pin?: string;
  name: string;
  state: AgentState;
  expectedHost: string;
  reportedHost: string;
  enrolledFrom: string;
  createdUnixMs: number;
  approvedUnixMs: number;
  revokedUnixMs: number;
  connected: boolean;
  /** P4: when the key last rotated (0 = never). */
  rotatedUnixMs: number;
  /** A rotation is waiting for the agent to reconnect with its new key. */
  rotationPending: boolean;
  session?: AgentSession;
}

/** P4: the outcome of a key rotation; the ID follows the new key. */
interface AgentRotated {
  newAgentId: string;
  newPin: string;
  completed: boolean;
}

interface AgentToken {
  tokenId: string;
  name: string;
  expectedHost: string;
  issuedUnixMs: number;
  expiresUnixMs: number;
}

interface AgentsList {
  agents: AgentRecord[];
  tokens: AgentToken[];
  hub: AgentHubStatus;
}

/** A new enrollment token; `enrollment` holds the secret and is shown once. */
interface AgentIssued {
  tokenId: string;
  enrollment: string;
  expiresUnixMs: number;
}

/** P2: what a path on an agent is. */
type AgentFileKind = "file" | "dir" | "symlink" | "other";

interface AgentFileInfo {
  name: string;
  kind: AgentFileKind;
  size: number;
  /** Permission bits only. */
  mode: number;
  modifiedUnixMs: number;
}

interface AgentEntry extends AgentFileInfo {
  path: string;
}

interface AgentListing {
  path: string;
  entries: AgentEntry[];
  /** The listing hit the 100 000-entry cap. */
  truncated: boolean;
  /** Entries left out as unsafe to show (names, not policy). */
  skipped: number;
}

interface AgentPolicyRoot {
  name: string;
  path: string;
  /** "ro" or "rw"; only "rw" roots accept writes. */
  mode: string;
  chmod: boolean;
  maxFileBytes: number;
  /** P5: "never" or "passkey". */
  delete: string;
  /** P5: "allow" or "passkey": replacing an existing file needs approval. */
  overwrite?: string;
  /** P5: "allow" or "passkey": every rename needs approval. */
  rename?: string;
}

/** The agent's effective local policy, as it reported it. */
interface AgentPolicy {
  roots: AgentPolicyRoot[];
  maxStreams: number;
  maxBandwidthBps: number;
  rpcTimeoutSecs: number;
  denyGlobs: string[];
  /** P4: "landlock (…)" or "none: …" (reduced isolation), as reported. */
  isolation: string;
  /** P5: passkey approvers listed on the agent. */
  approvers: string[];
}

/** P5: a passkey the agent accepts for an approval. */
interface AgentAllowedCredential {
  rpId: string;
  credentialId: string;
}

/** P5: the agent's one-time challenge for one gated operation. */
interface AgentChallenge {
  /** B1: the text approved; `challenge` is its SHA-256. */
  intent: string;
  /** Entries a recursive delete removes. */
  entries?: number;
  nonce: string;
  challenge: string;
  expiresUnixMs: number;
  allow: AgentAllowedCredential[];
}

/** P5: an operation a passkey approves. */
type AgentApprovalOp =
  | { op: "delete"; path: string; recursive: boolean }
  | { op: "overwrite"; path: string }
  | { op: "rename"; from: string; to: string; replace: boolean };

/** P5: a WebAuthn assertion (base64url fields). */
interface AgentApproval {
  credentialId: string;
  authenticatorData: string;
  clientDataJSON: string;
  signature: string;
}

/** P5: an assertion with its challenge's nonce, sent with the operation. */
interface AgentApproved {
  nonce: string;
  approval: AgentApproval;
}
