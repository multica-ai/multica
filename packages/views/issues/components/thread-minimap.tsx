import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { AnimatePresence, usePresence } from "motion/react";
import type { Nodes } from "mdast";
import { unified } from "unified";
import remarkParse from "remark-parse";
import remarkGfm from "remark-gfm";
import { ArrowDown, ArrowUp, CheckCircle2, ChevronRight, ListTree } from "@multica/ui/icons";
import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useActorName } from "@multica/core/workspace/hooks";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import { useT, useTimeAgo } from "../../i18n";
import { ProgressRing } from "./progress-ring";

// ThreadMinimap — quick-jump rail with a complete issue outline.
// The outline opens with the issue itself (title + description) and, when the
// issue has children, its sub-issues overview; every thread follows as a long
// tick with each reply a short tick beneath it, so the rail doubles as a map
// of where the conversation runs long. Hovering or focusing any tick opens one
// stationary, scrollable outline of those destinations. Rows jump to the same
// anchors as the ticks, including replies inside collapsed or resolved threads.
// Resolved threads start folded to their root row, on the rail and in the
// outline alike, until the reader expands them from the outline.

/**
 * Most ticks the rail draws before it drops the reply ticks and keeps one per
 * thread. Past this, ticks compressed to their minimum pitch stop being
 * individually targetable; the outline still lists every reply.
 */
function MinimapOutlineCard({
  cardRef,
  reducedMotion,
  onPointerEnter,
  onPointerLeave,
  onFocusCapture,
  onBlurCapture,
  children,
}: {
  cardRef: RefObject<HTMLDivElement | null>;
  reducedMotion: boolean;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
  onFocusCapture: () => void;
  onBlurCapture: () => void;
  children: ReactNode;
}) {
  const [isPresent, safeToRemove] = usePresence();

  useLayoutEffect(() => {
    const el = cardRef.current;
    if (!el || reducedMotion || typeof el.animate !== "function") return;
    const anim = el.animate(
      [
        { opacity: 0, translate: "6px 0", scale: "0.97" },
        { opacity: 1, translate: "0 0", scale: "1" },
      ],
      { duration: UI_MOTION_DURATION.fast * 1000, easing: UI_EASE_OUT_CSS },
    );
    return () => { anim.cancel(); };
  }, [cardRef, reducedMotion]);

  useEffect(() => {
    if (isPresent) return;
    const el = cardRef.current;
    if (el && !reducedMotion && typeof el.animate === "function") {
      const anim = el.animate(
        [
          { opacity: 1, translate: "0 0", scale: "1" },
          { opacity: 0, translate: "4px 0", scale: "0.97" },
        ],
        { duration: UI_MOTION_DURATION.micro * 1000, easing: "cubic-bezier(0.4, 0, 1, 1)", fill: "forwards" },
      );
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        safeToRemove();
      };
      anim.onfinish = finish;
      anim.oncancel = finish;
      return () => { anim.cancel(); };
    }
    safeToRemove();
    return undefined;
  }, [cardRef, isPresent, reducedMotion, safeToRemove]);

  return (
    <div
      ref={cardRef}
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      onFocusCapture={onFocusCapture}
      onBlurCapture={onBlurCapture}
      // Centered with auto margins, never a translate utility: the enter/exit
      // animation writes `translate`, which would drop the card by half its
      // height mid-animation and overflow the panel into a second scrollbar.
      className={cn(
        "absolute inset-y-0 right-8 my-auto h-fit max-h-[calc(100%-3rem)] w-80 max-w-[calc(100vw-4rem)] origin-right overflow-y-auto overscroll-contain rounded-xl bg-popover p-2 text-body text-popover-foreground shadow-floating ring-1 ring-foreground/10",
        isPresent ? "pointer-events-auto" : "pointer-events-none",
      )}
    >
      {children}
    </div>
  );
}

export const MAX_RAIL_TICKS = 80;

/** Intent delay before the card first appears; gliding afterwards is instant. */
const PREVIEW_OPEN_DELAY_MS = 150;
/** Grace period on leave — long enough to travel from rail onto the card. */
const PREVIEW_CLOSE_DELAY_MS = 150;

// Hover wave — Dock-style proximity magnification
//
// While the pointer travels along the rail, every tick scales with a cosine
// falloff of its distance to the cursor, so the hovered tick peaks and its
// neighbours taper off like a wave. Driven per-pointermove with direct style
// writes (no React re-render), batched read-then-write inside one rAF, on the
// compositor-friendly native `scale` property; the 100ms ease-out transition
// on the tick smooths between pointer samples and settles the collapse on
// leave. Only the hovered tick darkens — neighbours grow but keep their color.

/** Distance (px) at which a tick stops feeling the wave — ~4 tick pitches. */
const WAVE_RADIUS_PX = 56;
/** Peak horizontal scale of the hovered tick (12px base → 18px, staying inside 12–30px from the panel edge). */
const WAVE_MAX_SCALE = 1.5;

/**
 * Horizontal scale for a tick whose center is `distancePx` from the pointer.
 * Cosine-squared bell: smooth at the peak and at the radius edge (no kinks).
 */
export function waveScale(distancePx: number): number {
  const d = Math.abs(distancePx);
  if (d >= WAVE_RADIUS_PX) return 1;
  const t = Math.cos(((d / WAVE_RADIUS_PX) * Math.PI) / 2);
  return 1 + (WAVE_MAX_SCALE - 1) * t * t;
}

/**
 * Caps applied by `commentPreview`. Outline labels truncate visually,
 * but agent comments can be tens of KB of
 * markdown — capping here keeps the flattened strings (and the aria-labels
 * derived from them) small instead of shipping the whole comment into the DOM.
 */
const PREVIEW_TITLE_MAX = 200;
const PREVIEW_BODY_MAX = 300;
const previewParser = unified().use(remarkParse).use(remarkGfm);

function previewText(node: Nodes): string {
  switch (node.type) {
    case "text":
    case "inlineCode":
      return node.value;
    case "image":
    case "imageReference":
      return node.alt ?? "";
    case "code":
    case "html":
      return "";
    case "break":
      return "\n";
    default:
      if (!("children" in node)) return "";
      return node.children.map(previewText).join(
        ["root", "blockquote", "list", "listItem", "table", "tableRow"].includes(node.type) ? "\n" : "",
      );
  }
}

/**
 * Flatten comment markdown into a plain-text preview: `title` is the first
 * non-empty line (bold in the card), `body` is the remaining lines joined
 * into one muted excerpt. Read parsed text so escaped punctuation is decoded
 * once and never treated as Markdown syntax. Code blocks stay out of excerpts.
 */
