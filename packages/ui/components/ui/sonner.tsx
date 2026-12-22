"use client";

import {
  isValidElement,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import {
  toast,
  useSonner,
  type Action,
  type ToasterProps as SonnerToasterProps,
  type ToastT,
} from "sonner";
import { X } from "@multica/ui/icons";
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion";
import { cn } from "@multica/ui/lib/utils";

type ToastType = "default" | "success" | "error" | "warning" | "info" | "loading";
type ToastPosition =
  | "top-left"
  | "top-center"
  | "top-right"
  | "bottom-left"
  | "bottom-center"
  | "bottom-right";

export type ToasterProps = SonnerToasterProps & {
  /** Subtle 1.5px bottom countdown bar on auto-dismissing toasts. Defaults to true. */
  hairline?: boolean;
};

interface ManagedToast {
  key: string;
  data: ToastT;
  type: ToastType;
  version: number;
  removing: boolean;
}

interface ToastLayout {
  y: number;
  scale: number;
  height: number;
  z: number;
  behind: boolean;
  hidden: boolean;
}

const POSITIONS: readonly ToastPosition[] = [
  "top-left",
  "top-center",
  "top-right",
  "bottom-left",
  "bottom-center",
  "bottom-right",
];
const DEFAULT_DURATION_MS = 4000;
const EXIT_MS = 160;
const PEEK_PX = 10;
const SHRINK_STEP = 0.05;
const HIDDEN_LAYOUT: ToastLayout = {
  y: 0,
  scale: 1,
  height: 0,
  z: 0,
  behind: false,
  hidden: true,
};

function keyOf(id: string | number): string {
  return String(id);
}

function normalizeType(raw?: ToastT["type"]): ToastType {
  switch (raw) {
    case "success":
    case "error":
    case "warning":
    case "info":
    case "loading":
      return raw;
    default:
      return "default";
  }
}

function resolveNode(value: ToastT["title"] | ToastT["description"]): ReactNode {
  return typeof value === "function" ? value() : value;
}

function hasContent(node: ReactNode): boolean {
  return node != null && node !== "" && node !== false;
}

function isActionObject(value: ToastT["action"] | ToastT["cancel"]): value is Action {
  return (
    typeof value === "object" &&
    value !== null &&
    !isValidElement(value) &&
    "label" in value &&
    "onClick" in value
  );
}

function validDuration(value?: number): number | undefined {
  return typeof value === "number" &&
    (value === Number.POSITIVE_INFINITY || (Number.isFinite(value) && value >= 0))
    ? value
    : undefined;
}

function toastChanged(prev: ToastT, next: ToastT): boolean {
  return (
    prev.type !== next.type ||
    prev.title !== next.title ||
    prev.description !== next.description ||
    prev.action !== next.action ||
    prev.cancel !== next.cancel ||
    prev.icon !== next.icon ||
    prev.jsx !== next.jsx ||
    prev.duration !== next.duration
  );
}

/**
 * Single SVG status glyph that seamlessly morphs from a spinning loading arc
 * into a closed ring with a drawn check, cross, warning, or info mark.
 */
function ToastStatusIcon({
  type,
  version,
  reducedMotion,
}: {
  type: ToastType;
  version: number;
  reducedMotion: boolean;
}) {
  const isSettledState =
    type === "success" || type === "error" || type === "warning";
  const animateDraw = !reducedMotion;

  return (
    <svg
      viewBox="0 0 24 24"
      className={cn(
        "mc-toast-svg",
        isSettledState && animateDraw && "mc-toast-status-pop",
      )}
      key={`${type}-${version > 0 ? "morph" : "init"}`}
      aria-hidden="true"
    >
      <g
        className={cn(
          type === "loading" && !reducedMotion && "mc-toast-spin",
        )}
      >
        <circle
          className="mc-toast-ring"
          cx="12"
          cy="12"
          r="9.25"
          pathLength={1}
        />
      </g>
      <path
        className={cn(
          "mc-toast-mark",
          type === "success" && (animateDraw ? "mc-toast-mark-draw" : "opacity-100 [stroke-dashoffset:0]"),
        )}
        d="M8.3 12.4l2.5 2.5 4.9-5.3"
        pathLength={1}
      />
      <path
        className={cn(
          "mc-toast-mark",
          type === "error" && (animateDraw ? "mc-toast-mark-draw" : "opacity-100 [stroke-dashoffset:0]"),
        )}
        d="M9.5 9.5l5 5"
        pathLength={1}
      />
      <path
        className={cn(
          "mc-toast-mark",
          type === "error" &&
            (animateDraw
              ? "mc-toast-mark-draw mc-toast-mark-delay"
              : "opacity-100 [stroke-dashoffset:0]"),
        )}
        d="M14.5 9.5l-5 5"
        pathLength={1}
      />
      <path
        className={cn(
          "mc-toast-mark",
          type === "warning" && (animateDraw ? "mc-toast-mark-draw" : "opacity-100 [stroke-dashoffset:0]"),
        )}
        d="M12 8.2v4.5"
        pathLength={1}
      />
      <path
        className={cn(
          "mc-toast-mark",
          type === "warning" &&
            (animateDraw
              ? "mc-toast-mark-draw mc-toast-mark-delay"
              : "opacity-100 [stroke-dashoffset:0]"),
        )}
        d="M12 15.8h.01"
        pathLength={1}
      />
      <path className="mc-toast-info-glyph" d="M12 11.2v4.6M12 8.2h.01" />
    </svg>
  );
}

function ToastItem({
  item,
  layout,
  edge,
  paused,
  defaultDuration,
  hairline,
  closeButton,
  closeButtonAriaLabel,
  reducedMotion,
  onHeight,
  onDismiss,
}: {
  item: ManagedToast;
  layout: ToastLayout;
  /** 1 when anchored at bottom (down = dismiss), -1 at top. */
  edge: 1 | -1;
  paused: boolean;
  defaultDuration: number;
  hairline: boolean;
  closeButton: boolean;
  closeButtonAriaLabel: string;
  reducedMotion: boolean;
  onHeight: (key: string, height: number) => void;
  onDismiss: (item: ManagedToast, reason: "dismiss" | "auto") => void;
}) {
  const { data: t, type, version, removing } = item;
  const dismissible = t.dismissible !== false;
  const showClose = closeButton && dismissible && t.closeButton !== false;

  const titleNode = resolveNode(t.title);
  const descNode = resolveNode(t.description);

  const [mounted, setMounted] = useState(reducedMotion);
  const [swiping, setSwiping] = useState(false);
  const [ghost, setGhost] = useState<{
    title: ReactNode;
    description: ReactNode;
    version: number;
  } | null>(null);

  const contentRef = useRef<HTMLDivElement>(null);
  const swipeRef = useRef<HTMLDivElement>(null);
  const prevCopyRef = useRef({ title: titleNode, description: descNode, version });
  const ghostTimerRef = useRef<number | null>(null);
  const timerStateRef = useRef({ version: -1, remaining: 0 });
  const dragRef = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    axis: "x" | "y" | null;
    samples: { value: number; at: number }[];
  } | null>(null);
  const draggedRef = useRef(false);

  // Paint one frame off-edge, then glide in (instant under reduced motion).
  useEffect(() => {
    if (reducedMotion) {
      setMounted(true);
      return;
    }
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => setMounted(true));
    });
    return () => {
      cancelAnimationFrame(raf1);
      if (raf2) cancelAnimationFrame(raf2);
    };
  }, [reducedMotion]);

  // Measure content height so collapsed and fanned-out stacks glide smoothly.
  useLayoutEffect(() => {
    const el = contentRef.current;
    if (!el) return;
    const report = () => onHeight(item.key, el.offsetHeight);
    report();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(report);
    ro.observe(el);
    return () => ro.disconnect();
  }, [item.key, onHeight]);

  // Crossfade text on in-place updates (e.g., promise loading -> success/error).
  useLayoutEffect(() => {
    const prev = prevCopyRef.current;
    if (prev.version === version) return;
    prevCopyRef.current = { title: titleNode, description: descNode, version };
    if (reducedMotion || (prev.title === titleNode && prev.description === descNode)) {
      return;
    }
    setGhost(prev);
    if (ghostTimerRef.current !== null) window.clearTimeout(ghostTimerRef.current);
    ghostTimerRef.current = window.setTimeout(() => {
      ghostTimerRef.current = null;
      setGhost(null);
    }, 220);
  }, [version, titleNode, descNode, reducedMotion]);

  useEffect(() => {
    return () => {
      if (ghostTimerRef.current !== null) window.clearTimeout(ghostTimerRef.current);
    };
  }, []);

  // Auto-dismiss timer: restarts on in-place update, pauses while hovered/focused/hidden.
  const duration =
    validDuration(t.duration) ?? validDuration(defaultDuration) ?? DEFAULT_DURATION_MS;
  const timed = type !== "loading" && Number.isFinite(duration);
  const running = timed && !paused && !swiping && !removing;

  useEffect(() => {
    if (timerStateRef.current.version !== version) {
      timerStateRef.current = { version, remaining: duration };
    }
    if (!running) return;
    const currentVersion = version;
    const startedAt = Date.now();
    const timeoutId = window.setTimeout(() => {
      onDismiss(item, "auto");
    }, Math.max(0, timerStateRef.current.remaining));

    return () => {
      window.clearTimeout(timeoutId);
      if (timerStateRef.current.version === currentVersion) {
        timerStateRef.current.remaining = Math.max(
          0,
          timerStateRef.current.remaining - (Date.now() - startedAt),
        );
      }
    };
  }, [running, version, duration, item, onDismiss]);

  // Swipe-to-dismiss: sideways or outward over the near edge; inward pulls rubber-band back.
  const handlePointerDown = (e: ReactPointerEvent<HTMLLIElement>) => {
    if (!dismissible || e.button !== 0 || removing) return;
    if ((e.target as HTMLElement).closest("button, a, input, textarea, select")) return;
    dragRef.current = {
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      axis: null,
      samples: [],
    };
    draggedRef.current = false;
  };

  const handlePointerMove = (e: ReactPointerEvent<HTMLLIElement>) => {
    const drag = dragRef.current;
    const swipeEl = swipeRef.current;
    if (!drag || drag.pointerId !== e.pointerId || !swipeEl) return;
    const dx = e.clientX - drag.startX;
    const dy = e.clientY - drag.startY;
    if (!drag.axis) {
      if (Math.hypot(dx, dy) < 6) return;
      drag.axis = Math.abs(dx) > Math.abs(dy) ? "x" : "y";
      try {
        e.currentTarget.setPointerCapture(e.pointerId);
      } catch {
        // Synthetic pointer events in jsdom may not support capture.
      }
      draggedRef.current = true;
      setSwiping(true);
      swipeEl.style.transition = "none";
    }
    let delta = drag.axis === "x" ? dx : dy;
    const outward = drag.axis === "x" || delta * edge > 0;
    if (!outward) {
      delta = Math.sign(delta) * Math.pow(Math.abs(delta), 0.7) * 0.6;
    }
    const span = drag.axis === "x" ? swipeEl.offsetWidth || 356 : (swipeEl.offsetHeight || 64) * 2;
    swipeEl.style.transform =
      drag.axis === "x" ? `translateX(${delta}px)` : `translateY(${delta}px)`;
    swipeEl.style.opacity = outward
      ? String(Math.max(0.25, 1 - Math.abs(delta) / (span * 1.1)))
      : "";
    drag.samples.push({ value: delta, at: e.timeStamp });
    if (drag.samples.length > 6) drag.samples.shift();
  };

  const handlePointerEnd = (e: ReactPointerEvent<HTMLLIElement>) => {
    const drag = dragRef.current;
    const swipeEl = swipeRef.current;
    if (!drag || drag.pointerId !== e.pointerId) return;
    dragRef.current = null;
    if (!drag.axis || !swipeEl) return;
    setSwiping(false);

    const last = drag.samples[drag.samples.length - 1] ?? { value: 0, at: 0 };
    const first = drag.samples[0] ?? last;
    const velocity = last.at > first.at ? (last.value - first.value) / (last.at - first.at) : 0;
    const outward = drag.axis === "x" || last.value * edge > 0;
    const fastFlick = Math.abs(velocity) > 0.45 && Math.sign(velocity) === Math.sign(last.value);

    if (e.type === "pointerup" && outward && (Math.abs(last.value) > 64 || fastFlick)) {
      const distance = (drag.axis === "x" ? swipeEl.offsetWidth : swipeEl.offsetHeight) + 48;
      swipeEl.style.transition = reducedMotion
        ? "none"
        : "transform var(--duration-ui-standard) var(--ease-ui-out), opacity var(--duration-ui-fast) ease";
      swipeEl.style.transform = `${drag.axis === "x" ? "translateX" : "translateY"}(${Math.sign(last.value || 1) * distance}px)`;
      swipeEl.style.opacity = "0";
      onDismiss(item, "dismiss");
    } else {
      swipeEl.style.transition = "";
      swipeEl.style.transform = "";
      swipeEl.style.opacity = "";
    }
  };

  const inward = -edge;
  let transform = `translateY(${inward * layout.y}px) scale(${layout.scale})`;
  if (!mounted) {
    transform = `translateY(${edge * 100}%) scale(${layout.scale})`;
  } else if (removing) {
    transform = `translateY(${inward * layout.y + edge * 10}px) scale(${layout.scale * 0.96})`;
  }

  const actionObj = isActionObject(t.action) ? t.action : null;
  const cancelObj = isActionObject(t.cancel) ? t.cancel : null;
  const hasDualActions = actionObj !== null && cancelObj !== null;
  const hasSingleRightAction = !hasDualActions && (actionObj !== null || cancelObj !== null);
  const customIcon = t.icon != null && type !== "loading" ? t.icon : null;
  const showStatusIcon = customIcon !== null || type !== "default";

  const handleActionClick = (action: Action) => (e: ReactMouseEvent<HTMLButtonElement>) => {
    action.onClick(e);
    if (!e.defaultPrevented) {
      onDismiss(item, "dismiss");
    }
  };

  return (
    <li
      className={cn("mc-toast-item", t.className)}
      data-sonner-toast=""
      data-toast-id={item.key}
      data-type={type}
      data-behind={layout.behind ? "true" : undefined}
      data-removing={removing ? "true" : undefined}
      data-swiping={swiping ? "true" : undefined}
      data-dismissible={dismissible ? "true" : "false"}
      data-testid={t.testId}
      tabIndex={0}
      inert={layout.hidden || removing ? true : undefined}
      style={{
        transform,
        opacity: !mounted || removing || layout.hidden ? 0 : 1,
        height: layout.height ? `${layout.height}px` : undefined,
        zIndex: layout.z,
        transition: reducedMotion ? "none" : undefined,
        ...t.style,
      }}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={handlePointerEnd}
      onPointerCancel={handlePointerEnd}
      onClickCapture={(e) => {
        if (!draggedRef.current) return;
        draggedRef.current = false;
        e.stopPropagation();
        e.preventDefault();
      }}
    >
      <div
        ref={swipeRef}
        className="mc-toast-swipe"
        style={reducedMotion ? { transition: "none" } : undefined}
      >
        {t.jsx ? (
          <div ref={contentRef}>{t.jsx}</div>
        ) : (
          <div className="mc-toast-card">
            <div
              ref={contentRef}
              className="mc-toast-content"
              data-has-action={hasSingleRightAction ? "true" : undefined}
            >
              {showStatusIcon && (
                <span
                  className="mc-toast-icon"
                  data-icon=""
                  data-type={customIcon ? "custom" : type}
                >
                  {customIcon ?? (
                    <ToastStatusIcon
                      type={type}
                      version={version}
                      reducedMotion={reducedMotion}
                    />
                  )}
                </span>
              )}

              <div className="relative min-w-0 flex-1">
                <div
                  key={version}
                  data-toast-copy=""
                  className={cn(version > 0 && !reducedMotion && "mc-toast-copy-in")}
                >
                  {hasContent(titleNode) && (
                    <div
                      data-title=""
                      dir="auto"
                      className="text-label font-medium leading-5 text-foreground [overflow-wrap:anywhere]"
                    >
                      {titleNode}
                    </div>
                  )}
                  {hasContent(descNode) && (
                    <div
                      data-description=""
                      dir="auto"
                      className={cn(
                        "mt-0.5 text-label leading-[19px] text-muted-foreground [overflow-wrap:anywhere]",
                        t.descriptionClassName,
                      )}
                    >
                      {descNode}
                    </div>
                  )}
                </div>

                {ghost && (
                  <div
                    key={`ghost-${ghost.version}`}
                    className="mc-toast-copy-out"
                    aria-hidden="true"
                  >
                    {hasContent(ghost.title) && (
                      <div className="text-label font-medium leading-5 text-foreground [overflow-wrap:anywhere]">
                        {ghost.title}
                      </div>
                    )}
                    {hasContent(ghost.description) && (
                      <div className="mt-0.5 text-label leading-[19px] text-muted-foreground [overflow-wrap:anywhere]">
                        {ghost.description}
                      </div>
                    )}
                  </div>
                )}

                {hasDualActions && (
                  <div className="mt-2.5 flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      data-button=""
                      className="mc-toast-btn-primary"
                      style={actionObj.actionButtonStyle}
                      onClick={handleActionClick(actionObj)}
                    >
                      {actionObj.label}
                    </button>
                    <button
                      type="button"
                      data-cancel=""
                      className="mc-toast-btn text-caption"
                      style={cancelObj.actionButtonStyle}
                      onClick={handleActionClick(cancelObj)}
                    >
                      {cancelObj.label}
                    </button>
                  </div>
                )}

                {!actionObj && isValidElement(t.action) && (
                  <div className="mt-2">{t.action}</div>
                )}
                {!cancelObj && isValidElement(t.cancel) && (
                  <div className="mt-2">{t.cancel}</div>
                )}
              </div>

              {hasSingleRightAction && (actionObj ?? cancelObj) && (
                <button
                  type="button"
                  data-button=""
                  className="mc-toast-btn -my-1 max-w-[48%] shrink-0 self-center"
                  style={(actionObj ?? cancelObj)!.actionButtonStyle}
                  onClick={handleActionClick((actionObj ?? cancelObj)!)}
                >
                  <span className="block truncate" dir="auto">
                    {(actionObj ?? cancelObj)!.label}
                  </span>
                </button>
              )}
            </div>

            {hairline && timed && !reducedMotion && (
              <span className="mc-toast-timer" aria-hidden="true">
                <span
                  key={version}
                  className="mc-toast-timer-bar"
                  style={{
                    animationDuration: `${duration}ms`,
                    animationPlayState: running ? "running" : "paused",
                  }}
                />
              </span>
            )}
          </div>
        )}

        {showClose && (
          <button
            type="button"
            data-close-button=""
            className="mc-toast-close"
            aria-label={closeButtonAriaLabel}
            onClick={(e) => {
              e.stopPropagation();
              onDismiss(item, "dismiss");
            }}
          >
            <X className="size-2.5" strokeWidth={2.2} />
          </button>
        )}
      </div>
    </li>
  );
}

