import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { App, Alert, Button, Card, Empty, Popconfirm, Space, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useTranslation } from "react-i18next";
import { ApiError } from "../api/client";
import { listClusterNodes, runClusterNodeAction } from "../api/console";
import type { CandidateNode, RegisteredNode, RuntimeNode } from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert, LoadingSkeleton } from "../components/QueryFeedback";
import { StatusBadge, healthTone } from "../components/StatusBadge";

const { Text } = Typography;

export default function ClusterPage() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const queryClient = useQueryClient();

  const nodesQuery = useQuery({
    queryKey: ["cluster-nodes"],
    queryFn: listClusterNodes,
    refetchInterval: 15000,
  });

  const actionMutation = useMutation({
    mutationFn: ({ node, action }: { node: string; action: "join" | "decommission" }) =>
      runClusterNodeAction(node, action),
    onSuccess: (result) => {
      message.success(`${t("cluster.actionSuccess")}: ${result.status}`);
      queryClient.invalidateQueries({ queryKey: ["cluster-nodes"] });
    },
    onError: (error) => {
      const msg = error instanceof ApiError ? error.message : t("cluster.actionFailed");
      message.error(`${t("cluster.actionFailed")}: ${msg}`);
    },
  });

  if (nodesQuery.isLoading) return <LoadingSkeleton />;
  if (nodesQuery.isError) return <ErrorAlert error={nodesQuery.error} />;

  const data = nodesQuery.data!;
  const controlAvailable = data.control_available;
  const acting = actionMutation.isPending;

  const registeredColumns: ColumnsType<RegisteredNode> = [
    { title: t("cluster.nodeId"), dataIndex: "node_id", key: "node_id" },
    { title: t("cluster.localAddr"), dataIndex: "local_node_address", key: "local_node_address", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: t("cluster.grpcEndpoint"), dataIndex: "grpc_endpoint", key: "grpc_endpoint", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: t("cluster.joined"), dataIndex: "join", key: "join", render: (v: boolean) => (v ? <StatusBadge tone="success" text={t("common.yes")} /> : <StatusBadge tone="neutral" text={t("common.no")} />) },
  ];

  const runtimeColumns: ColumnsType<RuntimeNode> = [
    { title: t("cluster.name"), dataIndex: "name", key: "name", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: t("cluster.serviceName"), dataIndex: "service_name", key: "service_name" },
    { title: t("cluster.brokerUrl"), dataIndex: "broker_url", key: "broker_url", render: (v: string) => <Text className="font-mono text-xs">{v}</Text> },
    { title: t("cluster.status"), dataIndex: "status", key: "status", render: (v: string) => <StatusBadge tone={healthTone(v)} text={v || "-"} /> },
    { title: t("cluster.health"), dataIndex: "health", key: "health", render: (v?: string) => (v ? <StatusBadge tone={healthTone(v)} text={v} /> : "-") },
  ];

  const candidateColumns: ColumnsType<CandidateNode> = [
    { title: t("cluster.name"), dataIndex: "name", key: "name", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: t("cluster.podIp"), dataIndex: "pod_ip", key: "pod_ip", render: (v: string) => <Text className="font-mono text-xs">{v || "-"}</Text> },
    { title: t("cluster.phase"), dataIndex: "phase", key: "phase", render: (v: string) => <StatusBadge tone={healthTone(v)} text={v || "-"} /> },
    {
      title: t("cluster.joined"),
      dataIndex: "joined",
      key: "joined",
      render: (v: boolean) => (v ? <StatusBadge tone="success" text={t("common.yes")} /> : <StatusBadge tone="neutral" text={t("common.no")} />),
    },
    {
      title: t("common.actions"),
      key: "actions",
      render: (_, row) => (
        <Space>
          <Popconfirm
            title={t("cluster.confirmJoin")}
            okText={t("cluster.join")}
            cancelText={t("common.cancel")}
            disabled={!controlAvailable || row.joined || !row.join_eligible}
            onConfirm={() => actionMutation.mutate({ node: row.name, action: "join" })}
          >
            <Button
              size="small"
              type="primary"
              disabled={!controlAvailable || row.joined || !row.join_eligible}
              loading={acting}
            >
              {t("cluster.join")}
            </Button>
          </Popconfirm>
          <Popconfirm
            title={t("cluster.confirmDecommission")}
            okText={t("cluster.decommission")}
            okButtonProps={{ danger: true }}
            cancelText={t("common.cancel")}
            disabled={!controlAvailable || !row.joined}
            onConfirm={() => actionMutation.mutate({ node: row.name, action: "decommission" })}
          >
            <Button size="small" danger disabled={!controlAvailable || !row.joined} loading={acting}>
              {t("cluster.decommission")}
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader title={t("cluster.title")} subtitle={t("cluster.subtitle")} />

      {!controlAvailable && (
        <Alert
          type="warning"
          showIcon
          message={t("cluster.controlUnavailable")}
          description={data.control_error}
        />
      )}

      <Card className="shadow-sm border-sky-border" title={t("cluster.registered")}>
        <Table<RegisteredNode>
          rowKey="node_id"
          columns={registeredColumns}
          dataSource={data.registered_nodes ?? []}
          pagination={false}
          size="middle"
          locale={{ emptyText: <Empty description={t("cluster.emptyRegistered")} /> }}
        />
      </Card>

      <Card className="shadow-sm border-sky-border" title={t("cluster.runtime")}>
        <Table<RuntimeNode>
          rowKey="name"
          columns={runtimeColumns}
          dataSource={data.runtime_nodes ?? []}
          pagination={false}
          size="middle"
          locale={{ emptyText: <Empty description={t("cluster.emptyRuntime")} /> }}
        />
      </Card>

      <Card className="shadow-sm border-sky-border" title={t("cluster.candidates")}>
        <Table<CandidateNode>
          rowKey={(row) => row.name || String(row.node_id)}
          columns={candidateColumns}
          dataSource={data.candidate_nodes ?? []}
          pagination={false}
          size="middle"
          locale={{ emptyText: <Empty description={t("cluster.emptyCandidates")} /> }}
        />
      </Card>
    </div>
  );
}
