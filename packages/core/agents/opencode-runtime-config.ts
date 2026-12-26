export function opencodeRuntimeMode(config: unknown): string {
  if (!config || typeof config !== "object" || !("mode" in config)) return "";
  return typeof config.mode === "string" ? config.mode.trim() : "";
}

export function withOpencodeRuntimeMode(
  config: Record<string, unknown>,
  mode: string,
): Record<string, unknown> {
  const next = { ...config };
  const value = mode.trim();
  if (value) next.mode = value;
  else delete next.mode;
  return next;
}
