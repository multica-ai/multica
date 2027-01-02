import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import type { WorkspaceLinkInput } from "../types/workspace-link";
import { linkKeys } from "./queries";

/**
 * Link mutations are not optimistic: they run from settings forms where a
 * round-trip is acceptable, and the server validates the URL template.
 */
export function useCreateLink() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [...linkKeys.all(wsId), "create"],
    mutationFn: (data: WorkspaceLinkInput) => api.createWorkspaceLink(data, { workspaceId: wsId }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: linkKeys.all(wsId) });
    },
  });
}

export function useUpdateLink() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [...linkKeys.all(wsId), "update"],
    mutationFn: ({ id, ...data }: { id: string } & Partial<WorkspaceLinkInput>) =>
      api.updateWorkspaceLink(id, data, { workspaceId: wsId }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: linkKeys.all(wsId) });
    },
  });
}

export function useDeleteLink() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [...linkKeys.all(wsId), "delete"],
    mutationFn: (id: string) => api.deleteWorkspaceLink(id, { workspaceId: wsId }),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: linkKeys.all(wsId) });
    },
  });
}
