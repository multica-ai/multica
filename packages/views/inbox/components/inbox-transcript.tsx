"use client";

import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { isTaskMessageTaskId } from "@multica/core/chat/queries";
import { issueTasksOptions } from "@multica/core/issues/queries";
import type { AgentTask } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { TaskTranscriptDialog } from "../../common/task-transcript/task-transcript-dialog";
import { useLocale, useT } from "../../i18n";

interface Selection {
  issueId: string;
  taskIds: string[];
}

const TranscriptContext = createContext<{
  wsId: string;
  running: Map<string, string[]>;
  open: (selection: Selection) => void;
} | null>(null);

export function useInboxTranscript(wsId: string, issueId: string | null) {
  const context = useContext(TranscriptContext);
  if (!issueId || context?.wsId !== wsId) return null;
  const taskIds = context.running.get(issueId);
  return taskIds ? () => context.open({ issueId, taskIds }) : null;
}

function visibleRun(task: AgentTask, wsId: string) {
  // Older snapshots omit workspace_id. Redacted tasks are presence only.
  return Boolean(task.issue_id) &&
    isTaskMessageTaskId(task.id) &&
    !task.transcript_purged_at &&
    !("restricted" in task && task.restricted) &&
    (!("workspace_id" in task) || task.workspace_id === wsId);
}

/** One cache observer for both menus. Neither mounting a row nor opening a menu fetches logs. */
export function InboxTranscriptProvider({ wsId, children }: { wsId: string; children: ReactNode }) {
  const [selection, setSelection] = useState<Selection | null>(null);
  const { data } = useQuery({ ...agentTaskSnapshotOptions(wsId), enabled: false });
  const value = useMemo(() => {
    const running = new Map<string, string[]>();
    for (const task of data ?? []) {
      if (task.status !== "running" || !visibleRun(task, wsId)) continue;
      const ids = running.get(task.issue_id) ?? [];
      ids.push(task.id);
      running.set(task.issue_id, ids);
    }
    return { wsId, running, open: setSelection };
  }, [data, wsId]);

  useEffect(() => {
    if (!selection) return;
    const close = () => setSelection(null);
    window.addEventListener("multica:navigate", close);
    return () => window.removeEventListener("multica:navigate", close);
  }, [selection]);

  return (
    <TranscriptContext.Provider value={value}>
      {children}
      {selection && (
        <InboxTranscript
          wsId={wsId}
          selection={selection}
          snapshot={data ?? []}
          onSelect={setSelection}
        />
      )}
    </TranscriptContext.Provider>
  );
}

function InboxTranscript({ wsId, selection, snapshot, onSelect }: {
  wsId: string;
  selection: Selection;
  snapshot: AgentTask[];
  onSelect: (selection: Selection | null) => void;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const locale = useLocale();
  const { issueId, taskIds } = selection;
  const single = taskIds.length === 1;
  // A cancelled or superseded run can fall out of the snapshot entirely. Resolve
  // only the explicitly chosen ID on this issue, never its latest replacement.
  const current = single ? snapshot.find((task) => task.id === taskIds[0]) : undefined;
  const history = useQuery({
    ...issueTasksOptions(issueId),
    enabled: single && !current,
    // The Inbox may have prefetched this issue before the run ended.
    staleTime: 0,
    refetchOnWindowFocus: false,
    select: (tasks) => tasks.find((task) => task.id === taskIds[0]),
  });
  const resolving = single && !current && (history.isPending || history.isFetching);
  const selected = current ?? (history.isSuccess && !resolving ? history.data : undefined);
  const onOpenChange = (open: boolean) => {
    if (!open) onSelect(null);
  };
  if (single && selected?.issue_id === issueId && visibleRun(selected, wsId) &&
      ["running", "completed", "failed", "cancelled"].includes(selected.status)) {
    return (
      <TaskTranscriptDialog
        task={selected}
        isLive={selected.status === "running"}
        finalFocus
        onOpenChange={onOpenChange}
      />
    );
  }

  const choices = snapshot.filter((task) => task.issue_id === issueId && taskIds.includes(task.id) &&
    task.status === "running" && visibleRun(task, wsId));
  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.execution_log.transcript_tooltip)}</DialogTitle>
        </DialogHeader>
        {resolving ? (
          <p role="status">{t(($) => $.execution_log.loading)}</p>
        ) : single && !current && history.isError ? (
          <Button variant="ghost" onClick={() => void history.refetch()}>
            {t(($) => $.execution_log.load_failed_retry)}
          </Button>
        ) : choices.length === 0 ? (
          <p role="status" className="text-body text-muted-foreground">{t(($) => $.execution_log.empty)}</p>
        ) : (
          <div className="max-h-72 overflow-y-auto">
            {choices.map((task) => (
              <Button
                key={task.id}
                variant="ghost"
                className="w-full justify-between"
                onClick={() => onSelect({ issueId, taskIds: [task.id] })}
              >
                <span className="truncate">{getActorName("agent", task.agent_id)}</span>
                <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
                  {(task.started_at || task.created_at) && (
                    <>{new Date(task.started_at || task.created_at).toLocaleTimeString(locale)} · </>
                  )}
                  {task.id.slice(-6)}
                </span>
              </Button>
            ))}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
