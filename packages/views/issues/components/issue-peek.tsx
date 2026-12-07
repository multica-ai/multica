"use client";

import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
  type RefObject,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import { AnimatePresence, animate, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ChevronDown, ChevronUp, Maximize2, MessageSquare, X } from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";
import { cn } from "@multica/ui/lib/utils";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useModalStore } from "@multica/core/modals";
import { useWorkspacePaths } from "@multica/core/paths";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { prefetchIssuePage } from "@multica/core/issues/queries";
import { useIsGuest } from "@multica/core/permissions";
import {
  DOCKED_PEEK_WIDTH,
  clampDockedPeekWidth,
  useIssueOpeningStore,
} from "@multica/core/issues/stores/issue-opening-store";
import {
  createShortcutChord,
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { AppLink } from "../../navigation";
import { PAGE_GUTTER } from "../../layout/page-header";
import { WindowTitleBarProvider } from "../../platform/window-title-bar";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";
import { IssueDetail } from "./issue-detail";
import { useCardPeekHint } from "./peek-hints";
import {
  IssuePeekActionsContext,
  IssuePeekColumnsContext,
  IssuePeekIdContext,
  IssuePeekPositionContext,
  PEEK_TARGET_ATTR,
  hasIssueInColumns,
  locateInColumns,
  useIssuePeekActions,
  useIssuePeekColumns,
  useIssuePeekPosition,
  type IssuePeekActions,
  type IssuePeekColumns,
  type IssuePeekOrigin,
  type IssuePeekPosition,
} from "../surface/peek-context";

const NEXT_KEY = createShortcutChord("J");
const PREV_KEY = createShortcutChord("K");
const CLOSE_KEY = createShortcutChord("Escape");

/** Room the content keeps beside a docked panel. */
const DOCK_MIN_CONTENT = 360;
/** Narrower than this, a docked host floats its panel instead. */
const DOCK_MIN_HOST = DOCKED_PEEK_WIDTH.min + DOCK_MIN_CONTENT;
/** The docked width as rendered: never more than leaves the content its room. */
const DOCK_WIDTH = `min(var(--issue-peek-dock-width), calc(100% - ${DOCK_MIN_CONTENT}px))`;

type Step = "prevId" | "nextId" | "leftId" | "rightId";
// Vim keys work wherever focus is not in a text field; the arrows mirror them
// unless the panel is being read (see IssuePeekFollow).
const LETTER_STEPS: Record<string, Step> = { K: "prevId", J: "nextId", H: "leftId", L: "rightId" };
const ARROW_STEPS: Record<string, Step> = {
  ArrowUp: "prevId",
  ArrowDown: "nextId",
  ArrowLeft: "leftId",
  ArrowRight: "rightId",
};

/**
 * Owns the surface's side peek: which issue is open, the current view's order
 * for keyboard stepping, and the floating panel itself. Wraps the surface
 * content so the panel can position against it — it floats over the view,
 * below the page header and toolbar, which stay usable while it is open.
 *
 * Every view hosts it, so switching views keeps the peeked issue open; the new
 * view publishes its own order.
 *
 * Besides a focused card's own Space (see DraggableBoardCard), Space peeks the
 * issue under the pointer, so mouse users need not Tab to it first.
 *
 * `layout="dock"` docks the panel beside the content instead of over it: the
 * panel takes the host's full height at its right edge, and the content gives
 * up that width, so both stay whole. The Chat page uses it to keep the
 * conversation readable next to the issue it mentions.
 *
 * `scopeLabel` names what the published order is (the issues a conversation
 * mentions) when that is not the obvious view, beside the panel's position.
 */
export function IssuePeekHost({
  children,
  layout = "float",
  scopeLabel,
}: {
  children: ReactNode;
  layout?: "float" | "dock";
  scopeLabel?: string;
}) {
  const [peekId, setPeekId] = useState<string | null>(null);
  const [columns, setColumns] = useState<IssuePeekColumns | null>(null);
  // Where the next opening grows from; consumed by the panel as it mounts.
  const originRef = useRef<IssuePeekOrigin | null>(null);

  const actions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId, options) => {
        originRef.current = options?.origin ?? null;
        setPeekId(issueId);
      },
      toggle: (issueId, options) => {
        originRef.current = options?.origin ?? null;
        setPeekId((current) => (current === issueId ? null : issueId));
      },
      close: () => setPeekId(null),
      publishColumns: setColumns,
    }),
    [],
  );
  const openId = peekId;
  // A dock needs room for both columns; in a narrower host the panel floats.
  const hostRef = useRef<HTMLDivElement>(null);
  const [tooNarrowToDock, setTooNarrowToDock] = useState(false);
  useLayoutEffect(() => {
    const host = hostRef.current;
    if (layout !== "dock" || !host) return;
    const measure = () => {
      const width = host.getBoundingClientRect().width;
      setTooNarrowToDock(width > 0 && width < DOCK_MIN_HOST);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(host);
    return () => observer.disconnect();
  }, [layout]);
  const docked = layout === "dock" && !tooNarrowToDock;
  const takeOrigin = useCallback(() => {
    const origin = originRef.current;
    originRef.current = null;
    return origin;
  }, []);

  // Someone who has opened a peek needs no hint about how to.
  useEffect(() => {
    if (!openId) return;
    const { markPeekHintSeen } = useIssueOpeningStore.getState();
    markPeekHintSeen("card");
    markPeekHintSeen("mention");
  }, [openId]);
  const cardHint = useCardPeekHint(!!openId);

  const storedWidth = useIssueOpeningStore((state) => state.dockedPeekWidth);
  // Follows the pointer while the divider is dragged; saved on release. It
  // reaches the panel and the content as a CSS variable, so a drag re-renders
  // neither the panel nor the issue inside it.
  const [dragWidth, setDragWidth] = useState<number | null>(null);
  const dockWidth = dragWidth ?? storedWidth;
  const position = useMemo(() => locateInColumns(columns, openId), [columns, openId]);

  // Keep the latest columns and last known neighbours for the open issue so
  // deleting it can land on the next (or previous) surviving item even when
  // the list/board cache prunes the deleted row before `onDelete` fires.
  const columnsRef = useRef(columns);
  columnsRef.current = columns;
  const lastNeighboursRef = useRef<{
    issueId: string;
    nextId: string | null;
    prevId: string | null;
  } | null>(null);
  if (!openId) {
    lastNeighboursRef.current = null;
  } else if (position) {
    lastNeighboursRef.current = {
      issueId: openId,
      nextId: position.nextId,
      prevId: position.prevId,
    };
  }

  const handleDelete = useCallback((deletedId: string) => {
    setPeekId((current) => {
      if (current !== deletedId) return current;
      const cols = columnsRef.current;
      const pos = locateInColumns(cols, deletedId);
      const fallback =
        lastNeighboursRef.current?.issueId === deletedId
          ? lastNeighboursRef.current
          : null;
      for (const candidate of [
        pos?.nextId,
        pos?.prevId,
        fallback?.nextId,
        fallback?.prevId,
      ]) {
        if (candidate && candidate !== deletedId && hasIssueInColumns(cols, candidate)) {
          return candidate;
        }
      }
      return null;
    });
  }, []);

  // Tracked from pointer events rather than queried with `:hover`, so the
  // card under a stationary pointer is known without a layout read.
  const hoveredCardRef = useRef<string | null>(null);
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== " " || event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
      // A focused control keeps its own Space: buttons press, inputs type.
      if (isEditableShortcutTarget(event.target) || isControlTarget(event.target)) return;
      if (isPortalLayerShortcutTarget(event.target)) return;
      if (useModalStore.getState().modal) return;
      const hovered = hoveredCardRef.current;
      if (!hovered) return;
      event.preventDefault();
      actions.toggle(hovered);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [actions]);

  return (
    <IssuePeekActionsContext.Provider value={actions}>
      <IssuePeekIdContext.Provider value={openId}>
        <IssuePeekPositionContext.Provider value={position}>
          <IssuePeekColumnsContext.Provider value={columns}>
          <div
            ref={hostRef}
            data-peek-open={openId ? "" : undefined}
            data-peek-layout={docked ? "dock" : "float"}
            style={
              docked
                ? ({
                    "--issue-peek-dock-width": `${dockWidth}px`,
                    "--issue-peek-dock-render-width": DOCK_WIDTH,
                  } as CSSProperties)
                : undefined
            }
            className={cn(
              "group/peek relative flex min-h-0 flex-1 [--issue-peek-width:520px]",
              docked ? "flex-row" : "flex-col",
            )}
            onPointerOver={(event) => {
              const target = (event.target as Element).closest<HTMLElement>(`[${PEEK_TARGET_ATTR}]`);
              hoveredCardRef.current = target?.getAttribute(PEEK_TARGET_ATTR) || null;
              cardHint.onTargetHover(target, event);
            }}
            onPointerLeave={(event) => {
              hoveredCardRef.current = null;
              cardHint.onTargetHover(null, event);
            }}
          >
            {docked ? (
              // The content gives up the panel's width, easing along with the
              // panel's entry; it follows the divider without easing.
              <div
                data-resizing={dragWidth !== null ? "" : undefined}
                className="flex min-h-0 min-w-0 flex-1 flex-col transition-[margin] duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none data-[resizing]:transition-none"
                style={{ marginRight: openId ? DOCK_WIDTH : 0 }}
              >
                {children}
              </div>
            ) : (
              children
            )}
            {/* One stable key: switching issues swaps the content in place
                (J / K is keyboard navigation — it must not animate); only
                opening and closing the panel does. */}
            <AnimatePresence initial={false}>
              {openId && (
                <IssuePeekPanel
                  key="issue-peek"
                  issueId={openId}
                  onDelete={handleDelete}
                  takeOrigin={takeOrigin}
                  docked={docked}
                  onDockDrag={setDragWidth}
                  scopeLabel={scopeLabel}
                />
              )}
            </AnimatePresence>
            {cardHint.node}
          </div>
          </IssuePeekColumnsContext.Provider>
        </IssuePeekPositionContext.Provider>
      </IssuePeekIdContext.Provider>
    </IssuePeekActionsContext.Provider>
  );
}

