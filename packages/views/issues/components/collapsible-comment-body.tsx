"use client";

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
  type TransitionEvent,
} from "react";
import { BookOpen, ChevronDown } from "@multica/ui/icons";
import { prefersReducedMotion } from "@multica/core/appearance";
import { cn } from "@multica/ui/lib/utils";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { useLocale, useT } from "../../i18n";
import {
  COMMENT_FOLD_HEIGHT_MOBILE_PX,
  COMMENT_FOLD_HEIGHT_PX,
  COMMENT_FOLD_TRIGGER_MOBILE_PX,
  COMMENT_FOLD_TRIGGER_PX,
  COMMENT_READER_TRIGGER_MOBILE_PX,
  COMMENT_READER_TRIGGER_PX,
  estimateCommentMetrics,
  looksLikeLongComment,
} from "../utils/comment-body-metrics";
import { useCommentBodyFoldStore, useCommentComposerStore } from "@multica/core/issues/stores";

type CommentMotionState =
  | { phase: "expanding"; height: number }
  | { phase: "collapsing-measure"; height: number }
  | { phase: "collapsing"; height: number };

/**
 * Bidirectional smooth max-height animation matching `DynamicBlock`.
 * Clamps at `clampPx` while collapsed, eases to measured `scrollHeight` on
 * expand (then clears `maxHeight` and `overflow: hidden` at rest so focus rings
 * and popovers are never clipped), and eases back down from `scrollHeight` to
 * `clampPx` on collapse.
 */
function useCommentExpandStyle(
  collapsed: boolean,
  instant: boolean,
  clampPx: number,
  innerRef: React.RefObject<HTMLDivElement | null>,
): {
  style: CSSProperties | undefined;
  animating: boolean;
  onTransitionEnd: (event: TransitionEvent<HTMLDivElement>) => void;
} {
  const prevCollapsed = useRef(collapsed);
  const [motionState, setMotionState] = useState<CommentMotionState | null>(null);

  useLayoutEffect(() => {
    const wasCollapsed = prevCollapsed.current;
    prevCollapsed.current = collapsed;
    if (instant || prefersReducedMotion() || wasCollapsed === collapsed) {
      setMotionState(null);
      return;
    }
    const fullHeight = innerRef.current?.scrollHeight;
    if (!fullHeight || fullHeight <= clampPx) {
      setMotionState(null);
      return;
    }
    if (wasCollapsed && !collapsed) {
      setMotionState({ phase: "expanding", height: fullHeight });
    } else if (!wasCollapsed && collapsed) {
      setMotionState({ phase: "collapsing-measure", height: fullHeight });
    }
  }, [collapsed, instant, clampPx, innerRef]);

  useEffect(() => {
    if (motionState?.phase !== "collapsing-measure") return;
    // Flush layout so the `collapsing-measure` max-height (`transition: none`)
    // commits before transitioning to `clampPx`.
    void innerRef.current?.offsetHeight;
    const raf = requestAnimationFrame(() => {
      setMotionState({ phase: "collapsing", height: clampPx });
    });
    return () => cancelAnimationFrame(raf);
  }, [motionState?.phase, clampPx, innerRef]);

  const onTransitionEnd = (event: TransitionEvent<HTMLDivElement>) => {
    if (event.target === event.currentTarget && event.propertyName === "max-height") {
      setMotionState(null);
    }
  };

  if (motionState?.phase === "collapsing-measure") {
    return {
      style: { maxHeight: motionState.height, transition: "none" },
      animating: true,
      onTransitionEnd,
    };
  }
  if (motionState?.phase === "collapsing") {
    return {
      style: { maxHeight: motionState.height },
      animating: true,
      onTransitionEnd,
    };
  }
  if (collapsed) {
    return { style: { maxHeight: clampPx }, animating: false, onTransitionEnd };
  }
  if (motionState?.phase === "expanding") {
    return { style: { maxHeight: motionState.height }, animating: true, onTransitionEnd };
  }
  return { style: undefined, animating: false, onTransitionEnd };
}

/** Find the nearest vertically scrollable ancestor of `el`. */
function findScrollParent(el: HTMLElement | null): HTMLElement | null {
  let node = el?.parentElement ?? null;
  while (node) {
    const style = window.getComputedStyle(node);
    const overflowY = style.overflowY;
    if ((overflowY === "auto" || overflowY === "scroll") && node.scrollHeight > node.clientHeight) {
      return node;
    }
    node = node.parentElement;
  }
  return null;
}

/**
 * If collapsing a tall comment whose top scrolled above its scroll container,
 * pull the comment's header back near the top of the viewport so the reader
 * is not stranded inside unrelated comments below.
 */
export function anchorCommentTopOnCollapse(commentId: string, originEl: HTMLElement | null): void {
  if (typeof window === "undefined") return;
  const commentEl =
    originEl?.closest<HTMLElement>(`[id="comment-${commentId}"]`) ??
    document.getElementById(`comment-${commentId}`);
  if (!commentEl) return;
  const scroller = findScrollParent(commentEl);
  if (!scroller) return;
  const scrollerRect = scroller.getBoundingClientRect();
  const commentRect = commentEl.getBoundingClientRect();
  if (commentRect.top < scrollerRect.top) {
    const target = Math.max(0, scroller.scrollTop + commentRect.top - scrollerRect.top - 16);
    scroller.scrollTop = target;
  }
}

export interface CollapsibleCommentBodyProps {
  commentId: string;
  content: string;
  highlighted?: boolean;
  hasDraftAnnotations?: boolean;
  /** Exempt from automatic folding (latest comment, deep-link target, pinned). */
  exemptFromAutoFold?: boolean;
  onOpenReader?: () => void;
  onOverflowChange?: (overflowing: boolean) => void;
  onReaderEligibleChange?: (eligible: boolean) => void;
  className?: string;
  children: ReactNode;
}