export function commentPreview(markdown: string): { title: string; body: string } {
  const lines = previewText(previewParser.parse(markdown))
    .split(/\r?\n/)
    .map((line) => line.replace(/\s+/g, " ").trim())
    .filter(Boolean);
  return {
    title: (lines[0] ?? "").slice(0, PREVIEW_TITLE_MAX),
    body: lines.slice(1).join(" ").slice(0, PREVIEW_BODY_MAX),
  };
}

export interface ThreadMinimapThread {
  /** Root comment id — also the `comment-${id}` DOM anchor of the rendered row. */
  id: string;
  /** The thread's root comment entry (preview text + author fallback). */
  entry: TimelineEntry;
  /**
   * Whether the thread carries a resolution — derived by the caller with
   * `deriveThreadResolution`, so it covers both "Resolve thread" (root) and
   * "Resolve thread with comment" (reply), and stays true while the user has
   * a folded resolved thread expanded.
   */
  resolved: boolean;
  /** Unique authors across the root and every nested reply, in first-seen order. */
  participants: TimelineEntry[];
  /**
   * Live (non-deleted) replies in timeline order. Each gets a short tick and an
   * outline row unless its resolved thread is folded in the outline; its
   * `comment-${id}` anchor exists only once the thread is expanded in the
   * timeline, which the caller's `onJump` takes care of.
   */
  replies: TimelineEntry[];
  /** The reply that resolved the thread ("Resolve thread with comment"), if any. */
  resolutionReplyId: string | null;
  /** Reply IDs currently folded behind an agent-handoff bar (MUL-11552). */
  foldedHandoffIds?: ReadonlySet<string>;
  /**
   * When set, this entry represents a folded group of standalone top-level
   * agent-handoff threads so they remain visible and expandable in the outline.
   */
  topLevelHandoffFold?: {
    commentIds: string[];
    count: number;
  };
}

interface ThreadMinimapProps {
  /** The issue title + description section; always the first destination. */
  description: { targetId: string; title: string; onJump: () => void };
  /** The sub-issues overview; omitted when the issue has no children. */
  subIssues?: { targetId: string; done: number; total: number; onJump: () => void };
  threads: ThreadMinimapThread[];
  /** The issue detail scroll container; null until its callback ref populates. */
  scrollContainerEl: HTMLElement | null;
  /** Called with a thread root id or a reply id. */
  onJump: (commentId: string) => void;
  /** Called when the reader clicks a folded handoff group row in the outline. */
  onExpandHandoffs?: (commentIds: readonly string[]) => void;
  /** Called when the bottom end-cap arrow is clicked; defaults to scrolling to the container end. */
  onJumpToBottom?: () => void;
  /** True while virtualized tail rows are still unrendered, so the reader is not yet at the bottom. */
  tailPending?: boolean;
  /** Positioning within the page (e.g. `absolute right-3 top-12 bottom-0`) — owned by the caller, like FindBar. */
  className?: string;
}

/** An issue section ahead of the discussion: the description or the sub-issues overview. */
interface MinimapSectionItem<K extends "description" | "subIssues"> {
  kind: K;
  /** The section's DOM id — both its item identity and its scroll anchor. */
  id: string;
  anchorId: string;
}

/** A thread root or one of its replies. */
interface MinimapCommentItem<K extends "thread" | "reply"> {
  kind: K;
  /** Comment id; its DOM anchor is `comment-${id}`. */
  id: string;
  anchorId: string;
  entry: TimelineEntry;
  /** The thread itself for a root, the enclosing thread for a reply. */
  thread: ThreadMinimapThread;
  /** Index of the enclosing thread's own item. */
  threadIndex: number;
}

/** A collapsed group of intermediate agent-handoff comments (in-thread or top-level). */
interface MinimapHandoffFoldItem {
  kind: "handoff-fold";
  id: string;
  anchorId: string;
  commentIds: string[];
  count: number;
  topLevel?: boolean;
  thread: ThreadMinimapThread;
  threadIndex: number;
}

/** One rail tick / outline row. */
type MinimapItem =
  | MinimapSectionItem<"description">
  | MinimapSectionItem<"subIssues">
  | MinimapCommentItem<"thread">
  | MinimapCommentItem<"reply">
  | MinimapHandoffFoldItem;

function isThreadFolded(thread: ThreadMinimapThread, expandedResolvedIds: ReadonlySet<string>) {
  return thread.resolved && thread.replies.length > 0 && !expandedResolvedIds.has(thread.id);
}

function buildItems(
  descriptionId: string,
  subIssuesId: string | undefined,
  threads: readonly ThreadMinimapThread[],
  expandedResolvedIds: ReadonlySet<string>,
): MinimapItem[] {
  const items: MinimapItem[] = [
    { kind: "description", id: descriptionId, anchorId: descriptionId },
  ];
  if (subIssuesId) items.push({ kind: "subIssues", id: subIssuesId, anchorId: subIssuesId });
  for (const thread of threads) {
    const threadIndex = items.length;
    if (thread.topLevelHandoffFold) {
      items.push({
        kind: "handoff-fold",
        id: thread.id,
        anchorId: thread.id,
        commentIds: thread.topLevelHandoffFold.commentIds,
        count: thread.topLevelHandoffFold.count,
        topLevel: true,
        thread,
        threadIndex,
      });
      continue;
    }
    items.push({
      kind: "thread", id: thread.id, anchorId: `comment-${thread.id}`,
      entry: thread.entry, thread, threadIndex,
    });
    if (isThreadFolded(thread, expandedResolvedIds)) continue;
    const foldedIds = thread.foldedHandoffIds;
    let i = 0;
    while (i < thread.replies.length) {
      const reply = thread.replies[i]!;
      if (foldedIds?.has(reply.id)) {
        const grouped: string[] = [];
        while (i < thread.replies.length && foldedIds.has(thread.replies[i]!.id)) {
          grouped.push(thread.replies[i]!.id);
          i += 1;
        }
        items.push({
          kind: "handoff-fold",
          id: `handoff-fold:${grouped[0]!}`,
          anchorId: `comment-${thread.id}`,
          commentIds: grouped,
          count: grouped.length,
          thread,
          threadIndex,
        });
        continue;
      }
      items.push({
        kind: "reply", id: reply.id, anchorId: `comment-${reply.id}`,
        entry: reply, thread, threadIndex,
      });
      i += 1;
    }
  }
  return items;
}

const EMPTY_PREVIEW = { title: "", body: "" };

// useVisibleAnchorIds — "which rail destinations are on screen right now"
//
// Which ticked destinations intersect the scroll viewport, so the rail can
// darken their ticks. A thread root's anchor wraps its whole card, so a thread
// tick stays dark while any of the thread is on screen; a reply's anchor is its
// own row; the description and sub-issues anchors wrap their sections.
// Deliberately the rail's alone: "on screen" is a set, not a point, and
// only a column of ticks can show a span without suggesting multiple selection.
//
// Computed from DOM rects on scroll/resize instead of an IntersectionObserver
// because Virtuoso mounts/unmounts rows while scrolling — an observer would
// lose its targets. Unmounted rows are by definition outside the (overscanned)
// viewport, and replies of a folded thread have no row at all, so "no element"
// correctly counts as not visible.

