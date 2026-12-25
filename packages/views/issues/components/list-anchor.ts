import { createContext, useLayoutEffect, useRef } from "react";
import { PEEK_TARGET_ATTR } from "../surface/peek-context";

export type ListAnchor = { id: string; offset: number };
export const ListAnchorContext = createContext<ListAnchor | null>(null);

const ROW = '[data-mc="issue-row"]';
const HEADER = '[data-mc="issue-group-header"]';

export function captureListAnchor(root: HTMLElement | null): ListAnchor | null {
  const list = root?.querySelector<HTMLElement>('[data-tab-scroll-root="list"]');
  if (!list?.scrollTop) return null;
  const bounds = list.getBoundingClientRect();
  const top = bounds.top + (list.querySelector(HEADER)?.getBoundingClientRect().height ?? 0);
  for (const row of list.querySelectorAll<HTMLElement>(ROW)) {
    const rect = row.getBoundingClientRect();
    const id = row.getAttribute(PEEK_TARGET_ATTR);
    if (id && rect.top >= top - 0.5 && rect.bottom <= bounds.bottom) {
      return { id, offset: rect.top - top };
    }
  }
  return null;
}

// Jump by position within the target group first. Deep in a virtual list the
// row itself may not exist yet. Correct against its actual box once mounted.
export function useListAnchor(
  list: HTMLElement | null,
  anchor: ListAnchor | null,
  locate: (id: string) => { status: string; index: number } | undefined,
) {
  const finished = useRef<ListAnchor | null>(null);
  useLayoutEffect(() => {
    if (!list || !anchor || finished.current === anchor) return;
    const position = locate(anchor.id);
    const header = position && Array.from(list.querySelectorAll<HTMLElement>(HEADER))
      .find((el) => el.dataset.status === position.status);
    const group = header?.closest<HTMLElement>('[data-slot="accordion-item"]');
    if (!position || !group) return;
    const controller = new AbortController();
    const observer = new MutationObserver(align);
    const resize = new ResizeObserver(align);
    const timeout = window.setTimeout(stop, 1500);

    function stop() {
      finished.current = anchor;
      cleanup();
    }

    function cleanup() {
      controller.abort();
      observer.disconnect();
      resize.disconnect();
      clearTimeout(timeout);
    }
    function align() {
      if (controller.signal.aborted || !list || !anchor || !group || !position || !header) return;
      const row = Array.from(group.querySelectorAll(ROW)).find(
        (element) => element.getAttribute(PEEK_TARGET_ATTR) === anchor.id,
      );
      const origin = list.getBoundingClientRect().top + anchor.offset;
      const height = group.querySelector(ROW)?.getBoundingClientRect().height;
      if (row) {
        list.scrollTop += row.getBoundingClientRect().top - header.getBoundingClientRect().height - origin;
      } else if (height) {
        list.scrollTop += group.getBoundingClientRect().top + position.index * height - origin;
      }
    }
    for (const type of ["wheel", "pointerdown", "keydown", "touchstart"]) {
      list.addEventListener(type, stop, { signal: controller.signal });
    }
    observer.observe(group, { childList: true, subtree: true });
    resize.observe(group);
    align();
    return cleanup;
  }, [list, anchor, locate]);
}
