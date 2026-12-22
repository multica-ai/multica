"use client";

import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { ArrowUpRight, X } from "@multica/ui/icons";
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion";
import { cn } from "@multica/ui/lib/utils";

/* ============================================================================
 * Bottom-right Corner Clearance Registry
 *
 * Persistent corner notice cards (Desktop Update, Trial Welcome, Star Prompt,
 * What's New) register their visible DOM element here. The registry measures
 * the highest occupied top edge and publishes `--mc-toast-bottom-clearance` on
 * `<html>`, so transient toasts smoothly lift 12px above any active corner
 * card instead of covering its controls.
 * ============================================================================ */

const CORNER_TOAST_GAP_PX = 12;
const CLEARANCE_CSS_VAR = "--mc-toast-bottom-clearance";

const activeCornerElements = new Map<symbol, HTMLElement>();
let clearanceResizeObserver: ResizeObserver | null = null;
let windowResizeBound = false;

function syncCornerClearance() {
  if (typeof window === "undefined" || typeof document === "undefined") return;
  const viewportHeight = window.innerHeight;
  let maxClearance = 0;

  activeCornerElements.forEach((el) => {
    if (!el.isConnected) return;
    const rect = el.getBoundingClientRect();
    if (rect.height <= 0 || viewportHeight <= 0) return;
    const clearance = Math.ceil(viewportHeight - rect.top + CORNER_TOAST_GAP_PX);
    if (clearance > maxClearance) maxClearance = clearance;
  });

  if (maxClearance > 0) {
    document.documentElement.style.setProperty(CLEARANCE_CSS_VAR, `${maxClearance}px`);
  } else {
    document.documentElement.style.removeProperty(CLEARANCE_CSS_VAR);
  }
}

function ensureObservers() {
  if (typeof window === "undefined") return;
  if (!clearanceResizeObserver && typeof ResizeObserver !== "undefined") {
    clearanceResizeObserver = new ResizeObserver(syncCornerClearance);
  }
  if (!windowResizeBound) {
    windowResizeBound = true;
    window.addEventListener("resize", syncCornerClearance, { passive: true });
  }
}

function teardownObserversIfIdle() {
  if (activeCornerElements.size > 0) return;
  clearanceResizeObserver?.disconnect();
  clearanceResizeObserver = null;
  if (windowResizeBound && typeof window !== "undefined") {
    windowResizeBound = false;
    window.removeEventListener("resize", syncCornerClearance);
  }
}

/**
 * Registers a visible bottom-right corner surface so the global `<Toaster />`
 * lifts above it rather than overlapping its buttons.
 */
export function useCornerCardClearance(
  ref: RefObject<HTMLElement | null>,
  active: boolean,
): void {
  const tokenRef = useRef<symbol | null>(null);
  if (tokenRef.current === null) {
    tokenRef.current = Symbol("corner-card");
  }

  useLayoutEffect(() => {
    const token = tokenRef.current!;
    const el = active ? ref.current : null;
    if (!el) {
      if (activeCornerElements.has(token)) {
        const prevEl = activeCornerElements.get(token);
        if (prevEl) clearanceResizeObserver?.unobserve(prevEl);
        activeCornerElements.delete(token);
        syncCornerClearance();
        teardownObserversIfIdle();
      }
      return;
    }

    ensureObservers();
    activeCornerElements.set(token, el);
    clearanceResizeObserver?.observe(el);
    syncCornerClearance();

    return () => {
      clearanceResizeObserver?.unobserve(el);
      activeCornerElements.delete(token);
      syncCornerClearance();
      teardownObserversIfIdle();
    };
  }, [ref, active]);
}

/* ============================================================================
 * Subtle Geometric Top-Right Hairline Pattern
 * ============================================================================ */

export type CornerNoticePatternKind = "orbit" | "grid" | "rays" | "none";

export function CornerNoticePattern({ kind }: { kind: CornerNoticePatternKind }) {
  if (kind === "none") return null;

  return (
    <svg
      className="mc-notice-pattern"
      viewBox="0 0 220 160"
      fill="none"
      aria-hidden="true"
    >
      {kind === "orbit" && (
        <>
          <circle cx="190" cy="10" r="46" />
          <circle cx="190" cy="10" r="86" />
          <circle cx="190" cy="10" r="128" />
          <path d="M60 160 220 0M0 58h220M150 0v160" />
          <circle cx="150" cy="58" r="3.2" fill="var(--brand)" stroke="none" opacity="0.72" />
        </>
      )}
      {kind === "grid" && (
        <>
          {[30, 60, 90, 120, 150, 180, 210].map((x) => (
            <path key={`x${x}`} d={`M${x} 0v160`} />
          ))}
          {[20, 50, 80, 110, 140].map((y) => (
            <path key={`y${y}`} d={`M0 ${y}h220`} />
          ))}
          <rect x="150" y="50" width="30" height="30" fill="var(--brand)" fillOpacity="0.07" />
          <circle cx="180" cy="50" r="3.2" fill="var(--brand)" stroke="none" opacity="0.72" />
        </>
      )}
      {kind === "rays" && (
        <>
          {[0, 1, 2, 3, 4, 5, 6, 7].map((i) => (
            <path
              key={i}
              d={`M210 6 L${210 - Math.cos((i * Math.PI) / 16) * 230} ${6 + Math.sin((i * Math.PI) / 16) * 230}`}
            />
          ))}
          <path d="M120 6a90 90 0 0 0 90 90" />
          <circle cx="146" cy="70" r="3.2" fill="var(--brand)" stroke="none" opacity="0.72" />
        </>
      )}
    </svg>
  );
}

