"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { ReadonlyContent } from "../../editor";
import { indexCommentText } from "../../issues/components/comment-annotation-selection";
import { useT } from "../../i18n";
import { diffDocBlocks, diffWords, type TextSpan } from "./doc-diff";
import { watchDom } from "./dom-throttle";

/** Highlight names styled in packages/ui/styles/base.css. */
const REMOVED_HIGHLIGHT = "doc-diff-removed";
const ADDED_HIGHLIGHT = "doc-diff-added";
/** Unchanged blocks kept on each side of a change for context. */
const CONTEXT_BLOCKS = 1;

interface DiffSide {
  title: string;
  content: string;
}

function toRanges(nodes: ReturnType<typeof indexCommentText>["nodes"], spans: TextSpan[]): Range[] {
  return spans.flatMap(({ start, end }) => {
    const first = nodes.find((n) => n.start <= start && n.end > start);
    const last = nodes.find((n) => n.start < end && n.end >= end);
    if (!first || !last) return [];
    const range = document.createRange();
    range.setStart(first.node, start - first.start);
    range.setEnd(last.node, end - last.start);
    return [range];
  });
}

/** Marks the changed words inside each edited pair. Painted as ranges, so the
 *  rendered Markdown is never touched; without browser support the blocks
 *  keep their tint. */
function useWordHighlights(rootRef: React.RefObject<HTMLElement | null>, key: unknown) {
  useEffect(() => {
    const root = rootRef.current;
    if (!root || typeof Highlight === "undefined" || typeof CSS === "undefined" || !CSS.highlights) return;
    // Code blocks and diagrams render late, which replaces the text nodes.
    const stop = watchDom(root, () => {
      const removed: Range[] = [];
      const added: Range[] = [];
      for (const pair of root.querySelectorAll<HTMLElement>("[data-diff-pair]")) {
        const before = pair.querySelector<HTMLElement>('[data-diff="removed"]');
        const after = pair.querySelector<HTMLElement>('[data-diff="added"]');
        if (!before || !after) continue;
        const a = indexCommentText(before);
        const b = indexCommentText(after);
        const words = diffWords(a.text, b.text);
        removed.push(...toRanges(a.nodes, words.removed));
        added.push(...toRanges(b.nodes, words.added));
      }
      CSS.highlights.set(REMOVED_HIGHLIGHT, new Highlight(...removed));
      CSS.highlights.set(ADDED_HIGHLIGHT, new Highlight(...added));
    });
    return () => {
      stop();
      CSS.highlights.delete(REMOVED_HIGHLIGHT);
      CSS.highlights.delete(ADDED_HIGHLIGHT);
    };
  }, [rootRef, key]);
}

function ChangedSide({ kind, children }: { kind: "removed" | "added"; children: React.ReactNode }) {
  const { t } = useT("docs");
  return (
    <div
      role="group"
      aria-label={kind === "removed" ? t(($) => $.history.removed) : t(($) => $.history.added)}
      className={cn(
        "relative rounded-md py-2 pr-3 pl-7",
        kind === "removed" ? "bg-destructive/10" : "bg-success/10",
      )}
    >
      <span
        aria-hidden
        className={cn(
          "absolute top-2 left-2.5 font-mono select-none",
          kind === "removed" ? "text-destructive" : "text-success",
        )}
      >
        {kind === "removed" ? "-" : "+"}
      </span>
      <div data-diff={kind}>{children}</div>
    </div>
  );
}

function UnchangedBlocks({ blocks, first, last }: { blocks: string[]; first: boolean; last: boolean }) {
  const { t } = useT("docs");
  const [open, setOpen] = useState(false);
  // Before the first change only its neighbor matters, and after the last
  // likewise.
  const head = first ? 0 : CONTEXT_BLOCKS;
  const tail = last ? 0 : CONTEXT_BLOCKS;
  const hidden = blocks.length - head - tail;
  // Folding a single block would save nothing over its own button.
  if (open || hidden <= 1) return <ReadonlyContent content={blocks.join("\n\n")} />;
  return (
    <>
      {head > 0 && <ReadonlyContent content={blocks.slice(0, head).join("\n\n")} />}
      <Button variant="ghost" size="sm" className="w-full text-muted-foreground" onClick={() => setOpen(true)}>
        {t(($) => $.history.show_unchanged, { count: hidden })}
      </Button>
      {tail > 0 && <ReadonlyContent content={blocks.slice(-tail).join("\n\n")} />}
    </>
  );
}

/** What changed from `before` to `after`, rendered as documents. */
export function DocVersionDiff({ before, after }: { before: DiffSide; after: DiffSide }) {
  const { t } = useT("docs");
  const rootRef = useRef<HTMLDivElement>(null);
  const parts = useMemo(
    () => diffDocBlocks(before.content, after.content),
    [before.content, after.content],
  );
  const titleChanged = before.title !== after.title;
  useWordHighlights(rootRef, parts);
  if (!titleChanged && !parts.some((part) => part.kind === "change")) {
    return <p className="text-body text-muted-foreground">{t(($) => $.history.no_changes)}</p>;
  }
  return (
    <div ref={rootRef} className="space-y-3">
      {titleChanged && (
        <div data-diff-pair className="space-y-1 text-title font-semibold wrap-anywhere">
          <ChangedSide kind="removed">{before.title || t(($) => $.untitled)}</ChangedSide>
          <ChangedSide kind="added">{after.title || t(($) => $.untitled)}</ChangedSide>
        </div>
      )}
      {parts.map((part, i) =>
        part.kind === "same" ? (
          <UnchangedBlocks key={i} blocks={part.blocks} first={i === 0} last={i === parts.length - 1} />
        ) : (
          <div key={i} data-diff-pair className="space-y-1">
            {part.before.length > 0 && (
              <ChangedSide kind="removed">
                <ReadonlyContent content={part.before.join("\n\n")} />
              </ChangedSide>
            )}
            {part.after.length > 0 && (
              <ChangedSide kind="added">
                <ReadonlyContent content={part.after.join("\n\n")} />
              </ChangedSide>
            )}
          </div>
        ),
      )}
    </div>
  );
}
