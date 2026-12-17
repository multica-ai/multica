/**
 * Shared Chat slash control-command parser — mirrors
 * `server/internal/util/chat_command.go` so Web, Desktop, Mobile, and the
 * backend agree on exact command recognition (first non-empty line,
 * case-sensitive, token-bounded).
 */

export type ChatControlCommandKind =
  | "compact"
  | "clear"
  | "new"
  | "plan"
  | "issue"
  | "help";

export interface ParsedChatControlCommand {
  kind: ChatControlCommandKind;
  args: string;
  title?: string;
  description?: string;
}

export const CHAT_CONTROL_COMMAND_ORDER: readonly ChatControlCommandKind[] = [
  "compact",
  "clear",
  "new",
  "plan",
  "issue",
  "help",
] as const;

const PREFIXES: readonly { prefix: string; kind: ChatControlCommandKind }[] = [
  { prefix: "/help", kind: "help" },
  { prefix: "/new", kind: "new" },
  { prefix: "/clear", kind: "clear" },
  { prefix: "/compact", kind: "compact" },
  { prefix: "/plan", kind: "plan" },
  { prefix: "/issue", kind: "issue" },
];

export function parseChatControlCommand(body: string): ParsedChatControlCommand | null {
  const lines = body.split("\n");
  const firstIdx = lines.findIndex((line) => line.trim() !== "");
  if (firstIdx === -1) return null;

  const trimmed = lines[firstIdx]!.replace(/^[ \t]+/, "");
  for (const spec of PREFIXES) {
    if (!trimmed.startsWith(spec.prefix)) continue;
    const rest = trimmed.slice(spec.prefix.length);
    if (rest.length > 0 && rest[0] !== " " && rest[0] !== "\t") {
      return null;
    }

    const firstLineArgs = rest.trim();
    const following =
      firstIdx + 1 < lines.length
        ? lines.slice(firstIdx + 1).join("\n").replace(/[ \t\n]+$/, "")
        : "";
    const parts: string[] = [];
    if (firstLineArgs) parts.push(firstLineArgs);
    if (following) parts.push(following);
    const args = parts.join("\n").replace(/[ \t\n]+$/, "");

    if (spec.kind === "issue") {
      return {
        kind: spec.kind,
        args,
        title: firstLineArgs,
        description: following.trim(),
      };
    }
    return { kind: spec.kind, args };
  }

  return null;
}

export function isChatControlCommand(body: string): boolean {
  return parseChatControlCommand(body) !== null;
}
