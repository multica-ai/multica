"use client";

import { useMemo } from "react";
import { useTaskMessages } from "@multica/core/chat/queries";
import type { DeliveredSteer } from "@multica/core/issues/run-steering";
import type { AgentTask } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { useT } from "../../i18n";
import { AgentTranscriptDialog } from "./agent-transcript-dialog";
import { buildTimeline } from "./build-timeline";

/** Mount only for the selected run. Live messages and the final backfill share one cache. */
export function TaskTranscriptDialog({
  task,
  isLive,
  steers,
  finalFocus,
  onOpenChange,
}: {
  task: AgentTask;
  isLive: boolean;
  steers?: readonly DeliveredSteer[];
  finalFocus: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const { data, isPending, isError, refetch } = useTaskMessages(task, isLive, true);
  const items = useMemo(() => buildTimeline(data ?? []), [data]);
  return (
    <AgentTranscriptDialog
      open
      onOpenChange={onOpenChange}
      task={task}
      items={items}
      steers={steers}
      agentName={getActorName("agent", task.agent_id)}
      isLive={isLive}
      finalFocus={finalFocus}
      contentState={isPending ? (
        <p role="status" className="text-body text-muted-foreground">{t(($) => $.inline_run.loading)}</p>
      ) : isError ? (
        <div role="alert" className="text-body text-destructive">
          {t(($) => $.inline_run.load_failed)}
          <button className="ml-2 underline" type="button" onClick={() => void refetch()}>
            {t(($) => $.inline_run.try_again)}
          </button>
        </div>
      ) : undefined}
    />
  );
}