// Memoized, and blind to the column order: the host re-renders on every board
// reorder (a drag publishes columns on each hover), and none of that may reach
// IssueDetail. What does follow the order lives in IssuePeekFollow.
const IssuePeekPanel = memo(function IssuePeekPanel({
  issueId,
  onDelete,
  takeOrigin,
  docked,
  onDockDrag,
  scopeLabel,
}: {
  issueId: string;
  onDelete: (issueId: string) => void;
  takeOrigin: () => IssuePeekOrigin | null;
  /** Docks beside the content (see IssuePeekHost) instead of floating. */
  docked: boolean;
  onDockDrag: (width: number | null) => void;
  scopeLabel?: string;
}) {
  const { t } = useT("issues");
  const panelRef = useRef<HTMLElement>(null);
  // False while the exit animation plays: the closing panel no longer takes
  // clicks or keys, so the board is usable the moment the peek is dismissed.
  const isPresent = useIsPresent();
  const reduceMotion = useReducedMotion();
  const handleDelete = useCallback(() => onDelete(issueId), [onDelete, issueId]);
  const [growing] = useState(() => {
    const origin = takeOrigin();
    return reduceMotion ? null : origin;
  });
  useGrowFromOrigin(panelRef, growing);

  return (
    <motion.aside
      ref={panelRef}
      aria-label={t(($) => $.peek.panel_label)}
      data-issue-peek=""
      className={cn(
        "absolute z-30 flex flex-col",
        docked
          ? // Docked: the full height of the host's right edge, divided from
            // the content by a rule rather than floating over it.
            "inset-y-0 right-0 w-(--issue-peek-dock-render-width) border-l border-border bg-background"
          : cn(
              "right-2 top-2 w-[min(var(--issue-peek-width),calc(100%-1rem))] overflow-hidden",
              "rounded-xl bg-background shadow-[var(--floating-shadow)] ring-1 ring-floating-border",
              // Stops above the chat launcher, which owns the dashboard's
              // bottom-right corner — the panel's composer would sit under it.
              "above-chat-launcher",
            ),
        // Floats over the top of the page, which may be the window's drag
        // region (the Desktop issue window); without this, its header's
        // controls would move the window instead of taking the click.
        "[-webkit-app-region:no-drag]",
        !isPresent && "pointer-events-none",
      )}
      // Slides in from the edge it is anchored to, unless it grows out of
      // where it was asked for (useGrowFromOrigin owns the transform then);
      // the exit is shorter and travels half as far. Reduced motion keeps
      // only the fade.
      initial={
        growing
          ? { opacity: 1 }
          : { opacity: 0, transform: reduceMotion ? "translateX(0)" : "translateX(16px)" }
      }
      animate={{
        opacity: 1,
        ...(growing ? {} : { transform: "translateX(0)" }),
        transition: { duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        transform: reduceMotion ? "translateX(0)" : "translateX(8px)",
        transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
    >
      {isPresent && <IssuePeekFollow issueId={issueId} panelRef={panelRef} />}
      {docked && isPresent && <DockDivider panelRef={panelRef} onDrag={onDockDrag} />}
      <WindowTitleBarProvider value={null}>
        <ErrorBoundary
          resetKeys={[issueId]}
          // The default fallback is a bare message card; here it would be a
          // panel with no way to close it but Esc.
          fallback={({ error }) => (
            <div className="flex flex-1 min-h-0 flex-col">
              <div className={cn("flex h-12 shrink-0 items-center justify-end gap-1 border-b", PAGE_GUTTER)}>
                <IssuePeekTrailingActions issueId={issueId} />
              </div>
              <div className="flex flex-1 min-h-0 items-center justify-center px-4 text-center text-body text-muted-foreground">
                {error.message}
              </div>
            </div>
          )}
        >
          <IssueDetail
            key={issueId}
            issueId={issueId}
            variant="peek"
            defaultSidebarOpen={false}
            leadingAction={<IssuePeekNav scopeLabel={scopeLabel} />}
            trailingActions={<IssuePeekTrailingActions issueId={issueId} />}
            onDelete={handleDelete}
          />
        </ErrorBoundary>
      </WindowTitleBarProvider>
    </motion.aside>
  );
});

/** The panel's keyboard (Esc, J / K / H / L, arrows), neighbour prefetch, and keeping the peeked issue in view. */
function IssuePeekFollow({
  issueId,
  panelRef,
}: {
  issueId: string;
  panelRef: RefObject<HTMLElement | null>;
}) {
  const actions = useIssuePeekActions()!;
  const position = useIssuePeekPosition();
  const reduceMotion = useReducedMotion();

  useIssuePeekPrefetch(issueId, position);

  // Read through a ref so the listener is bound once, not on every step.
  const positionRef = useRef(position);
  positionRef.current = position;
  const columns = useIssuePeekColumns();
  const columnCountRef = useRef(0);
  columnCountRef.current = columns?.length ?? 0;

  useEffect(() => {
    // Whether the reader's last click landed in the panel. Clicking panel text
    // moves no focus, so this — not the key's target — is what says the arrows
    // should scroll the panel rather than step through the view.
    let readingPanel = false;
    const onPointerDown = (event: PointerEvent) => {
      readingPanel = !!panelRef.current?.contains(event.target as Node);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
      if (isEditableShortcutTarget(event.target)) return;
      if (isPortalLayerShortcutTarget(event.target)) return;
      if (useModalStore.getState().modal) return;

      if (event.key === "Escape") {
        event.preventDefault();
        actions.close();
        return;
      }
      let step = LETTER_STEPS[event.key.toUpperCase()];
      if (!step && event.key in ARROW_STEPS) {
        const inPanel =
          readingPanel || !!panelRef.current?.contains(event.target as Node);
        // Composite widgets (tabs, radios, sliders) own their arrow keys.
        if (inPanel || isArrowWidgetTarget(event.target)) return;
        step = ARROW_STEPS[event.key];
      }
      const target = step ? positionRef.current?.[step] : null;
      if (!target) {
        // Where H / L step across columns, the last column keeps them too:
        // L there is not a cue to edit labels.
        if ((step === "leftId" || step === "rightId") && columnCountRef.current > 1) event.preventDefault();
        return;
      }
      event.preventDefault();
      actions.open(target);
    };
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [actions, panelRef]);

  // Keep the peeked issue in sight: scroll it into its column, then scroll the
  // board sideways if the panel covers it (the board reserves room for this
  // while a peek is open — see BoardView).
  //
  // Checked on every order change, but acted on only when the element standing
  // for the issue is a new one: another issue, the same card remounted in
  // another column (an edit made here moved it), or another view. Reorders
  // that leave the element in place never scroll, so a reader who scrolled
  // the peeked card away is not pulled back by an unrelated update.
  const revealedRef = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const panel = panelRef.current;
    const host = panel?.parentElement;
    if (!panel || !host) return;
    const card = host.querySelector<HTMLElement>(
      `[${PEEK_TARGET_ATTR}="${CSS.escape(issueId)}"]`,
    );
    if (!card || card === revealedRef.current) return;
    revealedRef.current = card;
    card.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    const scroller = card.closest<HTMLElement>("[data-board-scroller]");
    // offsetLeft, not the panel's rect: on the first frame the rect is still
    // shifted by the slide-in animation.
    const panelLeft = host.getBoundingClientRect().left + panel.offsetLeft;
    const covered = card.getBoundingClientRect().right - (panelLeft - 16);
    if (scroller && covered > 0) {
      scroller.scrollBy?.({ left: covered, behavior: reduceMotion ? "auto" : "smooth" });
    }
  }, [issueId, position, panelRef, reduceMotion]);

  return null;
}

/**
 * Warms the adjacent issues in the current column (`nextId`, then `prevId`)
 * once the browser is idle, so stepping with J / K (or the prev/next arrows)
 * renders from cache instead of flashing IssueDetailSkeleton.
 */
function useIssuePeekPrefetch(issueId: string, position: IssuePeekPosition | null) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  // A guest's issue page shows no runs, and the server refuses them.
  const guest = useIsGuest(wsId);
  const nextId = position?.nextId ?? null;
  const prevId = position?.prevId ?? null;
  const targets = useMemo(() => {
    const picked: string[] = [];
    for (const candidate of [nextId, prevId]) {
      if (candidate && candidate !== issueId && !picked.includes(candidate)) {
        picked.push(candidate);
      }
    }
    return picked;
  }, [issueId, nextId, prevId]);
  const targetKey = targets.join(",");

  useEffect(() => {
    if (!wsId || !targetKey) return;
    let cancelled = false;
    const run = async () => {
      // One issue at a time: each fans out into up to four requests.
      for (const targetId of targets) {
        if (cancelled) return;
        await prefetchIssuePage(qc, wsId, targetId, undefined, { runs: !guest }).catch(() => {
          // A failed warm-up is retried when the user steps to that issue.
        });
      }
    };
    if (typeof window.requestIdleCallback === "function") {
      const id = window.requestIdleCallback(() => void run(), { timeout: 150 });
      return () => {
        cancelled = true;
        window.cancelIdleCallback(id);
      };
    }
    const timer = window.setTimeout(() => void run(), 100);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- keyed by target ids and viewer role
  }, [qc, wsId, targetKey, guest]);
}

function isArrowWidgetTarget(target: EventTarget | null) {
  return (
    target instanceof Element &&
    target.closest("[role='tab'], [role='radio'], [role='slider'], [role='spinbutton'], select") !== null
  );
}

/** A focused control whose own Space must win over the hovered-card peek. */
function isControlTarget(target: EventTarget | null) {
  return (
    target instanceof Element &&
    target.closest("a, button, select, summary, [role='button'], [role='menuitem'], [role='option'], [role='tab']") !== null
  );
}

/** Previous / next card in the peeked issue's board column. */
function IssuePeekNav({ scopeLabel }: { scopeLabel?: string }) {
  const { t } = useT("issues");
  const actions = useIssuePeekActions()!;
  const position = useIssuePeekPosition();
  const steps = [
    { label: t(($) => $.peek.previous), shortcut: PREV_KEY, icon: ChevronUp, target: position?.prevId },
    { label: t(($) => $.peek.next), shortcut: NEXT_KEY, icon: ChevronDown, target: position?.nextId },
  ];

  return (
    <div className="flex shrink-0 items-center">
      {steps.map(({ label, shortcut, icon: Icon, target }) => (
        <Tooltip key={shortcut.key}>
          <TooltipTrigger
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-muted-foreground"
                aria-label={label}
                disabled={!target}
                onClick={() => target && actions.open(target)}
              >
                <Icon />
              </Button>
            }
          />
          <TooltipContent side="bottom">
            {label}
            <ShortcutKeycaps shortcut={shortcut} decorative className="ml-1.5" />
          </TooltipContent>
        </Tooltip>
      ))}
      {position &&
        (scopeLabel ? (
          <span className="ml-1.5 inline-flex h-5.5 shrink-0 items-center gap-1 rounded-full bg-muted px-2 text-caption text-muted-foreground">
            <MessageSquare className="size-3 shrink-0" aria-hidden="true" />
            {scopeLabel}
            <span className="tabular-nums">{`${position.index} / ${position.total}`}</span>
          </span>
        ) : (
          <span className="ml-1 text-caption tabular-nums text-muted-foreground">
            {`${position.index} / ${position.total}`}
          </span>
        ))}
    </div>
  );
}

