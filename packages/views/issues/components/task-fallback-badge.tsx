"use client";

import type { AgentTask } from "@multica/core/types";
import { RefreshCw } from "@multica/ui/icons";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { useT } from "../../i18n";
import { failureReasonLabel } from "../../agents/components/tabs/task-failure";

function resolveFallbackReasonText(
  reason: string | undefined,
  tAgents: ReturnType<typeof useT<"agents">>["t"],
): string | null {
  if (!reason) return null;
  if (reason === "primary_unavailable") {
    return tAgents(($) => $.fallback.reason_primary_unavailable);
  }
  if (reason === "primary_cooling_down") {
    return tAgents(($) => $.fallback.reason_primary_cooling_down);
  }
  return failureReasonLabel(reason, tAgents) ?? reason;
}

/**
 * Compact inline indicator surfaced when a task ran on a configured fallback
 * runtime/model instead of the agent's primary configuration.
 */
export function TaskFallbackBadge({ task }: { task: AgentTask }) {
  const { t } = useT("agents");
  if (!task.fallback_index || task.fallback_index <= 0) {
    return null;
  }

  const label = t(($) => $.fallback.badge_label, {
    index: task.fallback_index,
  });
  const reasonText = resolveFallbackReasonText(task.fallback_reason, t);
  const modelHint = task.model?.trim() ? task.model.trim() : null;

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            data-testid="task-fallback-badge"
            className="inline-flex shrink-0 items-center gap-1 rounded-sm bg-warning/10 px-1.5 py-0.5 text-micro font-medium text-warning"
          />
        }
      >
        <RefreshCw className="size-3 shrink-0" aria-hidden="true" />
        <span>{label}</span>
      </TooltipTrigger>
      <TooltipContent className="max-w-xs space-y-0.5">
        <div className="font-medium">
          {modelHint ? `${label} · ${modelHint}` : label}
        </div>
        {reasonText && (
          <div className="text-muted-foreground">
            {t(($) => $.fallback.tooltip_switched, { reason: reasonText })}
          </div>
        )}
      </TooltipContent>
    </Tooltip>
  );
}
