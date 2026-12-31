/**
 * Shared mobile helper to open an attachment URL in the system browser
 * (`Linking.openURL`), exchanging own-origin auth-gated
 * `/api/attachments/<id>/download` paths for a fresh short-lived revocable
 * capability link via `api.getAttachmentForDownload` on each tap.
 *
 * Concurrent taps on the same attachment share one in-flight request so
 * double-tapping a markdown file link or chip does not open Safari twice.
 *
 * Kept separate from `attachment-url.ts` so `attachment-url.ts` remains pure
 * and free of React Native / API client runtime imports.
 */
import { Linking } from "react-native";
import { api } from "@/data/api";
import {
  extractOwnApiAttachmentDownloadId,
  resolveOpenableAttachmentUrl,
} from "./attachment-url";

const inFlightOpens = new Map<string, Promise<boolean>>();

export function openAttachmentUrl(
  rawUrl: string | null | undefined,
  opts?: {
    attachmentId?: string;
    onError?: () => void;
  },
): Promise<boolean> {
  if (!rawUrl) return Promise.resolve(false);

  const dedupKey =
    opts?.attachmentId || extractOwnApiAttachmentDownloadId(rawUrl) || rawUrl;
  const existing = inFlightOpens.get(dedupKey);
  if (existing) return existing;

  const task = (async () => {
    try {
      const target = await resolveOpenableAttachmentUrl(rawUrl, {
        attachmentId: opts?.attachmentId,
        fetchDownloadMetadata: (id) => api.getAttachmentForDownload(id),
      });
      if (!target) {
        opts?.onError?.();
        return false;
      }
      await Linking.openURL(target);
      return true;
    } catch {
      opts?.onError?.();
      return false;
    } finally {
      inFlightOpens.delete(dedupKey);
    }
  })();

  inFlightOpens.set(dedupKey, task);
  return task;
}
