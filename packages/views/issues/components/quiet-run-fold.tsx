"use client";

import { ChevronRight } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import { AgentAvatarStack } from "../../agents/components/agent-avatar-stack";
import { useT, useTimeAgo } from "../../i18n";
import type { CommentRun } from "./comment-runs";

/**
 * The one line a stretch of quiet runs folds into (MUL-10549). Open, the runs
 * and their activity render below it as usual, so it stays as their header.
 */
export function QuietRunFold({ runs, expanded, onToggle }: {
  runs: readonly CommentRun[];
  expanded: boolean;
  onToggle: () => void;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const timeAgo = useTimeAgo();
  const agentIds = [...new Set(runs.map((run) => run.task.agent_id))];
  const single = agentIds.length === 1;
  const endedAt = (run: CommentRun) => run.task.completed_at ?? run.task.created_at;
  const from = timeAgo(endedAt(runs[0]!));
  const to = timeAgo(endedAt(runs[runs.length - 1]!));
  return (
    <div className="pb-3 px-4 max-md:px-3" data-quiet-run-fold>
      <button
        type="button"
        aria-expanded={expanded}
        onClick={onToggle}
        className="flex max-w-full min-w-0 items-center gap-1.5 text-label text-muted-foreground transition-colors hover:text-foreground"
      >
        <ChevronRight
          className={cn(
            "h-3 w-3 shrink-0 transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
            expanded && "rotate-90",
          )}
        />
        <AgentAvatarStack agentIds={agentIds} size="xs" className="shrink-0" />
        <span className="min-w-0 truncate">
          {single && <span className="font-medium text-foreground">{getActorName("agent", agentIds[0]!)} </span>}
          {single
            ? t(($) => $.timeline.quiet_runs, { count: runs.length })
            : t(($) => $.timeline.quiet_runs_mixed, { count: runs.length })}
        </span>
        <span className="shrink-0 whitespace-nowrap">· {from === to ? from : `${from} – ${to}`}</span>
      </button>
    </div>
  );
}
