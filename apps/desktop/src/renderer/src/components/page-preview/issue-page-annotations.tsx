import type { ReactNode } from "react";
import { useShallow } from "zustand/react/shallow";
import { PageAnnotationsProvider } from "@multica/views/platform";
import { formatAnnotationIssue } from "@shared/element-grab/format-annotation";
import { lockAnnotations, unlockAnnotations, useAnnotationStore } from "@/stores/annotation-store";
import { AnnotationTray } from "./annotation-tray";

export function IssuePageAnnotations({ issueId, annotationKey, children }: {
  issueId: string;
  annotationKey: string;
  children: ReactNode;
}) {
  const annotations = useAnnotationStore(useShallow((s) => s.annotations.filter((a) => a.tabId === annotationKey)));
  return <PageAnnotationsProvider value={{
    issueId,
    hasContent: annotations.length > 0,
    render: (disabled) => annotations.length > 0 ? <AnnotationTray annotations={annotations} disabled={disabled} /> : null,
    compose: (content) => annotations.length > 0
      ? [content, formatAnnotationIssue(annotations).description].filter(Boolean).join("\n\n")
      : content,
    prepare: async () => {
      if (annotations.some((a) => a.screenshotStatus)) throw new Error("Screenshot upload is incomplete. Retry the upload or remove the note.");
      const ids = annotations.map((a) => a.id);
      lockAnnotations(ids);
      const attachments = annotations.flatMap((a) => a.screenshot ? [a.screenshot] : []);
      return {
        attachments,
        accepted: () => useAnnotationStore.getState().removeMany(annotations.map((annotation) => annotation.id)),
        settled: () => unlockAnnotations(ids),
      };
    },
  }}>{children}</PageAnnotationsProvider>;
}
