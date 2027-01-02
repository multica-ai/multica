"use client";

import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { RefreshCw, WifiOff } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { useOptionalWS, type WSStatus } from "@multica/core/realtime";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useT } from "../i18n";
import { RAIL_ICON_BUTTON_CLASS } from "./rail-styles";

/**
 * Delay before surfacing an initial `connecting` socket so normal startup
 * handshakes never flash a warning.
 */
export const REALTIME_CONNECTING_GRACE_MS = 4_000;

/**
 * Delay before surfacing a `reconnecting` socket so sub-second network or
 * proxy blips recover silently without visual churn.
 */
export const REALTIME_RECONNECTING_GRACE_MS = 1_500;

const RETRY_SPIN_MS = 600;

const subscribeNone = () => () => {};
const offlineStatus = (): WSStatus => "offline";

function RealtimeStatusPill({
  label,
  actionLabel,
  hint,
  retrying,
  reduceMotion,
  iconOnly,
  onReconnect,
}: {
  label: string;
  actionLabel: string;
  hint: string;
  retrying: boolean;
  reduceMotion: boolean;
  iconOnly: boolean;
  onReconnect: () => void;
}) {
  const isPresent = useIsPresent();
  const icon = retrying ? (
    <RefreshCw
      aria-hidden="true"
      className={cn(
        "shrink-0 text-warning",
        iconOnly ? "size-4" : "size-3.5",
        !reduceMotion && "animate-spin motion-reduce:animate-none",
      )}
    />
  ) : (
    <WifiOff
      aria-hidden="true"
      className={cn("shrink-0 text-warning", iconOnly ? "size-4" : "size-3.5")}
    />
  );
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : { opacity: 0, y: 4, scale: 0.96 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        y: reduceMotion ? 0 : 4,
        scale: reduceMotion ? 1 : 0.96,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
      className="flex min-w-0"
    >
      {iconOnly ? (
        <TooltipHint label={`${label} · ${actionLabel}`} side="right" delay={0}>
          <button
            type="button"
            data-slot="realtime-connection-status"
            onClick={onReconnect}
            aria-label={`${label}. ${actionLabel}`}
            className={RAIL_ICON_BUTTON_CLASS}
          >
            {icon}
          </button>
        </TooltipHint>
      ) : (
        <button
          type="button"
          data-slot="realtime-connection-status"
          onClick={onReconnect}
          title={hint}
          aria-label={`${label}. ${actionLabel}`}
          className="group inline-flex h-[22px] min-w-0 cursor-pointer items-center gap-1.5 rounded-md bg-page-canvas pr-2 pl-1.5 text-caption text-foreground ring-1 ring-surface-border outline-none transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
        >
          {icon}
          <span className="truncate font-medium">{label}</span>
          <span aria-hidden="true" className="text-faint-foreground">
            ·
          </span>
          <span className="shrink-0 text-muted-foreground transition-colors group-hover:text-foreground">
            {actionLabel}
          </span>
        </button>
      )}
    </motion.div>
  );
}

/**
 * Quiet bottom-bar indicator for a prolonged realtime disconnection (MUL-5369 /
 * MUL-11183). Renders nothing while connected, signed out, or during short
 * startup/blip grace periods. Clicking triggers an immediate socket reconnect
 * attempt and refreshes active non-errored queries so users always have a
 * direct recovery control even if `/ws` is blocked by a proxy. `iconOnly` fits
 * it to the icon rail, with the text in a tooltip.
 */
export function RealtimeConnectionStatus({ iconOnly = false }: { iconOnly?: boolean } = {}) {
  const { t } = useT("layout");
  const reduceMotion = useReducedMotion();
  const queryClient = useQueryClient();
  const ws = useOptionalWS();
  const status = useSyncExternalStore(
    ws?.subscribeStatus ?? subscribeNone,
    ws?.getStatus ?? offlineStatus,
    offlineStatus,
  );
  const [visible, setVisible] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const retryTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    if (status !== "connecting" && status !== "reconnecting") {
      setVisible(false);
      return;
    }
    const delay =
      status === "reconnecting"
        ? REALTIME_RECONNECTING_GRACE_MS
        : REALTIME_CONNECTING_GRACE_MS;
    const timer = setTimeout(() => setVisible(true), delay);
    return () => clearTimeout(timer);
  }, [status]);

  useEffect(() => {
    return () => {
      if (retryTimerRef.current) clearTimeout(retryTimerRef.current);
    };
  }, []);

  const handleReconnect = () => {
    ws?.reconnect?.();
    void queryClient.invalidateQueries({
      type: "active",
      predicate: (query) => query.state.status !== "error",
    });
    setRetrying(true);
    if (retryTimerRef.current) clearTimeout(retryTimerRef.current);
    retryTimerRef.current = setTimeout(() => {
      retryTimerRef.current = null;
      setRetrying(false);
    }, RETRY_SPIN_MS);
  };

  return (
    <AnimatePresence initial={false}>
      {visible && (
        <RealtimeStatusPill
          key="realtime-status-pill"
          label={t(($) => $.bottom_bar.realtime_paused)}
          actionLabel={t(($) => $.bottom_bar.realtime_reconnect)}
          hint={t(($) => $.bottom_bar.realtime_paused_hint)}
          retrying={retrying}
          reduceMotion={reduceMotion}
          iconOnly={iconOnly}
          onReconnect={handleReconnect}
        />
      )}
    </AnimatePresence>
  );
}
