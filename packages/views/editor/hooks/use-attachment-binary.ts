"use client";

/**
 * Shared React Query for fetching allowlisted client-parsed binary attachments
 * (XLSX, XLS, DOCX, ZIP, TAR/TGZ/TAR.GZ) via `/api/attachments/{id}/preview-binary`.
 *
 * The query key includes the effective workspace scope (explicit `workspaceId`
 * or the active route workspace slug) so switching workspaces never reuses
 * cached bytes from a different workspace request.
 */

import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceSlug } from "@multica/core/paths";

export function useAttachmentBinary(
  attachmentId: string | null | undefined,
  workspaceId?: string | null,
) {
  const routeSlug = useWorkspaceSlug();
  const workspaceScope = workspaceId || routeSlug || "";

  return useQuery({
    queryKey: ["attachment-binary", workspaceScope, attachmentId ?? ""] as const,
    queryFn: () =>
      workspaceId
        ? api.getAttachmentBinaryContent(attachmentId as string, { workspaceId })
        : api.getAttachmentBinaryContent(attachmentId as string),
    enabled: !!attachmentId,
    retry: false,
    staleTime: 5 * 60_000,
    gcTime: 15 * 60_000,
  });
}
