import { useQuery } from "@tanstack/react-query";
import { Empty, Input, Table, Tooltip, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { listRetainMessages } from "../api/console";
import type { RetainItem } from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert } from "../components/QueryFeedback";
import { formatBytes, formatNano } from "../lib/format";
import { useDebounced } from "../lib/useDebounced";

const { Text } = Typography;

export default function RetainPage() {
  const { t } = useTranslation();
  const [filter, setFilter] = useState("");
  const debounced = useDebounced(filter, 300);

  const query = useQuery({
    queryKey: ["retain", debounced],
    queryFn: () => listRetainMessages({ topic_filter: debounced || undefined, limit: 500 }),
    refetchInterval: 30000,
  });

  const columns: ColumnsType<RetainItem> = [
    { title: t("retain.topic"), dataIndex: "topic", key: "topic", render: (v: string) => <Text className="font-mono text-sm">{v}</Text> },
    { title: t("retain.qos"), dataIndex: "qos", key: "qos", align: "right" },
    {
      title: t("retain.payloadBytes"),
      dataIndex: "payload_bytes",
      key: "payload_bytes",
      align: "right",
      render: (v: number) => formatBytes(v),
    },
    {
      title: t("retain.payloadPreview"),
      dataIndex: "payload_preview",
      key: "payload_preview",
      ellipsis: true,
      render: (v?: string) =>
        v ? (
          <Tooltip title={v}>
            <Text className="font-mono text-xs">{v}</Text>
          </Tooltip>
        ) : (
          "-"
        ),
    },
    {
      title: t("retain.publisher"),
      dataIndex: "publisher_client_id",
      key: "publisher_client_id",
      render: (v?: string) => <Text className="font-mono text-sm">{v || "-"}</Text>,
    },
    {
      title: t("retain.createdAt"),
      dataIndex: "created_at_unix_nano",
      key: "created_at_unix_nano",
      render: (v?: number) => formatNano(v),
    },
    {
      title: t("retain.expiredAt"),
      dataIndex: "expired_at_unix_nano",
      key: "expired_at_unix_nano",
      render: (v?: number) => formatNano(v),
    },
  ];

  return (
    <div className="space-y-4">
      <PageHeader
        title={t("retain.title")}
        subtitle={t("retain.subtitle")}
        extra={
          <Input.Search
            allowClear
            placeholder={t("retain.topicFilter")}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            style={{ width: 280 }}
            className="font-mono"
          />
        }
      />
      {query.isError ? (
        <ErrorAlert error={query.error} />
      ) : (
        <Table<RetainItem>
          rowKey="topic"
          columns={columns}
          dataSource={query.data?.items ?? []}
          loading={query.isLoading}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          locale={{ emptyText: <Empty description={t("retain.empty")} /> }}
        />
      )}
    </div>
  );
}
