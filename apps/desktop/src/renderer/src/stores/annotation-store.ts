import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage, createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "@multica/core/platform";
import { getApi } from "@multica/core/api";
import { createSafeId } from "@multica/core/utils";
import type { Attachment } from "@multica/core/types";
import { GRAB_BUDGET, type GrabPayload, type GrabScreenshot, type PageAnnotation } from "@shared/element-grab/grab-types";

// File bytes only live in memory while uploading or waiting for an explicit retry.
const pending = new Map<string, File>();
const uploading = new Set<string>();
const sending = new Set<string>();
function cleanup(attachment: Attachment | null) {
  if (attachment && !attachment.issue_id && !attachment.comment_id && !attachment.chat_session_id) {
    void getApi().deleteAttachment(attachment.id, attachment.workspace_id ? { workspaceId: attachment.workspace_id } : undefined).catch(() => {});
  }
}
interface AnnotationState {
  annotations: PageAnnotation[];
  add: (input: { tabId: string; payload: GrabPayload; screenshot: GrabScreenshot | null; note?: string }) => PageAnnotation | null;
  updateNote: (id: string, note: string) => void;
  retry: (id: string) => Promise<void>;
  remove: (id: string) => void;
  removeTab: (key: string) => void;
  removeMany: (ids: string[]) => void;
}
export const useAnnotationStore = create<AnnotationState>()(persist((set, get) => ({
  annotations: [],
  add({ tabId, payload, screenshot, note = "" }) {
    if (get().annotations.filter((a) => a.tabId === tabId).length >= GRAB_BUDGET.annotationsMaxPerTab) return null;
    const annotation: PageAnnotation = { id: createSafeId(), tabId, payload, note: note.slice(0, 4000), createdAt: new Date().toISOString(), screenshot: null,
      screenshotStatus: screenshot ? "uploading" : undefined };
    if (screenshot) {
      const bytes = Uint8Array.from(atob(screenshot.dataUrl.split(",")[1] ?? ""), (char) => char.charCodeAt(0));
      pending.set(annotation.id, new File([bytes], `annotation-${annotation.id}.png`, { type: "image/png" }));
    }
    set((state) => ({ annotations: [...state.annotations, annotation] }));
    if (screenshot) void get().retry(annotation.id);
    return annotation;
  },
  updateNote(id, note) {
    if (sending.has(id)) return;
    set((state) => ({ annotations: state.annotations.map((a) => a.id === id ? { ...a, note: note.slice(0, 4000) } : a) }));
  },
  async retry(id) {
    const file = pending.get(id);
    if (!file || uploading.has(id)) return;
    uploading.add(id);
    set((state) => ({ annotations: state.annotations.map((a) => a.id === id ? { ...a, screenshotStatus: "uploading" } : a) }));
    try {
      // No issueId: the comment submission owns binding this upload.
      const uploaded = await getApi().uploadFile(file);
      const attachment = { ...uploaded, download_url: "" };
      pending.delete(id);
      if (!get().annotations.some((a) => a.id === id)) { cleanup(attachment); return; }
      set((state) => ({ annotations: state.annotations.map((a) => a.id === id ? { ...a, screenshot: attachment, screenshotStatus: undefined } : a) }));
    } catch {
      set((state) => ({ annotations: state.annotations.map((a) => a.id === id ? { ...a, screenshotStatus: "failed" } : a) }));
    } finally { uploading.delete(id); }
  },
  remove(id) {
    if (sending.has(id)) return;
    const note = get().annotations.find((a) => a.id === id);
    set((state) => ({ annotations: state.annotations.filter((a) => a.id !== id) }));
    pending.delete(id);
    if (note) cleanup(note.screenshot);
  },
  removeTab(key) { for (const a of get().annotations.filter((a) => a.tabId === key)) get().remove(a.id); },
  // Accepted uploads are now comment-owned: never delete them here.
  removeMany(ids) {
    for (const id of ids) { pending.delete(id); sending.delete(id); }
    set((state) => ({ annotations: state.annotations.filter((a) => !ids.includes(a.id)) }));
  },
}), {
  name: "multica-page-annotations-badge",
  storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
  partialize: (state) => ({ annotations: state.annotations }),
}));
registerForWorkspaceRehydration(() => useAnnotationStore.persist.rehydrate());

export function lockAnnotations(ids: string[]) { for (const id of ids) sending.add(id); }
export function unlockAnnotations(ids: string[]) { for (const id of ids) sending.delete(id); }
