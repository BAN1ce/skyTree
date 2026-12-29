import { Alert, Skeleton } from "antd";
import { useTranslation } from "react-i18next";
import { ApiError } from "../api/client";

export function ErrorAlert({ error }: { error: unknown }) {
  const { t } = useTranslation();
  const message =
    error instanceof ApiError ? error.message : t("common.requestFailed");
  return <Alert type="error" showIcon message={t("common.requestFailed")} description={message} />;
}

export function LoadingSkeleton({ rows = 6 }: { rows?: number }) {
  return <Skeleton active paragraph={{ rows }} />;
}
