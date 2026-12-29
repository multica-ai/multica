"use client";

/**
 * Issue-create binding for the coordinated-upload engine (MUL-5181, L2).
 *
 * The unified create-issue dialog owns one upload pool (`draft.attachments`)
 * and one body (`draft.description`). A file picked or pasted here survives
 * dialog close, settles into the description even if the dialog closed
 * mid-upload, aborts on logout, and binds at create time via `attachment_ids`.
 */

import { useMemo, type RefObject } from "react";
import { attachmentToDraftUpload, type DraftUpload } from "@multica/core/drafts";
import { useIssueDraftStore } from "@multica/core/issues/stores";
import type { UploadGate } from "../editor/use-upload-gate";
import type { ContentEditorRef } from "../editor/content-editor";
import {
  useCoordinatedUploads,
  type CoordinatedUploads,
  type UploadDraftBinding,
} from "../editor/use-coordinated-uploads";

function appendMarkdown(existing: string, markdown: string): string {
  return existing.trim() ? `${existing.replace(/\s+$/, "")}\n\n${markdown}` : markdown;
}

export function useIssueCreateUploads(
  editorGate: UploadGate,
  editorRef: RefObject<ContentEditorRef | null>,
  useDraft: typeof useIssueDraftStore = useIssueDraftStore,
  registryKey = "issue-create",
): CoordinatedUploads {
  const uploads = useDraft((s) => s.draft.attachments);

  const binding = useMemo<UploadDraftBinding>(
    () => {
      function draftUploads(): DraftUpload[] {
        return useDraft.getState().draft.attachments ?? [];
      }

      function setDraftUploads(next: DraftUpload[]): void {
        useDraft.getState().setDraft({ attachments: next });
      }
      return {
        registryKey,
        getUploads: draftUploads,
        addUpload: (u) => {
          const cur = draftUploads();
          if (cur.some((x) => x.clientUploadId === u.clientUploadId)) return;
          setDraftUploads([...cur, u]);
        },
        settleUpload: (id, att) => {
          const cur = draftUploads();
          if (!cur.some((u) => u.clientUploadId === id)) return;
          // attachmentToDraftUpload strips the response-scoped signed
          // download_url before the row is persisted.
          setDraftUploads(
            cur.map((u) =>
              u.clientUploadId === id ? { ...attachmentToDraftUpload(att), clientUploadId: id } : u,
            ),
          );
        },
        failUpload: (id, error) => {
          const cur = draftUploads();
          const target = cur.find((u) => u.clientUploadId === id);
          if (!target) return;
          setDraftUploads(
            cur.map((u) =>
              u.clientUploadId === id
                ? {
                    clientUploadId: id,
                    status: "failed",
                    filename: target.filename,
                    size: target.size,
                    contentType: target.contentType,
                    error,
                  }
                : u,
            ),
          );
        },
        removeUpload: (id) => {
          const cur = draftUploads();
          if (!cur.some((u) => u.clientUploadId === id)) return;
          setDraftUploads(cur.filter((u) => u.clientUploadId !== id));
        },
        getBody: () => useDraft.getState().draft.description,
        appendToBody: (md) => {
          const state = useDraft.getState();
          state.setDraft({ description: appendMarkdown(state.draft.description, md) });
        },
      };
    },
    [registryKey, useDraft],
  );

  return useCoordinatedUploads(binding, uploads, {}, editorGate, editorRef);
}
