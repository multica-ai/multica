"use client";

import { createContext, useCallback, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ChevronDown } from "@multica/ui/icons";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { AppLink } from "../navigation";
import { usePageHeaderTitleBar } from "./page-header";
import { PANEL_SURFACE_CLASS } from "./rail-styles";

/**
 * Building blocks of the space panels. Rows share the Settings navigation
 * styling: Settings renders its own column in the same card, and switching
 * between it and a shell panel must not change how a nav row looks.
 */

/** A section root stays lit on its child routes (a project on its detail page). */
export function isPathWithin(pathname: string, href: string): boolean {
  return pathname === href || pathname.startsWith(href + "/");
}

/**
 * The title band of every left column — the space panels and the list columns
 * of Inbox, Chat and Settings — so the space name reads the same in all of
 * them. Pages that own the column (Inbox, Chat, Settings) render it as their h1.
 */
export function PanelHeader({
  title,
  as: Heading = "h2",
  leading,
  meta,
  children,
}: {
  title: React.ReactNode;
  as?: "h1" | "h2";
  /** Before the title: the nav trigger on pages that also render below `md`. */
  leading?: React.ReactNode;
  /** Beside the title, e.g. a count. */
  meta?: React.ReactNode;
  /** Trailing actions (icon buttons). */
  children?: React.ReactNode;
}) {
  const titleBar = usePageHeaderTitleBar();
  // `pe-panel-header` centres a 28px action on the same line as a section's
  // 24px action (`PanelBody` `scrollbar-gutter-panel` + `PanelSection pr-1`)
  // under standard overlay and fine-pointer WebKit/Blink scrollbars (in
  // `forced-colors: active` native `thin` scrollbar width is OS-defined).
  return (
    <div
      className={cn(
        "flex h-12 shrink-0 items-center gap-1 ps-5 pe-panel-header",
        titleBar.className,
      )}
      style={titleBar.style}
    >
      {leading}
      <div className="flex min-w-0 flex-1 items-center gap-2">
        {/* A control passed as the title truncates its own label; clipping
            here would also cut off its hover background. */}
        <Heading
          className={cn(
            "text-body font-medium tracking-[-0.005em]",
            typeof title === "string" ? "truncate" : "flex min-w-0",
          )}
        >
          {title}
        </Heading>
        {meta}
      </div>
      {children}
    </div>
  );
}

const PanelScrollContext = createContext<RefObject<HTMLDivElement | null> | null>(null);

const PanelStickyFooterContext = createContext<{
  reportStuck: (id: string, stuck: boolean) => void;
} | null>(null);

/** The scroll container of the enclosing `PanelBody`, for lists that virtualize inside it. */
export function usePanelScrollRef() {
  return useContext(PanelScrollContext);
}

/**
 * After collapsing an expanded list, scrolls just enough to bring the
 * collapsed target back into the scrollport, its bottom 16px above the
 * scrollport's bottom edge. A list collapsed while scrolled below its head
 * leaves the target above; a preview taller than the panel, collapsed from
 * near its head, can leave it below. `"above"` corrects only the first, for
 * use while exiting rows still hold the target lower than where it will rest.
 */
export function keepCollapsedTargetInView(
  scroller: HTMLElement | null,
  target: HTMLElement | null,
  edges: "both" | "above" = "both",
) {
  if (!scroller || !target) return;
  const scrollerRect = scroller.getBoundingClientRect();
  if (scrollerRect.height <= 0) return;
  const targetRect = target.getBoundingClientRect();
  const above = targetRect.top < scrollerRect.top;
  const below = edges === "both" && targetRect.bottom > scrollerRect.bottom;
  if (!above && !below) return;
  const nextTop = scroller.scrollTop + (targetRect.bottom - scrollerRect.bottom) + 16;
  scroller.scrollTop = Math.max(0, nextTop);
}

/**
 * Whether `PanelBody` masks its scroll edges. Some Android Chromium/WebView
 * builds paint the mask's opaque stop as a solid black layer inside the
 * compact nav sheet, covering its rows, so the sheet turns the fade off on
 * touch screens, where scrolling already shows the overflow.
 */
export const PanelScrollFadeContext = createContext(true);

