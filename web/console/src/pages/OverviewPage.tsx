import { useQuery } from "@tanstack/react-query";
import { Card, Col, Empty, Row, Statistic, Table, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useTranslation } from "react-i18next";
import { getClusterHealth, getClusterOverview, getSummary } from "../api/console";
import type { RaftGroupOverview } from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert, LoadingSkeleton } from "../components/QueryFeedback";
import { StatusBadge, healthTone } from "../components/StatusBadge";

const { Text } = Typography;

export default function OverviewPage() {
  const { t } = useTranslation();

  const summaryQuery = useQuery({
    queryKey: ["summary"],
    queryFn: getSummary,
    refetchInterval: 15000,
  });
  const overviewQuery = useQuery({
    queryKey: ["cluster-overview"],
    queryFn: getClusterOverview,
    refetchInterval: 15000,
  });
  const healthQuery = useQuery({
    queryKey: ["cluster-health"],
    queryFn: getClusterHealth,
    refetchInterval: 15000,
    enabled: summaryQuery.data?.cluster_enabled ?? false,
  });

  if (summaryQuery.isLoading) return <LoadingSkeleton />;
  if (summaryQuery.isError) return <ErrorAlert error={summaryQuery.error} />;

  const summary = summaryQuery.data!;
  const backlog = summary.delivery_backlog;
  const overview = overviewQuery.data;

  const raftColumns: ColumnsType<RaftGroupOverview> = [
    { title: t("overview.groupName"), dataIndex: "cluster_name", key: "cluster_name" },
    { title: t("overview.kind"), dataIndex: "kind", key: "kind" },
    {
      title: t("overview.leader"),
      key: "leader",
      render: (_, row) =>
        row.has_leader ? (
          <StatusBadge tone="success" text={`#${row.leader_node_id ?? "-"}`} />
        ) : (
          <StatusBadge tone="warning" text={t("overview.noLeader")} />
        ),
    },
    {
      title: t("overview.health"),
      dataIndex: "health",
      key: "health",
      render: (value: string) => <StatusBadge tone={healthTone(value)} text={value || "-"} />,
    },
    {
      title: t("overview.replication"),
      dataIndex: "replication_status",
      key: "replication_status",
      render: (value: string) => <Text className="font-mono text-sm">{value || "-"}</Text>,
    },
  ];

  return (
    <div className="space-y-6">
      <PageHeader title={t("overview.title")} subtitle={t("overview.subtitle")} />

      <Row gutter={[16, 16]}>
        <Col xs={24} sm={12} xl={6}>
          <Card className="shadow-sm border-sky-border">
            <Statistic title={t("overview.onlineClients")} value={summary.online_clients} />
          </Card>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <Card className="shadow-sm border-sky-border">
            <div className="text-sky-muted text-sm mb-2">{t("overview.clusterMode")}</div>
            <Tag color={summary.cluster_enabled ? "green" : "default"}>
              {summary.cluster_enabled ? t("overview.enabled") : t("overview.disabled")}
            </Tag>
            <div className="mt-2 text-sky-muted text-sm">
              {t("overview.serverPort")}: <Text className="font-mono">{summary.server_port}</Text>
            </div>
          </Card>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <Card className="shadow-sm border-sky-border">
            <div className="text-sky-muted text-sm mb-2">{t("overview.storageDriver")}</div>
            <Text className="font-mono text-base">{summary.storage_driver || "-"}</Text>
          </Card>
        </Col>
        <Col xs={24} sm={12} xl={6}>
          <Card className="shadow-sm border-sky-border">
            <Statistic
              title={t("overview.deliveryBacklog")}
              value={backlog.supported ? backlog.pending_tasks : "-"}
              suffix={backlog.supported ? t("overview.pendingTasks") : undefined}
            />
            {backlog.supported ? (
              <div className="mt-2 text-sky-muted text-sm">
                {t("overview.activeClients")}: {backlog.active_clients}
              </div>
            ) : (
              <div className="mt-2 text-sky-muted text-xs">{t("overview.backlogUnsupported")}</div>
            )}
          </Card>
        </Col>
      </Row>

      <Card
        className="shadow-sm border-sky-border"
        title={t("overview.raftGroups")}
        extra={
          summary.cluster_enabled && healthQuery.data ? (
            <div className="flex items-center gap-3 text-sm">
              <StatusBadge tone="success" text={`${t("overview.healthy")}: ${healthQuery.data.healthy}`} />
              <StatusBadge tone="error" text={`${t("overview.unhealthy")}: ${healthQuery.data.unhealthy}`} />
              <StatusBadge tone="neutral" text={`${t("overview.unknown")}: ${healthQuery.data.unknown}`} />
            </div>
          ) : null
        }
      >
        {!summary.cluster_enabled ? (
          <Empty description={t("overview.noCluster")} />
        ) : (
          <Table<RaftGroupOverview>
            rowKey={(row) => `${row.cluster_id}-${row.cluster_name}`}
            columns={raftColumns}
            dataSource={overview?.raft_groups ?? []}
            loading={overviewQuery.isLoading}
            pagination={false}
            size="middle"
          />
        )}
      </Card>
    </div>
  );
}