/* ============================================================================
 * Unified Persistent Corner Notice Card Surface
 * ============================================================================ */

export type CornerNoticeBadgeTone = "neutral" | "success" | "brand" | "warning";

export interface CornerNoticeCardProps {
  badge?: string;
  badgeTone?: CornerNoticeBadgeTone;
  pattern?: CornerNoticePatternKind;
  titleId?: string;
  title: ReactNode;
  body?: ReactNode;
  closeLabel?: string;
  closeDisabled?: boolean;
  onClose?: () => void;
  /** Optional leading footer slot (e.g., changelog link). */
  footerLeading?: ReactNode;
  /** Optional trailing footer slot (action buttons). */
  footerActions?: ReactNode;
  /** Optional extra body content rendered between description and footer. */
  children?: ReactNode;
  className?: string;
}

const BADGE_TONE_CLASS: Record<CornerNoticeBadgeTone, string> = {
  neutral: "bg-muted text-muted-foreground",
  success: "bg-success-soft text-success",
  brand: "bg-brand/10 text-brand",
  warning: "bg-warning-soft text-warning",
};

/**
 * Shared corner width matching the global toast stack (356px desktop, full
 * width with launcher inset gutters on narrow viewports).
 */
export const CORNER_NOTICE_WIDTH_CLASS =
  "w-[min(22.25rem,calc(100%-2*var(--chat-launcher-inset)))]";

export function CornerNoticeCard({
  badge,
  badgeTone = "neutral",
  pattern = "orbit",
  titleId,
  title,
  body,
  closeLabel,
  closeDisabled = false,
  onClose,
  footerLeading,
  footerActions,
  children,
  className,
}: CornerNoticeCardProps) {
  const hasFooter = footerLeading != null || footerActions != null;

  return (
    <div className={cn("mc-notice-card relative", className)}>
      <CornerNoticePattern kind={pattern} />
      <div className="relative px-4 pt-3 pb-4">
        <div className="mb-2 flex min-h-6 items-center justify-between gap-2">
          {badge ? (
            <span
              className={cn(
                "inline-flex h-5 max-w-full items-center truncate rounded-sm px-1.5 text-micro font-medium tracking-wide",
                BADGE_TONE_CLASS[badgeTone],
              )}
              dir="auto"
              title={badge}
            >
              {badge}
            </span>
          ) : (
            <span />
          )}
          {onClose && (
            <button
              type="button"
              aria-label={closeLabel ?? "Close"}
              disabled={closeDisabled}
              onClick={(e) => {
                e.stopPropagation();
                onClose();
              }}
              className="grid size-6 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground outline-none transition-colors duration-100 hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50"
            >
              <X className="size-3.5" />
            </button>
          )}
        </div>

        <h2
          id={titleId}
          dir="auto"
          className="pr-1 text-body-lg font-medium leading-6 text-foreground [overflow-wrap:anywhere]"
        >
          {title}
        </h2>

        {body && (
          <p
            dir="auto"
            className="mt-1 pr-1 text-label leading-5 text-muted-foreground [overflow-wrap:anywhere]"
          >
            {body}
          </p>
        )}

        {children}

        {hasFooter && (
          <div className="mt-3.5 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center">{footerLeading}</div>
            <div className="ml-auto flex items-center gap-1.5">{footerActions}</div>
          </div>
        )}
      </div>
    </div>
  );
}

/* ============================================================================
 * Stacked Persistent Corner Notices
 *
 * Displays persistent notice cards stacked behind each other: only the front
 * card is readable and focusable, up to two more peek 12px below it. Dismissing
 * the front card slides it away and glides the next one into place.
 * ============================================================================ */

export interface CornerNoticeItem {
  id: string;
  badge?: string;
  badgeTone?: CornerNoticeBadgeTone;
  title: string;
  text: string;
  pattern?: CornerNoticePatternKind;
  action?: {
    label: string;
    href?: string;
    onClick?: () => void;
    external?: boolean;
  };
  closeLabel?: string;
}

export interface CornerNoticeStackProps {
  notices: readonly CornerNoticeItem[];
  onDismiss?: (notice: CornerNoticeItem) => void;
  ariaLabel?: string;
  className?: string;
}

const STACK_PEEK_PX = 12;
const STACK_LEAVE_MS = 160;

