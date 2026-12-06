import { useCallback, useEffect, useRef, type RefObject } from "react";

/** Follow delayed replies and growing run output after the reader sends a message. */
export function useFollowPostedMessage(
  container: HTMLElement | null,
  content: RefObject<HTMLElement | null>,
  scrollToEnd: () => void,
  conversationId: string,
) {
  const cleanup = useRef<(() => void) | null>(null);
  const stop = useCallback(() => {
    cleanup.current?.();
    cleanup.current = null;
  }, []);
  useEffect(() => stop, [container, conversationId, stop]);

  return useCallback(() => {
    stop();
    if (!container || !content.current) return;
    let frame = 0;
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(scrollToEnd);
    };
    const onWheel = (event: WheelEvent) => {
      if (event.deltaY < 0) stop();
    };
    const onKey = (event: KeyboardEvent) => {
      if (["Home", "PageUp", "ArrowUp", "Tab"].includes(event.key) || (event.shiftKey && event.key === " ")) stop();
    };
    const observer = new ResizeObserver(schedule);
    observer.observe(container);
    observer.observe(content.current);
    container.addEventListener("wheel", onWheel, { passive: true });
    // Includes touches, scrollbar drags and navigation via the reading rail.
    document.addEventListener("pointerdown", stop, true);
    document.addEventListener("keydown", onKey);
    cleanup.current = () => {
      observer.disconnect();
      cancelAnimationFrame(frame);
      container.removeEventListener("wheel", onWheel);
      document.removeEventListener("pointerdown", stop, true);
      document.removeEventListener("keydown", onKey);
    };
    schedule();
  }, [container, content, scrollToEnd, stop]);
}