function IssuePeekTrailingActions({ issueId }: { issueId: string }) {
  const { t } = useT("issues");
  const actions = useIssuePeekActions()!;
  const paths = useWorkspacePaths();
  const issueRef = useIssueRouteRef(useWorkspaceId(), issueId);

  return (
    <>
      <Tooltip>
        <TooltipTrigger
          render={
            <AppLink
              href={paths.issueDetail(issueRef)}
              aria-label={t(($) => $.peek.open_full_page)}
              className={cn(buttonVariants({ variant: "ghost", size: "icon-sm" }), "text-muted-foreground")}
            />
          }
        >
          <Maximize2 />
        </TooltipTrigger>
        <TooltipContent side="bottom">{t(($) => $.peek.open_full_page)}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              className="text-muted-foreground"
              aria-label={t(($) => $.peek.close)}
              onClick={actions.close}
            />
          }
        >
          <X />
        </TooltipTrigger>
        <TooltipContent side="bottom">
          {t(($) => $.peek.close)}
          <ShortcutKeycaps shortcut={CLOSE_KEY} decorative className="ml-1.5" />
        </TooltipContent>
      </Tooltip>
    </>
  );
}

/**
 * Grows an opening panel out of `origin`, the element the peek was asked for
 * from (an issue mention's hover card, or the mention). The panel starts
 * clipped to the origin's box at the origin's place, then moves into its own
 * place while the clip opens to its full size, so the issue reads as that
 * element opening up. Nothing is scaled, so the content never distorts.
 * Measured before paint, from the panel's settled box.
 */
