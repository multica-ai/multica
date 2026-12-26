import type { AgentAvailability } from "@multica/core/agents";
import { detectTelepathyToolCall } from "@multica/core/telepathy";
import type { TaskMessagePayload } from "@multica/core/types";
import { useT } from "../../i18n";

export interface TaskStatusPillStageOverrides {
  /** Override for queued / starting_up while waiting for a kickoff lead to pick up. */
  waiting?: string;
  /** Override for initial thinking stage before first output or tool call. */
  thinking?: string;
}

export interface ChatResolvedStage {
  label: string;
  static?: boolean;
}

export type ChatStageKey =
  | "offline"
  | "reconnecting"
  | "retrying"
  | "queued"
  | "waiting_local_directory"
  | "starting_up"
  | "thinking"
  | "typing";

export type ChatToolKey =
  | "running_command"
  | "reading_files"
  | "searching_code"
  | "making_edits"
  | "searching_web"
  | "telepathy_send"
  | "telepathy_wait"
  | "fallback";

/**
 * Unified regex-based tool classification covering Claude, Codex, Gemini/Agy,
 * and MCP tool naming conventions. Unknown tools fall back to "Working".
 */
export function classifyToolKey(toolName: string | undefined): ChatToolKey {
  const name = (toolName ?? "").trim().toLowerCase();
  if (!name) return "fallback";
  if (/(?:^|[_.:/-])(web_?search|web_?fetch|search_?web|read_?url|fetch_?url|browse)/.test(name)) {
    return "searching_web";
  }
  if (/(?:^|[_.:/-])(bash|shell|exec|exec_?command|run_?command|terminal|cmd|command_status)/.test(name)) {
    return "running_command";
  }
  if (/(?:^|[_.:/-])(write|edit|multi_?edit|patch|apply_?patch|replace|create_?file|delete_?file)/.test(name)) {
    return "making_edits";
  }
  if (/(?:^|[_.:/-])(grep|search|find_?by_?name|ripgrep|rg|code_?search)/.test(name)) {
    return "searching_code";
  }
  if (/(?:^|[_.:/-])(read|view_?file|glob|list_?dir|ls|cat|inspect|outline)/.test(name)) {
    return "reading_files";
  }
  return "fallback";
}

/**
 * Pure stage decision returning translation keys. Keeping the decision pure
 * makes it easy to follow priority rules without translation noise.
 */
export function pickStageKeys(
  status: string | undefined,
  taskMessages: readonly Partial<TaskMessagePayload>[],
  availability: AgentAvailability | undefined,
): {
  stageKey: ChatStageKey;
  toolKey?: ChatToolKey;
  static?: boolean;
  needsWaitReason?: boolean;
} {
  // A deferred chat task is an older turn waiting for its retry backoff, not
  // active model work. Keep this ahead of availability hints so the specific
  // retry state never degrades to a misleading queued/thinking label.
  if (status === "deferred") return { stageKey: "retrying" };
  if (
    (status === "queued" || status === "dispatched") &&
    availability === "offline"
  ) {
    return { stageKey: "offline", static: true };
  }
  if (
    (status === "queued" || status === "dispatched") &&
    availability === "unstable"
  ) {
    return { stageKey: "reconnecting" };
  }
  // Daemon-emitted hold state for the local_directory flow: the project is
  // pinned to a path that another task currently owns.
  if (status === "waiting_local_directory") {
    return {
      stageKey: "waiting_local_directory",
      static: true,
      needsWaitReason: true,
    };
  }
  if (status === "queued") return { stageKey: "queued" };
  if (status === "dispatched") return { stageKey: "starting_up" };

  // running: latest meaningful message decides the label.
  let latest: Partial<TaskMessagePayload> | null = null;
  let answered = false;
  for (let i = taskMessages.length - 1; i >= 0; i--) {
    const m = taskMessages[i];
    if (m && m.type !== "error" && m.type !== "tool_result") {
      latest = m;
      break;
    }
    if (m?.type === "tool_result") answered = true;
  }

  if (!latest) return { stageKey: "thinking" };
  if (latest.type === "thinking") return { stageKey: "thinking" };
  if (latest.type === "text") return { stageKey: "typing" };
  if (latest.type === "tool_use") {
    // A Telepathy message reaches the person, so it never reads as a command
    // or a tool call; a wait holds for their reply until its result is in.
    const telepathy = detectTelepathyToolCall(latest.tool, latest.input);
    if (telepathy) {
      if (answered) return { stageKey: "thinking" };
      return {
        stageKey: "thinking",
        toolKey: telepathy.waits ? "telepathy_wait" : "telepathy_send",
      };
    }
    const toolKey = classifyToolKey(latest.tool);
    return { stageKey: "thinking", toolKey };
  }
  return { stageKey: "thinking" };
}

export function effectiveTaskStatus(
  status: string | undefined,
  taskMessages: readonly Partial<TaskMessagePayload>[],
): string | undefined {
  // A retry keeps the task's earlier stream history. Deferred is the newer,
  // server-authoritative state and must win over that stale running evidence.
  if (status === "deferred") return status;
  return taskMessages.length > 0 ? "running" : status;
}

export function useResolveChatStage(): (
  status: string | undefined,
  taskMessages: readonly Partial<TaskMessagePayload>[],
  availability: AgentAvailability | undefined,
  waitReason?: string,
  overrides?: TaskStatusPillStageOverrides,
) => ChatResolvedStage {
  const { t } = useT("chat");
  return (status, taskMessages, availability, waitReason, overrides) => {
    const decision = pickStageKeys(status, taskMessages, availability);
    if (decision.toolKey) {
      return {
        label: t(($) => $.status_pill.tools[decision.toolKey!]),
      };
    }
    const reason = waitReason?.trim();
    if (decision.needsWaitReason && reason) {
      return {
        label: t(($) => $.status_pill.stages.waiting_local_directory_reason, {
          reason,
        }),
        static: decision.static,
      };
    }
    if (
      (decision.stageKey === "queued" || decision.stageKey === "starting_up") &&
      overrides?.waiting
    ) {
      return { label: overrides.waiting, static: decision.static };
    }
    if (decision.stageKey === "thinking" && overrides?.thinking) {
      return { label: overrides.thinking, static: decision.static };
    }
    return {
      label: t(($) => $.status_pill.stages[decision.stageKey]),
      static: decision.static,
    };
  };
}
