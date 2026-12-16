"use client";

/**
 * LazyRichBlock — near-viewport, stable-size mount gate for rich blocks
 * (MUL-4922 performance contract).
 *
 * A long chat session or a long comment thread can contain dozens of Mermaid
 * diagrams and sandboxed HTML iframes. Instantiating them all at once costs a
 * Mermaid render (async, layout-heavy) and an iframe (its own document +
 * script execution) per block, whether or not the user ever scrolls to them.
 * This shell defers each rich leaf until it is near the viewport.
 *
 * Two properties make this safe inside Virtuoso's virtualized list:
 *
 * 1. STABLE SIZE. The shell reserves the block's expected height BEFORE mounting.
 *    The leaf takes over sizing once its first preview or error is ready.
 *    A permanent floor would strand empty space below short diagrams and
 *    filtered HTML. Each leaf supplies its session-cached size or skeleton
 *    height so the list never measures a zero-height placeholder.
 *
 * 2. MOUNT-ONCE LATCH. Once mounted the block is never unmounted, even when
 *    scrolled far away. Unmounting would re-run Mermaid and rebuild the iframe
 *    on every pass, and would discard the viewer's pan/zoom state — trading a
 *    one-time cost for a repeated one. Memory is bounded by "blocks the user
 *    actually scrolled past", not by the whole transcript.
 */

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { PreviewReadyContext } from "../editor/hooks/use-preview-ready";
import { useRichContentScrollRoot } from "./scroll-root";
import {
  hasBlockMounted,
  markBlockMounted,
  mountedBlockKey,
} from "./mounted-block-registry";

// Restoring an already-mounted block must happen before paint, or a recycled
// Virtuoso row would flash its placeholder on the way back into view.
// useLayoutEffect does not run on the server (and warns if called there), so the
// server takes the plain-effect branch — neither runs during SSR, so the first
// frame is unaffected either way.
const useIsomorphicLayoutEffect =
  typeof window !== "undefined" ? useLayoutEffect : useEffect;

/**
 * How far outside the viewport a block starts mounting. Sized to cover
 * Virtuoso's own overscan (`increaseViewportBy` is 400px top / 600px bottom in
 * the chat list) so a block is ready by the time it is scrolled into view,
 * without eagerly building the whole transcript.
 */
const NEAR_VIEWPORT_ROOT_MARGIN = "800px 0px";

function supportsIntersectionObserver(): boolean {
  return typeof window !== "undefined" && typeof window.IntersectionObserver === "function";
}

