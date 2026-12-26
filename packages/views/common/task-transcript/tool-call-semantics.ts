export type ToolCallSemantics =
  | { kind: "skill"; name: string; identity: string; source: "tool" | "file" }
  | { kind: "mcp"; server: string; tool: string; identity: string };

export interface ToolCallEvent {
  input?: Record<string, unknown>;
  details_hidden?: boolean;
  detailsHidden?: boolean;
}

export interface ToolCallLabels {
  skill: (name: string) => string;
  mcp: (server: string, tool: string) => string;
}

const DEFAULT_LABELS: ToolCallLabels = {
  skill: (name) => `Skill · ${name}`,
  mcp: (server, tool) => `MCP · ${server} / ${tool}`,
};

function text(value: unknown): string | null {
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  return trimmed || null;
}

function skill(name: string, source: "tool" | "file" = "tool"): ToolCallSemantics {
  return { kind: "skill", name, identity: JSON.stringify(["skill", name]), source };
}

function mcp(server: string, tool: string): ToolCallSemantics {
  return { kind: "mcp", server, tool, identity: JSON.stringify(["mcp", server, tool]) };
}

export function toolCallLabel(
  call: ToolCallSemantics,
  labels: ToolCallLabels = DEFAULT_LABELS,
): string {
  return call.kind === "skill" ? labels.skill(call.name) : labels.mcp(call.server, call.tool);
}

const LABEL_TARGET_SENTINEL = "\u0000";

/** Derive the compact badge from the localized label without duplicating locale keys. */
export function toolCallBadge(
  call: ToolCallSemantics,
  labels: ToolCallLabels = DEFAULT_LABELS,
): string {
  const template = call.kind === "skill"
    ? labels.skill(LABEL_TARGET_SENTINEL)
    : labels.mcp(call.server, LABEL_TARGET_SENTINEL);
  const [rawPrefix = ""] = template.split(LABEL_TARGET_SENTINEL);
  const prefix = rawPrefix.trim();
  const tokens = prefix.split(" ");
  return tokens.length > 1 ? tokens.slice(0, -1).join(" ") : prefix;
}

/** Withheld events may contribute their protocol tool name, never their payload. */
export function toolCallDetailsHidden(
  ...items: (ToolCallEvent | undefined)[]
): boolean {
  return items.some((item) => item?.details_hidden === true || item?.detailsHidden === true);
}

export function resolveToolCallEvent(
  tool: string | undefined,
  item: ToolCallEvent | undefined,
  detailsHidden = false,
): ToolCallSemantics | null {
  const hidden = detailsHidden || toolCallDetailsHidden(item);
  return resolveToolCall(tool, hidden ? undefined : item?.input);
}

const READ_FILE_TOOLS: Record<string, true> = {
  read: true,
  read_file: true,
  view_file: true,
};

// Codex records an MCP call as `server` plus the target's `arguments`; the
// mcpToolCall envelope also names its `tool`. Any other top-level key makes
// `server` an ordinary business argument rather than protocol evidence.
function isMcpInput(input: Record<string, unknown> | undefined, envelope: boolean): boolean {
  return Object.keys(input ?? {}).every((key) =>
    key === "server" || key === "arguments" || (envelope && key === "tool"),
  );
}

function skillFromReadPath(input: Record<string, unknown> | undefined): ToolCallSemantics | null {
  const path = text(input?.file_path) ?? text(input?.path);
  if (!path) return null;
  const segments = path.replaceAll("\\", "/").split("/");
  if (segments.length < 3) return null;
  const file = segments[segments.length - 1];
  const name = text(segments[segments.length - 2]);
  const parent = segments[segments.length - 3];
  return file === "SKILL.md" && parent === "skills" && name ? skill(name, "file") : null;
}

/** Resolve only provider-native shapes that identify a Skill or MCP target exactly. */
export function resolveToolCall(
  tool: string | undefined,
  input: Record<string, unknown> | undefined,
): ToolCallSemantics | null {
  const rawTool = text(tool);
  if (!rawTool) return null;

  if (rawTool.startsWith("mcp__")) {
    const remainder = rawTool.slice("mcp__".length);
    const separator = remainder.indexOf("__");
    if (separator < 0) return null;
    const server = text(remainder.slice(0, separator));
    const target = text(remainder.slice(separator + 2));
    return server && target ? mcp(server, target) : null;
  }

  // Explicit structured MCP evidence outranks a colliding local tool name.
  const server = text(input?.server);
  const envelope = rawTool === "mcpToolCall";
  if (server && isMcpInput(input, envelope)) {
    const target = envelope ? text(input?.tool) : rawTool;
    return target ? mcp(server, target) : null;
  }

  if (rawTool === "Skill") {
    const name = text(input?.skill);
    return name ? skill(name) : null;
  }

  if (rawTool === "call_mcp_tool") {
    const serverName = text(input?.ServerName);
    const target = text(input?.ToolName);
    return serverName && target ? mcp(serverName, target) : null;
  }

  if (READ_FILE_TOOLS[rawTool.toLowerCase()]) return skillFromReadPath(input);
  return null;
}

/** Avoid repeating the target already carried by the compact call label. */
export function toolCallDetail(
  call: ToolCallSemantics,
  summary: string,
  labels: ToolCallLabels = DEFAULT_LABELS,
): string {
  if (
    summary === toolCallLabel(call, labels) ||
    (call.kind === "skill" && summary === call.name) ||
    (call.kind === "mcp" && (
      summary === call.server ||
      summary === call.tool ||
      summary === `${call.server} / ${call.tool}`
    ))
  ) return "";
  return summary;
}

export function toolCallText(
  call: ToolCallSemantics,
  summary: string,
  labels: ToolCallLabels = DEFAULT_LABELS,
): string {
  const detail = toolCallDetail(call, summary, labels);
  return detail ? `${toolCallLabel(call, labels)} · ${detail}` : toolCallLabel(call, labels);
}

function mcpArguments(input: Record<string, unknown> | undefined): Record<string, unknown> | undefined {
  for (const value of [input?.arguments, input?.Arguments]) {
    if (value && typeof value === "object" && !Array.isArray(value)) {
      return value as Record<string, unknown>;
    }
  }
  return undefined;
}

/** Summarize visible arguments without repeating the target or opening withheld input. */
export function toolCallEventSummary(
  call: ToolCallSemantics | null,
  item: ToolCallEvent | undefined,
  detailsHidden: boolean,
  summarize: (input: Record<string, unknown> | undefined) => string,
  labels: ToolCallLabels = DEFAULT_LABELS,
): string {
  if (detailsHidden || toolCallDetailsHidden(item)) return "";
  if (!call) return summarize(item?.input);
  if (call.kind === "skill" && call.source === "file") return "";
  const input = item?.input;
  const visibleInput = call.kind === "skill" && input
    ? Object.fromEntries(Object.entries(input).filter(([key]) => key !== "skill"))
    : call.kind === "mcp"
      ? mcpArguments(input) ?? input
      : input;
  const summary = summarize(visibleInput);
  return toolCallDetail(call, summary, labels);
}
