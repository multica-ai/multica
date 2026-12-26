"use client";

import { useCallback } from "react";
import type { DiffAnnotationAnchor } from "@multica/core/drafts/reply-annotation";
import { useT } from "../../i18n";

/** Localized "lines 3–5 (after)" for the UI; the posted reply uses English. */
export function useDiffLinesLabel() {
  const { t } = useT("issues");
  return useCallback((anchor: Pick<DiffAnnotationAnchor, "before" | "after">) => {
    const part = (span: [number, number] | undefined, side: "before" | "after") => {
      if (!span) return "";
      const sideLabel = side === "after" ? t(($) => $.reply.annotations.side_after) : t(($) => $.reply.annotations.side_before);
      return span[0] === span[1]
        ? t(($) => $.reply.annotations.lines_single, { line: span[0], side: sideLabel })
        : t(($) => $.reply.annotations.lines_range, { start: span[0], end: span[1], side: sideLabel });
    };
    return [part(anchor.before, "before"), part(anchor.after, "after")].filter(Boolean).join(" → ");
  }, [t]);
}