function sameIdSet(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false;
  for (const v of a) if (!b.has(v)) return false;
  return true;
}

const SCROLL_EDGE_EPSILON_PX = 16;

interface MinimapScrollState {
  visibleIds: Set<string>;
  atTop: boolean;
  atBottom: boolean;
}

const EMPTY_SCROLL_STATE: MinimapScrollState = {
  visibleIds: new Set(),
  atTop: false,
  atBottom: false,
};

function useMinimapScrollState(
  anchorIds: readonly string[],
  scrollContainerEl: HTMLElement | null,
  tailPending: boolean,
): MinimapScrollState {
  const [state, setState] = useState<MinimapScrollState>(EMPTY_SCROLL_STATE);

  useEffect(() => {
    const container = scrollContainerEl;
    if (!container) {
      setState(EMPTY_SCROLL_STATE);
      return;
    }

    let raf = 0;
    const compute = () => {
      raf = 0;
      const rect = container.getBoundingClientRect();
      const nextIds = new Set<string>();
      for (const id of anchorIds) {
        const el = document.getElementById(id);
        if (!el) continue;
        const r = el.getBoundingClientRect();
        if (r.bottom > rect.top && r.top < rect.bottom) nextIds.add(id);
      }
      const atTop = container.scrollTop <= SCROLL_EDGE_EPSILON_PX;
      const atBottom =
        !tailPending &&
        container.scrollHeight - container.scrollTop - container.clientHeight <= SCROLL_EDGE_EPSILON_PX;

      setState((prev) =>
        sameIdSet(prev.visibleIds, nextIds) && prev.atTop === atTop && prev.atBottom === atBottom
          ? prev
          : { visibleIds: nextIds, atTop, atBottom },
      );
    };
    const schedule = () => {
      if (!raf) raf = requestAnimationFrame(compute);
    };

    compute();
    container.addEventListener("scroll", schedule, { passive: true });
    // Content height changes without scroll events: Virtuoso mounting rows
    // after first paint, streamed agent replies growing, window resizes.
    const ro = new ResizeObserver(schedule);
    ro.observe(container);
    if (container.firstElementChild) ro.observe(container.firstElementChild);
    return () => {
      container.removeEventListener("scroll", schedule);
      ro.disconnect();
      if (raf) cancelAnimationFrame(raf);
    };
  }, [anchorIds, scrollContainerEl, tailPending]);

  return state;
}

function MinimapEdgeCap({
  direction,
  label,
  disabled,
  reducedMotion,
  onPointerEnter,
  onPointerLeave,
  onClick,
}: {
  direction: "top" | "bottom";
  label: string;
  disabled: boolean;
  reducedMotion: boolean;
  onPointerEnter: () => void;
  onPointerLeave: () => void;
  onClick: React.MouseEventHandler<HTMLButtonElement>;
}) {
  const capRef = useRef<HTMLDivElement | null>(null);
  const [isPresent, safeToRemove] = usePresence();
  const isTop = direction === "top";
  const offset = isTop ? "0 4px" : "0 -4px";

  useLayoutEffect(() => {
    const el = capRef.current;
    if (!el || reducedMotion || typeof el.animate !== "function") return;
    const anim = el.animate(
      [
        { opacity: 0, translate: offset },
        { opacity: 1, translate: "0 0" },
      ],
      { duration: UI_MOTION_DURATION.fast * 1000, easing: UI_EASE_OUT_CSS },
    );
    return () => { anim.cancel(); };
  }, [offset, reducedMotion]);

  useEffect(() => {
    if (isPresent) return;
    const el = capRef.current;
    if (el && !reducedMotion && typeof el.animate === "function") {
      const anim = el.animate(
        [
          { opacity: 1, translate: "0 0" },
          { opacity: 0, translate: offset },
        ],
        { duration: UI_MOTION_DURATION.micro * 1000, easing: "cubic-bezier(0.4, 0, 1, 1)", fill: "forwards" },
      );
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        safeToRemove();
      };
      anim.onfinish = finish;
      anim.oncancel = finish;
      return () => { anim.cancel(); };
    }
    safeToRemove();
    return undefined;
  }, [isPresent, offset, reducedMotion, safeToRemove]);

  return (
    <div
      ref={capRef}
      inert={!isPresent || undefined}
      onPointerEnter={onPointerEnter}
      onPointerLeave={onPointerLeave}
      // Seated directly outside the tick stack with seamless padding (no gap),
      // so pointer travel from the rail onto the arrow never triggers leave
      // and the ticks themselves never shift vertically.
      className={cn(
        "absolute -right-0.5 flex justify-end",
        isTop ? "bottom-full pb-1" : "top-full pt-1",
        isPresent ? "pointer-events-auto" : "pointer-events-none",
      )}
    >
      <TooltipHint label={label} side="left">
        <button
          type="button"
          data-minimap-edge={direction}
          aria-label={label}
          disabled={disabled}
          onClick={onClick}
          className={cn(
            "flex h-6 w-5 items-center justify-center rounded-md transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            disabled
              ? "cursor-default text-faint-foreground"
              : "cursor-pointer text-muted-foreground hover:bg-surface-hover hover:text-foreground",
          )}
        >
          {isTop ? <ArrowUp className="size-3.5" /> : <ArrowDown className="size-3.5" />}
        </button>
      </TooltipHint>
    </div>
  );
}

/**
 * The item currently highlighted in the outline and rail. Keyed by item id, not
 * position, so sub-issues appearing or a thread folding doesn't shift the
 * highlight onto a different row.
 */
interface PreviewAnchor {
  id: string;
}

