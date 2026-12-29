import {
  ApiOutlined,
  ClockCircleOutlined,
  ClusterOutlined,
  DashboardOutlined,
  LogoutOutlined,
  PushpinOutlined,
  ShareAltOutlined,
} from "@ant-design/icons";
import { useQuery } from "@tanstack/react-query";
import { Breadcrumb, Dropdown, Layout, Menu } from "antd";
import { useTranslation } from "react-i18next";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import { fetchHealth } from "../api/client";
import { useAuth } from "../auth/AuthContext";
import LanguageSwitcher from "../components/LanguageSwitcher";
import { StatusBadge } from "../components/StatusBadge";

const { Header, Sider, Content } = Layout;

export default function ConsoleLayout() {
  const { credentials, logout } = useAuth();
  const location = useLocation();
  const navigate = useNavigate();
  const { t } = useTranslation();

  const navItems = [
    { key: "/", label: t("nav.overview"), icon: <DashboardOutlined /> },
    { key: "/clients", label: t("nav.clients"), icon: <ApiOutlined /> },
    { key: "/subscriptions", label: t("nav.subscriptions"), icon: <ShareAltOutlined /> },
    { key: "/retain", label: t("nav.retain"), icon: <PushpinOutlined /> },
    { key: "/will-delay", label: t("nav.willDelay"), icon: <ClockCircleOutlined /> },
    { key: "/cluster", label: t("nav.cluster"), icon: <ClusterOutlined /> },
  ];

  const titles: Record<string, string> = {
    "/": t("nav.overview"),
    "/clients": t("nav.clients"),
    "/subscriptions": t("nav.subscriptions"),
    "/retain": t("nav.retain"),
    "/will-delay": t("nav.willDelay"),
    "/cluster": t("nav.cluster"),
  };

  const selectedKey =
    navItems
      .map((item) => item.key)
      .filter((key) => key !== "/" && location.pathname.startsWith(key))
      .sort((a, b) => b.length - a.length)[0] ?? "/";

  const { data: health } = useQuery({
    queryKey: ["health"],
    queryFn: fetchHealth,
    refetchInterval: 10000,
    retry: false,
  });

  const connectionTone =
    health == null
      ? "neutral"
      : health.status === "ok" || health.status === "healthy"
        ? "success"
        : "error";
  const connectionText =
    health == null
      ? t("layout.checking")
      : connectionTone === "success"
        ? t("layout.connected")
        : t("layout.disconnected");

  return (
    <Layout className="min-h-screen">
      <Sider width={240} className="!bg-white border-r border-sky-border">
        <div className="px-5 py-6 border-b border-sky-border">
          <span className="inline-flex rounded-full bg-sky-primary px-3 py-1 text-xs font-bold text-white">
            {t("layout.brand")}
          </span>
          <div className="mt-3 text-sm text-sky-muted leading-relaxed">
            {t("layout.subtitle")}
          </div>
        </div>
        <Menu
          mode="inline"
          selectedKeys={[selectedKey]}
          items={navItems.map((item) => ({
            ...item,
            onClick: () => navigate(item.key),
          }))}
          className="border-none px-2 pt-2"
        />
      </Sider>
      <Layout>
        <Header className="!bg-white !px-6 flex items-center justify-between border-b border-sky-border h-16">
          <Breadcrumb
            items={[
              { title: t("common.console") },
              { title: titles[selectedKey] ?? t("common.page") },
            ]}
          />
          <div className="flex items-center gap-4">
            <StatusBadge tone={connectionTone} text={connectionText} />
            <LanguageSwitcher />
            <Dropdown
              menu={{
                items: [
                  { key: "user", label: credentials?.username, disabled: true },
                  { type: "divider" },
                  {
                    key: "logout",
                    icon: <LogoutOutlined />,
                    label: t("layout.logout"),
                    onClick: logout,
                  },
                ],
              }}
            >
              <button
                type="button"
                className="rounded-full bg-sky-primary-subtle px-3 py-1 text-sm font-medium text-sky-primary-hover cursor-pointer border-0"
              >
                {credentials?.username ?? "admin"}
              </button>
            </Dropdown>
          </div>
        </Header>
        <Content className="p-6 bg-sky-bg min-h-[calc(100vh-64px)]">
          <Outlet />
        </Content>
      </Layout>
    </Layout>
  );
}
