const CREDENTIALS_KEY = "skytree.console.credentials";

export type Credentials = {
  username: string;
  basic: string;
};

export class ApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export function encodeBasic(username: string, password: string): string {
  return btoa(`${username}:${password}`);
}

export function loadCredentials(): Credentials | null {
  try {
    const raw = localStorage.getItem(CREDENTIALS_KEY);
    if (!raw) return null;
    return JSON.parse(raw) as Credentials;
  } catch {
    return null;
  }
}

export function saveCredentials(credentials: Credentials) {
  localStorage.setItem(CREDENTIALS_KEY, JSON.stringify(credentials));
}

export function clearCredentials() {
  localStorage.removeItem(CREDENTIALS_KEY);
}

// Same-origin in production (served under /console by the broker on :9526);
// in dev the Vite proxy forwards /api and /metrics to the broker.
const apiBase = import.meta.env.VITE_API_BASE_URL ?? "";

type Envelope<T> = {
  code?: number;
  msg?: string;
  success: boolean;
  data?: T;
};

export async function apiFetch<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const headers = new Headers(options.headers);
  if (options.body && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const credentials = loadCredentials();
  if (credentials) {
    headers.set("Authorization", `Basic ${credentials.basic}`);
  }

  let response: Response;
  try {
    response = await fetch(`${apiBase}${path}`, {
      ...options,
      headers,
      credentials: "include",
    });
  } catch {
    throw new ApiError("network_unreachable", 0);
  }

  const payload = (await response.json().catch(() => ({}))) as Envelope<T> & {
    error?: string;
  };

  if (!response.ok || payload.success === false) {
    const message =
      payload.msg || payload.error || `request_failed_${response.status}`;
    throw new ApiError(message, response.status);
  }

  return payload.data as T;
}

// Health probe is a plain JSON object (not wrapped in the envelope).
export async function fetchHealth(): Promise<{ status: string }> {
  const headers = new Headers();
  const credentials = loadCredentials();
  if (credentials) {
    headers.set("Authorization", `Basic ${credentials.basic}`);
  }
  const response = await fetch(`${apiBase}/health`, {
    headers,
    credentials: "include",
  });
  const payload = (await response.json().catch(() => ({}))) as {
    status?: string;
  };
  return { status: payload.status ?? (response.ok ? "ok" : "unavailable") };
}