function MinimapTick({
  kind,
  itemId,
  label,
  inViewport,
  isHighlighted,
  onClick,
}: {
  kind: MinimapItem["kind"];
  /** Item id — how pointer and focus handlers map a tick back to its row. */
  itemId: string;
  label: string;
  inViewport: boolean;
  /** The corresponding outline row is active. */
  isHighlighted: boolean;
  onClick: React.MouseEventHandler<HTMLButtonElement>;
}) {
  const isReply = kind === "reply";
  return (
    <button
      type="button"
      aria-label={label}
      data-item-id={itemId}
      // Reply ticks stay out of the tab order: dozens of stops on a 6px rail
      // would bury the thread ticks. Keyboard users reach every reply through
      // the outline, which opens as soon as a thread tick takes focus.
      tabIndex={isReply ? -1 : undefined}
      onClick={onClick}
      // 18px wide, tick flushed to the right end: with the rail inset 12px
      // (see the caller's className) the hit strip and peak hover wave span
      // 12–30px from the panel edge, leaving 10px resting clearance and 4px
      // active/hit clearance against the reading column's 34px symmetric
      // visual margin in both classic (`--sb-gutter: 10px`) and overlay
      // scrollbar modes — so it never sits on the scrollbar nor on body text.
      // Reply ticks take half the pitch, so a thread's replies pack tightly
      // under it and each thread reads as one group.
      className={cn(
        "group/tick flex w-[18px] cursor-pointer items-center justify-end focus-visible:outline-none",
        isReply ? "min-h-1 flex-[0_1_0.4375rem]" : "min-h-[5px] flex-[0_1_0.875rem]",
      )}
    >
      <span
        className={cn(
          // Enlargement is a right-anchored `scale` (compositor-friendly, and
          // what the JS wave writes inline), so ticks grow inward, away from
          // the scrollbar. The 100ms ease-out doubles as smoothing between
          // pointer samples and as the settle on leave. Reply ticks are half
          // the length of thread ticks and share their colors.
          "h-0.5 origin-right rounded-full transition-[scale,background-color] duration-100 ease-ui-out motion-reduce:transition-none",
          isReply ? "w-1.5" : "w-3",
          inViewport ? "bg-foreground/70" : "bg-muted-foreground/30",
          !isHighlighted && "group-hover/tick:bg-foreground",
          // CSS floor states for when no inline wave value is present:
          // the open card's tick stays grown while the pointer rests on the
          // card, keyboard focus grows without a pointer, and reduced-motion
          // swaps the wave for a plain hover grow.
          isHighlighted && "scale-x-[1.5] bg-brand",
          "group-focus-visible/tick:scale-x-[1.5]",
          !isHighlighted && "group-focus-visible/tick:bg-foreground",
          "motion-reduce:group-hover/tick:scale-x-[1.5]",
        )}
      />
    </button>
  );
}

interface ThreadOutlineData {
  description: ThreadMinimapProps["description"];
  subIssues?: ThreadMinimapProps["subIssues"];
  threads: ThreadMinimapThread[];
}

function useThreadOutlineModel({ description, subIssues, threads }: ThreadOutlineData) {
  const { t } = useT("issues");
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const [expandedResolvedIds, setExpandedResolvedIds] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const toggleThreadReplies = useCallback((threadId: string) => {
    setExpandedResolvedIds((prev) => {
      const next = new Set(prev);
      if (!next.delete(threadId)) next.add(threadId);
      return next;
    });
  }, []);
  const descriptionId = description.targetId;
  const subIssuesId = subIssues?.targetId;
  const items = useMemo(
    () => buildItems(descriptionId, subIssuesId, threads, expandedResolvedIds),
    [descriptionId, subIssuesId, threads, expandedResolvedIds],
  );
  const indexById = useMemo(
    () => new Map(items.map((item, i) => [item.id, i] as const)),
    [items],
  );

  // Flattened previews, cached per comment by content so an unrelated timeline
  // update (reaction, new reply elsewhere) doesn't re-flatten every comment.
  // Section items have no comment body; their titles come from props.
  const prevPreviewsRef = useRef<Map<string, { content: string | undefined; preview: { title: string; body: string } }>>(new Map());
  const previews = useMemo(() => {
    const next = new Map<string, { content: string | undefined; preview: { title: string; body: string } }>();
    const arr = items.map((item) => {
      if (item.kind === "description" || item.kind === "subIssues" || item.kind === "handoff-fold") {
        return EMPTY_PREVIEW;
      }
      const cached = prevPreviewsRef.current.get(item.id);
      const preview =
        cached && cached.content === item.entry.content
          ? cached.preview
          : commentPreview(item.entry.content ?? "");
      next.set(item.id, { content: item.entry.content, preview });
      return preview;
    });
    prevPreviewsRef.current = next;
    return arr;
  }, [items]);

  const actorName = useCallback(
    (entry: TimelineEntry) => entry.actor_name || getActorName(entry.actor_type, entry.actor_id),
    [getActorName],
  );
  const itemTitle = useCallback(
    (item: MinimapItem, index: number) => {
      if (item.kind === "description") return description.title.slice(0, PREVIEW_TITLE_MAX);
      if (item.kind === "subIssues") return t(($) => $.detail.sub_issues_label);
      if (item.kind === "handoff-fold") {
        return t(($) => $.comment.handoff_fold.minimap_folded, { count: item.count });
      }
      return isDeletedComment(item.entry)
        ? t(($) => $.comment.deleted_placeholder)
        : previews[index]!.title || actorName(item.entry);
    },
    [actorName, description.title, previews, t],
  );
  // Accessible name shared by a tick and its outline row: the description row
  // shows the issue title but is announced as the description, resolution is
  // announced on thread ticks, and a reply names its author up front.
  const itemLabel = useCallback(
    (item: MinimapItem, index: number) => {
      if (item.kind === "description") return t(($) => $.detail.description_nav_label);
      const title = itemTitle(item, index);
      if (item.kind === "subIssues" || item.kind === "handoff-fold") return title;
      if (item.kind === "reply") {
        return t(($) => $.detail.thread_nav_reply_label, { author: actorName(item.entry), title });
      }
      return item.thread.resolved ? t(($) => $.detail.thread_nav_resolved_label, { title }) : title;
    },
    [actorName, itemTitle, t],
  );
  const avatarFor = useCallback(
    (entry: TimelineEntry, size: "xs" | "sm") => {
      const name = actorName(entry);
      const avatarUrl = entry.actor_avatar_url?.startsWith("/")
        ? resolvePublicFileUrl(entry.actor_avatar_url)
        : entry.actor_avatar_url ?? getActorAvatarUrl(entry.actor_type, entry.actor_id);
      return (
        <ActorAvatar
          name={name}
          initials={getActorInitials(entry.actor_type, entry.actor_id, name)}
          avatarUrl={avatarUrl}
          isAgent={entry.actor_type === "agent"}
          size={size}
        />
      );
    },
    [actorName, getActorAvatarUrl, getActorInitials],
  );

  return {
    t,
    items,
    indexById,
    expandedResolvedIds,
    toggleThreadReplies,
    actorName,
    itemTitle,
    itemLabel,
    avatarFor,
  };
}

