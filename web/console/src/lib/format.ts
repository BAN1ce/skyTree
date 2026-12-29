export function formatNano(unixNano?: number): string {
  if (!unixNano) return "-";
  return new Date(unixNano / 1e6).toLocaleString();
}

export function formatMicro(unixMicro?: number): string {
  if (!unixMicro) return "-";
  return new Date(unixMicro / 1e3).toLocaleString();
}

export function formatTime(value?: string): string {
  if (!value) return "-";
  const ts = new Date(value);
  if (Number.isNaN(ts.getTime()) || ts.getTime() <= 0) return "-";
  return ts.toLocaleString();
}

export function formatBytes(bytes?: number): string {
  if (bytes == null) return "-";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
