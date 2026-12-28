"use client";

import { useMemo } from "react";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { contextWindowForProvider } from "@multica/core/chat";
import { useT } from "../../i18n";

const RING_SIZE = 16;
const RING_STROKE = 2;
const RING_RADIUS = (RING_SIZE - RING_STROKE) / 2;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;

// Occupancy tiers tint the ring: routine usage stays muted, the approaching
// compaction/limit band turns warning, and near-full turns destructive so the
// user notices before the agent starts truncating.
const TIER_SAFE = "text-muted-foreground";
const TIER_WARNING = "text-warning";
const TIER_CRITICAL = "text-destructive";
const WARNING_AT = 0.7;
const CRITICAL_AT = 0.9;

function tierClass(fraction: number): string {
  if (fraction >= CRITICAL_AT) return TIER_CRITICAL;
  if (fraction >= WARNING_AT) return TIER_WARNING;
  return TIER_SAFE;
}

/**
 * The composer's context-usage ring (bottom-right, next to the mic). Shows the
 * session's latest reported context footprint — the server derives it from
 * task usage (largest per-request input side), so it updates as the agent
 * reports usage, not live per token.
 *
 * Only renders when a reading exists: runtimes that never report usage stay
 * clean. The window denominator comes from the runtime provider's known
 * context window; the tooltip states it, since it is a per-provider
 * approximation rather than a per-model figure.
 */
export function ChatContextIndicator({
  contextTokens,
  provider,
}: {
  contextTokens: number | null | undefined;
  /** The runtime provider decides the tooltip's window denominator. */
  provider?: string | null;
}) {
  const { t } = useT("chat");

  const window = contextWindowForProvider(provider);
  const fraction = useMemo(() => {
    if (!contextTokens || contextTokens <= 0) return 0;
    return Math.min(contextTokens / window, 1);
  }, [contextTokens, window]);

  if (!contextTokens || contextTokens <= 0) return null;

  const percent = Math.round(fraction * 100);
  const tier = tierClass(fraction);

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            data-mc="chat-context-indicator"
            className={tier}
            aria-label={t(($) => $.context.aria, { percent })}
          >
            <svg
              width={RING_SIZE}
              height={RING_SIZE}
              viewBox={`0 0 ${RING_SIZE} ${RING_SIZE}`}
              className="-rotate-90"
              aria-hidden="true"
            >
              <circle
                cx={RING_SIZE / 2}
                cy={RING_SIZE / 2}
                r={RING_RADIUS}
                fill="none"
                strokeWidth={RING_STROKE}
                className="stroke-current opacity-25"
              />
              <circle
                cx={RING_SIZE / 2}
                cy={RING_SIZE / 2}
                r={RING_RADIUS}
                fill="none"
                strokeWidth={RING_STROKE}
                strokeLinecap="round"
                strokeDasharray={`${fraction * RING_CIRCUMFERENCE} ${RING_CIRCUMFERENCE}`}
                className="stroke-current"
              />
            </svg>
          </span>
        }
      />
      <TooltipContent side="top" className="max-w-72">
        <span className="flex flex-col gap-0.5">
          <span className="font-medium">{t(($) => $.context.title, { percent })}</span>
          <span className="text-micro opacity-80">
            {t(($) => $.context.used, { tokens: contextTokens.toLocaleString() })}
          </span>
          <span className="text-micro opacity-80">
            {t(($) => $.context.window, { window: window.toLocaleString() })}
          </span>
        </span>
      </TooltipContent>
    </Tooltip>
  );
}
