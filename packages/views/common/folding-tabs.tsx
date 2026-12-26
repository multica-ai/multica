"use client";

import {
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
} from "react";
import {
  animate,
  motion,
  useMotionValue,
  type AnimationPlaybackControls,
  type MotionValue,
} from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import type { IconComponent } from "@multica/ui/icons";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

export interface FoldingTabItem<T extends string> {
  id: T;
  label: string;
  icon: IconComponent;
  /** Tooltip shown when the tab is folded to icon-only. Defaults to `label`. */
  tooltip?: string;
  /** Content rendered inside `[data-tab-label]` after the label text (folds away when closed). */
  labelSuffix?: ReactNode;
  /** Content rendered outside `[data-tab-label]` (stays visible when closed). */
  trailing?: ReactNode;
  /** Extra attributes forwarded to the `<button role="tab">` element. */
  buttonProps?: Pick<
    ButtonHTMLAttributes<HTMLButtonElement>,
    "aria-description" | "aria-expanded"
  > &
    Record<`data-${string}`, string | undefined>;
}

const FOLDING_TAB_SIZES = {
  sm: {
    highlight: "h-5",
    button: "h-5 px-1",
    icon: "size-3.5",
  },
  md: {
    highlight: "h-7",
    button: "h-7 px-1.5",
    icon: "size-4",
  },
  lg: {
    highlight: "h-8",
    button: "h-8 px-2",
    icon: "size-4",
  },
} as const;

export type FoldingTabSize = keyof typeof FOLDING_TAB_SIZES;

/**
 * Tabs where only the open tab shows its label and closed tabs fold down to
 * their icons (named by a tooltip). Switching slides the highlight straight to
 * the new tab while its name unfolds and the previous tab folds back into its
 * icon.
 */
export function FoldingTabs<T extends string>({
  items,
  value,
  onSelect,
  onPrefetch,
  ariaLabel,
  size = "sm",
  className,
}: {
  items: readonly FoldingTabItem<T>[];
  value: T;
  onSelect: (id: T) => void;
  onPrefetch?: (id: T) => void;
  ariaLabel: string;
  size?: FoldingTabSize;
  className?: string;
}) {
  const reduceMotion = useReducedMotion();
  const listRef = useRef<HTMLDivElement>(null);
  const [folding, setFolding] = useState<T | null>(null);
  const idsKey = items.map((item) => item.id).join("\0");
  const ids = useMemo(() => (idsKey ? (idsKey.split("\0") as T[]) : []), [idsKey]);
  const highlight = useTabSwitchMotion(
    listRef,
    ids,
    value,
    true,
    reduceMotion ? 0 : UI_MOTION_DURATION.standard,
    setFolding,
  );
  const sizeTokens = FOLDING_TAB_SIZES[size];

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    if (ids.length === 0) return;
    event.preventDefault();
    const currentIndex = ids.indexOf(value);
    const baseIndex = currentIndex >= 0 ? currentIndex : 0;
    const at = baseIndex + (event.key === "ArrowRight" ? 1 : -1);
    const next = ids[(at + ids.length) % ids.length]!;
    onSelect(next);
    event.currentTarget
      .querySelector<HTMLElement>(`[data-folding-tab="${next}"]`)
      ?.focus();
  };

  return (
    <div
      ref={listRef}
      role="tablist"
      aria-label={ariaLabel}
      onKeyDown={onKeyDown}
      className={cn("relative flex min-w-0 items-center gap-0.5", className)}
    >
      <motion.span
        aria-hidden
        className={cn(
          "absolute top-0 left-0 rounded-md bg-surface-selected",
          sizeTokens.highlight,
        )}
        style={{ x: highlight.x, width: highlight.width }}
      />
      {items.map((item) => {
        const active = item.id === value;
        const Icon = item.icon;
        const button = (
          <button
            type="button"
            role="tab"
            data-folding-tab={item.id}
            aria-selected={active}
            tabIndex={active ? 0 : -1}
            onClick={() => onSelect(item.id)}
            onPointerEnter={
              onPrefetch && !active ? () => onPrefetch(item.id) : undefined
            }
            onFocus={
              onPrefetch && !active ? () => onPrefetch(item.id) : undefined
            }
            {...item.buttonProps}
            className={cn(
              "relative flex items-center rounded-md outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              sizeTokens.button,
              // The open tab gives up width before the icons do; a label
              // still too long for a narrow panel truncates.
              active || item.id === folding ? "min-w-0" : "shrink-0",
              active
                ? "text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {/* A closed tab's name is folded to nothing rather than hidden,
                so it still names the tab; a switch animates both parts. */}
            <span
              data-tab-icon
              aria-hidden
              className={cn(
                "flex shrink-0 items-center overflow-hidden",
                active && "w-0 opacity-0",
              )}
            >
              <Icon className={cn(sizeTokens.icon, "shrink-0")} />
            </span>
            <span
              data-tab-label
              className={cn(
                "flex min-w-0 items-center overflow-hidden",
                !active && "w-0 opacity-0",
              )}
            >
              <span className="truncate px-0.5">{item.label}</span>
              {item.labelSuffix}
            </span>
            {item.trailing}
          </button>
        );
        // Every tab keeps the same element as it opens and closes, so arrow
        // keys keep focus on it; only the icons' tooltips are enabled.
        return (
          <Tooltip key={item.id} disabled={active}>
            <TooltipTrigger render={button} />
            <TooltipContent side="bottom">
              {item.tooltip ?? item.label}
            </TooltipContent>
          </Tooltip>
        );
      })}
    </div>
  );
}

const EASE = { ease: UI_EASE_OUT } as const;

