import { useQuery } from "@tanstack/react-query";
import { Button, Card, Col, Empty, Input, InputNumber, Row, Table, Tag, Tree, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type { DataNode } from "antd/es/tree";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { getShareGroupMembers, getSubscriptionTree } from "../api/console";
import type { ShareGroupMember, SubscriptionSummary, SubscriptionTreeNode } from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert, LoadingSkeleton } from "../components/QueryFeedback";

const { Text } = Typography;

type ClientsByKey = Record<string, SubscriptionSummary[]>;

function buildTree(
  node: SubscriptionTreeNode,
  path: string,
  acc: ClientsByKey,
): DataNode {
  const key = `${path}/${node.topic_section}`;
  if (node.clients.length > 0) {
    acc[key] = node.clients;
  }
  return {
    key,
    title: (
      <span>
        <Text className="font-mono">{node.topic_section || "/"}</Text>
        {node.clients.length > 0 && (
          <Tag className="ml-2" color="cyan">
            {node.clients.length}
          </Tag>
        )}
      </span>
    ),
    children: node.children?.map((child) => buildTree(child, key, acc)) ?? [],
  };
}

export default function SubscriptionsPage() {
  const { t } = useTranslation();

  const [topic, setTopic] = useState("");
  const [maxDepth, setMaxDepth] = useState<number | null>(null);
  const [appliedTopic, setAppliedTopic] = useState("");
  const [appliedDepth, setAppliedDepth] = useState<number | undefined>(undefined);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);

  const treeQuery = useQuery({
    queryKey: ["subscription-tree", appliedTopic, appliedDepth],
    queryFn: () =>
      getSubscriptionTree({ topic: appliedTopic || undefined, max_depth: appliedDepth }),
  });

  const { treeData, clientsByKey } = useMemo(() => {
    const acc: ClientsByKey = {};
    const root = treeQuery.data?.root;
    const data = root ? [buildTree(root, "", acc)] : [];
    return { treeData: data, clientsByKey: acc };
  }, [treeQuery.data]);

  const selectedClients = selectedKey ? clientsByKey[selectedKey] ?? [] : [];

  const clientColumns: ColumnsType<SubscriptionSummary> = [
    { title: t("clients.clientId"), dataIndex: "client_id", key: "client_id", render: (v?: string) => <Text className="font-mono">{v || "-"}</Text> },
    { title: t("subscriptions.topic"), dataIndex: "topic", key: "topic", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: "QoS", dataIndex: "qos", key: "qos" },
    { title: t("subscriptions.subId"), dataIndex: "subscription_identifier", key: "sub_id", render: (v?: number) => v || "-" },
  ];

  return (
    <div className="space-y-6">
      <PageHeader title={t("subscriptions.title")} subtitle={t("subscriptions.subtitle")} />

      <Card className="shadow-sm border-sky-border" title={t("subscriptions.treeTitle")}>
        <div className="mb-4 flex flex-wrap items-end gap-3">
          <div>
            <div className="mb-1 text-sky-muted text-sm">{t("subscriptions.topicFilter")}</div>
            <Input
              value={topic}
              onChange={(e) => setTopic(e.target.value)}
              placeholder="sport/#"
              style={{ width: 240 }}
              className="font-mono"
            />
          </div>
          <div>
            <div className="mb-1 text-sky-muted text-sm">{t("subscriptions.maxDepth")}</div>
            <InputNumber min={1} value={maxDepth} onChange={setMaxDepth} style={{ width: 120 }} />
          </div>
          <Button
            type="primary"
            onClick={() => {
              setAppliedTopic(topic.trim());
              setAppliedDepth(maxDepth ?? undefined);
              setSelectedKey(null);
            }}
          >
            {t("subscriptions.apply")}
          </Button>
        </div>

        {treeQuery.isLoading ? (
          <LoadingSkeleton rows={4} />
        ) : treeQuery.isError ? (
          <ErrorAlert error={treeQuery.error} />
        ) : treeData.length === 0 ? (
          <Empty description={t("subscriptions.emptyTree")} />
        ) : (
          <Row gutter={24}>
            <Col xs={24} md={10}>
              <Tree
                treeData={treeData}
                defaultExpandAll
                selectedKeys={selectedKey ? [selectedKey] : []}
                onSelect={(keys) => setSelectedKey((keys[0] as string) ?? null)}
              />
            </Col>
            <Col xs={24} md={14}>
              <div className="mb-2 text-sky-muted text-sm">{t("subscriptions.clientsOnTopic")}</div>
              {selectedClients.length === 0 ? (
                <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t("clients.noSubscriptions")} />
              ) : (
                <Table<SubscriptionSummary>
                  rowKey={(row) => `${row.client_id}-${row.topic}`}
                  columns={clientColumns}
                  dataSource={selectedClients}
                  size="small"
                  pagination={false}
                />
              )}
            </Col>
          </Row>
        )}
      </Card>

      <ShareGroupCard />
    </div>
  );
}

function ShareGroupCard() {
  const { t } = useTranslation();
  const [group, setGroup] = useState("");
  const [appliedGroup, setAppliedGroup] = useState("");

  const membersQuery = useQuery({
    queryKey: ["share-group", appliedGroup],
    queryFn: () => getShareGroupMembers(appliedGroup),
    enabled: !!appliedGroup,
  });

  const columns: ColumnsType<ShareGroupMember> = [
    { title: t("subscriptions.member"), dataIndex: "client_id", key: "client_id", render: (v: string) => <Text className="font-mono">{v}</Text> },
    { title: t("subscriptions.topicFilterCol"), dataIndex: "topic_filter", key: "topic_filter", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
  ];

  return (
    <Card className="shadow-sm border-sky-border" title={t("subscriptions.shareGroupTitle")}>
      <div className="mb-4 flex items-end gap-3">
        <Input
          value={group}
          onChange={(e) => setGroup(e.target.value)}
          placeholder={t("subscriptions.shareGroupPlaceholder")}
          style={{ width: 280 }}
          onPressEnter={() => setAppliedGroup(group.trim())}
        />
        <Button type="primary" onClick={() => setAppliedGroup(group.trim())}>
          {t("subscriptions.query")}
        </Button>
      </div>
      {membersQuery.isError ? (
        <ErrorAlert error={membersQuery.error} />
      ) : (
        <Table<ShareGroupMember>
          rowKey={(row) => `${row.client_id}-${row.topic_filter}`}
          columns={columns}
          dataSource={membersQuery.data?.items ?? []}
          loading={membersQuery.isFetching}
          size="small"
          pagination={false}
          locale={{ emptyText: <Empty description={t("subscriptions.emptyMembers")} /> }}
        />
      )}
    </Card>
  );
}
