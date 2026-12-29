import { useQuery } from "@tanstack/react-query";
import { DatePicker, Empty, Table, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import type { Dayjs } from "dayjs";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { listDueWillDelayTasks } from "../api/console";
import type { WillDelayTask } from "../api/types";
import { PageHeader } from "../components/PageHeader";
import { ErrorAlert } from "../components/QueryFeedback";
import { formatMicro } from "../lib/format";

const { Text } = Typography;

export default function WillDelayPage() {
  const { t } = useTranslation();
  const [before, setBefore] = useState<Dayjs | null>(null);

  const beforeMicro = before ? before.valueOf() * 1000 : undefined;

  const query = useQuery({
    queryKey: ["will-delay", beforeMicro],
    queryFn: () => listDueWillDelayTasks({ before: beforeMicro, limit: 500 }),
    refetchInterval: 30000,
  });

  const columns: ColumnsType<WillDelayTask> = [
    {
      title: t("willDelay.clientId"),
      dataIndex: "client_id",
      key: "client_id",
      render: (v: string) => <Text className="font-mono">{v}</Text>,
    },
    {
      title: t("willDelay.scheduledAt"),
      dataIndex: "scheduled_at_unix_micro",
      key: "scheduled_at_unix_micro",
      render: (v: number) => formatMicro(v),
    },
    {
      title: t("willDelay.delaySeconds"),
      dataIndex: "scheduled_delay_seconds",
      key: "scheduled_delay_seconds",
      align: "right",
    },
  ];

  return (
    <div className="space-y-4">
      <PageHeader
        title={t("willDelay.title")}
        subtitle={t("willDelay.subtitle")}
        extra={
          <DatePicker
            showTime
            value={before}
            onChange={setBefore}
            placeholder={t("willDelay.before")}
          />
        }
      />
      {query.isError ? (
        <ErrorAlert error={query.error} />
      ) : (
        <Table<WillDelayTask>
          rowKey={(row) => `${row.client_id}-${row.scheduled_at_unix_micro}`}
          columns={columns}
          dataSource={query.data?.items ?? []}
          loading={query.isLoading}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          locale={{ emptyText: <Empty description={t("willDelay.empty")} /> }}
        />
      )}
    </div>
  );
}
