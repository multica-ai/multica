"use client";

import { useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { issueTasksOptions } from "@multica/core/issues/queries";
import { useTaskMessages } from "@multica/core/chat/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { AgentTask } from "@multica/core/types/agent";
import { AgentTranscriptDialog } from "../../common/task-transcript/agent-transcript-dialog";
import { buildTimeline } from "../../common/task-transcript/build-timeline";
import { useT } from "../../i18n";

const ACTIVE_STATUSES: ReadonlySet<AgentTask["status"]> = new Set([
  "queued",
  "dispatched",
  "waiting_local_directory",
  "running",
]);

interface LinkedTranscriptDialogProps {
  issueId: string;
  taskId: string;
  /** Called when the reader closes the dialog, or the link names no run of this issue. */
  onClose: () => void;
}

/**
 * Opens the transcript a `#transcript-<taskId>` issue link names. Resolves the
 * run from the issue's execution history (the same cache the execution log and
 * header chip read), so a link to a run of another issue does not open here.
 */
export function LinkedTranscriptDialog({ issueId, taskId, onClose }: LinkedTranscriptDialogProps) {
  const { t } = useT("issues");
  const { data: tasks, isSuccess } = useQuery(issueTasksOptions(issueId));
  const task = tasks?.find((candidate) => candidate.id === taskId);
  const missing = isSuccess && !task;

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    if (!missing) return;
    toast.error(t(($) => $.detail.transcript_not_found));
    onCloseRef.current();
  }, [missing, t]);

  if (!task) return null;
  return <LinkedTranscriptDialogBody task={task} onClose={onClose} />;
}

function LinkedTranscriptDialogBody({ task, onClose }: { task: AgentTask; onClose: () => void }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const isLive = ACTIVE_STATUSES.has(task.status);
  const { data, isPending, isError, refetch } = useTaskMessages(task.id, isLive);
  const items = useMemo(() => buildTimeline(data ?? []), [data]);

  return (
    <AgentTranscriptDialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      task={task}
      items={items}
      agentName={getActorName("agent", task.agent_id)}
      isLive={isLive}
      contentState={
        isPending ? (
          <p role="status" className="text-body text-muted-foreground">
            {t(($) => $.inline_run.loading)}
          </p>
        ) : isError ? (
          <div role="alert" className="text-body text-destructive">
            {t(($) => $.inline_run.load_failed)}
            <button className="ml-2 underline" type="button" onClick={() => void refetch()}>
              {t(($) => $.inline_run.try_again)}
            </button>
          </div>
        ) : undefined
      }
    />
  );
}