export function CollapsibleCommentBody({
  commentId,
  content,
  highlighted = false,
  hasDraftAnnotations = false,
  exemptFromAutoFold = false,
  onOpenReader,
  onOverflowChange,
  onReaderEligibleChange,
  className,
  children,
}: CollapsibleCommentBodyProps) {
  const { t } = useT("issues");
  const locale = useLocale();
  const isMobile = useIsMobile();
  const triggerPx = isMobile ? COMMENT_FOLD_TRIGGER_MOBILE_PX : COMMENT_FOLD_TRIGGER_PX;
  const clampPx = isMobile ? COMMENT_FOLD_HEIGHT_MOBILE_PX : COMMENT_FOLD_HEIGHT_PX;
  const readerTriggerPx = isMobile ? COMMENT_READER_TRIGGER_MOBILE_PX : COMMENT_READER_TRIGGER_PX;

  const autoFoldEnabled = useCommentComposerStore((s) => s.autoFoldLongComments);
  const isExpandedInStore = useCommentBodyFoldStore((s) => s.expandedIds.has(commentId));
  const isInstantExpand = useCommentBodyFoldStore((s) => s.instantExpandedIds.has(commentId));
  const isManuallyCollapsed = useCommentBodyFoldStore((s) => s.manuallyCollapsedIds.has(commentId));
  const expand = useCommentBodyFoldStore((s) => s.expand);

  const innerRef = useRef<HTMLDivElement>(null);
  const preClamp = useMemo(() => looksLikeLongComment(content), [content]);
  const [measuredOverflowing, setMeasuredOverflowing] = useState<boolean | null>(null);
  const [measuredReaderEligible, setMeasuredReaderEligible] = useState<boolean | null>(null);

  useLayoutEffect(() => {
    const el = innerRef.current;
    if (!el) return;
    const measure = () => {
      const height = el.scrollHeight;
      // jsdom / detached elements report 0 — do not overwrite pre-clamp state
      // when layout is unavailable.
      if (height === 0) return;
      setMeasuredOverflowing(height > triggerPx);
      setMeasuredReaderEligible(height > readerTriggerPx);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [triggerPx, readerTriggerPx, content]);

  const overflowing = measuredOverflowing ?? (autoFoldEnabled ? preClamp : false);
  const readerEligible = measuredReaderEligible ?? preClamp;

  useEffect(() => {
    onOverflowChange?.(overflowing);
  }, [overflowing, onOverflowChange]);

  useEffect(() => {
    onReaderEligibleChange?.(readerEligible);
  }, [readerEligible, onReaderEligibleChange]);

  const exempt = (hasDraftAnnotations || exemptFromAutoFold) && !isManuallyCollapsed;
  const expanded = isExpandedInStore || exempt;
  const collapsed = autoFoldEnabled && overflowing && !expanded;

  const expandMotion = useCommentExpandStyle(collapsed, isInstantExpand, clampPx, innerRef);
  const metrics = useMemo(() => (overflowing ? estimateCommentMetrics(content) : null), [overflowing, content]);

  const formattedCount = useMemo(() => {
    if (!metrics || metrics.roundedCount === 0) return null;
    const formatted = new Intl.NumberFormat(locale).format(metrics.roundedCount);
    return metrics.isCjkDominant
      ? t(($) => $.comment.fold.approx_chars, { value: formatted })
      : t(($) => $.comment.fold.approx_words, { value: formatted });
  }, [metrics, locale, t]);

  const handleExpand = useCallback(() => {
    expand(commentId);
  }, [expand, commentId]);

  return (
    <div className={cn("relative", className)}>
      <div
        data-comment-body-collapsed={collapsed ? commentId : undefined}
        className={cn(
          "relative transition-[max-height] duration-200 ease-ui-out motion-reduce:transition-none",
          (collapsed || expandMotion.animating) && "overflow-hidden",
        )}
        style={expandMotion.style}
        onTransitionEnd={expandMotion.onTransitionEnd}
      >
        <div ref={innerRef}>{children}</div>

        {collapsed && (
          <>
            <div
              aria-hidden
              className={cn(
                "pointer-events-none absolute inset-x-0 bottom-0 h-28 bg-gradient-to-b from-transparent",
                highlighted
                  ? "via-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]/80 to-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]"
                  : "via-card/80 to-card",
              )}
            />
            <div
              data-find-ignore
              className="absolute bottom-2 left-1/2 z-2 inline-flex max-w-[calc(100%-1rem)] -translate-x-1/2 items-center overflow-hidden rounded-lg border border-surface-border bg-surface shadow-surface"
            >
              <button
                type="button"
                onClick={handleExpand}
                className="inline-flex h-[30px] cursor-pointer items-center gap-1.5 px-2.5 text-caption font-medium whitespace-nowrap text-foreground transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
              >
                <ChevronDown className="size-3.5 shrink-0" aria-hidden />
                <span>{t(($) => $.comment.fold.show_all)}</span>
                {formattedCount && (
                  <span className="font-normal text-muted-foreground">· {formattedCount}</span>
                )}
              </button>
              {onOpenReader && (
                <>
                  <span className="h-4 w-px shrink-0 bg-border" aria-hidden />
                  <button
                    type="button"
                    onClick={onOpenReader}
                    className="inline-flex h-[30px] cursor-pointer items-center gap-1.5 px-2.5 text-caption font-medium whitespace-nowrap text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
                  >
                    <BookOpen className="size-3.5 shrink-0" aria-hidden />
                    <span>{t(($) => $.comment.reader.open_button)}</span>
                  </button>
                </>
              )}
            </div>
          </>
        )}
      </div>
    </div>
  );
}
