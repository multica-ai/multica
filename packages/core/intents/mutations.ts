import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import type {
  CreateIntentRequest,
  Intent,
  IntentDetail,
  IntentWarTable,
  UpdateIntentRequest,
} from "../types/intent";
import { intentKeys } from "./queries";
import { patchIntentInWarTable } from "./war-table";

/** Creating waits for the server: the new card appears once it exists. */
export function useCreateIntent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (data: CreateIntentRequest) => api.createIntent(data),
    onSettled: () => qc.invalidateQueries({ queryKey: intentKeys.all(wsId) }),
  });
}

/**
 * Optimistic edit (status, title, measure, owner, date, parent): the board,
 * the detail and the list show the change at once, roll back on failure, and
 * refetch on settle.
 */
export function useUpdateIntent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ id, ...data }: { id: string } & UpdateIntentRequest) => api.updateIntent(id, data),
    onMutate: async ({ id, ...data }) => {
      const patch: Partial<Intent> = { ...data };
      if (data.status !== undefined) patch.status_changed_at = new Date().toISOString();
      const boardKey = intentKeys.warTable(wsId);
      const detailKey = intentKeys.detail(wsId, id);
      const listKey = intentKeys.list(wsId);
      await Promise.all([
        qc.cancelQueries({ queryKey: boardKey }),
        qc.cancelQueries({ queryKey: detailKey }),
        qc.cancelQueries({ queryKey: listKey }),
      ]);
      const prevBoard = qc.getQueryData<IntentWarTable>(boardKey);
      const prevDetail = qc.getQueryData<IntentDetail>(detailKey);
      const prevList = qc.getQueryData<{ intents: Intent[]; total: number }>(listKey);
      qc.setQueryData<IntentWarTable>(boardKey, (old) => patchIntentInWarTable(old, id, patch));
      qc.setQueryData<IntentDetail>(detailKey, (old) =>
        old?.intent
          ? {
              ...old,
              intent: { ...old.intent, ...patch },
              card: old.card.intent ? { ...old.card, intent: { ...old.card.intent, ...patch } } : old.card,
            }
          : old,
      );
      qc.setQueryData<{ intents: Intent[]; total: number }>(listKey, (old) =>
        old ? { ...old, intents: old.intents.map((intent) => (intent.id === id ? { ...intent, ...patch } : intent)) } : old,
      );
      return { prevBoard, prevDetail, prevList, boardKey, detailKey, listKey };
    },
    onError: (_err, _vars, ctx) => {
      if (!ctx) return;
      qc.setQueryData(ctx.boardKey, ctx.prevBoard);
      qc.setQueryData(ctx.detailKey, ctx.prevDetail);
      qc.setQueryData(ctx.listKey, ctx.prevList);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: intentKeys.all(wsId) }),
  });
}

/** Deleting waits for the server; callers navigate away only on success. */
export function useDeleteIntent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.deleteIntent(id),
    onSettled: () => qc.invalidateQueries({ queryKey: intentKeys.all(wsId) }),
  });
}

/** Set or clear (`null`) an issue's own intent. */
export function useSetIssueIntent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ issueId, intentId }: { issueId: string; intentId: string | null }) =>
      api.setIssueIntent(issueId, intentId),
    onSuccess: (assignment, { issueId }) => {
      qc.setQueryData(intentKeys.issue(wsId, issueId), assignment);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: intentKeys.all(wsId) }),
  });
}
