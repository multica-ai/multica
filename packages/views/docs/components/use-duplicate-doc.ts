"use client";

import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useCreateDoc } from "@multica/core/docs";
import { useWorkspacePaths } from "@multica/core/paths";
import type { DocSummary } from "@multica/core/types";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";

// The server stores titles up to 300 characters; leave room for the suffix
// every locale adds.
const MAX_BASE_TITLE = 270;

/**
 * Copies a doc into the same folder with the same visibility and opens the
 * copy. `edited` is what the caller's editor holds beyond the saved doc;
 * without it the server is asked to save live edits first, so the copy has
 * what people have typed so far.
 */
export function useDuplicateDoc() {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const createDoc = useCreateDoc();
  return async (doc: DocSummary, edited?: { title: string; content?: string }) => {
    try {
      const content = edited?.content ?? (await api.getDoc(doc.id, { flush: true })).content;
      const title = (edited?.title ?? doc.title).trim() || t(($) => $.untitled);
      const copy = await createDoc.mutateAsync({
        title: t(($) => $.actions.copy_title, {
          title: Array.from(title).slice(0, MAX_BASE_TITLE).join(""),
        }),
        content,
        folderId: doc.folderId,
        visibility: doc.visibility,
      });
      push(p.docDetail(copy.id));
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t(($) => $.errors.duplicate));
    }
  };
}
