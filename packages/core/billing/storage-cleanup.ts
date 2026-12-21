import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { StorageCleanupResult } from "../types";
import { storageUsageKeys } from "./storage-limit";

/**
 * Storage cleanup (MUL-11338): an admin frees attachment storage by deleting
 * the attachments uploaded more than N days ago to issues that are done or
 * closed. The preview reports what that deletes and the cutoff it used; the
 * cleanup runs against that cutoff, so it deletes what was previewed.
 */

/** The ages the cleanup offers, in days. */
export const STORAGE_CLEANUP_AGE_OPTIONS = [30, 90, 180, 365] as const;
export type StorageCleanupAge = (typeof STORAGE_CLEANUP_AGE_OPTIONS)[number];

export const storageCleanupKeys = {
  all: (wsId: string) => ["workspace-storage-cleanup", wsId] as const,
  preview: (wsId: string, olderThanDays: number) =>
    [...storageCleanupKeys.all(wsId), "preview", olderThanDays] as const,
};

/** Always refetched when the dialog opens: the figures change as people work. */
export function storageCleanupPreviewOptions(wsId: string, olderThanDays: number) {
  return queryOptions({
    queryKey: storageCleanupKeys.preview(wsId, olderThanDays),
    queryFn: () => api.previewStorageCleanup(wsId, olderThanDays),
    enabled: wsId.length > 0,
    staleTime: 0,
    gcTime: 0,
  });
}

/**
 * The server stops a cleanup request after a time budget and reports
 * `hasMore`; one mutation keeps calling until everything is deleted. The
 * bound only guards against a server that keeps answering hasMore.
 */
const MAX_CLEANUP_REQUESTS = 200;

export function useRunStorageCleanup(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (createdBefore: string): Promise<StorageCleanupResult> => {
      const total: StorageCleanupResult = { deletedCount: 0, freedBytes: 0, hasMore: false };
      for (let i = 0; i < MAX_CLEANUP_REQUESTS; i++) {
        const result = await api.runStorageCleanup(wsId, createdBefore);
        total.deletedCount += result.deletedCount;
        total.freedBytes += result.freedBytes;
        total.hasMore = result.hasMore;
        if (!result.hasMore || result.deletedCount === 0) break;
      }
      return total;
    },
    // Partial progress is committed even when a later request fails.
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: storageUsageKeys.all(wsId) });
      void queryClient.invalidateQueries({ queryKey: storageCleanupKeys.all(wsId) });
    },
  });
}
