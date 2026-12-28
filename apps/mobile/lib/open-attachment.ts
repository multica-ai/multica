/**
 * Shared mobile helper to open an attachment URL in the system browser
 * (`Linking.openURL`), exchanging own-origin auth-gated
 * `/api/attachments/<id>/download` paths for a fresh short-lived revocable
 * capability link via `api.getAttachmentForDownload` on each tap.
 *
 * Kept separate from `attachment-url.ts` so `attachment-url.ts` remains pure
 * and free of React Native / API client runtime imports.
 */
import { Linking } from "react-native";
import { api } from "@/data/api";
import { resolveOpenableAttachmentUrl } from "./attachment-url";

export async function openAttachmentUrl(
  rawUrl: string | null | undefined,
  opts?: {
    attachmentId?: string;
    onError?: () => void;
  },
): Promise<boolean> {
  if (!rawUrl) return false;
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
  }
}
