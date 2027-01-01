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
import { ArrowUpRight, ChevronDown, ChevronUp, X } from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";
import { useIsCompact } from "@multica/ui/hooks/use-mobile";
import { cn } from "@multica/ui/lib/utils";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useModalStore } from "@multica/core/modals";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import type { Issue } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { prefetchIssuePage } from "@multica/core/issues/queries";
import { useIsGuest } from "@multica/core/permissions";
import { useIssueOpeningStore } from "@multica/core/issues/stores/issue-opening-store";
import {
  createShortcutChord,
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { AppLink } from "../../navigation";
import { ChatPreviewDockContext, hasFullscreenPreview, PreviewBack, usePreviewDock } from "../../editor/preview-dock";
import { DockDivider, MIN_CONTENT_WIDTH } from "../../layout/dock-divider";
import { PAGE_GUTTER } from "../../layout/page-header";
import { WindowTitleBarProvider } from "../../platform/window-title-bar";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";
import { IssueDetail } from "./issue-detail";
import {
  IssuePeekActionsContext,
  IssuePeekAnchorContext,
  IssuePeekColumnsContext,
  IssuePeekHostRefContext,
  IssuePeekIdContext,
  IssuePeekPositionContext,
  IssuePeekReturnPreviewContext,
  PEEK_TARGET_ATTR,
  hasIssueInColumns,
  locateInColumns,
  nextOpenPeekState,
  nextTogglePeekState,
  useIssuePeekActions,
  useIssuePeekColumns,
  useIssuePeekPosition,
  type IssuePeekActions,
  type IssuePeekColumns,
  type IssuePeekOrigin,
  type IssuePeekPosition,
  type IssuePeekState,
} from "../surface/peek-context";

const NEXT_KEY = createShortcutChord("J");
const PREV_KEY = createShortcutChord("K");
const CLOSE_KEY = createShortcutChord("Escape");

/** The docked width as rendered: never more than leaves the content its room. */
const DOCK_WIDTH = `min(var(--issue-peek-dock-width), calc(100% - ${MIN_CONTENT_WIDTH}px))`;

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
 * Owns the surface's side preview: which issue is open, the current view's
 * order for keyboard stepping, and the unified docked panel itself.
 *
 * Across every desktop surface (Inbox, Issue detail, Chat, Issues views), the
 * preview docks flush along the host's right edge while the content smoothly
 * gives up that width so both columns stay readable side by side. A host too
 * narrow for both columns (under `MIN_DOCK_WIDTH`, or a compact phone layout)
 * falls back to a flush edge-to-edge overlay drawer with click-outside dismiss.
 *
 * Besides a focused card's own Space (see DraggableBoardCard), Space peeks the
 * issue under the pointer, so mouse users need not Tab to it first.
 *
 * `scopeLabel` names what the published order is (e.g. issues mentioned in a
 * conversation or in the current issue) beside the panel's position counter.
 */
export function IssuePeekHost({
  children,
  pageIssues,
  scopeLabel,
  scopeIcon,
  highlightStepMention = false,
  onPeekOpen,
}: {
  children: ReactNode;
  /** Issue surfaces supply the rows behind the published ids for full-page navigation. */
  pageIssues?: readonly Issue[];
  scopeLabel?: string;
  scopeIcon?: ReactNode;
  /** When true, stepping via J / K or the header arrows highlights the target issue's first mention chip in the host content. */
  highlightStepMention?: boolean;
  /** Fired whenever an issue peek opens inside this host (e.g. so an enclosing drawer can yield). */
  onPeekOpen?: () => void;
}) {
  const isCompact = useIsCompact();
  const [peek, setPeek] = useState<IssuePeekState | null>(null);
  const peekId = peek?.issueId ?? null;
  const peekAnchorId = peek?.anchorId ?? null;
  const [columns, setColumns] = useState<IssuePeekColumns | null>(null);
  const [hostReturnFile, setHostReturnFile] = useState<string | null>(null);
  // Where the next opening grows from; consumed by the panel as it mounts.
  const originRef = useRef<IssuePeekOrigin | null>(null);
  const contentRef = useRef<HTMLDivElement>(null);

  const dock = usePreviewDock(!!peekId, {
    observeHost: true,
    compact: isCompact,
    renderBack: peekId ? (close) => <BackToPeek issueId={peekId} onBack={close} /> : undefined,
  });
  const peekHidden = dock.collapsed || (dock.active && !dock.details);
  const hiddenRef = useRef(peekHidden);
  hiddenRef.current = peekHidden;
  const { hostRef, showDetails } = dock;
  // Resolve identifiers only when leaving the surface. A column reorder must
  // not change the actions object subscribed to by every card.
  const paths = useWorkspacePaths();
  const source = useRef({ columns, pageIssues, paths });
  source.current = { columns, pageIssues, paths };
  const actions = useMemo<IssuePeekActions>(
    () => ({
      open: (issueId, options) => {
        originRef.current = options?.origin ?? null;
        showDetails();
        setPeek((prev) => nextOpenPeekState(prev, issueId, options));
      },
      toggle: (issueId, options) => {
        originRef.current = options?.origin ?? null;
        showDetails();
        const visible = !hiddenRef.current;
        setPeek((prev) => nextTogglePeekState(prev, issueId, visible, options));
      },
      close: () => setPeek(null),
      publishColumns: setColumns,
      rememberPage: (issueId) => {
        const { columns, pageIssues, paths } = source.current;
        const column = columns?.find((ids) => ids.includes(issueId));
        if (!pageIssues || !column || column.length < 2) return;
        const byId = new Map(pageIssues.map((issue) => [issue.id, issue]));
        const pages: string[] = [];
        for (const id of column) {
          const issue = byId.get(id);
          if (!issue) return;
          pages.push(paths.issueDetail(issueRouteRef(issue)));
        }
        useActiveIssueViewStore.setState({ pageOrder: { paths: pages, index: column.indexOf(issueId) } });
      },
    }),
    [showDetails],
  );
  const openId = peekId;
  const onPeekOpenRef = useRef(onPeekOpen);
  onPeekOpenRef.current = onPeekOpen;
  useEffect(() => {
    if (openId) onPeekOpenRef.current?.();
  }, [openId]);
  const visiblePeekId = peekHidden ? null : openId;
  const visibleAnchorId = peekHidden ? null : peekAnchorId;
  // A dock needs room for both columns; in a narrower host the panel becomes
  // a flush edge-to-edge overlay drawer.
  const docked = !dock.narrow;
  const takeOrigin = useCallback(() => {
    const origin = originRef.current;
    originRef.current = null;
    return origin;
  }, []);

  const storedWidth = useIssueOpeningStore((state) => state.dockedPeekWidth);
  // Follows the pointer while the divider is dragged; saved on release. It
  // reaches the panel and the content as a CSS variable, so a drag re-renders
  // neither the panel nor the issue inside it.
  const [dragWidth, setDragWidth] = useState<number | null>(null);
  const dockWidth = dragWidth ?? storedWidth;
  const reserved = dock.active && !dock.details ? dock.width : openId ? DOCK_WIDTH : "0px";
  const position = useMemo(() => locateInColumns(columns, openId), [columns, openId]);
  const hasNav = (!!position && position.total >= 2) || (columns !== null && columns.length > 1);
  const returnFile = dock.details ? dock.filename : hostReturnFile;
  const stepTo = useCallback(
    (targetId: string) => {
      if (highlightStepMention && contentRef.current) {
        const match = contentRef.current.querySelector<HTMLElement>(
          `[data-peek-mention="${CSS.escape(targetId)}"][data-peek-anchor]`,
        );
        const anchorId = match?.getAttribute("data-peek-anchor") ?? undefined;
        if (anchorId) {
          actions.open(targetId, { anchorId });
          match?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
          return;
        }
      }
      actions.open(targetId);
    },
    [actions, highlightStepMention],
  );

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
    setPeek((current) => {
      if (current?.issueId !== deletedId) return current;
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
          return { issueId: candidate, anchorId: null };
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
      if (isPortalLayerShortcutTarget(event.target) || hasFullscreenPreview()) return;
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
      <IssuePeekIdContext.Provider value={visiblePeekId}>
        <IssuePeekAnchorContext.Provider value={visibleAnchorId}>
          <IssuePeekPositionContext.Provider value={position}>
            <IssuePeekColumnsContext.Provider value={columns}>
              <IssuePeekHostRefContext.Provider value={hostRef}>
                <IssuePeekReturnPreviewContext.Provider value={setHostReturnFile}>
                  <div
                    ref={hostRef}
                    data-peek-open={openId ? "" : undefined}
                    data-peek-layout={docked ? "dock" : "drawer"}
                    style={
                      {
                        "--issue-peek-dock-width": `${dockWidth}px`,
                        "--issue-peek-dock-render-width": DOCK_WIDTH,
                      } as CSSProperties
                    }
                    className="group/peek relative flex min-h-0 flex-1 flex-row"
                    onPointerOver={(event) => {
                      hoveredCardRef.current =
                        (event.target as Element).closest(`[${PEEK_TARGET_ATTR}]`)?.getAttribute(PEEK_TARGET_ATTR) ||
                        null;
                    }}
                    onPointerLeave={() => {
                      hoveredCardRef.current = null;
                    }}
                  >
                    {/* The content gives up the panel's width, easing along with the
                        panel's entry; it follows the divider without easing. */}
                    <div
                      ref={contentRef}
                      data-resizing={dragWidth !== null ? "" : undefined}
                      className="flex min-h-0 min-w-0 flex-1 flex-col group-data-[preview-resizing]/peek:transition-none transition-[margin] duration-200 ease-ui-out motion-reduce:transition-none data-[resizing]:transition-none"
                      style={{ marginRight: docked && !dock.collapsed ? reserved : "0px" }}
                    >
                      <ChatPreviewDockContext.Provider value={dock}>
                        {children}
                      </ChatPreviewDockContext.Provider>
                    </div>
                    <AnimatePresence initial={false}>
                      {!docked && openId && !peekHidden && (
                        <IssuePeekDrawerBackdrop key="issue-peek-backdrop" onClose={actions.close} />
                      )}
                    </AnimatePresence>
                    {/* One stable key: switching issues swaps the content in place
                        (J / K is keyboard navigation — it must not animate); only
                        opening and closing the panel does. */}
                    <AnimatePresence initial={false}>
                      {openId && (
                        <IssuePeekPanel
                          key="issue-peek"
                          issueId={openId}
                          onDelete={handleDelete}
                          onStep={stepTo}
                          takeOrigin={takeOrigin}
                          hidden={peekHidden}
                          hasNav={hasNav}
                          returnFile={returnFile}
                          docked={docked}
                          onDockDrag={setDragWidth}
                          scopeLabel={scopeLabel}
                          scopeIcon={scopeIcon}
                        />
                      )}
                    </AnimatePresence>
                  </div>
                </IssuePeekReturnPreviewContext.Provider>
              </IssuePeekHostRefContext.Provider>
            </IssuePeekColumnsContext.Provider>
          </IssuePeekPositionContext.Provider>
        </IssuePeekAnchorContext.Provider>
      </IssuePeekIdContext.Provider>
    </IssuePeekActionsContext.Provider>
  );
}

function IssuePeekDrawerBackdrop({ onClose }: { onClose: () => void }) {
  const isPresent = useIsPresent();
  const reduceMotion = useReducedMotion();
  return (
    <motion.div
      aria-hidden="true"
      data-testid="issue-peek-backdrop"
      className={cn(
        "absolute inset-0 z-20 bg-backdrop-scrim",
        !isPresent && "pointer-events-none",
      )}
      initial={{ opacity: reduceMotion ? 1 : 0 }}
      animate={{
        opacity: 1,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
      onClick={onClose}
    />
  );
}

// Memoized, and blind to the column order: the host re-renders on every board
// reorder (a drag publishes columns on each hover), and none of that may reach
// IssueDetail. What does follow the order lives in IssuePeekFollow.
const IssuePeekPanel = memo(function IssuePeekPanel({
  issueId,
  onDelete,
  onStep,
  takeOrigin,
  docked,
  hidden,
  hasNav,
  returnFile,
  onDockDrag,
  scopeLabel,
  scopeIcon,
}: {
  issueId: string;
  onDelete: (issueId: string) => void;
  onStep: (targetId: string) => void;
  takeOrigin: () => IssuePeekOrigin | null;
  /** Docks beside the content when wide; becomes a flush overlay drawer when narrow. */
  docked: boolean;
  hidden: boolean;
  hasNav: boolean;
  returnFile: string | null;
  onDockDrag: (width: number | null) => void;
  scopeLabel?: string;
  scopeIcon?: ReactNode;
}) {
  const { t } = useT("issues");
  const panelRef = useRef<HTMLElement>(null);
  // False while the exit animation plays: the closing panel no longer takes
  // clicks or keys, so the board is usable the moment the peek is dismissed.
  const isPresent = useIsPresent();
  const actions = useIssuePeekActions()!;
  const back = returnFile ? <PreviewBack label={returnFile} onBack={actions.close} /> : null;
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
      data-issue-peek-nav={hasNav ? "" : undefined}
      inert={hidden || !isPresent}
      className={cn(
        "absolute inset-y-0 right-0 z-30 flex flex-col border-l border-border bg-background",
        docked
          ? "w-(--issue-peek-dock-render-width)"
          : "w-[min(var(--issue-peek-dock-width),100%)] shadow-floating",
        // Covers the top of the page, which may be the window's drag region
        // (the Desktop issue window); without this, its header's controls
        // would move the window instead of taking the click.
        "[-webkit-app-region:no-drag]",
        !isPresent && "pointer-events-none",
        hidden && "invisible",
      )}
      // Slides in from the right edge, unless it grows out of where it was
      // asked for (useGrowFromOrigin owns the transform then); the exit is
      // shorter and travels half as far. Reduced motion lands in one frame.
      initial={
        growing
          ? { opacity: 1 }
          : reduceMotion
            ? { opacity: 1, transform: "translateX(0)" }
            : { opacity: 0, transform: "translateX(16px)" }
      }
      animate={{
        opacity: 1,
        ...(growing ? {} : { transform: "translateX(0)" }),
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.standard, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: reduceMotion ? 1 : 0,
        transform: reduceMotion ? "translateX(0)" : "translateX(8px)",
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
    >
      {isPresent && !hidden && <IssuePeekFollow issueId={issueId} panelRef={panelRef} onStep={onStep} />}
      {docked && isPresent && <PeekDivider panelRef={panelRef} onDrag={onDockDrag} />}
      <WindowTitleBarProvider value={null}>
        <ErrorBoundary
          resetKeys={[issueId]}
          // The default fallback is a bare message card; here it would be a
          // panel with no way to close it but Esc.
          fallback={({ error }) => (
            <div className="flex flex-1 min-h-0 flex-col">
              <div className={cn("flex h-12 shrink-0 items-center justify-end gap-1 border-b", PAGE_GUTTER)}>
                {back}
                <IssuePeekFallbackOpenLink issueId={issueId} />
                <IssuePeekTrailingActions hasBack={!!back} />
              </div>
              <div className="flex flex-1 min-h-0 items-center justify-center px-4 text-center text-body text-muted-foreground">
                {error.message}
              </div>
            </div>
          )}
        >
          <IssuePeekAnchorContext.Provider value={null}>
            <IssueDetail
              key={issueId}
              issueId={issueId}
              variant="peek"
              defaultSidebarOpen={false}
              leadingAction={<>{back}<IssuePeekNav onStep={onStep} scopeLabel={back ? undefined : scopeLabel} scopeIcon={scopeIcon} /></>}
              trailingActions={<IssuePeekTrailingActions hasBack={!!back} />}
              onDelete={handleDelete}
            />
          </IssuePeekAnchorContext.Provider>
        </ErrorBoundary>
      </WindowTitleBarProvider>
    </motion.aside>
  );
});

function PeekDivider({ panelRef, onDrag }: {
  panelRef: RefObject<HTMLElement | null>;
  onDrag: (width: number | null) => void;
}) {
  const { t } = useT("issues");
  const width = useIssueOpeningStore((state) => state.dockedPeekWidth);
  const commit = useIssueOpeningStore((state) => state.setDockedPeekWidth);
  return <DockDivider panelRef={panelRef} label={t(($) => $.peek.resize)} width={width} onDrag={onDrag} onCommit={commit} />;
}

/** The panel's keyboard (Esc, J / K / H / L, arrows), neighbour prefetch, and keeping the peeked issue in view. */
function IssuePeekFollow({
  issueId,
  panelRef,
  onStep,
}: {
  issueId: string;
  panelRef: RefObject<HTMLElement | null>;
  onStep: (targetId: string) => void;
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
      if (isPortalLayerShortcutTarget(event.target) || hasFullscreenPreview()) return;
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
      onStep(target);
    };
    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [actions, onStep, panelRef]);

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

function BackToPeek({ issueId, onBack }: { issueId: string; onBack: () => void }) {
  const ref = useIssueRouteRef(useWorkspaceId(), issueId);
  const { t } = useT("issues");
  return <PreviewBack label={ref === issueId ? t(($) => $.peek.panel_label) : ref} onBack={onBack} />;
}

/** Previous / next issue in the active context; hidden when there is nothing to step through. */
function IssuePeekNav({
  onStep,
  scopeLabel,
  scopeIcon,
}: {
  onStep: (targetId: string) => void;
  scopeLabel?: string;
  scopeIcon?: ReactNode;
}) {
  const { t } = useT("issues");
  const position = useIssuePeekPosition();
  if (!position || position.total < 2) return null;

  const steps = [
    { label: t(($) => $.peek.previous), shortcut: PREV_KEY, icon: ChevronUp, target: position.prevId },
    { label: t(($) => $.peek.next), shortcut: NEXT_KEY, icon: ChevronDown, target: position.nextId },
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
                onClick={() => target && onStep(target)}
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
      {scopeLabel ? (
        <span className="ml-1.5 inline-flex h-5.5 shrink-0 items-center gap-1 rounded-full bg-muted px-2 text-caption text-muted-foreground">
          {scopeIcon}
          {scopeLabel}
          <span className="tabular-nums">{`${position.index} / ${position.total}`}</span>
        </span>
      ) : (
        <span className="ml-1 text-caption tabular-nums text-muted-foreground">
          {`${position.index} / ${position.total}`}
        </span>
      )}
    </div>
  );
}

function IssuePeekFallbackOpenLink({ issueId }: { issueId: string }) {
  const peek = useIssuePeekActions();
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const issueRef = useIssueRouteRef(useWorkspaceId(), issueId);
  const openLabel = t(($) => $.peek.open_full_page);

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <AppLink
            href={paths.issueDetail(issueRef)}
            onNavigateInPlace={() => peek?.rememberPage?.(issueId)}
            aria-label={issueRef !== issueId ? `${issueRef}: ${openLabel}` : openLabel}
            className={cn(buttonVariants({ variant: "ghost", size: "icon-sm" }), "text-muted-foreground")}
          />
        }
      >
        <ArrowUpRight aria-hidden="true" />
      </TooltipTrigger>
      <TooltipContent side="bottom">{openLabel}</TooltipContent>
    </Tooltip>
  );
}

function IssuePeekTrailingActions({ hasBack }: { hasBack: boolean }) {
  const { t } = useT("issues");
  const actions = useIssuePeekActions()!;

  if (hasBack) return null;

  return (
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
    panel.style.boxShadow = "";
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
    // The clip cuts off the panel's border and shadow; an inset rule keeps an
    // edge on it, like the card it grows from, until it settles.
    panel.style.boxShadow = "inset 0 0 0 1px var(--border)";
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
        panel.style.boxShadow = "";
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
