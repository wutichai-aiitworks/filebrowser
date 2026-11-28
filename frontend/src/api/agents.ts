import { fetchJSON } from "./utils";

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

export const disconnect = (agentId: string) =>
  fetchJSON<{ wasConnected: boolean }>(
    `${base}/${encodeURIComponent(agentId)}/disconnect`,
    json("POST")
  );
