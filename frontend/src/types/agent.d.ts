/** fbhub (filebrowser-agent control-plane hub), as seen by the admin UI. */
type AgentState = "pending" | "active" | "revoked" | "unknown";

interface AgentHubStatus {
  hubPin: string;
  version: string;
  sessions: number;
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
  session?: AgentSession;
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
