import { Typography } from "antd";
import type { ReactNode } from "react";

const { Title, Paragraph } = Typography;

export function PageHeader({
  title,
  subtitle,
  extra,
}: {
  title: string;
  subtitle?: string;
  extra?: ReactNode;
}) {
  return (
    <div className="mb-6 flex items-start justify-between gap-4">
      <div>
        <Title level={3} className="!mb-1">
          {title}
        </Title>
        {subtitle && (
          <Paragraph type="secondary" className="!mb-0">
            {subtitle}
          </Paragraph>
        )}
      </div>
      {extra && <div className="flex items-center gap-2">{extra}</div>}
    </div>
  );
}
