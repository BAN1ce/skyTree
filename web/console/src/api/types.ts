// Types mirror the backend structs in skyTree/api/console.go and cluster.go.

export type DeliveryBacklog = {
  supported: boolean;
  reason?: string;
  pending_tasks: number;
  active_clients: number;
};

export type ConsoleSummary = {
  timestamp: string;
  server_port: number;
  cluster_enabled: boolean;
  online_clients: number;
  storage_driver: string;
  metrics_path: string;
  delivery_backlog: DeliveryBacklog;
};

export type ClientSummary = {
  client_id: string;
  username?: string;
  remote_addr?: string;
  keep_alive_second: number;
  idle_second: number;
  online: boolean;
};

export type ClientList = {
  total: number;
  items: ClientSummary[];
};

export type WillMessageSummary = {
  topic: string;
  qos: number;
  retain: boolean;
  payload_bytes: number;
  will_delay_second?: number;
  message_expiry_second?: number;
};

export type UnfinishedMessageItem = {
  message_id: string;
  packet_id: number;
  qos: number;
  state: string;
  is_outgoing: boolean;
  subscribe_topic?: string;
};

export type SessionSummary = {
  client_id: string;
  exists: boolean;
  session_expiry_second: number;
  expire_at_unix_nano?: number;
  will_message?: WillMessageSummary;
  unfinished_message_count: number;
  unfinished_message_sample: UnfinishedMessageItem[];
};

export type SessionOwnerSummary = {
  client_id: string;
  node_id: number;
  online: boolean;
};

export type SubscriptionSummary = {
  client_id?: string;
  topic: string;
  qos: number;
  no_local: boolean;
  retain_as_published: boolean;
  retain_handling: number;
  subscription_identifier?: number;
};

export type DeliveryCursor = {
  client_id: string;
  generation: number;
  last_ts: string;
  last_task_id: string;
  updated_ts: string;
};

export type DeliveryTask = {
  task_id: string;
  message_id: string;
  created_at: string;
  delivery_qos: number;
  generation: number;
  share_group?: string;
  subscription_ids: number[];
};

export type DeliverySummary = {
  cursor?: DeliveryCursor;
  tasks: DeliveryTask[];
};

export type ClientDetail = {
  client: ClientSummary;
  session?: SessionSummary;
  owner?: SessionOwnerSummary;
  subscriptions: SubscriptionSummary[];
  delivery?: DeliverySummary;
};

export type SubscriptionTreeNode = {
  topic_section: string;
  topic: string;
  clients: SubscriptionSummary[];
  children: SubscriptionTreeNode[];
};

export type SubscriptionTree = {
  root?: SubscriptionTreeNode;
};

export type ShareGroupMember = {
  client_id: string;
  topic_filter: string;
};

export type ShareGroupMemberList = {
  total: number;
  items: ShareGroupMember[];
};

export type RetainItem = {
  topic: string;
  qos: number;
  payload_bytes: number;
  payload_preview?: string;
  created_at_unix_nano?: number;
  expired_at_unix_nano?: number;
  publisher_client_id?: string;
};

export type RetainList = {
  total: number;
  items: RetainItem[];
};

export type WillDelayTask = {
  client_id: string;
  scheduled_at_unix_micro: number;
  scheduled_delay_seconds: number;
};

export type WillDelayList = {
  total: number;
  items: WillDelayTask[];
};

export type RegisteredNode = {
  node_id: number;
  local_node_address: string;
  grpc_addr: string;
  grpc_endpoint: string;
  join: boolean;
};

export type RuntimeNode = {
  name: string;
  service_name: string;
  broker_url: string;
  health_url: string;
  status: string;
  health?: string;
  container?: string;
};

export type CandidateNode = {
  node_id: number;
  name: string;
  namespace: string;
  pod_name: string;
  pod_ip: string;
  service_name: string;
  raft_address: string;
  grpc_endpoint: string;
  phase: string;
  joined: boolean;
  join_eligible: boolean;
  reason?: string;
};

export type ClusterNodeList = {
  registered_nodes: RegisteredNode[];
  runtime_nodes: RuntimeNode[];
  candidate_nodes: CandidateNode[];
  control_available: boolean;
  control_error?: string;
};

export type RaftGroupJoinResult = {
  cluster_id: number;
  cluster_name: string;
  status: string;
  error?: string;
};

export type ClusterNodeActionResult = {
  node: string;
  action: string;
  status: string;
  message?: string;
  raft_groups?: RaftGroupJoinResult[];
};

export type RaftGroupOverview = {
  cluster_id: number;
  cluster_name: string;
  kind: string;
  shard_id?: number;
  has_leader: boolean;
  leader_node_id?: number;
  health: string;
  replication_status: string;
};

export type ClusterOverview = {
  timestamp: string;
  cluster_enabled: boolean;
  raft_groups: RaftGroupOverview[];
  delivery_backlog: DeliveryBacklog;
};

export type ClusterHealthItem = {
  cluster_id: number;
  cluster_name: string;
  status: string;
  failure_count: number;
  last_check: string;
  last_success: string;
  latency_ms: number;
  error?: string;
};

export type ClusterHealthSummary = {
  timestamp: string;
  total: number;
  healthy: number;
  unhealthy: number;
  unknown: number;
  clusters: ClusterHealthItem[];
};