function ThreadOutlineList({
  items,
  subIssues,
  activeIndex,
  expandedResolvedIds,
  actorName,
  itemTitle,
  itemLabel,
  avatarFor,
  onActivate,
  onJump,
  onToggleThreadReplies,
}: {
  items: readonly MinimapItem[];
  subIssues?: ThreadMinimapProps["subIssues"];
  activeIndex?: number;
  expandedResolvedIds: ReadonlySet<string>;
  actorName: (entry: TimelineEntry) => string;
  itemTitle: (item: MinimapItem, index: number) => string;
  itemLabel: (item: MinimapItem, index: number) => string;
  avatarFor: (entry: TimelineEntry, size: "xs" | "sm") => ReactNode;
  onActivate?: (itemId: string) => void;
  onJump: (item: MinimapItem, event: React.MouseEvent<HTMLButtonElement>) => void;
  onToggleThreadReplies: (threadId: string, event: React.MouseEvent<HTMLButtonElement>) => void;
}) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const rowClassName =
    "flex min-w-0 flex-1 items-center gap-3 rounded-md px-3 py-2 text-left text-body text-muted-foreground transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring data-active:font-medium data-active:text-brand";

  return (
    /* One <li> per item, sections and replies included, so row index === item index. */
    <ul>
      {items.map((item, index) => {
        const title = itemTitle(item, index);
        const rowProps = {
          type: "button" as const,
          onPointerEnter: onActivate ? () => onActivate(item.id) : undefined,
          onFocus: onActivate ? () => onActivate(item.id) : undefined,
          onClick: (event: React.MouseEvent<HTMLButtonElement>) => onJump(item, event),
          "data-active": activeIndex === index || undefined,
          "aria-label": itemLabel(item, index),
        };

        if (item.kind === "description") {
          return (
            <li key={item.id} className="flex items-center">
              <button {...rowProps} className={rowClassName}>
                <span className="min-w-0 flex-1 truncate">{title}</span>
              </button>
            </li>
          );
        }

        if (item.kind === "subIssues") {
          const progress = subIssues
            ? t(($) => $.detail.sub_issues_nav_progress, { done: subIssues.done, total: subIssues.total })
            : undefined;
          return (
            <li key={item.id} className="flex items-center">
              <button {...rowProps} aria-description={progress} className={rowClassName}>
                <span className="min-w-0 flex-1 truncate">{title}</span>
                {subIssues && (
                  <span
                    role="progressbar"
                    aria-label={title}
                    aria-valuemin={0}
                    aria-valuemax={subIssues.total}
                    aria-valuenow={subIssues.done}
                    aria-valuetext={progress}
                    className="inline-flex shrink-0 items-center gap-1.5 text-caption tabular-nums text-muted-foreground"
                  >
                    <ProgressRing done={subIssues.done} total={subIssues.total} />
                    <span>{subIssues.done}/{subIssues.total}</span>
                  </span>
                )}
              </button>
            </li>
          );
        }

        if (item.kind === "handoff-fold") {
          if (item.topLevel) {
            const participantNames = item.thread.participants.map(actorName);
            return (
              <li key={item.id} className="flex items-center gap-0.5">
                <button
                  {...rowProps}
                  className="flex w-full items-center gap-1.5 rounded-md py-1.5 pl-2.5 pr-3 text-left text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
                  <span className="min-w-0 flex-1 truncate">{title}</span>
                  {item.thread.participants.length > 0 && (
                    <span className="inline-flex shrink-0 items-center -space-x-1" aria-hidden="true">
                      {item.thread.participants.slice(0, 3).map((participant, participantIndex) => (
                        <span
                          key={`${participant.actor_type}:${participant.actor_id}`}
                          title={participantNames[participantIndex]!}
                          className="inline-flex rounded-full ring-2 ring-popover"
                        >
                          {avatarFor(participant, "xs")}
                        </span>
                      ))}
                    </span>
                  )}
                </button>
              </li>
            );
          }
          return (
            <li
              key={item.id}
              className="relative ml-3 before:absolute before:inset-y-0 before:left-0 before:w-px before:bg-surface-border"
            >
              <button
                {...rowProps}
                className="flex w-full items-center gap-1.5 rounded-md py-1 pl-3 pr-3 text-left text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <ChevronRight className="size-3 shrink-0" aria-hidden="true" />
                <span className="min-w-0 flex-1 truncate">{title}</span>
              </button>
            </li>
          );
        }

        if (item.kind === "reply") {
          return (
            // The guide line runs down the left of consecutive reply rows,
            // tying them to the thread row above.
            <li
              key={item.id}
              className="relative ml-3 before:absolute before:inset-y-0 before:left-0 before:w-px before:bg-surface-border"
            >
              <button
                {...rowProps}
                className="flex w-full items-center gap-2 rounded-md py-1 pl-3 pr-3 text-left text-label text-muted-foreground transition-colors hover:bg-surface-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring data-active:font-medium data-active:text-brand"
              >
                <span className="inline-flex shrink-0" aria-hidden="true">
                  {avatarFor(item.entry, "xs")}
                </span>
                <span className="min-w-0 flex-1 truncate">{title}</span>
                {item.thread.resolutionReplyId === item.id && (
                  <CheckCircle2
                    className="size-3 shrink-0 text-success"
                    aria-label={t(($) => $.comment.resolve.resolution_badge)}
                  />
                )}
                <span className="shrink-0 text-micro font-normal tabular-nums text-muted-foreground">
                  {timeAgo(item.entry.created_at)}
                </span>
              </button>
            </li>
          );
        }

        const thread = item.thread;
        const participantNames = thread.participants.map(actorName);
        const canFold = thread.resolved && thread.replies.length > 0;
        const folded = isThreadFolded(thread, expandedResolvedIds);
        return (
          <li key={item.id} className="flex items-center gap-0.5">
            <button
              {...rowProps}
              aria-description={participantNames.join(", ") || undefined}
              className={rowClassName}
            >
              <span className="flex min-w-0 flex-1 items-center gap-1.5">
                <span className="truncate">{title}</span>
                {thread.resolved && (
                  <CheckCircle2
                    className="size-3.5 shrink-0 text-success"
                    aria-label={t(($) => $.comment.resolve.thread_resolved_badge)}
                  />
                )}
              </span>
              <span className="inline-flex shrink-0 items-center -space-x-1.5" aria-hidden="true">
                {thread.participants.slice(0, 3).map((participant, participantIndex) => (
                  <span
                    key={`${participant.actor_type}:${participant.actor_id}`}
                    title={participantNames[participantIndex]!}
                    className="inline-flex rounded-full ring-2 ring-popover"
                  >
                    {avatarFor(participant, "sm")}
                  </span>
                ))}
                {thread.participants.length > 3 && (
                  <span
                    title={participantNames.slice(3).join(", ")}
                    className="inline-flex h-5 min-w-5 items-center justify-center rounded-full bg-muted px-0.5 text-micro font-medium tabular-nums text-muted-foreground ring-2 ring-popover"
                  >
                    +{thread.participants.length - 3}
                  </span>
                )}
              </span>
            </button>
            {canFold && (
              <button
                type="button"
                aria-expanded={!folded}
                aria-label={
                  folded
                    ? t(($) => $.detail.thread_nav_show_replies, { count: thread.replies.length })
                    : t(($) => $.detail.thread_nav_hide_replies)
                }
                onPointerEnter={onActivate ? () => onActivate(item.id) : undefined}
                onFocus={onActivate ? () => onActivate(item.id) : undefined}
                onClick={(event) => onToggleThreadReplies(thread.id, event)}
                className="flex h-7 shrink-0 items-center gap-0.5 rounded-md pl-1.5 pr-1 text-micro tabular-nums text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {thread.replies.length}
                <ChevronRight
                  aria-hidden="true"
                  className={cn(
                    "size-3.5 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                    !folded && "rotate-90",
                  )}
                />
              </button>
            )}
          </li>
        );
      })}
    </ul>
  );
}

