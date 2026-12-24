"use client";

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { RotateCcw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { cn } from "@multica/ui/lib/utils";
import type { IssueTextSave } from "@multica/core/issues/use-issue-text-save";
import { PanelDisclosure } from "../../layout/panel-nav";
import { useT } from "../../i18n";

/**
 * Says in place that the title or description above is not on the server yet,
 * and offers the ways out. Saves that work show nothing. A conflict has its
 * own panel.
 */
export function IssueUnsavedBar({
  field,
  status,
  saving,
  onRetry,
  onDiscard,
}: {
  field: "title" | "description";
  status: IssueTextSave["status"];
  saving: boolean;
  onRetry: () => void;
  onDiscard: () => void;
}) {
  const { t } = useT("issues");
  return (
    <PanelDisclosure open={status === "failed" || status === "offline"}>
      {status === "offline" ? (
        <p role="status" data-testid={`issue-${field}-offline`} className="flex min-h-9 items-center pt-2 text-caption text-muted-foreground">
          {t(($) => $.detail.unsaved.offline)}
        </p>
      ) : (
        <div
          role="alert"
          data-testid={`issue-${field}-unsaved`}
          className="flex min-h-9 flex-wrap items-center gap-x-2 gap-y-1 pt-2 text-caption text-destructive"
        >
          <span className="min-w-0">{t(($) => $.detail.unsaved[field])}</span>
          <div className="flex shrink-0 items-center gap-1">
            <Button type="button" size="sm" variant="outline" className="h-6 px-2 text-caption" disabled={saving} onClick={onRetry}>
              {saving ? <Spinner className="size-3" /> : <RotateCcw className="size-3" aria-hidden />}
              {t(($) => $.comment.retry_send)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="h-6 px-2 text-caption text-muted-foreground hover:text-destructive"
              disabled={saving}
              onClick={onDiscard}
            >
              {t(($) => $.detail.unsaved[field === "title" ? "discard_title" : "discard_description"])}
            </Button>
          </div>
        </div>
      )}
    </PanelDisclosure>
  );
}

/** The dock's 12px gap and 32px row above the composer, and 12px over that. */
const CLEAR_OF_DOCK_PX = 56;

/**
 * Keeps its content in view while the block it ends is on screen: it floats
 * over the page, above the row that holds Jump to latest, until the reader
 * reaches its place at the end.
 */
export function AboveComposer({ active, composerEl, children }: {
  /** There is content to keep in view. */
  active: boolean;
  /** The composer while it is pinned to the bottom, else null. */
  composerEl: HTMLElement | null;
  children: ReactNode;
}) {
  const [composerHeight, setComposerHeight] = useState(0);
  const [floating, setFloating] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const endRef = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!active || !composerEl) return;
    const measure = () => setComposerHeight(composerEl.offsetHeight);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(composerEl);
    return () => observer.disconnect();
  }, [active, composerEl]);
  useEffect(() => {
    if (!active || !ref.current || !endRef.current || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(
      ([end]) => end && setFloating(!end.isIntersecting && end.boundingClientRect.top > 0),
      {
        root: ref.current.closest("[data-tab-scroll-root]"),
        rootMargin: `0px 0px -${getComputedStyle(ref.current).bottom} 0px`,
      },
    );
    observer.observe(endRef.current);
    return () => observer.disconnect();
  }, [active, composerEl, composerHeight]);
  return (
    <>
      <div
        ref={ref}
        data-floating={floating || undefined}
        className={cn(
          "sticky z-20 w-fit max-w-full",
          "before:pointer-events-none before:absolute before:-inset-x-3 before:top-1 before:-bottom-1 before:-z-10 before:rounded-lg before:border before:border-surface-border before:bg-popover before:opacity-0 before:shadow-menu before:transition-opacity before:duration-150 before:ease-ui-out empty:before:hidden data-floating:before:opacity-100 motion-reduce:before:transition-none",
          !composerEl && "bottom-17 max-md:bottom-[calc(var(--chat-launcher-clearance)+var(--chat-launcher-inset)+2.75rem)]",
        )}
        style={composerEl ? { bottom: composerHeight + CLEAR_OF_DOCK_PX } : undefined}
      >
        {children}
      </div>
      <div ref={endRef} aria-hidden />
    </>
  );
}
