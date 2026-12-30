import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { StorageCleanupResult } from "../types";
import { storageUsageKeys } from "./storage-limit";

/**
 * Storage cleanup (MUL-11338): an admin frees attachment storage by deleting
 * the attachments uploaded more than N days ago that belong to done or closed
 * issues or that nothing uses. One preview reports every offered age and pins
 * what it counted on the server; the cleanup deletes only from that pinned
 * set, so it never deletes more than was previewed.
 */

/** The ages the cleanup offers, in days. */
export const STORAGE_CLEANUP_AGE_OPTIONS = [7, 30, 90, 180] as const;
export type StorageCleanupAge = (typeof STORAGE_CLEANUP_AGE_OPTIONS)[number];

export const storageCleanupKeys = {
  all: (wsId: string) => ["workspace-storage-cleanup", wsId] as const,
  preview: (wsId: string) => [...storageCleanupKeys.all(wsId), "preview"] as const,
};

/**
 * Always refetched when the dialog opens: the figures change as people work.
 * Each fetch pins a new set, which is what the figures shown describe.
 */
export function storageCleanupPreviewOptions(wsId: string) {
  return queryOptions({
    queryKey: storageCleanupKeys.preview(wsId),
    queryFn: () => api.previewStorageCleanup(wsId, STORAGE_CLEANUP_AGE_OPTIONS),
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
    mutationFn: async (run: {
      previewId: string;
      olderThanDays: number;
    }): Promise<StorageCleanupResult> => {
      const total: StorageCleanupResult = {
        deletedCount: 0,
        freedBytes: 0,
        hasMore: false,
        remainingCount: 0,
      };
      for (let i = 0; i < MAX_CLEANUP_REQUESTS; i++) {
        const result = await api.runStorageCleanup(wsId, run);
        total.deletedCount += result.deletedCount;
        total.freedBytes += result.freedBytes;
        total.hasMore = result.hasMore;
        total.remainingCount = result.remainingCount;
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
