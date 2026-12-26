"use client";

import { useMutation, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import type { TaskMessagePayload } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function TaskToolApprovals({ taskId, messages, children }: {
  taskId: string; messages: readonly TaskMessagePayload[]; children?: ReactNode;
}) {
  const requests = messages.filter(m => m.task_id === taskId && m.type === "tool_use" &&
    m.call_id && m.content === "agents-api:approval-request");
  if (!requests.length) return children ?? null;
  const completed = new Set(messages.filter(m => m.task_id === taskId && m.type === "tool_result").map(m => m.call_id));
  const open = requests.filter(m => !completed.has(m.call_id));
  return open.length ? <PendingApprovals taskId={taskId} requests={open}>{children}</PendingApprovals> : children ?? null;
}

function PendingApprovals({ taskId, requests, children }: { taskId: string; requests: TaskMessagePayload[]; children?: ReactNode }) {
  const ws = useWorkspaceId();
  const { t } = useT("common");
  const state = useQuery({
    queryKey: ["task-tool-approvals", ws, taskId],
    queryFn: () => api.getTaskToolApprovals(taskId),
    refetchInterval: 2000,
  });
  if (state.isError) return <p role="alert">{t($ => $.tool_approval.load_failed)}</p>;
  const pending = requests.filter(m => m.call_id && state.data?.pending.includes(m.call_id));
  if (!pending.length) return children ?? null;
  return pending.map(m => (
    <ApprovalCard key={m.call_id} request={m} canDecide={state.data?.can_decide === true}
      refresh={() => state.refetch()} />
  ));
}

function ApprovalCard({ request, canDecide, refresh }: {
  request: TaskMessagePayload; canDecide: boolean; refresh: () => Promise<unknown>;
}) {
  const { t } = useT("common");
  const decision = useMutation({
    mutationFn: (choice: "allow" | "deny") => api.decideTaskToolApproval(request.task_id, request.call_id!, choice),
    onSettled: refresh,
    retry: false,
  });
  const disabled = decision.isPending || decision.isSuccess;
  return <section className="my-2 min-w-0 space-y-2 rounded-md border p-3 text-body">
    <p role="status">{decision.isSuccess ? t($ => $.tool_approval.submitted) : t($ => $.tool_approval.waiting)}</p>
    <p className="break-all font-medium">{request.tool}</p>
    <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-all text-caption">{JSON.stringify(request.input ?? {}, null, 2)}</pre>
    {canDecide && <div className="flex gap-2" aria-busy={decision.isPending}>
      <Button type="button" size="sm" disabled={disabled} onClick={() => decision.mutate("allow")}>{t($ => $.tool_approval.allow)}</Button>
      <Button type="button" size="sm" variant="outline" disabled={disabled} onClick={() => decision.mutate("deny")}>{t($ => $.tool_approval.deny)}</Button>
    </div>}
    {decision.isError && <p role="alert">{t($ => $.tool_approval.decision_failed)}</p>}
  </section>;
}