const EMPTY_ANCHOR_IDS: readonly string[] = [];

/**
 * Header trigger for the same issue outline when the desktop reading pane is
 * narrower than `@xl` (36rem / 576px) and the right-edge tick rail yields so
 * the reading column stays symmetrically compact.
 */
export function ThreadOutlineButton({
  description,
  subIssues,
  threads,
  scrollContainerEl,
  onJump,
  onExpandHandoffs,
  onJumpToBottom,
  tailPending = false,
}: Pick<
  ThreadMinimapProps,
  "description" | "subIssues" | "threads" | "scrollContainerEl" | "onJump" | "onExpandHandoffs" | "onJumpToBottom" | "tailPending"
>) {
  const [open, setOpen] = useState(false);
  const {
    t,
    items,
    expandedResolvedIds,
    toggleThreadReplies,
    actorName,
    itemTitle,
    itemLabel,
    avatarFor,
  } = useThreadOutlineModel({ description, subIssues, threads });
  const { atTop, atBottom } = useMinimapScrollState(EMPTY_ANCHOR_IDS, scrollContainerEl, tailPending);

  const descriptionJump = description.onJump;
  const subIssuesJump = subIssues?.onJump;
  const handleJump = useCallback(
    (item: MinimapItem) => {
      if (item.kind === "handoff-fold") {
        onExpandHandoffs?.(item.commentIds);
        return;
      }
      setOpen(false);
      if (item.kind === "description") descriptionJump();
      else if (item.kind === "subIssues") subIssuesJump?.();
      else onJump(item.id);
    },
    [descriptionJump, subIssuesJump, onJump, onExpandHandoffs],
  );
  const handleJumpToTop = useCallback(() => {
    setOpen(false);
    descriptionJump();
  }, [descriptionJump]);
  const handleJumpToBottom = useCallback(() => {
    setOpen(false);
    if (onJumpToBottom) {
      onJumpToBottom();
    } else if (scrollContainerEl) {
      scrollContainerEl.scrollTop = scrollContainerEl.scrollHeight;
    }
  }, [onJumpToBottom, scrollContainerEl]);
  const handleToggleReplies = useCallback(
    (threadId: string) => {
      toggleThreadReplies(threadId);
    },
    [toggleThreadReplies],
  );

  // Same visibility rule as ThreadMinimap: a bare description alone needs no outline.
  if (threads.length === 0 && !subIssues) return null;

  const topLabel = atTop ? t(($) => $.detail.already_at_top) : t(($) => $.detail.scroll_to_top);
  const bottomLabel = atBottom
    ? t(($) => $.detail.already_at_bottom)
    : t(($) => $.detail.scroll_to_bottom);
  const edgeBtnClass =
    "flex min-w-0 flex-1 items-center justify-center gap-1.5 rounded-md px-2 py-1.5 text-caption transition-colors motion-reduce:transition-none focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <IconButton
            data-thread-outline-trigger=""
            label={t(($) => $.detail.quick_jump_label)}
            tooltipSide="bottom"
            variant={open ? "secondary" : "ghost"}
            className={open ? "" : "text-muted-foreground"}
          >
            <ListTree />
          </IconButton>
        }
      />
      <PopoverContent
        align="end"
        data-thread-outline-popover=""
        className="flex max-h-[min(28rem,calc(100dvh-5rem))] w-80 max-w-[calc(100vw-2rem)] flex-col gap-0 overflow-hidden p-0"
      >
        <nav
          aria-label={t(($) => $.detail.quick_jump_label)}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-2"
        >
          <ThreadOutlineList
            items={items}
            subIssues={subIssues}
            expandedResolvedIds={expandedResolvedIds}
            actorName={actorName}
            itemTitle={itemTitle}
            itemLabel={itemLabel}
            avatarFor={avatarFor}
            onJump={handleJump}
            onToggleThreadReplies={handleToggleReplies}
          />
        </nav>
        <div className="flex shrink-0 items-center gap-1 border-t border-border/60 p-1.5">
          <button
            type="button"
            data-outline-edge="top"
            aria-label={topLabel}
            disabled={atTop}
            onClick={handleJumpToTop}
            className={cn(
              edgeBtnClass,
              atTop
                ? "cursor-default text-faint-foreground"
                : "cursor-pointer text-muted-foreground hover:bg-surface-hover hover:text-foreground",
            )}
          >
            <ArrowUp className="size-3.5 shrink-0" />
            <span className="truncate">{topLabel}</span>
          </button>
          <button
            type="button"
            data-outline-edge="bottom"
            aria-label={bottomLabel}
            disabled={atBottom}
            onClick={handleJumpToBottom}
            className={cn(
              edgeBtnClass,
              atBottom
                ? "cursor-default text-faint-foreground"
                : "cursor-pointer text-muted-foreground hover:bg-surface-hover hover:text-foreground",
            )}
          >
            <ArrowDown className="size-3.5 shrink-0" />
            <span className="truncate">{bottomLabel}</span>
          </button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

