import { useCallback, useEffect, useRef, useState } from "react";
import { useRestoredViewState, useViewStateWriter } from "../../platform";

interface TimelineAnchor { commentId: string; offset: number }
interface AnchorSnapshot { key: string; anchor: TimelineAnchor | null }

function readAnchor(value: string | undefined): TimelineAnchor | null {
  if (!value) return null;
  try {
    const anchor: unknown = JSON.parse(value);
    if (typeof anchor !== "object" || !anchor || !("commentId" in anchor) || !("offset" in anchor)) return null;
    return typeof anchor.commentId === "string" && /^[A-Za-z0-9_-]+$/.test(anchor.commentId)
      && typeof anchor.offset === "number" && Number.isFinite(anchor.offset)
      ? { commentId: anchor.commentId, offset: anchor.offset } : null;
  } catch { return null; }
}

/** Keep reading position in the platform's route/tab memento, not in pixel estimates. */
export function useIssueTimelineAnchor({
  containerKey, container, ready, skipRestore, preview = false,
}: {
  containerKey: string;
  container: HTMLElement | null;
  ready: boolean;
  skipRestore: boolean;
  preview?: boolean;
}) {
  const key = `timeline-anchor:${containerKey}`;
  const saved = useRestoredViewState(key);
  const write = useViewStateWriter();
  const snapshotRef = useRef<AnchorSnapshot | null>(null);
  if (snapshotRef.current?.key !== key) snapshotRef.current = { key, anchor: readAnchor(saved) };
  // The authoritative list can insert or remove whole rows above the
  // reader. Restore the last visible preview comment once, just as on a
  // tab return. A fresh notification still has priority.
  const previewPosition = useRef<AnchorSnapshot | null>(null);
  if (!preview && previewPosition.current) {
    if (previewPosition.current.key === key && ready && !skipRestore) {
      snapshotRef.current = previewPosition.current;
    }
    previewPosition.current = null;
  }
  const snapshot = snapshotRef.current;
  // A fresh notification selection owns the landing, even after it marks its
  // highlight consumed. It must not revive the previous reading position.
  // Dropped only once the timeline is ready: until then a landing can still
  // turn out to have no target, and the reader's place is the fallback.
  if (skipRestore && ready) snapshot.anchor = null;
  const [completed, setCompleted] = useState<AnchorSnapshot | null>(null);
  const pending = !skipRestore && completed !== snapshot ? snapshot.anchor : null;
  const complete = useCallback(() => setCompleted(snapshot), [snapshot]);

  useEffect(() => {
    if (!container || !ready || skipRestore || pending) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // Reuse the pre-input reading position when a sidebar changes the
    // viewport width. The virtualizer may already have compensated for some
    // rewrapped rows. Correct only the residual, once, before paint.
    let beforeResize: { row: HTMLElement; width: number; offset: number } | undefined;
    let observer: ResizeObserver | undefined;
    const align = () => {
      if (!beforeResize) return;
      const c = container.getBoundingClientRect();
      if (c.width === beforeResize.width) return;
      const { row, offset } = beforeResize;
      beforeResize = undefined;
      if (!c.width || !container.contains(row)) return;
      const delta = row.getBoundingClientRect().top - c.top - offset;
      if (Math.abs(delta) >= 1) container.scrollTop += delta;
    };
    const capture = (input = false) => {
      beforeResize = undefined;
      const c = container.getBoundingClientRect();
      if (!c.width || !c.height || typeof document.elementFromPoint !== "function") return;
      // Hit testing finds the visible reply without measuring every offscreen
      // placeholder on each scroll of a long thread.
      const el = document.elementFromPoint(c.left + c.width / 2, c.top + c.height / 2)
        ?.closest<HTMLElement>('[id^="comment-"]');
      const anchor = el && container.contains(el)
        ? { commentId: el.id.slice("comment-".length), offset: el.getBoundingClientRect().top - c.top }
        : null;
      if (input && el && anchor && container.scrollTop > 0 && typeof ResizeObserver !== "undefined") {
        // Register after the list has mounted so its own observer runs first.
        if (!observer) {
          observer = new ResizeObserver(align);
          observer.observe(container);
        }
        beforeResize = { row: el, width: c.width, offset: anchor.offset };
      }
      if (preview) {
        previewPosition.current = anchor && container.scrollTop > 0 ? { key, anchor } : null;
      }
      write(key, anchor ? JSON.stringify(anchor) : undefined);
    };
    // Desktop commits view state through its tab store. Save after scrolling
    // settles, and before navigation input, instead of updating that store on
    // every animation frame.
    const onInput = () => capture(true);
    const schedule = () => {
      // Native scroll anchoring can fire before the resize observer on
      // desktop. Cancel on a user scroll, not the pending width change.
      if (beforeResize && container.getBoundingClientRect().width === beforeResize.width) {
        beforeResize = undefined;
      }
      clearTimeout(timer);
      timer = setTimeout(capture, 100);
    };
    container.addEventListener("scroll", schedule, { passive: true });
    document.addEventListener("pointerdown", onInput, true);
    document.addEventListener("keydown", onInput, true);
    const frame = requestAnimationFrame(() => capture());
    return () => {
      clearTimeout(timer);
      cancelAnimationFrame(frame);
      observer?.disconnect();
      container.removeEventListener("scroll", schedule);
      document.removeEventListener("pointerdown", onInput, true);
      document.removeEventListener("keydown", onInput, true);
    };
  }, [container, ready, skipRestore, pending, key, write, preview]);

  return { pending, complete };
}