/**
 * Animates a switch between folding tabs: the highlight slides to the new tab
 * while its name unfolds and the old tab's folds back into its icon.
 *
 * Everything is measured once, before the first frame paints: where each part
 * is now and where the switch leaves it, header space the switch frees or
 * takes included. Every part then eases there on the same curve, the
 * highlight with them, from where it is to the new tab's final box.
 */
function useTabSwitchMotion<T extends string>(
  listRef: RefObject<HTMLDivElement | null>,
  ids: readonly T[],
  tab: T,
  enabled: boolean,
  seconds: number,
  setFolding: (tab: T | null) => void,
): { x: MotionValue<number>; width: MotionValue<number> } {
  const x = useMotionValue(0);
  const width = useMotionValue(0);
  const shown = useRef<T | null>(null);
  // The open tab's name as it last settled: where it folds from.
  const openLabelWidth = useRef(0);
  const running = useRef<AnimationPlaybackControls[]>([]);

  useLayoutEffect(() => {
    const list = listRef.current;
    if (!list) return;
    const button = (id: T) =>
      list.querySelector<HTMLElement>(`[data-folding-tab="${id}"]`);
    const part = (id: T, name: "icon" | "label") =>
      button(id)?.querySelector<HTMLElement>(`[data-tab-${name}]`) ?? null;

    if (!enabled) {
      // Motion turned off mid-switch: drop what the stopped animation left.
      shown.current = null;
      for (const el of list.querySelectorAll<HTMLElement>(
        "[data-tab-icon], [data-tab-label]",
      )) {
        el.style.width = "";
        el.style.opacity = "";
        el.querySelector<HTMLElement>(".truncate")?.style.removeProperty(
          "text-overflow",
        );
      }
      return;
    }

    const activeButton = button(tab);
    const activeLabel = part(tab, "label");
    if (!activeButton || !activeLabel) return;

    const buttons = ids
      .map(button)
      .filter((el): el is HTMLElement => el !== null);
    const parts = ids.flatMap((id) => {
      const iconEl = part(id, "icon");
      const labelEl = part(id, "label");
      return iconEl && labelEl ? [iconEl, labelEl] : [];
    });

    const box = (el: HTMLElement) => {
      const rect = el.getBoundingClientRect();
      return { x: rect.left - list.getBoundingClientRect().left, w: rect.width };
    };
    const settle = () => {
      for (const el of parts) {
        el.style.width = "";
        el.style.opacity = "";
        el.querySelector<HTMLElement>(".truncate")?.style.removeProperty(
          "text-overflow",
        );
      }
      const target = box(activeButton);
      x.set(target.x);
      width.set(target.w);
      openLabelWidth.current = activeLabel.getBoundingClientRect().width;
    };

    const from = shown.current;
    shown.current = tab;
    const fromButton = from !== null ? button(from) : null;

    let cancelled = false;
    if (from !== null && from !== tab && seconds > 0 && fromButton) {
      // Where every part is: mid-switch, its inline style; settled, what the
      // tab it belongs to showed before this switch.
      const start = parts.map((el) => {
        if (el.style.width) {
          return {
            w: parseFloat(el.style.width),
            o: parseFloat(el.style.opacity || "1"),
          };
        }
        const id = el.closest<HTMLElement>("[data-folding-tab]")!.dataset
          .foldingTab as T;
        if (el.hasAttribute("data-tab-label")) {
          return id === from
            ? { w: openLabelWidth.current, o: 1 }
            : { w: 0, o: 0 };
        }
        return id === from
          ? { w: 0, o: 0 }
          : {
              w: el.firstElementChild!.getBoundingClientRect().width,
              o: 1,
            };
      });
      const highlightFrom = { x: x.get(), w: width.get() };

      // Where the switch leaves them, the old tab already holding its place
      // as it will once folded.
      for (const el of parts) {
        el.style.width = "";
        el.style.opacity = "";
      }
      fromButton.style.flexShrink = "0";
      const end = parts.map((el) => ({
        w: el.getBoundingClientRect().width,
        o: el.classList.contains("opacity-0") ? 0 : 1,
      }));
      const toEnd = box(activeButton);
      fromButton.style.flexShrink = "";

      parts.forEach((el, i) => {
        el.style.width = `${start[i]!.w}px`;
        el.style.opacity = String(start[i]!.o);
        el.querySelector<HTMLElement>(".truncate")?.style.setProperty(
          "text-overflow",
          "clip",
        );
      });

      const transition = { duration: seconds, ...EASE };
      running.current = [
        ...parts.map((el, i) =>
          animate(
            el,
            {
              width: [`${start[i]!.w}px`, `${end[i]!.w}px`],
              opacity: [start[i]!.o, end[i]!.o],
            },
            transition,
          ),
        ),
        // Straight to where the new tab ends up, on the parts' curve. Tracking
        // the tabs as they move would bulge past the end when the new tab
        // starts far from where it settles.
        animate(x, [highlightFrom.x, toEnd.x], transition),
        animate(width, [highlightFrom.w, toEnd.w], transition),
      ];
      setFolding(from);
      void Promise.all(running.current).then(() => {
        if (cancelled) return;
        running.current = [];
        setFolding(null);
        settle();
      });
    } else {
      setFolding(null);
      settle();
    }

    // A count arriving, the panel resizing or showing from hidden moves the
    // tabs without a switch.
    const observer = new ResizeObserver(() => {
      if (running.current.length === 0) settle();
    });
    buttons.forEach((btn) => observer.observe(btn));
    parts.forEach((el) => observer.observe(el));
    return () => {
      cancelled = true;
      observer.disconnect();
      // Stopped where they are: a switch mid-way starts from these inline styles.
      for (const controls of running.current) controls.stop();
      running.current = [];
    };
  }, [listRef, ids, tab, enabled, seconds, setFolding, x, width]);

  return { x, width };
}
