import { App as AntApp, ConfigProvider } from "antd";
import enUS from "antd/locale/en_US";
import zhCN from "antd/locale/zh_CN";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { AuthProvider, useAuth } from "./auth/AuthContext";
import ErrorBoundary from "./components/ErrorBoundary";
import ConsoleLayout from "./layout/ConsoleLayout";
import ClientsPage from "./pages/ClientsPage";
import ClusterPage from "./pages/ClusterPage";
import LoginPage from "./pages/LoginPage";
import NotFoundPage from "./pages/NotFoundPage";
import OverviewPage from "./pages/OverviewPage";
import RetainPage from "./pages/RetainPage";
import SubscriptionsPage from "./pages/SubscriptionsPage";
import WillDelayPage from "./pages/WillDelayPage";
import { skyTreeTheme } from "./theme/antdTheme";

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } },
});

function ProtectedRoutes() {
  const { credentials } = useAuth();
  if (!credentials) return <Navigate to="/login" replace />;
  return (
    <Routes>
      <Route element={<ConsoleLayout />}>
        <Route index element={<OverviewPage />} />
        <Route path="clients" element={<ClientsPage />} />
        <Route path="subscriptions" element={<SubscriptionsPage />} />
        <Route path="retain" element={<RetainPage />} />
        <Route path="will-delay" element={<WillDelayPage />} />
        <Route path="cluster" element={<ClusterPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}

function LoginGate() {
  const { credentials } = useAuth();
  if (credentials) return <Navigate to="/" replace />;
  return <LoginPage />;
}

export default function App() {
  const { i18n } = useTranslation();
  const antdLocale = i18n.resolvedLanguage === "en" ? enUS : zhCN;
  return (
    <ConfigProvider theme={skyTreeTheme} locale={antdLocale}>
      <AntApp>
        <ErrorBoundary>
          <QueryClientProvider client={queryClient}>
            <AuthProvider>
              <BrowserRouter basename="/console">
                <Routes>
                  <Route path="/login" element={<LoginGate />} />
                  <Route path="/*" element={<ProtectedRoutes />} />
                </Routes>
              </BrowserRouter>
            </AuthProvider>
          </QueryClientProvider>
        </ErrorBoundary>
      </AntApp>
    </ConfigProvider>
  );
}