const Toaster = ({
  id,
  position = "bottom-right",
  duration = DEFAULT_DURATION_MS,
  visibleToasts = 3,
  expand = false,
  gap = 10,
  hairline = true,
  closeButton = true,
  containerAriaLabel = "Notifications",
  toastOptions,
  className,
  style,
}: ToasterProps) => {
  const reducedMotion = useUIReducedMotion();
  const { toasts: liveFromStore } = useSonner();

  const [records, setRecords] = useState<ManagedToast[]>([]);

  const [heights, setHeights] = useState<Record<string, number>>({});
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [touched, setTouched] = useState(false);
  const [tabHidden, setTabHidden] = useState(false);
  const [politeAnnouncement, setPoliteAnnouncement] = useState("");
  const [assertiveAnnouncement, setAssertiveAnnouncement] = useState("");

  const sectionRef = useRef<HTMLElement>(null);
  const frozenLayoutsRef = useRef(new Map<string, ToastLayout>());
  const lastFrontHeightRef = useRef(0);
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const pointerTypeRef = useRef("mouse");
  const announcedRef = useRef(new Map<string, number>());
  const settledKeysRef = useRef(new Set<string>());
  const exitTimersRef = useRef(new Map<string, number>());

  const scheduleDrop = useCallback(
    (key: string) => {
      const existingTimer = exitTimersRef.current.get(key);
      if (existingTimer !== undefined) window.clearTimeout(existingTimer);
      const delay = reducedMotion ? 0 : EXIT_MS;
      const tid = window.setTimeout(() => {
        exitTimersRef.current.delete(key);
        setRecords((prev) => prev.filter((r) => !(r.key === key && r.removing)));
      }, delay);
      exitTimersRef.current.set(key, tid);
    },
    [reducedMotion],
  );

  useEffect(() => {
    const timers = exitTimersRef.current;
    return () => {
      timers.forEach((tid) => window.clearTimeout(tid));
      timers.clear();
    };
  }, []);

  // Reconcile incoming Sonner store snapshots with local animated exit records.
  useEffect(() => {
    const incoming = liveFromStore.filter((t) => (t.toasterId ?? null) === (id ?? null));
    const incomingByKey = new Map(incoming.map((t) => [keyOf(t.id), t]));
    const externallyDismissed: ManagedToast[] = [];

    setRecords((prev) => {
      const prevByKey = new Map(prev.map((r) => [r.key, r]));
      const next: ManagedToast[] = [];

      // Keep newest-first ordering from Sonner store for all active toasts.
      for (const t of incoming) {
        const key = keyOf(t.id);
        settledKeysRef.current.delete(key);
        const existingTimer = exitTimersRef.current.get(key);
        if (existingTimer !== undefined) {
          window.clearTimeout(existingTimer);
          exitTimersRef.current.delete(key);
        }
        const existing = prevByKey.get(key);
        const nextType = normalizeType(t.type);
        if (existing && !existing.removing) {
          const changed = toastChanged(existing.data, t);
          next.push(
            changed
              ? { ...existing, data: t, type: nextType, version: existing.version + 1 }
              : existing,
          );
        } else {
          next.push({
            key,
            data: t,
            type: nextType,
            version: 0,
            removing: false,
          });
        }
      }

      // Preserve removing toasts briefly for exit animation.
      for (const existing of prev) {
        if (incomingByKey.has(existing.key)) continue;
        if (existing.removing) {
          next.push(existing);
        } else {
          externallyDismissed.push(existing);
          next.push({ ...existing, removing: true });
        }
      }

      return next;
    });

    for (const removed of externallyDismissed) {
      if (!settledKeysRef.current.has(removed.key)) {
        settledKeysRef.current.add(removed.key);
        removed.data.onDismiss?.(removed.data);
      }
      scheduleDrop(removed.key);
    }
  }, [liveFromStore, id, scheduleDrop]);

  const dismissItem = useCallback(
    (item: ManagedToast, reason: "dismiss" | "auto") => {
      if (settledKeysRef.current.has(item.key)) return;
      settledKeysRef.current.add(item.key);

      setRecords((prev) =>
        prev.map((r) => (r.key === item.key ? { ...r, removing: true } : r)),
      );

      if (reason === "auto") {
        item.data.onAutoClose?.(item.data);
      } else {
        item.data.onDismiss?.(item.data);
      }

      toast.dismiss(item.data.id);
      scheduleDrop(item.key);
    },
    [scheduleDrop],
  );

  const where: ToastPosition = POSITIONS.includes(position as ToastPosition)
    ? (position as ToastPosition)
    : "bottom-right";
  const [yEdge, xEdge] = where.split("-") as ["top" | "bottom", "left" | "center" | "right"];
  const edge: 1 | -1 = yEdge === "bottom" ? 1 : -1;

  const live = useMemo(() => records.filter((r) => !r.removing), [records]);
  const expanded = expand || hovered || focused || touched;
  const paused = hovered || focused || touched || tabHidden;
  const limit = Number.isFinite(visibleToasts) ? Math.max(1, Math.floor(visibleToasts)) : 3;
  const gapPx = Number.isFinite(gap) ? gap : 10;

  const handleHeight = useCallback((key: string, height: number) => {
    setHeights((map) => (map[key] === height ? map : { ...map, [key]: height }));
  }, []);

  // Compute collapsed / expanded vertical positions using measured heights.
  const frontHeight = (live[0] && heights[live[0].key]) || lastFrontHeightRef.current;
  if (frontHeight) lastFrontHeightRef.current = frontHeight;

  const layouts = new Map<string, ToastLayout>();
  let stackedY = 0;
  live.forEach((item, index) => {
    const ownHeight = heights[item.key] ?? 0;
    const depth = Math.min(index, limit - 1);
    const layout: ToastLayout = expanded
      ? {
          y: stackedY,
          scale: 1,
          height: ownHeight,
          z: live.length - index,
          behind: false,
          hidden: index >= limit,
        }
      : {
          y: depth * PEEK_PX,
          scale: 1 - depth * SHRINK_STEP,
          height: index === 0 ? ownHeight : frontHeight,
          z: live.length - index,
          behind: index > 0,
          hidden: index >= limit,
        };
    if (index < limit) stackedY += ownHeight + gapPx;
    layouts.set(item.key, layout);
    frozenLayoutsRef.current.set(item.key, layout);
  });

  const shownCount = Math.min(live.length, limit);
  const stackHeight = !live.length
    ? 0
    : expanded
      ? Math.max(0, stackedY - gapPx)
      : frontHeight + PEEK_PX * (shownCount - 1);

  // Clean up height cache for removed toasts.
  useEffect(() => {
    const activeKeys = new Set(records.map((r) => r.key));
    setHeights((map) => {
      const stale = Object.keys(map).filter((k) => !activeKeys.has(k));
      if (!stale.length) return map;
      const next = { ...map };
      stale.forEach((k) => delete next[k]);
      return next;
    });
    frozenLayoutsRef.current.forEach((_, k) => {
      if (!activeKeys.has(k)) frozenLayoutsRef.current.delete(k);
    });
    if (!live.length) setTouched(false);
  }, [records, live.length]);

  // Announce new and updated toasts to assistive technology.
  useEffect(() => {
    const section = sectionRef.current;
    if (!section) return;
    live.forEach((item) => {
      if (announcedRef.current.get(item.key) === item.version) return;
      announcedRef.current.set(item.key, item.version);
      const node = Array.from(section.querySelectorAll<HTMLElement>("[data-toast-id]")).find(
        (el) => el.dataset.toastId === item.key,
      );
      const text = node?.querySelector("[data-toast-copy]")?.textContent?.trim();
      if (!text) return;
      const setRegion = item.type === "error" ? setAssertiveAnnouncement : setPoliteAnnouncement;
      setRegion((old) => (old === text ? `${text}\u00A0` : text));
    });
    announcedRef.current.forEach((_, k) => {
      if (!records.some((r) => r.key === k)) announcedRef.current.delete(k);
    });
  }, [records, live]);

  // Pause timers while the tab/window is hidden.
  useEffect(() => {
    const syncVisibility = () => setTabHidden(document.visibilityState === "hidden");
    syncVisibility();
    document.addEventListener("visibilitychange", syncVisibility);
    return () => document.removeEventListener("visibilitychange", syncVisibility);
  }, []);

  // Touch devices: tapping outside folds an expanded stack.
  useEffect(() => {
    if (!touched) return;
    const onPointerDown = (e: PointerEvent) => {
      if (!sectionRef.current?.contains(e.target as Node)) setTouched(false);
    };
    document.addEventListener("pointerdown", onPointerDown);
    return () => document.removeEventListener("pointerdown", onPointerDown);
  }, [touched]);

  const toastNodes = () =>
    Array.from(
      sectionRef.current?.querySelectorAll<HTMLElement>(
        "[data-toast-id]:not([data-removing='true'])",
      ) ?? [],
    );

  // F8 moves keyboard focus to the newest toast and fans the stack out.
  useEffect(() => {
    const onWindowKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "F8" && e.code !== "F8") return;
      const first = toastNodes().find((el) => !el.inert);
      if (!first) return;
      e.preventDefault();
      if (!sectionRef.current?.contains(document.activeElement)) {
        returnFocusRef.current = document.activeElement as HTMLElement | null;
      }
      first.focus();
    };
    window.addEventListener("keydown", onWindowKeyDown);
    return () => window.removeEventListener("keydown", onWindowKeyDown);
  }, []);

  const handleKeyDown = (e: ReactKeyboardEvent<HTMLElement>) => {
    if (e.key !== "Escape" || !live.length) return;
    e.preventDefault();
    e.stopPropagation();
    const host = (e.target as HTMLElement).closest<HTMLElement>("[data-toast-id]");
    const target = live.find((item) => item.key === host?.dataset.toastId) ?? live[0];
    if (!target) return;
    const idx = live.indexOf(target);
    dismissItem(target, "dismiss");
    const remaining = live.filter((item) => item.key !== target.key);
    const next = remaining[Math.min(idx, remaining.length - 1)];
    const nextNode = next && toastNodes().find((el) => el.dataset.toastId === next.key);
    if (nextNode) nextNode.focus();
    else if (returnFocusRef.current?.isConnected) returnFocusRef.current.focus();
    else (document.activeElement as HTMLElement | null)?.blur();
  };

  const handleFocus = (e: ReactFocusEvent<HTMLElement>) => {
    if ((e.target as HTMLElement).matches?.(":focus-visible")) setFocused(true);
  };

  const handleBlur = (e: ReactFocusEvent<HTMLElement>) => {
    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setFocused(false);
  };

  const closeAriaLabel = toastOptions?.closeButtonAriaLabel ?? "Dismiss notification";

  return (
    <section
      ref={sectionRef}
      data-mc="toaster"
      data-y={yEdge}
      data-x={xEdge}
      data-expanded={expanded ? "true" : undefined}
      data-empty={!live.length ? "true" : undefined}
      aria-label={`${containerAriaLabel} (F8)`}
      tabIndex={-1}
      className={cn("mc-toaster", className)}
      style={
        reducedMotion
          ? ({ transition: "none", ...style } as CSSProperties)
          : style
      }
      onKeyDown={handleKeyDown}
      onFocus={handleFocus}
      onBlur={handleBlur}
      onPointerDownCapture={(e) => {
        pointerTypeRef.current = e.pointerType;
      }}
      onPointerEnter={(e) => {
        if (e.pointerType === "mouse") setHovered(true);
      }}
      onPointerLeave={(e) => {
        if (e.pointerType === "mouse") setHovered(false);
      }}
      onClick={() => {
        if (pointerTypeRef.current !== "mouse" && live.length > 1) setTouched(true);
      }}
    >
      <ol className="mc-toaster-list" style={{ height: `${stackHeight}px` }}>
        {records.map((item) => {
          const layout =
            layouts.get(item.key) ?? frozenLayoutsRef.current.get(item.key) ?? HIDDEN_LAYOUT;
          return (
            <ToastItem
              key={item.key}
              item={item}
              layout={layout}
              edge={edge}
              paused={paused || layout.hidden}
              defaultDuration={toastOptions?.duration ?? duration}
              hairline={hairline}
              closeButton={toastOptions?.closeButton ?? closeButton}
              closeButtonAriaLabel={closeAriaLabel}
              reducedMotion={reducedMotion}
              onHeight={handleHeight}
              onDismiss={dismissItem}
            />
          );
        })}
      </ol>

      <div className="sr-only" role="status" aria-live="polite">
        {politeAnnouncement}
      </div>
      <div className="sr-only" role="alert">
        {assertiveAnnouncement}
      </div>
    </section>
  );
};

export { Toaster };
