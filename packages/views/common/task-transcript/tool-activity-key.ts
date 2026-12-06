export type ToolKey =
  | "running_command"
  | "reading_files"
  | "searching_code"
  | "making_edits"
  | "searching_web"
  | "fallback";

// Tool slug → translation key. Unknown tools fall back to "Working".
const TOOL_KEY_BY_SLUG: Record<string, Exclude<ToolKey, "fallback">> = {
  bash: "running_command",
  exec: "running_command",
  read: "reading_files",
  glob: "reading_files",
  grep: "searching_code",
  write: "making_edits",
  edit: "making_edits",
  multi_edit: "making_edits",
  multiedit: "making_edits",
  web_search: "searching_web",
  websearch: "searching_web",
};

export function toolActivityKey(tool: string): ToolKey {
  return TOOL_KEY_BY_SLUG[tool.toLowerCase()] ?? "fallback";
}
