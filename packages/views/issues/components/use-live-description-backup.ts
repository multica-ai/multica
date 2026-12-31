import { useEffect, useRef } from "react";
import type { IssueTextSave } from "@multica/core/issues/use-issue-text-save";
import { sharedMarkdown, type DocCollabState } from "../../docs/components/use-doc-collab";

const KEEP_DELAY_MS = 500;

/**
 * Keeps a copy on this device of what was typed into a live description while
 * it had no connection. The live session sends the text itself once it is
 * back, and only lives in memory, so the copy is what a reload finds. It goes
 * away as soon as the session reports everything sent.
 *
 * `filesIn` lists the files uploaded here that a text shows. The live session
 * links them to the issue itself; a copy that is saved instead has to say.
 */
export function useLiveDescriptionBackup(
  live: Extract<DocCollabState, { mode: "live" }> | null,
  base: string,
  { keep, discard }: Pick<IssueTextSave, "keep" | "discard">,
  filesIn: (markdown: string) => string[],
) {
  const baseRef = useRef(base);
  baseRef.current = base;
  const filesInRef = useRef(filesIn);
  filesInRef.current = filesIn;
  const document = live?.collaboration.document;
  const hasUnsentEdits = live?.hasUnsentEdits;
  const unsent = !!live?.unsent;
  const keptFor = useRef<unknown>(null);

  useEffect(() => {
    if (!document || !hasUnsentEdits) return;
    const store = () => {
      keptFor.current = document;
      const text = sharedMarkdown(document);
      keep({ text, base: baseRef.current, attachmentIds: filesInRef.current(text) });
    };
    const onPageHide = () => {
      if (hasUnsentEdits()) store();
    };
    window.addEventListener("pagehide", onPageHide);
    if (!unsent) {
      if (keptFor.current === document) discard();
      keptFor.current = null;
      return () => window.removeEventListener("pagehide", onPageHide);
    }
    store();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const onEdit = () => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        timer = undefined;
        store();
      }, KEEP_DELAY_MS);
    };
    document.on("update", onEdit);
    return () => {
      window.removeEventListener("pagehide", onPageHide);
      document.off("update", onEdit);
      if (timer === undefined) return;
      clearTimeout(timer);
      // Leaving the page before the last edits were copied.
      if (hasUnsentEdits()) store();
    };
  }, [document, hasUnsentEdits, unsent, keep, discard]);
}
