import type { ThemeConfig } from "antd";

export const skyTreeTheme: ThemeConfig = {
  token: {
    colorPrimary: "#0D9488",
    colorInfo: "#0D9488",
    colorSuccess: "#10B981",
    colorWarning: "#F59E0B",
    colorError: "#EF4444",
    colorBgLayout: "#F8FAFC",
    colorBgContainer: "#FFFFFF",
    colorText: "#0F172A",
    colorTextSecondary: "#64748B",
    colorBorder: "#E2E8F0",
    borderRadius: 10,
    fontFamily: '"Plus Jakarta Sans", system-ui, sans-serif',
    fontSize: 14,
  },
  components: {
    Layout: {
      siderBg: "#FFFFFF",
      headerBg: "#FFFFFF",
      bodyBg: "#F8FAFC",
    },
    Menu: {
      itemBorderRadius: 8,
      itemSelectedBg: "#CCFBF1",
      itemSelectedColor: "#0F766E",
      itemHoverBg: "#F0FDFA",
    },
    Button: {
      primaryShadow: "none",
    },
    Table: {
      headerBg: "#F8FAFC",
    },
  },
};
