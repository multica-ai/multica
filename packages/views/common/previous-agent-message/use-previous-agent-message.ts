import { useCallback, useEffect, useRef, useState } from "react";
import { useReducedMotion } from "@multica/core/appearance";
import { onReaderTakeover } from "./reader-takeover";

/** Marks the button, so pressing it again does not count as the reader taking over. */
export const PREVIOUS_AGENT_MESSAGE_ATTR = "data-previous-agent-message";

/** Slack for sub-pixel layout, so the message just landed on is not "above". */
const ABOVE_EPSILON_PX = 4;
const GLIDE_TIME_CONSTANT_MS = 80;
const GLIDE_MAX_MS = 2500;
/** Frames to wait for a virtual list to render the row it was sent to. */
const MOUNT_MAX_FRAMES = 60;
const SETTLED_FRAMES = 3;

export interface AgentMessageAnchor {
  key: string;
  element: HTMLElement;
}

/** How a virtualized list exposes its agent messages. Memoize it. */
export interface AgentMessageSource {
  /** Rendered agent messages, in page order. */
  mounted(): AgentMessageAnchor[];
  find(key: string): HTMLElement | null;
  /** The nearest row above the rendered ones that holds agent messages, listed in page order. */
  earlier(): { keys: readonly string[]; reveal(): void } | null;
  /** Where a landed message's top sits below the top of the viewport, in px. */
  topOffset(element: HTMLElement): number;
}

function distanceToLanding(scroller: HTMLElement, element: HTMLElement, source: AgentMessageSource) {
  return element.getBoundingClientRect().top - scroller.getBoundingClientRect().top - source.topOffset(element);
}

type Target = { keys: readonly string[]; reveal?: () => void };

function previousTarget(
  scroller: HTMLElement,
  source: AgentMessageSource,
  fromKey: string | null,
): Target | null {
  const mounted = source.mounted();
  const from = fromKey === null ? -1 : mounted.findIndex(({ key }) => key === fromKey);
  const above = from >= 0
    ? mounted[from - 1]
    : mounted.findLast(({ element }) => distanceToLanding(scroller, element, source) < -ABOVE_EPSILON_PX);
  return above ? { keys: [above.key] } : source.earlier();
}

/**
 * Steps the reader up through a conversation, one agent message at a time.
 *
 * The scroll re-measures its target every frame instead of animating to a
 * precomputed offset: rows above the viewport are only estimated until they
 * render, so any offset known at click time can be wrong by the time it is
 * reached. A press during a scroll continues from that scroll's target, so
 * quick presses never collapse into one step.
 */
export function usePreviousAgentMessage(
  scroller: HTMLElement | null,
  source: AgentMessageSource,
  { enabled = true, onStart }: { enabled?: boolean; onStart?: () => void } = {},
) {
  const reduceMotion = useReducedMotion();
  const [visible, setVisible] = useState(false);
  const sourceRef = useRef(source);
  sourceRef.current = source;
  const glideRef = useRef<{ key: string | null; stop: () => void } | null>(null);

  useEffect(() => {
    if (!enabled || !scroller) {
      setVisible(false);
      return;
    }
    let frame = 0;
    const measure = () => {
      frame = 0;
      setVisible(previousTarget(scroller, source, null) !== null);
    };
    const schedule = () => {
      if (frame === 0) frame = requestAnimationFrame(measure);
    };
    schedule();
    scroller.addEventListener("scroll", schedule, { passive: true });
    // Rows measure, stream and fold without a scroll event.
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    observer?.observe(scroller);
    for (const child of Array.from(scroller.children)) observer?.observe(child);
    return () => {
      scroller.removeEventListener("scroll", schedule);
      observer?.disconnect();
      cancelAnimationFrame(frame);
    };
  }, [enabled, scroller, source]);

  const cancel = useCallback(() => glideRef.current?.stop(), []);
  useEffect(() => cancel, [cancel, scroller]);

  const jump = useCallback(() => {
    if (!scroller) return;
    const running = glideRef.current;
    // Still waiting for the last target to render: there is nothing to step from yet.
    if (running && running.key === null) return;
    const target = previousTarget(scroller, sourceRef.current, running?.key ?? null);
    if (!target) return;
    running?.stop();
    onStart?.();

    let frame = 0;
    let waited = 0;
    let settled = 0;
    let previousTime = performance.now();
    const deadline = previousTime + GLIDE_MAX_MS;
    const glide = {
      key: target.reveal ? null : target.keys[0] ?? null,
      stop: () => {
        cancelAnimationFrame(frame);
        detach();
        if (glideRef.current === glide) glideRef.current = null;
      },
    };
    const detach = onReaderTakeover(scroller.ownerDocument, glide.stop, `[${PREVIOUS_AGENT_MESSAGE_ATTR}]`);
    glideRef.current = glide;

    const tick = () => {
      const now = performance.now();
      const elapsed = now - previousTime;
      previousTime = now;
      if (!scroller.isConnected || now >= deadline) return glide.stop();
      const current = sourceRef.current;
      // A revealed row can hold several messages, some of them folded away.
      glide.key ??= target.keys.findLast((key) => current.find(key)) ?? null;
      const element = glide.key === null ? null : current.find(glide.key);
      if (!element) {
        if (++waited >= MOUNT_MAX_FRAMES) return glide.stop();
      } else {
        const distance = distanceToLanding(scroller, element, current);
        if (Math.abs(distance) <= 1) {
          if (++settled >= SETTLED_FRAMES) return glide.stop();
        } else {
          settled = 0;
          const eased = Math.abs(distance) * (1 - Math.exp(-elapsed / GLIDE_TIME_CONSTANT_MS));
          const step = reduceMotion ? Math.abs(distance) : Math.min(Math.abs(distance), Math.max(1, eased));
          scroller.scrollTop += Math.sign(distance) * step;
        }
      }
      frame = requestAnimationFrame(tick);
    };
    target.reveal?.();
    frame = requestAnimationFrame(tick);
  }, [scroller, onStart, reduceMotion]);

  return { visible, jump, cancel };
}