function useGrowFromOrigin(panelRef: RefObject<HTMLElement | null>, origin: IssuePeekOrigin | null) {
  useLayoutEffect(() => {
    const panel = panelRef.current;
    if (!panel || !origin) return;
    // Measure the settled box; a rerun (Strict Mode) finds the last run's start.
    panel.style.transform = "";
    panel.style.clipPath = "";
    const box = panel.getBoundingClientRect();
    if (box.width === 0) return;
    const width = Math.min(origin.width, box.width);
    const height = Math.min(origin.height, box.height);
    const fromTransform = `translate(${origin.left - box.left}px, ${origin.top - box.top}px)`;
    const fromClip = `inset(0px ${box.width - width}px ${box.height - height}px 0px round ${ORIGIN_RADIUS}px)`;
    const toClip = `inset(0px 0px 0px 0px round ${getComputedStyle(panel).borderRadius || "0px"})`;
    // The first frame must already be at the origin: the animation starts on
    // the next one, and a frame of the full panel would flash before it.
    panel.style.transform = fromTransform;
    panel.style.clipPath = fromClip;
    const growth = animate(
      panel,
      {
        transform: [fromTransform, "translate(0px, 0px)"],
        clipPath: [fromClip, toClip],
      },
      { duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT },
    );
    // Hand the box back once settled: a clip left in place would cut off the
    // floating panel's ring and shadow. The animation commits its last frame
    // as it finishes, so this waits a frame past that.
    let settle = 0;
    growth.then(() => {
      settle = requestAnimationFrame(() => {
        panel.style.transform = "";
        panel.style.clipPath = "";
      });
    });
    return () => {
      growth.stop();
      cancelAnimationFrame(settle);
    };
    // Once, as the panel mounts.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
}

/** The hover card's corner radius, which the growing panel starts from. */
const ORIGIN_RADIUS = 8;

const DOCK_DIVIDER_STEP = 16;

/**
 * The docked panel's left edge, dragged (or moved with the arrow keys) to set
 * its width. The width follows the pointer without easing and is saved on
 * release; the content always keeps `DOCK_MIN_CONTENT`.
 */
function DockDivider({
  panelRef,
  onDrag,
}: {
  panelRef: RefObject<HTMLElement | null>;
  onDrag: (width: number | null) => void;
}) {
  const { t } = useT("issues");
  const width = useIssueOpeningStore((state) => state.dockedPeekWidth);
  const setDockedPeekWidth = useIssueOpeningStore((state) => state.setDockedPeekWidth);
  const fit = (next: number) => {
    const host = panelRef.current?.parentElement?.getBoundingClientRect().width ?? 0;
    return clampDockedPeekWidth(host > 0 ? Math.min(next, host - DOCK_MIN_CONTENT) : next);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={t(($) => $.peek.resize)}
      aria-valuenow={width}
      tabIndex={0}
      className="group/divider absolute inset-y-0 -left-1.5 z-10 w-3 cursor-col-resize touch-none outline-none"
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        event.preventDefault();
        const handle = event.currentTarget;
        handle.setPointerCapture(event.pointerId);
        const startX = event.clientX;
        const startWidth = width;
        let latest = startWidth;
        const onMove = (move: PointerEvent) => {
          latest = fit(startWidth + startX - move.clientX);
          onDrag(latest);
        };
        const onUp = () => {
          handle.removeEventListener("pointermove", onMove);
          handle.removeEventListener("pointerup", onUp);
          handle.removeEventListener("pointercancel", onUp);
          setDockedPeekWidth(latest);
          onDrag(null);
        };
        handle.addEventListener("pointermove", onMove);
        handle.addEventListener("pointerup", onUp);
        handle.addEventListener("pointercancel", onUp);
      }}
      onKeyDown={(event) => {
        const step = event.key === "ArrowLeft" ? DOCK_DIVIDER_STEP : event.key === "ArrowRight" ? -DOCK_DIVIDER_STEP : 0;
        if (!step) return;
        event.preventDefault();
        setDockedPeekWidth(fit(width + step));
      }}
    >
      <span className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-transparent transition-colors group-hover/divider:bg-brand/50 group-focus-visible/divider:bg-brand group-active/divider:bg-brand" />
    </div>
  );
}
