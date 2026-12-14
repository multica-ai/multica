export const CLI_TOOL_LARK_CLI = "lark-cli";

export type RuntimeCLIToolState =
  | "not_installed"
  | "downloading"
  | "verifying"
  | "ready"
  | "failed";

export interface RuntimeCLIToolStatus {
  status: RuntimeCLIToolState;
  version?: string;
  source?: string;
  step?: string;
  error?: string;
  updated_at?: string;
}

export const LARK_CLI_MANUAL_COMMAND =
  "MULTICA_LARK_CLI_DOWNLOAD_BASE_URL=https://registry.npmmirror.com/-/binary/lark-cli multica daemon ensure-lark-cli";

const VALID_STATES: ReadonlySet<string> = new Set([
  "not_installed",
  "downloading",
  "verifying",
  "ready",
  "failed",
]);

function readOptionalString(obj: Record<string, unknown>, key: string): string | undefined {
  const value = obj[key];
  return typeof value === "string" && value.trim() !== "" ? value.trim() : undefined;
}

/**
 * Extracts a daemon-reported companion CLI tool status from `runtime.metadata.cli_tools`.
 * Returns null for older daemons that do not report `cli_tools` yet.
 */
export function getRuntimeCLIToolStatus(
  metadata: Record<string, unknown> | null | undefined,
  tool: string = CLI_TOOL_LARK_CLI,
): RuntimeCLIToolStatus | null {
  if (!metadata || typeof metadata !== "object") return null;
  const tools = metadata.cli_tools;
  if (!tools || typeof tools !== "object" || Array.isArray(tools)) return null;
  const raw = (tools as Record<string, unknown>)[tool];
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const entry = raw as Record<string, unknown>;
  const status = typeof entry.status === "string" ? entry.status : "";
  if (!VALID_STATES.has(status)) return null;
  return {
    status: status as RuntimeCLIToolState,
    version: readOptionalString(entry, "version"),
    source: readOptionalString(entry, "source"),
    step: readOptionalString(entry, "step"),
    error: readOptionalString(entry, "error"),
    updated_at: readOptionalString(entry, "updated_at"),
  };
}