export function PanelBody({
  children,
  onClickCapture,
  onAuxClickCapture,
}: {
  children: React.ReactNode;
  onClickCapture?: React.MouseEventHandler<HTMLDivElement>;
  onAuxClickCapture?: React.MouseEventHandler<HTMLDivElement>;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const stuckIdsRef = useRef(new Set<string>());
  const [hasStuckFooter, setHasStuckFooter] = useState(false);
  const reportStuck = useCallback((id: string, stuck: boolean) => {
    const set = stuckIdsRef.current;
    const had = set.has(id);
    if (stuck === had) return;
    if (stuck) set.add(id);
    else set.delete(id);
    setHasStuckFooter(set.size > 0);
  }, []);
  const stickyFooterContext = useMemo(() => ({ reportStuck }), [reportStuck]);
  const fadeStyle = useScrollFade(ref, 24, "vertical", { suppressEnd: hasStuckFooter });
  const fade = useContext(PanelScrollFadeContext);
  return (
    <div
      ref={ref}
      style={fade ? fadeStyle : undefined}
      onClickCapture={onClickCapture}
      onAuxClickCapture={onAuxClickCapture}
      // While a list's collapse bar can pin to the bottom edge, reserve its
      // height in scroll padding so "Show in sidebar" and keyboard focus
      // bring a row to rest above the bar instead of behind it.
      className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain scrollbar-gutter-panel after:pointer-events-none after:block after:h-4 has-[[data-slot=panel-sticky-collapse]]:scroll-pb-[calc(var(--nav-item-height,2rem)+0.75rem)] [&>section:first-child]:mt-0"
    >
      <PanelScrollContext.Provider value={ref}>
        <PanelStickyFooterContext.Provider value={stickyFooterContext}>
          {children}
        </PanelStickyFooterContext.Provider>
      </PanelScrollContext.Provider>
    </div>
  );
}

/**
 * Pins a list's collapse button ("Show fewer" / "Show less") to the bottom
 * edge of `PanelBody` while `active` and the list overflows past the
 * scrollport, returning seamlessly to normal document flow once the user
 * scrolls to the end of the list.
 */
export function PanelStickyCollapse({
  active,
  as = "div",
  bleed = "panel",
  className,
  children,
}: {
  active: boolean;
  as?: "div" | "li";
  bleed?: "panel" | "tree";
  className?: string;
  children: React.ReactNode;
}) {
  const id = useId();
  const scrollRef = usePanelScrollRef();
  const stickyFooter = useContext(PanelStickyFooterContext);
  const settled = usePanelDisclosureSettled();
  const stickyRef = useRef<HTMLElement | null>(null);
  const sentinelRef = useRef<HTMLElement | null>(null);
  const clickedWhileActiveRef = useRef(false);
  const [stuck, setStuck] = useState(false);

  if (!active && stuck) setStuck(false);
  const isStuck = active && stuck;

  useLayoutEffect(() => {
    if (active || !clickedWhileActiveRef.current) return;
    clickedWhileActiveRef.current = false;
    const scroller = scrollRef?.current ?? null;
    const target = stickyRef.current;
    if (!scroller || !target) return;

    // Lists inside AnimatePresence (e.g. InboxSection <= 50 rows) shrink their
    // exiting rows over ~150ms, so the target only rises to where it rests as
    // they go. Until then, pull it back only when it rose above the
    // scrollport, keep tracking the parent unless the user takes over
    // scrolling, and check the bottom edge once the rows are gone.
    keepCollapsedTargetInView(scroller, target, "above");

    const parent = target.parentElement;
    if (!parent) {
      keepCollapsedTargetInView(scroller, target);
      return;
    }
    // Keyboard scrolling (PageDown, End, arrows, Space) can come from focus
    // anywhere in the document, so listen there rather than on the scroller.
    const doc = scroller.ownerDocument;
    const stop = () => {
      ro.disconnect();
      clearTimeout(timer);
      scroller.removeEventListener("wheel", stop);
      scroller.removeEventListener("pointerdown", stop);
      scroller.removeEventListener("touchstart", stop);
      doc.removeEventListener("keydown", stop, true);
    };
    const ro = new ResizeObserver(() => {
      keepCollapsedTargetInView(scroller, target, "above");
    });
    ro.observe(parent);
    scroller.addEventListener("wheel", stop, { passive: true });
    scroller.addEventListener("pointerdown", stop, { passive: true });
    scroller.addEventListener("touchstart", stop, { passive: true });
    doc.addEventListener("keydown", stop, true);
    const timer = window.setTimeout(() => {
      stop();
      keepCollapsedTargetInView(scroller, target);
    }, 300);
    return stop;
  }, [active, scrollRef]);

  useEffect(() => {
    if (!active) {
      stickyFooter?.reportStuck(id, false);
      return;
    }
    const scroller = scrollRef?.current;
    const stickyEl = stickyRef.current;
    const sentinelEl = sentinelRef.current;
    if (!scroller || !stickyEl || !sentinelEl) return;

    if (typeof IntersectionObserver === "undefined") return;

    // One observer watches the bar and the zero-height sentinel at the list's
    // natural end. The bar is stuck while it shows in the scrollport and the
    // sentinel still lies below it; scrolling, resizing and pagination all
    // move one of the two across the scrollport's edge, which fires a change.
    // A jump (e.g. "Show in sidebar") can carry the sentinel from above the
    // scrollport to below it without an entry of its own, so each callback
    // re-reads both positions instead of trusting the entries it was given.
    // `settled` re-creates the observer once a parent disclosure stops
    // clipping, since clipping hides the bar from it while it animates.
    let last: boolean | null = null;
    const io = new IntersectionObserver(
      () => {
        const root = scroller.getBoundingClientRect();
        if (root.height <= 0) return;
        const bar = stickyEl.getBoundingClientRect();
        // Edge-adjacent counts as showing, as it does for the observer: a bar
        // whose top rests exactly on the bottom edge gets no further callback
        // as it slides fully into view. The sentinel stays strict, so the
        // list's exact end still releases the bar.
        const next =
          bar.bottom >= root.top &&
          bar.top <= root.bottom &&
          sentinelEl.getBoundingClientRect().top > root.bottom;
        if (next !== last) {
          last = next;
          setStuck(next);
          stickyFooter?.reportStuck(id, next);
        }
      },
      { root: scroller },
    );
    io.observe(stickyEl);
    io.observe(sentinelEl);

    return () => {
      io.disconnect();
      stickyFooter?.reportStuck(id, false);
    };
  }, [active, id, scrollRef, stickyFooter, settled]);

  const Tag = as;
  const endBleed =
    "-me-[max(0.125rem,var(--sb-pad,0.5rem)_-_var(--sb-gutter,0px))] pe-[max(0.125rem,var(--sb-pad,0.5rem)_-_var(--sb-gutter,0px))]";
  const bleedClass =
    bleed === "tree"
      ? `-ml-[9px] pl-[9px] ${endBleed}`
      : `-ms-[var(--sb-pad,0.5rem)] ps-[var(--sb-pad,0.5rem)] ${endBleed}`;

  if (!active) {
    return (
      <Tag ref={stickyRef as never} className={className}>
        {children}
      </Tag>
    );
  }

  return (
    <>
      <Tag
        ref={stickyRef as never}
        data-slot="panel-sticky-collapse"
        data-stuck={isStuck ? "true" : "false"}
        onClickCapture={() => {
          clickedWhileActiveRef.current = true;
        }}
        className={cn(
          "sticky bottom-0 z-sticky border-t py-1 transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
          bleedClass,
          isStuck ? cn("border-surface-border", PANEL_SURFACE_CLASS) : "border-transparent bg-transparent",
          className,
        )}
      >
        {children}
      </Tag>
      <Tag ref={sentinelRef as never} aria-hidden="true" className="h-0" />
    </>
  );
}

const PanelDisclosureSettledContext = createContext(true);

/**
 * False while an enclosing `PanelDisclosure` is still opening, when the rows
 * inside are not at their final position and scrolling to one would miss it.
 */
export function usePanelDisclosureSettled() {
  return useContext(PanelDisclosureSettledContext);
}

const DISCLOSURE_INITIAL = { height: 0, opacity: 0 };
const DISCLOSURE_OPEN = {
  height: "auto",
  opacity: 1,
  transition: { duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT },
};
const DISCLOSURE_EXIT = {
  height: 0,
  opacity: 0,
  transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
};

function PanelDisclosureInner({
  id,
  className,
  settled,
  onOpened,
  children,
}: {
  id?: string;
  className?: string;
  settled: boolean;
  onOpened: () => void;
  children: React.ReactNode;
}) {
  const isPresent = useIsPresent();
  // Drive clipping from React state rather than Motion's `transitionEnd`: when
  // WAAPI opacity settles after JS height, `addValue("overflow", ...)` updates
  // `latestValues` without scheduling a render, leaving `overflow: hidden`
  // stuck in the DOM and trapping `position: sticky` inside the disclosure.
  // `flow-root` keeps child margins (such as `SidebarIssueList`'s `mb-2`)
  // inside the disclosure once clipping clears, without clipping or trapping sticky.
  const clipping = !isPresent || !settled;
  return (
    <motion.div
      id={id}
      inert={!isPresent}
      initial={DISCLOSURE_INITIAL}
      animate={DISCLOSURE_OPEN}
      exit={DISCLOSURE_EXIT}
      onAnimationComplete={(definition) => {
        if (isPresent && definition === DISCLOSURE_OPEN) onOpened();
      }}
      className={cn("flow-root", clipping && "overflow-hidden", !isPresent && "pointer-events-none", className)}
    >
      {children}
    </motion.div>
  );
}

/**
 * Smooth 150ms height + opacity disclosure matched to sidebar and section
 * chevron rotation. Unmounts children after exit (and immediately under
 * reduced motion) so collapsed lists release their subscriptions.
 */
export function PanelDisclosure({
  open,
  id,
  className,
  children,
}: {
  open: boolean;
  id?: string;
  className?: string;
  children: React.ReactNode;
}) {
  const reduceMotion = useReducedMotion();
  const parentSettled = usePanelDisclosureSettled();
  const [settled, setSettled] = useState(open);
  if (settled !== open && (!open || reduceMotion)) setSettled(open);
  if (reduceMotion) {
    return open ? (
      <div id={id} className={cn("flow-root", className)}>
        {children}
      </div>
    ) : null;
  }
  return (
    <PanelDisclosureSettledContext.Provider value={parentSettled && settled}>
      <AnimatePresence initial={false}>
        {open && (
          <PanelDisclosureInner
            key="disclosure"
            id={id}
            className={className}
            settled={settled}
            onOpened={() => setSettled(true)}
          >
            {children}
          </PanelDisclosureInner>
        )}
      </AnimatePresence>
    </PanelDisclosureSettledContext.Provider>
  );
}

export function PanelSection({
  label,
  icon,
  heading,
  action,
  collapsed,
  onCollapsedChange,
  children,
  ...props
}: Omit<React.ComponentProps<"section">, "children" | "className"> & {
  label: string;
  /** Optional leading icon rendered inline before `label` when `heading` is not set. */
  icon?: React.ReactNode;
  /**
   * Shown in place of the label (the Inbox's tabs), which then only names the
   * section for assistive tech. With `onCollapsedChange`, a chevron after it
   * toggles the section; it takes room only while the section is collapsed,
   * so the heading must collapse it too.
   */
  heading?: React.ReactNode;
  /** Rendered at the end of the label row (e.g. a create button). */
  action?: React.ReactNode;
  /** With `onCollapsedChange`, the label toggles the section's content. */
  collapsed?: boolean;
  onCollapsedChange?: (collapsed: boolean) => void;
  children: React.ReactNode;
}) {
  const id = useId();
  const contentId = useId();
  const collapsible = !!onCollapsedChange;
  const chevron = (
    <ChevronDown
      aria-hidden
      className={cn(
        "size-3.5 shrink-0 transition-[rotate,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
        collapsed
          ? "-rotate-90"
          : "opacity-0 group-hover/section:opacity-100 group-focus-within/section:opacity-100",
      )}
    />
  );
  return (
    <section {...props} data-mc="panel-section" aria-labelledby={id} className="mt-5">
      <div className="group/section flex h-7 items-center gap-1 pl-3 pr-1">
        {heading ? (
          <>
            <h3 id={id} className="sr-only">
              {label}
            </h3>
            <div className="flex min-w-0 flex-1 items-center gap-0.5 text-caption font-medium text-muted-foreground">
              {heading}
              {collapsible && (
                <button
                  type="button"
                  aria-label={label}
                  aria-expanded={!collapsed}
                  aria-controls={collapsed ? undefined : contentId}
                  onClick={() => onCollapsedChange(!collapsed)}
                  className={cn(
                    "flex size-5 shrink-0 items-center justify-center rounded-md outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    // An open section leaves the row to its heading; the
                    // heading itself collapses it (the Inbox's open tab).
                    !collapsed && "sr-only focus-visible:not-sr-only",
                  )}
                >
                  {chevron}
                </button>
              )}
            </div>
          </>
        ) : (
          <h3 id={id} className="min-w-0 flex-1 truncate text-caption font-medium text-muted-foreground">
            {collapsible ? (
              <button
                type="button"
                aria-expanded={!collapsed}
                aria-controls={collapsed ? undefined : contentId}
                onClick={() => onCollapsedChange(!collapsed)}
                className="-mx-1 flex max-w-full items-center gap-1 rounded-md px-1 outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
              >
                {icon}
                <span className="truncate">{label}</span>
                {chevron}
              </button>
            ) : icon ? (
              <span className="flex items-center gap-1">
                {icon}
                <span className="truncate">{label}</span>
              </span>
            ) : (
              label
            )}
          </h3>
        )}
        {action}
      </div>
      <PanelDisclosure open={!collapsed} id={contentId}>
        {children}
      </PanelDisclosure>
    </section>
  );
}

export function PanelList({
  children,
  className,
  ...props
}: React.ComponentProps<"ul">) {
  return (
    <ul className={cn("space-y-px", className)} {...props}>
      {children}
    </ul>
  );
}

export const PANEL_ROW_CLASS =
  "flex min-h-[var(--nav-item-height,1.75rem)] w-full items-center gap-2 rounded-nav-item px-2.5 py-[var(--nav-item-padding-y,0.25rem)] text-left text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring";

/** The `nav-item` theme anchor; every row with an active state carries it. */
export function panelRowAnchor(active: boolean) {
  return { "data-mc": "nav-item", "data-active": active ? "true" : "false" } as const;
}

export function panelRowStateClass(active: boolean) {
  return active
    ? "bg-nav-item-active text-nav-item-active-foreground hover:bg-nav-item-active"
    : "text-nav-item hover:bg-nav-item-hover hover:text-nav-item-hover-foreground";
}

export function PanelCount({ value, className }: { value: number; className?: string }) {
  if (value <= 0) return null;
  return (
    <span className={cn("shrink-0 text-caption tabular-nums text-faint-foreground", className)}>
      {value}
    </span>
  );
}

interface PanelLinkProps {
  href: string;
  label: string;
  active: boolean;
  /** Leading visual; icons are sized by the row. */
  icon?: React.ReactNode;
  /** Second line under the label (agent activity, schedule). */
  description?: React.ReactNode;
  /** End of the row: a count, a status, a tag. */
  trailing?: React.ReactNode;
  /** Runs before navigation, e.g. to select a list scope the page reads. */
  onNavigate?: () => void;
  onContextMenu?: React.MouseEventHandler<HTMLAnchorElement>;
  /** Rendered beside the link, inside the row's list item: a right-click menu,
   *  which must not nest inside the anchor. */
  menu?: React.ReactNode;
  className?: string;
}

export function PanelLink({
  href,
  label,
  active,
  icon,
  description,
  trailing,
  onNavigate,
  onContextMenu,
  menu,
  className,
}: PanelLinkProps) {
  return (
    <li>
      <AppLink
        href={href}
        newTabTitle={label}
        aria-current={active ? "page" : undefined}
        onClick={onNavigate}
        onContextMenu={onContextMenu}
        {...panelRowAnchor(active)}
        className={cn(
          PANEL_ROW_CLASS,
          panelRowStateClass(active),
          "[&_svg:not([class*='size-'])]:size-[15px] [&_svg]:shrink-0",
          className,
        )}
      >
        {icon}
        {description ? (
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate">{label}</span>
            <span className="truncate text-caption font-normal text-muted-foreground">
              {description}
            </span>
          </span>
        ) : (
          <span className="min-w-0 flex-1 truncate">{label}</span>
        )}
        {trailing}
      </AppLink>
      {menu}
    </li>
  );
}
