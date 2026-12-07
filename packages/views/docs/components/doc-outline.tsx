"use client";
import { useEffect, useState, type RefObject } from "react";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { watchDom } from "./dom-throttle";

export interface OutlineHeading {
  level: number;
  text: string;
  element: HTMLElement;
}

/** The outline shows only when a document has at least this many headings. */
export const MIN_OUTLINE_HEADINGS = 3;
/** Distance below the scroll top at which a heading counts as the current one. */
const ACTIVE_OFFSET = 96;
/** Space kept above a heading the outline scrolls to. */
const SCROLL_MARGIN = 24;

const DEFAULT_HEADING_SELECTOR = ".ProseMirror > h1, .ProseMirror > h2, .ProseMirror > h3";

/** Top-level H1–H3 of the rendered document, in order; empty headings skipped.
 *  An editor still mounting behind `hidden` has no positions yet, so it is not read. */
export function readOutline(
  root: ParentNode,
  selector: string = DEFAULT_HEADING_SELECTOR,
): OutlineHeading[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector))
    .filter((element) => !element.closest("[hidden]"))
    .map((element) => ({
      level: Number(element.tagName.slice(1)),
      text: element.textContent?.trim() ?? "",
      element,
    }))
    .filter((heading) => heading.text !== "");
}

function sameOutline(a: OutlineHeading[], b: OutlineHeading[]): boolean {
  return (
    a.length === b.length &&
    a.every(
      (heading, i) =>
        heading.level === b[i]!.level &&
        heading.text === b[i]!.text &&
        heading.element === b[i]!.element,
    )
  );
}

/**
 * Headings of the editor under `rootRef`, kept current as the user types. A
 * new `bodyKey` reads them again at once, for a host that swaps what the root
 * shows. Which heading is current is tracked by `DocOutline` itself: scrolling
 * then re-renders only the outline, never the page holding the editor.
 */
export function useDocOutline(
  rootRef: RefObject<HTMLElement | null>,
  scrollRef: RefObject<HTMLElement | null>,
  bodyKey?: string | number,
  selector: string = DEFAULT_HEADING_SELECTOR,
) {
  const [headings, setHeadings] = useState<OutlineHeading[]>([]);

  useEffect(() => {
    const root = rootRef.current;
    if (!root) return;
    // The editor mounts after first paint and re-renders headings in place, so
    // watch the DOM rather than the Markdown.
    return watchDom(root, () => {
      const next = readOutline(root, selector);
      setHeadings((prev) => (sameOutline(prev, next) ? prev : next));
    });
  }, [rootRef, bodyKey, selector]);

  const scrollTo = (heading: OutlineHeading) => {
    const scroller = scrollRef.current;
    if (!scroller) return;
    const offset =
      heading.element.getBoundingClientRect().top -
      scroller.getBoundingClientRect().top;
    scroller.scrollTo({
      top: scroller.scrollTop + offset - SCROLL_MARGIN,
      behavior: "smooth",
    });
  };

  return { headings, scrollTo };
}

/** Which of `headings` the scroll position of `scrollRef` is in. */
function useActiveHeading(
  headings: OutlineHeading[],
  scrollRef: RefObject<HTMLElement | null>,
): number {
  const [activeIndex, setActiveIndex] = useState(0);
  useEffect(() => {
    const scroller = scrollRef.current;
    if (!scroller || headings.length === 0) return;
    const update = () => {
      const line = scroller.getBoundingClientRect().top + ACTIVE_OFFSET;
      let active = 0;
      headings.forEach((heading, i) => {
        if (heading.element.getBoundingClientRect().top <= line) active = i;
      });
      setActiveIndex(active);
    };
    update();
    scroller.addEventListener("scroll", update, { passive: true });
    return () => scroller.removeEventListener("scroll", update);
  }, [headings, scrollRef]);
  return activeIndex;
}

export function DocOutline({
  headings,
  scrollRef,
  onSelect,
  className,
}: {
  headings: OutlineHeading[];
  scrollRef: RefObject<HTMLElement | null>;
  onSelect: (heading: OutlineHeading) => void;
  className?: string;
}) {
  const { t } = useT("docs");
  const activeIndex = useActiveHeading(headings, scrollRef);
  const minLevel = Math.min(...headings.map((heading) => heading.level));
  return (
    <nav
      aria-label={t(($) => $.outline)}
      className={cn("sticky top-8 max-h-[70vh] overflow-y-auto", className)}
    >
      <ul className="border-l">
        {headings.map((heading, i) => (
          <li key={`${i}:${heading.text}`}>
            <button
              type="button"
              aria-current={i === activeIndex ? "location" : undefined}
              onClick={() => onSelect(heading)}
              className={cn(
                "-ml-px block w-full truncate border-l-2 py-1 pr-2 text-left text-caption transition-colors",
                i === activeIndex
                  ? "border-foreground text-foreground"
                  : "border-transparent text-muted-foreground hover:text-foreground",
              )}
              style={{ paddingLeft: 12 + (heading.level - minLevel) * 12 }}
            >
              {heading.text}
            </button>
          </li>
        ))}
      </ul>
    </nav>
  );
}
