"use client";

import { useMemo } from "react";
import { useT } from "../../i18n";
import { formatBytes } from "../format-bytes";
import { isOutputTruncated, type TimelineItem } from "./build-timeline";
import {
  CommandDetailSurface,
  DiffDetailSurface,
  FileWriteSurface,
  PatchDetailSurface,
  ToolDetailSurface,
} from "./detail-surfaces";
import { languageForPath } from "./diff-highlight";
import { redactSecrets } from "./redact";
import { base64ByteLength, readImageResult, traceEventDetail } from "./trace-event-presenter";

/** Pre-existing render ceiling for a body with no server-side budget. */
const DISPLAY_CLIP_CHARS = 8000;

function readPathFromInput(input: Record<string, unknown> | undefined): string | undefined {
  if (!input) return undefined;
  const path = input.file_path ?? input.path;
  return typeof path === "string" ? path : undefined;
}

/** One payload, rendered as what it is. */
export function StepBody({ item }: { item: TimelineItem }) {
  const { t } = useT("agents");
  const detail = useMemo(() => traceEventDetail(item), [item]);
  const image = useMemo(() => readImageResult(item.output), [item.output]);
  // Stated where the output actually ends, for a reader who has just reached
  // the bottom and is wondering whether that was all of it.
  const note = isOutputTruncated(item) ? t(($) => $.transcript.output_truncated_note) : undefined;

  // A screenshot is a picture, not a 200KB base64 string in a <pre>.
  if (image) {
    return (
      <figure className="px-2 py-1">
        <img
          src={`data:${image.mediaType};base64,${image.base64}`}
          alt={t(($) => $.transcript.image_result)}
          className="max-h-80 w-full rounded-md border object-contain"
        />
        <figcaption className="pt-1 text-micro text-faint-foreground">
          {t(($) => $.transcript.image_result)} · {formatBytes(base64ByteLength(image.base64))}
        </figcaption>
        {note && <span className="block pt-1 text-micro text-faint-foreground">{note}</span>}
      </figure>
    );
  }

  // Tool input has no server-side budget, so it is clipped for display.
  const clipForDisplay = (text: string) =>
    text.length > DISPLAY_CLIP_CHARS
      ? `${redactSecrets(text.slice(0, DISPLAY_CLIP_CHARS))}\n${t(($) => $.transcript.display_clipped)}`
      : redactSecrets(text);

  switch (detail.kind) {
    case "diff":
      return <DiffDetailSurface lines={detail.lines} path={detail.path} />;
    case "patch":
      return <PatchDetailSurface files={detail.files} truncated={detail.truncated} />;
    case "file":
      return <FileWriteSurface text={detail.text} lineCount={detail.lineCount} path={detail.path} />;
    case "command":
      return (
        <CommandDetailSurface
          command={clipForDisplay(detail.command)}
          params={detail.params && clipForDisplay(detail.params)}
        />
      );
    default: {
      // A stored tool result is already capped at 8192 bytes by the daemon, so
      // clipping it again could only shave a couple of hundred more characters
      // — under a note that already reports the same loss.
      const clipped =
        item.type === "tool_result" ? redactSecrets(detail.text) : clipForDisplay(detail.text);
      const path = item.type === "tool_use" ? readPathFromInput(item.input) : undefined;
      return (
        <ToolDetailSurface
          text={clipped}
          language={path ? languageForPath(path) : undefined}
          note={note}
        />
      );
    }
  }
}