export function CornerNoticeStack({
  notices,
  onDismiss,
  ariaLabel = "Notifications",
  className,
}: CornerNoticeStackProps) {
  const reducedMotion = useUIReducedMotion();
  const [items, setItems] = useState<CornerNoticeItem[]>(() => [...notices]);
  const [leavingIds, setLeavingIds] = useState<Set<string>>(() => new Set());
  const dismissedIdsRef = useRef<Set<string>>(new Set());
  const [prevNotices, setPrevNotices] = useState(notices);
  const [heights, setHeights] = useState<Record<string, number>>({});
  const cardRefs = useRef(new Map<string, HTMLElement>());
  const stackRef = useRef<HTMLElement>(null);
  const timersRef = useRef(new Map<string, number>());

  if (notices !== prevNotices) {
    setPrevNotices(notices);
    setItems(notices.filter((n) => !dismissedIdsRef.current.has(n.id)));
  }

  useEffect(() => {
    const timers = timersRef.current;
    return () => {
      timers.forEach((tid) => window.clearTimeout(tid));
      timers.clear();
    };
  }, []);

  const visible = items.filter((n) => !leavingIds.has(n.id));
  const behindCount = Math.min(Math.max(visible.length - 1, 0), 2);

  useCornerCardClearance(stackRef, visible.length > 0);

  useLayoutEffect(() => {
    const measure = () => {
      const next: Record<string, number> = {};
      cardRefs.current.forEach((el, id) => {
        next[id] = el.scrollHeight + el.offsetHeight - el.clientHeight;
      });
      setHeights(next);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    cardRefs.current.forEach((el) => ro.observe(el));
    return () => ro.disconnect();
  }, [items]);

  const handleDismiss = (notice: CornerNoticeItem) => {
    if (leavingIds.has(notice.id)) return;
    setLeavingIds((prev) => new Set(prev).add(notice.id));
    onDismiss?.(notice);

    const delay = reducedMotion ? 0 : STACK_LEAVE_MS;
    const tid = window.setTimeout(() => {
      timersRef.current.delete(notice.id);
      dismissedIdsRef.current.add(notice.id);
      setItems((list) => list.filter((n) => n.id !== notice.id));
      setLeavingIds((prev) => {
        const next = new Set(prev);
        next.delete(notice.id);
        return next;
      });
    }, delay);
    timersRef.current.set(notice.id, tid);
  };

  if (items.length === 0) return null;

  const frontHeight = visible[0] ? (heights[visible[0].id] ?? 0) : 0;

  return (
    <section
      ref={stackRef}
      aria-label={ariaLabel}
      data-slot="corner-notice-stack"
      className={cn("mc-notice-stack", CORNER_NOTICE_WIDTH_CLASS, className)}
      style={{
        height: visible.length ? frontHeight + behindCount * STACK_PEEK_PX : 0,
        transition: reducedMotion ? "none" : undefined,
      }}
    >
      {items.map((notice) => {
        const index = visible.findIndex((n) => n.id === notice.id);
        const leaving = index === -1;
        const depth = Math.max(0, index);
        if (!leaving && depth > 3) return null;
        const isBehind = !leaving && depth > 0;
        const ownHeight = heights[notice.id] ?? frontHeight;
        const y =
          leaving || depth === 0
            ? 0
            : frontHeight - Math.min(ownHeight, frontHeight) + Math.min(depth, 2) * STACK_PEEK_PX;
        const scale = leaving ? 1 : 1 - Math.min(depth, 2) * 0.05;
        const titleId = `corner-notice-${notice.id}-title`;

        return (
          <article
            key={notice.id}
            ref={(el) => {
              if (el) cardRefs.current.set(notice.id, el);
              else cardRefs.current.delete(notice.id);
            }}
            className="mc-notice-stack-card"
            data-depth={leaving ? undefined : depth}
            data-leaving={leaving ? "true" : undefined}
            aria-labelledby={titleId}
            aria-hidden={isBehind || undefined}
            inert={isBehind || leaving ? true : undefined}
            style={{
              zIndex: leaving ? 10 : 10 - depth,
              transform: leaving ? undefined : `translateY(${y}px) scale(${scale})`,
              opacity: depth > 2 ? 0 : undefined,
              maxHeight: isBehind && frontHeight ? frontHeight : undefined,
              transition: reducedMotion ? "none" : undefined,
            }}
          >
            <CornerNoticeCard
              badge={notice.badge}
              badgeTone={notice.badgeTone}
              pattern={notice.pattern ?? "orbit"}
              titleId={titleId}
              title={notice.title}
              body={notice.text}
              closeLabel={notice.closeLabel ?? `Dismiss ${notice.title}`}
              onClose={() => handleDismiss(notice)}
              footerActions={
                notice.action ? (
                  notice.action.href ? (
                    <a
                      href={notice.action.href}
                      onClick={notice.action.onClick}
                      className="mc-toast-btn text-caption no-underline"
                      {...(notice.action.external
                        ? { target: "_blank", rel: "noreferrer" }
                        : {})}
                    >
                      {notice.action.label}
                      {notice.action.external && (
                        <ArrowUpRight className="size-3 text-muted-foreground" />
                      )}
                    </a>
                  ) : (
                    <button
                      type="button"
                      className="mc-toast-btn text-caption"
                      onClick={notice.action.onClick}
                    >
                      {notice.action.label}
                    </button>
                  )
                ) : undefined
              }
            />
          </article>
        );
      })}
    </section>
  );
}
