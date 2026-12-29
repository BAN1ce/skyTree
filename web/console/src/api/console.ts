import { apiFetch } from "./client";
import type {
  ClientDetail,
  ClientList,
  ClusterHealthSummary,
  ClusterNodeActionResult,
  ClusterNodeList,
  ClusterOverview,
  ConsoleSummary,
  RetainList,
  ShareGroupMemberList,
  SubscriptionTree,
  WillDelayList,
} from "./types";

const CONSOLE = "/api/v1/console";
const CLUSTER = "/api/v1/cluster";

function qs(params: Record<string, string | number | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== "" && value !== null) {
      search.set(key, String(value));
    }
  }
  const str = search.toString();
  return str ? `?${str}` : "";
}

export function getSummary() {
  return apiFetch<ConsoleSummary>(`${CONSOLE}/summary`);
}

export function listClients(params: { client_id?: string; limit?: number }) {
  return apiFetch<ClientList>(`${CONSOLE}/clients${qs(params)}`);
}

export function getClient(clientId: string) {
  return apiFetch<ClientDetail>(
    `${CONSOLE}/clients/${encodeURIComponent(clientId)}`,
  );
}

export function getSubscriptionTree(params: {
  topic?: string;
  max_depth?: number;
}) {
  return apiFetch<SubscriptionTree>(
    `${CONSOLE}/subscriptions/tree${qs(params)}`,
  );
}

export function getShareGroupMembers(shareGroup: string) {
  return apiFetch<ShareGroupMemberList>(
    `${CONSOLE}/share-groups/${encodeURIComponent(shareGroup)}/members`,
  );
}

export function listRetainMessages(params: {
  topic_filter?: string;
  limit?: number;
}) {
  return apiFetch<RetainList>(`${CONSOLE}/retain${qs(params)}`);
}

export function listDueWillDelayTasks(params: {
  before?: number;
  limit?: number;
}) {
  return apiFetch<WillDelayList>(`${CONSOLE}/will-delay/due${qs(params)}`);
}

export function listClusterNodes() {
  return apiFetch<ClusterNodeList>(`${CONSOLE}/cluster/nodes`);
}

export function runClusterNodeAction(
  node: string,
  action: "join" | "decommission",
) {
  return apiFetch<ClusterNodeActionResult>(
    `${CONSOLE}/cluster/nodes/${encodeURIComponent(node)}/actions`,
    {
      method: "POST",
      body: JSON.stringify({ action }),
    },
  );
}

export function getClusterOverview() {
  return apiFetch<ClusterOverview>(`${CLUSTER}/overview`);
}

export function getClusterHealth() {
  return apiFetch<ClusterHealthSummary>(`${CLUSTER}/health`);
}
