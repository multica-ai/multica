"use client";

/**
 * Shared React Query for fetching allowlisted client-parsed binary attachments
 * (XLSX, DOCX, ZIP, TAR/TGZ/TAR.GZ) via `/api/attachments/{id}/preview-binary`.
 */

import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";

export function useAttachmentBinary(
  attachmentId: string | null | undefined,
  workspaceId?: string | null,
) {
  return useQuery({
    queryKey: ["attachment-binary", attachmentId ?? ""] as const,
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
