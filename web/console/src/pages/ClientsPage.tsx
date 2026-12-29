import { useQuery } from "@tanstack/react-query";
import {
  Descriptions,
  Drawer,
  Empty,
  Input,
  Skeleton,
  Table,
  Tabs,
  Tag,
  Typography,
} from "antd";
import type { ColumnsType } from "antd/es/table";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { getClient, listClients } from "../api/console";
import type {
  ClientDetail,
  ClientSummary,
  DeliveryTask,
  SubscriptionSummary,
  UnfinishedMessageItem,
} from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert } from "../components/QueryFeedback";
import { StatusBadge } from "../components/StatusBadge";
import { formatNano, formatTime } from "../lib/format";
import { useDebounced } from "../lib/useDebounced";

const { Text } = Typography;

export default function ClientsPage() {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const debouncedSearch = useDebounced(search, 300);
  const [selected, setSelected] = useState<string | null>(null);

  const listQuery = useQuery({
    queryKey: ["clients", debouncedSearch],
    queryFn: () => listClients({ client_id: debouncedSearch || undefined, limit: 200 }),
    refetchInterval: 15000,
  });

  const columns: ColumnsType<ClientSummary> = [
    {
      title: t("clients.clientId"),
      dataIndex: "client_id",
      key: "client_id",
      render: (value: string) => <Text className="font-mono">{value}</Text>,
    },
    { title: t("clients.username"), dataIndex: "username", key: "username", render: (v?: string) => v || "-" },
    {
      title: t("clients.remoteAddr"),
      dataIndex: "remote_addr",
      key: "remote_addr",
      render: (v?: string) => <Text className="font-mono text-sm">{v || "-"}</Text>,
    },
    {
      title: t("clients.keepAlive"),
      dataIndex: "keep_alive_second",
      key: "keep_alive_second",
      align: "right",
      render: (v: number) => t("common.seconds", { count: v }),
    },
    {
      title: t("clients.idle"),
      dataIndex: "idle_second",
      key: "idle_second",
      align: "right",
      render: (v: number) => t("common.seconds", { count: v }),
    },
    {
      title: t("clients.status"),
      dataIndex: "online",
      key: "online",
      render: (online: boolean) =>
        online ? (
          <StatusBadge tone="success" text={t("common.online")} />
        ) : (
          <StatusBadge tone="neutral" text={t("common.offline")} />
        ),
    },
  ];

  return (
    <div className="space-y-4">
      <PageHeader
        title={t("clients.title")}
        subtitle={t("clients.subtitle")}
        extra={
          <Input.Search
            allowClear
            placeholder={t("clients.searchPlaceholder")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            style={{ width: 280 }}
          />
        }
      />
      {listQuery.isError ? (
        <ErrorAlert error={listQuery.error} />
      ) : (
        <Table<ClientSummary>
          rowKey="client_id"
          columns={columns}
          dataSource={listQuery.data?.items ?? []}
          loading={listQuery.isLoading}
          onRow={(row) => ({ onClick: () => setSelected(row.client_id) })}
          rowClassName="cursor-pointer"
          locale={{ emptyText: <Empty description={t("clients.empty")} /> }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
        />
      )}
      <ClientDetailDrawer clientId={selected} onClose={() => setSelected(null)} />
    </div>
  );
}

function ClientDetailDrawer({
  clientId,
  onClose,
}: {
  clientId: string | null;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const detailQuery = useQuery({
    queryKey: ["client", clientId],
    queryFn: () => getClient(clientId!),
    enabled: !!clientId,
  });

  const detail = detailQuery.data;

  return (
    <Drawer
      title={t("clients.detailTitle")}
      width={520}
      open={!!clientId}
      onClose={onClose}
      destroyOnClose
    >
      {detailQuery.isLoading ? (
        <Skeleton active paragraph={{ rows: 8 }} />
      ) : detailQuery.isError ? (
        <ErrorAlert error={detailQuery.error} />
      ) : detail ? (
        <Tabs
          items={[
            {
              key: "session",
              label: t("clients.tabSession"),
              children: <SessionTab detail={detail} />,
            },
            {
              key: "subscriptions",
              label: t("clients.tabSubscriptions"),
              children: <SubscriptionsTab subscriptions={detail.subscriptions} />,
            },
            {
              key: "delivery",
              label: t("clients.tabDelivery"),
              children: <DeliveryTab detail={detail} />,
            },
            {
              key: "owner",
              label: t("clients.tabOwner"),
              children: <OwnerTab detail={detail} />,
            },
          ]}
        />
      ) : null}
    </Drawer>
  );
}

function SessionTab({ detail }: { detail: ClientDetail }) {
  const { t } = useTranslation();
  const session = detail.session;
  if (!session || !session.exists) return <Empty description={t("clients.noSession")} />;

  const sampleColumns: ColumnsType<UnfinishedMessageItem> = [
    { title: t("clients.messageId"), dataIndex: "message_id", key: "message_id", render: (v: string) => <Text className="font-mono text-xs">{v}</Text> },
    { title: t("clients.packetId"), dataIndex: "packet_id", key: "packet_id" },
    { title: "QoS", dataIndex: "qos", key: "qos" },
    { title: t("clients.state"), dataIndex: "state", key: "state" },
    {
      title: t("clients.outgoing"),
      dataIndex: "is_outgoing",
      key: "is_outgoing",
      render: (v: boolean) => (v ? t("clients.outgoingYes") : t("clients.outgoingNo")),
    },
  ];

  return (
    <div className="space-y-4">
      <Descriptions column={1} size="small" bordered>
        <Descriptions.Item label={t("clients.sessionExists")}>
          {session.exists ? t("common.yes") : t("common.no")}
        </Descriptions.Item>
        <Descriptions.Item label={t("clients.sessionExpiry")}>
          {session.session_expiry_second}
        </Descriptions.Item>
        <Descriptions.Item label={t("clients.expireAt")}>
          {formatNano(session.expire_at_unix_nano)}
        </Descriptions.Item>
        <Descriptions.Item label={t("clients.unfinishedCount")}>
          {session.unfinished_message_count}
        </Descriptions.Item>
      </Descriptions>

      {session.will_message && (
        <Descriptions column={1} size="small" bordered title={t("clients.willMessage")}>
          <Descriptions.Item label={t("clients.willTopic")}>
            <Text className="font-mono">{session.will_message.topic}</Text>
          </Descriptions.Item>
          <Descriptions.Item label={t("clients.willQos")}>{session.will_message.qos}</Descriptions.Item>
          <Descriptions.Item label={t("clients.willRetain")}>
            {session.will_message.retain ? t("common.yes") : t("common.no")}
          </Descriptions.Item>
          <Descriptions.Item label={t("clients.willPayload")}>
            {session.will_message.payload_bytes}
          </Descriptions.Item>
          {session.will_message.will_delay_second ? (
            <Descriptions.Item label={t("clients.willDelay")}>
              {session.will_message.will_delay_second}
            </Descriptions.Item>
          ) : null}
        </Descriptions>
      )}

      {session.unfinished_message_sample.length > 0 && (
        <div>
          <div className="mb-2 text-sky-muted text-sm">{t("clients.unfinishedSample")}</div>
          <Table<UnfinishedMessageItem>
            rowKey={(row) => `${row.message_id}-${row.packet_id}`}
            columns={sampleColumns}
            dataSource={session.unfinished_message_sample}
            size="small"
            pagination={false}
          />
        </div>
      )}
    </div>
  );
}

function SubscriptionsTab({ subscriptions }: { subscriptions: SubscriptionSummary[] }) {
  const { t } = useTranslation();
  if (subscriptions.length === 0) return <Empty description={t("clients.noSubscriptions")} />;
  const columns: ColumnsType<SubscriptionSummary> = [
    { title: t("subscriptions.topic"), dataIndex: "topic", key: "topic", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: "QoS", dataIndex: "qos", key: "qos" },
    { title: t("subscriptions.noLocal"), dataIndex: "no_local", key: "no_local", render: (v: boolean) => (v ? t("common.yes") : t("common.no")) },
    { title: t("subscriptions.subId"), dataIndex: "subscription_identifier", key: "sub_id", render: (v?: number) => v || "-" },
  ];
  return (
    <Table<SubscriptionSummary>
      rowKey={(row) => `${row.topic}-${row.qos}`}
      columns={columns}
      dataSource={subscriptions}
      size="small"
      pagination={false}
    />
  );
}

function DeliveryTab({ detail }: { detail: ClientDetail }) {
  const { t } = useTranslation();
  const delivery = detail.delivery;
  if (!delivery) return <Empty description={t("clients.noDelivery")} />;

  const columns: ColumnsType<DeliveryTask> = [
    { title: t("clients.taskId"), dataIndex: "task_id", key: "task_id", render: (v: string) => <Text className="font-mono text-xs">{v}</Text> },
    { title: t("clients.messageId"), dataIndex: "message_id", key: "message_id", render: (v: string) => <Text className="font-mono text-xs">{v}</Text> },
    { title: t("clients.deliveryQos"), dataIndex: "delivery_qos", key: "delivery_qos" },
    { title: t("clients.shareGroup"), dataIndex: "share_group", key: "share_group", render: (v?: string) => v || "-" },
    { title: t("clients.createdAt"), dataIndex: "created_at", key: "created_at", render: (v: string) => formatTime(v) },
  ];

  return (
    <div className="space-y-4">
      {delivery.cursor && (
        <Descriptions column={1} size="small" bordered title={t("clients.deliveryCursor")}>
          <Descriptions.Item label={t("clients.generation")}>{delivery.cursor.generation}</Descriptions.Item>
          <Descriptions.Item label={t("clients.lastTaskId")}>
            <Text className="font-mono text-xs">{delivery.cursor.last_task_id || "-"}</Text>
          </Descriptions.Item>
          <Descriptions.Item label={t("clients.lastTs")}>{formatTime(delivery.cursor.last_ts)}</Descriptions.Item>
          <Descriptions.Item label={t("clients.updatedTs")}>{formatTime(delivery.cursor.updated_ts)}</Descriptions.Item>
        </Descriptions>
      )}
      <div>
        <div className="mb-2 text-sky-muted text-sm">{t("clients.deliveryTasks")}</div>
        <Table<DeliveryTask>
          rowKey="task_id"
          columns={columns}
          dataSource={delivery.tasks}
          size="small"
          pagination={false}
        />
      </div>
    </div>
  );
}

function OwnerTab({ detail }: { detail: ClientDetail }) {
  const { t } = useTranslation();
  const owner = detail.owner;
  if (!owner) return <Empty description={t("clients.noOwner")} />;
  return (
    <Descriptions column={1} size="small" bordered>
      <Descriptions.Item label={t("clients.clientId")}>
        <Text className="font-mono">{owner.client_id}</Text>
      </Descriptions.Item>
      <Descriptions.Item label={t("clients.ownerNode")}>{owner.node_id}</Descriptions.Item>
      <Descriptions.Item label={t("clients.ownerOnline")}>
        {owner.online ? <Tag color="green">{t("common.online")}</Tag> : <Tag>{t("common.offline")}</Tag>}
      </Descriptions.Item>
    </Descriptions>
  );
}