export function LazyRichBlock({
  reservedHeightPx,
  sourceKey,
  children,
}: {
  /** Expected initial height, reserved until the preview finishes loading. */
  reservedHeightPx: number;
  /**
   * Stable identity for this block's content. Used to remember that it has
   * already been mounted, so a virtualized row that gets recycled and later
   * re-created does not pay the mount cost again.
   */
  sourceKey?: string;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const scrollRoot = useRichContentScrollRoot();
  const registryKey = sourceKey == null ? null : mountedBlockKey("rich", sourceKey);
  // ALWAYS false on the first render, on both server and client.
  //
  // Deriving this from feature detection (`typeof window`, IntersectionObserver
  // presence) would make the first frame environment-dependent: the server, with
  // no `window`, would render the full Mermaid/HTML subtree while the browser's
  // hydration pass renders a placeholder — a markup mismatch, and an SSR that
  // silently bypasses the lazy gate it is supposed to honour. `"use client"`
  // does not opt a component out of Next's server render, so the only safe
  // initial state is the one both environments can agree on.
  //
  // Everything environment-specific happens in the effect below, which never
  // runs on the server.
  const [mounted, setMounted] = useState(false);
  const [ready, setReady] = useState(false);

  // A delayed diagram may finish after the reader has scrolled past it.
  // Virtuoso sees a whole comment as one item and cannot anchor paragraphs
  // within it. Measure the bottom before releasing the floor.
  const anchor = useRef<{ scroller: HTMLElement; bottom: number } | null>(null);
  const release = useCallback(() => {
    const shell = ref.current;
    if (shell) {
      let scroller = scrollRoot ?? shell.parentElement;
      while (scroller && scroller.scrollTop === 0) scroller = scroller.parentElement;
      if (scroller) {
        const bottom = shell.getBoundingClientRect().bottom;
        const top = scroller === document.scrollingElement ? 0 : scroller.getBoundingClientRect().top;
        if (bottom <= top) anchor.current = { scroller, bottom };
      }
    }
    setReady(true);
  }, [scrollRoot]);

  useIsomorphicLayoutEffect(() => {
    if (!ready || !anchor.current || !ref.current) return;
    const shell = ref.current;
    const { scroller, bottom } = anchor.current;
    anchor.current = null;
    // Like keepThreadRowAnchored, measure after Virtuoso's resize observer.
    // An earlier scrollTop write looks like an upward scroll to Virtuoso
    // and can make it compensate for the same shrink a second time.
    const settle = () => {
      if (!scroller.contains(shell)) return;
      const residual = shell.getBoundingClientRect().bottom - bottom;
      if (Math.abs(residual) >= 1) scroller.scrollTop += residual;
    };
    if (typeof ResizeObserver === "undefined") return settle();
    const observer = new ResizeObserver(() => {
      observer.disconnect();
      settle();
    });
    observer.observe(shell);
    return () => observer.disconnect();
  }, [ready]);

  // Restore a block this session has already built. Kept out of the initial
  // state for the same reason as everything else here: the registry is empty on
  // the server, so seeding from it would make the first frame differ between
  // server and client.
  useIsomorphicLayoutEffect(() => {
    if (mounted || registryKey == null) return;
    if (hasBlockMounted(registryKey)) setMounted(true);
  }, [mounted, registryKey]);

  useEffect(() => {
    if (mounted) return;

    // No IntersectionObserver (jsdom, older webviews): fall back to mounting
    // eagerly. This runs in an effect rather than in the initial state so the
    // first committed frame still matches the server's.
    if (!supportsIntersectionObserver()) {
      setMounted(true);
      return;
    }

    const el = ref.current;
    if (!el) return;

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          // Latch: stop observing so the block never unmounts on scroll-away.
          setMounted(true);
          observer.disconnect();
        }
      },
      {
        // Clip against the surface's own scroll container when there is one.
        // With the default (viewport) root, rootMargin would expand the wrong
        // box and a Chat block would only load once already visible.
        root: scrollRoot,
        rootMargin: NEAR_VIEWPORT_ROOT_MARGIN,
      },
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [mounted, scrollRoot]);

  // Record the mount so a recycled row can skip straight to the built block.
  useEffect(() => {
    if (mounted && registryKey != null) markBlockMounted(registryKey);
  }, [mounted, registryKey]);

  return (
    <div
      ref={ref}
      data-rich-block-shell=""
      data-mounted={mounted ? "" : undefined}
      // The shell, not the block inside it, owns the space around the block
      // (MUL-7733). A child's bottom margin cannot collapse through a box with
      // a min-height, so on the block it sat inside the reservation: the gap
      // below grew by a paragraph margin and the page shifted on mount. Here
      // it collapses with the paragraphs on both sides, and the prose
      // first/last-child reset still applies.
      className="my-5"
      style={{ minHeight: ready ? undefined : reservedHeightPx }}
    >
      {mounted ? (
        <PreviewReadyContext.Provider value={ready ? null : release}>
          {children}
        </PreviewReadyContext.Provider>
      ) : <RichBlockPlaceholder />}
    </div>
  );
}

/**
 * Pre-mount placeholder. Deliberately inert and unlabelled-as-loading: it fills
 * reserved space rather than announcing work, because nothing is loading yet —
 * the block simply has not been scrolled near.
 */
function RichBlockPlaceholder() {
  return (
    <div
      className="h-full w-full rounded-md border border-border/50 bg-muted/20"
      aria-hidden="true"
    />
  );
}