export function ThreadMinimap({
  description,
  subIssues,
  threads,
  scrollContainerEl,
  onJump,
  onExpandHandoffs,
  onJumpToBottom,
  tailPending = false,
  className,
}: ThreadMinimapProps) {
  const {
    t,
    items,
    indexById,
    expandedResolvedIds,
    toggleThreadReplies,
    actorName,
    itemTitle,
    itemLabel,
    avatarFor,
  } = useThreadOutlineModel({ description, subIssues, threads });
  // Item indexes that get a rail tick: every destination while they fit;
  // beyond MAX_RAIL_TICKS the reply ticks drop and sections + threads remain.
  const railIndexes = useMemo(() => {
    const tickable = items.flatMap((item, i) => (item.kind === "handoff-fold" ? [] : [i]));
    return tickable.length <= MAX_RAIL_TICKS
      ? tickable
      : tickable.filter((i) => items[i]!.kind !== "reply");
  }, [items]);
  const railAnchorIds = useMemo(
    () => railIndexes.map((i) => items[i]!.anchorId),
    [items, railIndexes],
  );
  const { visibleIds, atTop, atBottom } = useMinimapScrollState(
    railAnchorIds,
    scrollContainerEl,
    tailPending,
  );

  const shimRef = useRef<HTMLDivElement | null>(null);
  const navRef = useRef<HTMLElement | null>(null);
  const cardRef = useRef<HTMLDivElement | null>(null);

  // Hover wave + preview targeting. Pointer position lives in refs and ticks
  // are scaled with direct style writes so pointermove never re-renders the
  // component; the rAF guard coalesces bursts to one batched read-then-write
  // per frame. The same rect pass selects the corresponding outline row.
  const waveRafRef = useRef(0);
  const pointerYRef = useRef<number | null>(null);
  const reducedMotion = useReducedMotion();
  const reducedMotionRef = useRef(reducedMotion);
  useEffect(() => {
    reducedMotionRef.current = reducedMotion;
  }, [reducedMotion]);

  const [preview, setPreview] = useState<PreviewAnchor | null>(null);
  const [railActive, setRailActive] = useState(false);
  const previewRef = useRef<PreviewAnchor | null>(null);
  const pendingAnchorRef = useRef<PreviewAnchor | null>(null);
  const openTimerRef = useRef<number | null>(null);
  const closeTimerRef = useRef<number | null>(null);

  const showPreview = useCallback((anchor: PreviewAnchor | null) => {
    previewRef.current = anchor;
    setPreview((prev) =>
      prev?.id === anchor?.id ? prev : anchor,
    );
  }, []);

  useEffect(() => {
    return () => {
      if (waveRafRef.current) cancelAnimationFrame(waveRafRef.current);
      if (openTimerRef.current !== null) window.clearTimeout(openTimerRef.current);
      if (closeTimerRef.current !== null) window.clearTimeout(closeTimerRef.current);
    };
  }, []);

  const cancelClose = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  // The active row can disappear under the reader: sub-issues all removed, a
  // reply deleted, a thread folded. Removing a focused row does not reliably
  // emit blur, so close the outline explicitly instead of highlighting nothing.
  const previewIndex = preview ? indexById.get(preview.id) : undefined;
  useEffect(() => {
    if (!preview || previewIndex !== undefined) return;
    cancelClose();
    if (openTimerRef.current !== null) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    pendingAnchorRef.current = null;
    showPreview(null);
  }, [preview, previewIndex, cancelClose, showPreview]);

  const scheduleClose = useCallback(() => {
    cancelClose();
    if (openTimerRef.current !== null) {
      window.clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null;
      if (!shimRef.current?.contains(document.activeElement)) {
        showPreview(null);
        setRailActive(false);
      }
    }, PREVIEW_CLOSE_DELAY_MS);
  }, [cancelClose, showPreview]);

  const descriptionJump = description.onJump;
  const subIssuesJump = subIssues?.onJump;
  const handleJumpToTop = useCallback(
    (event: React.MouseEvent<HTMLButtonElement>) => {
      if (event.detail > 0) {
        event.currentTarget.blur();
        cancelClose();
      }
      descriptionJump();
    },
    [cancelClose, descriptionJump],
  );
  const handleJumpToBottom = useCallback(
    (event: React.MouseEvent<HTMLButtonElement>) => {
      if (event.detail > 0) {
        event.currentTarget.blur();
        cancelClose();
      }
      if (onJumpToBottom) {
        onJumpToBottom();
      } else if (scrollContainerEl) {
        scrollContainerEl.scrollTop = scrollContainerEl.scrollHeight;
      }
    },
    [cancelClose, onJumpToBottom, scrollContainerEl],
  );
  const handleJump = useCallback((item: MinimapItem, event: React.MouseEvent<HTMLButtonElement>) => {
    // Mouse clicks must not pin a hover outline through leftover button focus.
    // Keyboard activation keeps focus so the reader can continue navigating.
    if (event.detail > 0) {
      event.currentTarget.blur();
      // Blur schedules a close; keep the card until the pointer actually leaves.
      cancelClose();
    }
    if (item.kind === "handoff-fold") {
      onExpandHandoffs?.(item.commentIds);
      return;
    }
    if (item.kind === "description") descriptionJump();
    else if (item.kind === "subIssues") subIssuesJump?.();
    else onJump(item.id);
  }, [cancelClose, descriptionJump, subIssuesJump, onJump, onExpandHandoffs]);

  const runWave = useCallback(() => {
    waveRafRef.current = 0;
    const nav = navRef.current;
    const shim = shimRef.current;
    if (!nav || !shim) return;
    const y = pointerYRef.current;
    const buttons = nav.querySelectorAll<HTMLButtonElement>("button");
    // Read pass, then write pass — never interleaved, one reflow at most.
    const scales: string[] = [];
    let nearest: { id: string; dist: number } | null = null;
    buttons.forEach((b) => {
      if (y === null) {
        scales.push("");
        return;
      }
      const r = b.getBoundingClientRect();
      const centerY = r.top + r.height / 2;
      const dist = Math.abs(y - centerY);
      const s = reducedMotionRef.current ? 1 : waveScale(y - centerY);
      scales.push(s > 1.001 ? `${s.toFixed(3)} 1` : "");
      const id = b.dataset.itemId;
      if (id && (!nearest || dist < nearest.dist)) nearest = { id, dist };
    });
    buttons.forEach((b, i) => {
      const tick = b.firstElementChild as HTMLElement | null;
      if (!tick) return;
      const s = scales[i]!;
      // Clearing the inline value hands control back to the CSS floor states
      // (open-card tick / focus-visible / reduced-motion hover).
      if (s) tick.style.setProperty("scale", s);
      else tick.style.removeProperty("scale");
    });

    if (y === null || !nearest) return;
    const { id } = nearest as { id: string };
    const anchor: PreviewAnchor = { id };
    pendingAnchorRef.current = anchor;
    if (previewRef.current) {
      // Already open: gliding highlights the matching row without moving the card.
      showPreview(anchor);
    } else if (openTimerRef.current === null) {
      openTimerRef.current = window.setTimeout(() => {
        openTimerRef.current = null;
        if (pointerYRef.current !== null) showPreview(pendingAnchorRef.current);
      }, PREVIEW_OPEN_DELAY_MS);
    }
  }, [showPreview]);
  const scheduleWave = useCallback(() => {
    if (!waveRafRef.current) waveRafRef.current = requestAnimationFrame(runWave);
  }, [runWave]);
  const handleRailEnter = useCallback(() => {
    cancelClose();
    setRailActive(true);
  }, [cancelClose]);
  const handleCapPointerEnter = useCallback(() => {
    cancelClose();
    setRailActive(true);
    pointerYRef.current = null;
    scheduleWave();
  }, [cancelClose, scheduleWave]);
  const handleWaveMove = useCallback(
    (e: React.PointerEvent) => {
      cancelClose();
      setRailActive(true);
      pointerYRef.current = e.clientY;
      scheduleWave();
    },
    [cancelClose, scheduleWave],
  );
  const handleWaveLeave = useCallback(() => {
    pointerYRef.current = null;
    scheduleWave();
    scheduleClose();
  }, [scheduleWave, scheduleClose]);

  // Keyboard parity: focusing a tick opens its outline row immediately —
  // there is no pointer, so there is no accidental-hover to debounce.
  const handleFocus = useCallback(
    (e: React.FocusEvent) => {
      const btn = (e.target as HTMLElement).closest("button");
      if (!btn) return;
      cancelClose();
      setRailActive(true);
      const id = btn.dataset.itemId;
      if (!id) return;
      showPreview({ id });
    },
    [cancelClose, showPreview],
  );

  useEffect(() => {
    const card = cardRef.current;
    if (!card || previewIndex === undefined) return;
    // Rail navigation should reveal its row in a long outline. Moving within
    // the list itself must leave its scroll position under the reader's control.
    if (pointerYRef.current === null && !navRef.current?.contains(document.activeElement)) return;
    const row = card.querySelectorAll("li")[previewIndex];
    if (!row) return;
    if (row.offsetTop < card.scrollTop) card.scrollTop = row.offsetTop;
    else if (row.offsetTop + row.offsetHeight > card.scrollTop + card.clientHeight) {
      card.scrollTop = row.offsetTop + row.offsetHeight - card.clientHeight;
    }
  }, [previewIndex]);

  // The description is always present, so it alone is no reason to draw a
  // rail; one more destination (a thread or the sub-issues) makes it useful.
  if (threads.length === 0 && !subIssues) return null;

  // With reply ticks dropped, a highlighted reply row lights its thread's tick.
  const previewItem = previewIndex === undefined ? undefined : items[previewIndex];
  const highlightedTick =
    previewItem === undefined
      ? undefined
      : items.length > MAX_RAIL_TICKS && previewItem.kind === "reply"
        ? previewItem.threadIndex
        : previewIndex;

  return (
    // Positioning shim; only the nav and the card take pointer events so the
    // strip never blocks content clicks.
    <div
      ref={shimRef}
      data-thread-minimap=""
      onKeyDown={(event) => {
        if (event.key !== "Escape") return;
        event.preventDefault();
        event.stopPropagation();
        const activeId = previewRef.current?.id;
        const activeIndex = activeId === undefined ? undefined : indexById.get(activeId);
        if (cardRef.current?.contains(document.activeElement) && activeIndex !== undefined) {
          // A reply whose tick was dropped returns focus to its thread's tick.
          const active = items[activeIndex]!;
          const fallbackId = active.kind === "reply" ? active.thread.id : undefined;
          const ticks = [...(navRef.current?.querySelectorAll<HTMLButtonElement>("button") ?? [])];
          const tick =
            ticks.find((b) => b.dataset.itemId === active.id) ??
            ticks.find((b) => b.dataset.itemId === fallbackId);
          tick?.focus();
        }
        cancelClose();
        if (openTimerRef.current !== null) {
          window.clearTimeout(openTimerRef.current);
          openTimerRef.current = null;
        }
        showPreview(null);
        setRailActive(false);
      }}
      // z-30, like the find bar: the outline must paint over every sticky
      // affordance pinned in the timeline (comment headers z-10, resolve
      // collapse bars z-20), which jumping into a resolved thread now pins.
      // py-10 leaves room above and below a max-height rail for the hover edge
      // arrow caps without clipping at the header or viewport bottom.
      className={cn("pointer-events-none z-30 flex flex-col justify-center py-10", className)}
    >
      <div
        onPointerEnter={handleRailEnter}
        onFocusCapture={handleFocus}
        onBlurCapture={scheduleClose}
        className="pointer-events-auto relative flex max-h-full flex-col items-end"
      >
        <AnimatePresence initial={false}>
          {railActive && (
            <MinimapEdgeCap
              key="edge-top"
              direction="top"
              label={atTop ? t(($) => $.detail.already_at_top) : t(($) => $.detail.scroll_to_top)}
              disabled={atTop}
              reducedMotion={reducedMotion}
              onPointerEnter={handleCapPointerEnter}
              onPointerLeave={scheduleClose}
              onClick={handleJumpToTop}
            />
          )}
        </AnimatePresence>

        <nav
          ref={navRef}
          aria-label={t(($) => $.detail.quick_jump_label)}
          onPointerMove={handleWaveMove}
          onPointerLeave={handleWaveLeave}
          // Bounded height + shrinkable ticks: when comments outgrow the rail,
          // flex compresses the spacing (down to min-h) instead of overflowing.
          className="flex max-h-full flex-col overflow-hidden"
        >
          {railIndexes.map((i) => {
            const item = items[i]!;
            return (
              <MinimapTick
                key={item.id}
                kind={item.kind}
                itemId={item.id}
                label={itemLabel(item, i)}
                inViewport={visibleIds.has(item.anchorId)}
                isHighlighted={highlightedTick === i}
                onClick={(event) => handleJump(item, event)}
              />
            );
          })}
        </nav>

        <AnimatePresence initial={false}>
          {railActive && (
            <MinimapEdgeCap
              key="edge-bottom"
              direction="bottom"
              label={atBottom ? t(($) => $.detail.already_at_bottom) : t(($) => $.detail.scroll_to_bottom)}
              disabled={atBottom}
              reducedMotion={reducedMotion}
              onPointerEnter={handleCapPointerEnter}
              onPointerLeave={scheduleClose}
              onClick={handleJumpToBottom}
            />
          )}
        </AnimatePresence>
      </div>

      <AnimatePresence initial={false}>
        {previewIndex !== undefined && (
          <MinimapOutlineCard
            key="minimap-outline"
            cardRef={cardRef}
            reducedMotion={reducedMotion}
            onPointerEnter={cancelClose}
            onPointerLeave={scheduleClose}
            onFocusCapture={cancelClose}
            onBlurCapture={scheduleClose}
          >
            <ThreadOutlineList
              items={items}
              subIssues={subIssues}
              activeIndex={previewIndex}
              expandedResolvedIds={expandedResolvedIds}
              actorName={actorName}
              itemTitle={itemTitle}
              itemLabel={itemLabel}
              avatarFor={avatarFor}
              onActivate={(id) => showPreview({ id })}
              onJump={handleJump}
              onToggleThreadReplies={(threadId, event) => {
                if (event.detail > 0) {
                  event.currentTarget.blur();
                  cancelClose();
                }
                toggleThreadReplies(threadId);
              }}
            />
          </MinimapOutlineCard>
        )}
      </AnimatePresence>
    </div>
  );
}
