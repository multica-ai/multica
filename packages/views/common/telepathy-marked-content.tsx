"use client";

import { useMemo } from "react";
import { splitTelepathyMarkers } from "@multica/core/telepathy";
import { RichContent, type RichContentProps } from "../rich-content";
import { TelepathyMarkerChip } from "./telepathy-step";

/**
 * Agent-written Markdown with its Telepathy marker lines drawn as chips.
 *
 * A line the daemon reads as a Telepathy message (`⟪telepathy⟫ …` and its
 * share and ASCII forms, outside fenced code) renders as a `TelepathyMarkerChip`
 * instead of the raw marker; the Markdown around it renders unchanged. Text
 * without a marker renders as one `RichContent` with the same props, and the
 * first Markdown run keeps its key when a marker arrives mid-stream, so a live
 * answer is not remounted.
 */
export function TelepathyRichContent(props: RichContentProps) {
  const { content } = props;
  const segments = useMemo(() => splitTelepathyMarkers(content), [content]);
  if (segments.length === 1 && segments[0]!.type === "text") {
    return <RichContent key="md:0" {...props} />;
  }
  let textIndex = 0;
  let markerIndex = 0;
  return (
    <>
      {segments.map((segment) =>
        segment.type === "text" ? (
          <RichContent key={`md:${textIndex++}`} {...props} content={segment.text} />
        ) : (
          <TelepathyMarkerChip
            key={`tp:${markerIndex++}`}
            kind={segment.kind}
            message={segment.message}
          />
        ),
      )}
    </>
  );
}
