import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import {
  clearCredentials,
  encodeBasic,
  loadCredentials,
  saveCredentials,
  type Credentials,
} from "../api/client";

type AuthContextValue = {
  credentials: Credentials | null;
  login: (username: string, password: string) => void;
  logout: () => void;
};

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [credentials, setCredentials] = useState<Credentials | null>(() =>
    loadCredentials(),
  );

  const value = useMemo<AuthContextValue>(
    () => ({
      credentials,
      login: (username, password) => {
        const next: Credentials = {
          username,
          basic: encodeBasic(username, password),
        };
        saveCredentials(next);
        setCredentials(next);
      },
      logout: () => {
        clearCredentials();
        setCredentials(null);
      },
    }),
    [credentials],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used within AuthProvider");
  return ctx;
}
