"use client";

import { useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { ThinkingSpinner } from "./thinking-spinner";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import type { AgentAvailability } from "@multica/core/agents";
import type { ChatPendingTask, TaskMessagePayload } from "@multica/core/types";
import { formatElapsedSecs } from "../lib/format";
import { useT } from "../../i18n";

export interface TaskStatusPillStageOverrides {
  /** Override for queued / starting_up while waiting for a kickoff lead to pick up. */
  waiting?: string;
  /** Override for initial thinking stage before first output or tool call. */
  thinking?: string;
}

interface Props {
  /** Server-authoritative pending-task snapshot (`created_at` anchors the timer). */
  pendingTask: ChatPendingTask;
  /** Live task-message stream — the latest non-error entry decides the running-stage label. */
  taskMessages: readonly TaskMessagePayload[];
  /** Resolved presence; pass `undefined` to suppress availability hints. */
  availability: AgentAvailability | undefined;
  /** Optional stage label overrides (e.g. Project Lead kickoff copy). */
  stageLabelOverrides?: TaskStatusPillStageOverrides;
}

interface Stage {
  label: string;
  static?: boolean;
}

type StageKey =
  | "offline"
  | "reconnecting"
  | "retrying"
  | "queued"
  | "waiting_local_directory"
  | "starting_up"
  | "thinking"
  | "typing";

type ToolKey =
  | "running_command"
  | "reading_files"
  | "searching_code"
  | "making_edits"
  | "searching_web"
  | "fallback";

// Unified regex-based tool classification covering Claude, Codex, Gemini/Agy,
// and MCP tool naming conventions. Unknown tools fall back to "Working".
export function classifyToolKey(toolName: string | undefined): ToolKey {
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

// Pure stage decision returning translation keys. The hook below maps these
// keys into localized labels — keeping the decision pure makes it easy to
// follow the priority rules without translation noise.
export function pickStageKeys(
  status: string | undefined,
  taskMessages: readonly TaskMessagePayload[],
  availability: AgentAvailability | undefined,
): {
  stageKey: StageKey;
  toolKey?: ToolKey;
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
  // pinned to a path that another task currently owns. The daemon publishes
  // this status string when it dequeues a task but can't acquire the path
  // lock; the renderer surfaces a dedicated label so the user understands
  // why a queued task isn't moving.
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
  let latest: TaskMessagePayload | null = null;
  for (let i = taskMessages.length - 1; i >= 0; i--) {
    const m = taskMessages[i];
    if (m && m.type !== "error" && m.type !== "tool_result") {
      latest = m;
      break;
    }
  }

  if (!latest) return { stageKey: "thinking" };
  if (latest.type === "thinking") return { stageKey: "thinking" };
  if (latest.type === "text") return { stageKey: "typing" };
  if (latest.type === "tool_use") {
    const toolKey = classifyToolKey(latest.tool);
    // tool_use is technically still "thinking + tool" — surface the tool
    // label in the toolKey channel; main stage label uses the tool one.
    return { stageKey: "thinking", toolKey };
  }
  return { stageKey: "thinking" };
}

export function effectiveTaskStatus(
  status: string | undefined,
  taskMessages: readonly TaskMessagePayload[],
): string | undefined {
  // A retry keeps the task's earlier stream history. Deferred is the newer,
  // server-authoritative state and must win over that stale running evidence.
  if (status === "deferred") return status;
  return taskMessages.length > 0 ? "running" : status;
}

function useResolveStage(): (
  status: string | undefined,
  taskMessages: readonly TaskMessagePayload[],
  availability: AgentAvailability | undefined,
  waitReason?: string,
  overrides?: TaskStatusPillStageOverrides,
) => Stage {
  const { t } = useT("chat");
  return (status, taskMessages, availability, waitReason, overrides) => {
    const decision = pickStageKeys(status, taskMessages, availability);
    if (decision.toolKey) {
      return {
        label: t(($) => $.status_pill.tools[decision.toolKey!]),
      };
    }
    // A parked task that names what it is parked on turns an unexplained wait
    // into an actionable one: the user can see it is a sibling task, not a
    // hung agent, and decide whether cancelling is worth it. Older servers send
    // no reason, so the bare label has to stay reachable.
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

export function TaskStatusPill({
  pendingTask,
  taskMessages,
  availability,
  stageLabelOverrides,
}: Props) {
  const resolveStage = useResolveStage();
  const reduceMotion = useReducedMotion();
  // Anchor: locked on first render. Once set we never reassign — otherwise
  // the timer would visibly snap backwards when an optimistic-seeded
  // `Date.now()` anchor is later replaced by a server-side created_at that
  // happened a few hundred ms earlier. Monotonic elapsed > strict accuracy.
  const anchorRef = useRef<number | null>(null);
  if (anchorRef.current === null) {
    if (pendingTask.created_at) {
      const t = Date.parse(pendingTask.created_at);
      anchorRef.current = Number.isFinite(t) ? t : Date.now();
    } else {
      anchorRef.current = Date.now();
    }
  }
  const anchor = anchorRef.current;

  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);

  // Effective status — streamed messages prove a task has started, except
  // when the server has since moved that same task into retry backoff.
  const status = effectiveTaskStatus(pendingTask.status, taskMessages);
  const elapsedSecs = Math.max(0, Math.floor((now - anchor) / 1000));
  // Read the reason only when the effective status is still the waiting one:
  // streamed messages can promote a cached waiting task to "running" locally
  // before the next server payload clears the stored text.
  const stage = resolveStage(
    status,
    taskMessages,
    availability,
    status === "waiting_local_directory" ? pendingTask.wait_reason : undefined,
    stageLabelOverrides,
  );

  return (
    <div
      className="flex items-center gap-1.5 px-1 text-caption text-muted-foreground"
      aria-live="polite"
    >
      {!stage.static && (
        <ThinkingSpinner size={14} />
      )}
      <span className="inline-flex min-w-0 items-center truncate">
        <AnimatePresence mode="wait" initial={false}>
          <motion.span
            key={stage.label}
            initial={reduceMotion ? false : { opacity: 0, y: 4 }}
            animate={{
              opacity: 1,
              y: 0,
              transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
            }}
            exit={{
              opacity: 0,
              y: reduceMotion ? 0 : -4,
              transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }}
            className="inline-flex min-w-0 truncate"
          >
            <ShimmerText active={!stage.static}>
              {stage.label}
            </ShimmerText>
          </motion.span>
        </AnimatePresence>
        <span aria-hidden="true" className="mx-1 shrink-0 text-faint-foreground">·</span>
        <span className="shrink-0 opacity-70 tabular-nums">{formatElapsedSecs(elapsedSecs)}</span>
      </span>
    </div>
  );
}
