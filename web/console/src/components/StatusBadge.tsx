import { Badge } from "antd";

type Tone = "success" | "warning" | "error" | "neutral";

const toneColor: Record<Tone, string> = {
  success: "#10B981",
  warning: "#F59E0B",
  error: "#EF4444",
  neutral: "#94A3B8",
};

export function StatusBadge({ tone, text }: { tone: Tone; text: string }) {
  return <Badge color={toneColor[tone]} text={text} />;
}

// Maps backend health/status strings to one of the four semantic tones,
// deliberately avoiding rainbow colors (ui-design-brain rule).
export function healthTone(status?: string): Tone {
  switch ((status ?? "").toLowerCase()) {
    case "healthy":
    case "running":
    case "ready":
    case "ok":
      return "success";
    case "unhealthy":
    case "error":
    case "failed":
      return "error";
    case "joining":
    case "pending":
    case "degraded":
      return "warning";
    default:
      return "neutral";
  }
}
