import { LockOutlined, UserOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Form, Input, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { encodeBasic } from "../api/client";
import { useAuth } from "../auth/AuthContext";
import LanguageSwitcher from "../components/LanguageSwitcher";

const { Title, Paragraph } = Typography;

const apiBase = import.meta.env.VITE_API_BASE_URL ?? "";

type FormValues = { username: string; password: string };

export default function LoginPage() {
  const { login } = useAuth();
  const { t } = useTranslation();
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const onFinish = async (values: FormValues) => {
    setSubmitting(true);
    setError(null);
    const basic = encodeBasic(values.username, values.password);
    try {
      const response = await fetch(`${apiBase}/api/v1/console/summary`, {
        headers: { Authorization: `Basic ${basic}` },
        credentials: "include",
      });
      if (response.status === 401 || response.status === 403) {
        setError(t("login.invalid"));
        return;
      }
      if (!response.ok) {
        setError(t("login.failed"));
        return;
      }
      login(values.username, values.password);
    } catch {
      setError(t("login.unreachable"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center bg-sky-bg p-4">
      <div className="absolute right-6 top-6">
        <LanguageSwitcher />
      </div>
      <Card className="w-full max-w-md shadow-sm border-sky-border">
        <div className="mb-6">
          <span className="inline-flex rounded-full bg-sky-primary px-3 py-1 text-xs font-bold text-white">
            SkyTree
          </span>
          <Title level={3} className="!mt-4 !mb-1">
            {t("login.title")}
          </Title>
          <Paragraph type="secondary" className="!mb-0">
            {t("login.subtitle")}
          </Paragraph>
        </div>
        {error && (
          <Alert type="error" showIcon message={error} className="!mb-4" />
        )}
        <Form<FormValues> layout="vertical" onFinish={onFinish} requiredMark={false}>
          <Form.Item
            label={t("login.username")}
            name="username"
            rules={[{ required: true, message: t("login.usernameRequired") }]}
          >
            <Input prefix={<UserOutlined />} size="large" autoComplete="username" />
          </Form.Item>
          <Form.Item
            label={t("login.password")}
            name="password"
            rules={[{ required: true, message: t("login.passwordRequired") }]}
          >
            <Input.Password
              prefix={<LockOutlined />}
              size="large"
              autoComplete="current-password"
            />
          </Form.Item>
          <Button
            type="primary"
            htmlType="submit"
            size="large"
            block
            loading={submitting}
          >
            {t("login.signIn")}
          </Button>
        </Form>
      </Card>
    </div>
  );
}
