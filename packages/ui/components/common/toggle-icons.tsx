"use client";

import { useId } from "react";
import { ICON_STROKE_WIDTH } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";

interface ToggleIconBaseProps {
  className?: string;
  strokeWidth?: number;
  "aria-label"?: string;
}

/**
 * Unified Pin ↔ Unpin morph icon. Replaces fragmented rotated/slash/filled pin
 * treatments with a single glyph that tilts 32° hollow when unpinned and
 * settles upright with a solid head when pinned (150ms ease-out).
 */
export function PinToggleIcon({
  pinned,
  className,
  strokeWidth = ICON_STROKE_WIDTH,
  "aria-label": ariaLabel,
}: ToggleIconBaseProps & { pinned: boolean }) {
  return (
    <svg
      aria-label={ariaLabel}
      aria-hidden={ariaLabel ? undefined : true}
      role={ariaLabel ? "img" : undefined}
      data-slot="pin-toggle-icon"
      data-pinned={pinned ? "true" : "false"}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={cn("icon icon-pin size-4 shrink-0", className)}
    >
      <g
        className={cn(
          "origin-[12px_12px] transition-[rotate,translate] duration-150 ease-ui-out motion-reduce:transition-none",
          pinned ? "translate-y-[0.5px] rotate-0" : "translate-y-0 rotate-[32deg]",
        )}
      >
        <path
          fill="currentColor"
          fillOpacity={pinned ? 1 : 0}
          className="transition-[fill-opacity] duration-150 ease-ui-out motion-reduce:transition-none"
          d="M9.25 4 C9.25 3.5 9.25 3.29 9.4 3.15 C9.54 3 9.75 3 10.25 3 L13.75 3 C14.25 3 14.46 3 14.6 3.15 C14.75 3.29 14.75 3.5 14.75 4 L14.75 7.25 C14.75 7.75 14.75 7.96 14.84 8.22 C14.92 8.49 15.04 8.66 15.34 9.06 L17.12 11.53 C17.56 12.14 17.74 12.39 17.65 12.57 C17.56 12.75 17.25 12.75 16.5 12.75 L7.5 12.75 C6.75 12.75 6.44 12.75 6.35 12.57 C6.26 12.39 6.44 12.14 6.88 11.53 L8.66 9.06 C8.96 8.66 9.08 8.49 9.16 8.22 C9.25 7.96 9.25 7.75 9.25 7.25 Z"
        />
        <path d="M12 12.75v8.25M8 3h8" />
      </g>
    </svg>
  );
}

/**
 * Unified Show ↔ Hide morph icon. Draws a single diagonal slash across the eye
 * with a lockstep SVG mask cutout so the stroke stays clean on every surface
 * (light, dark, hover, sidebar, custom themes) without hardcoded cut colors.
 */
export function VisibilityToggleIcon({
  visible,
  className,
  strokeWidth = ICON_STROKE_WIDTH,
}: ToggleIconBaseProps & { visible: boolean }) {
  const maskId = useId();
  const slashed = !visible;

  return (
    <svg
      aria-hidden="true"
      data-slot="visibility-toggle-icon"
      data-visible={visible ? "true" : "false"}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={cn("icon icon-eye size-4 shrink-0", className)}
    >
      <defs>
        <mask id={maskId}>
          <rect x="0" y="0" width="24" height="24" fill="white" />
          <line
            x1="4.75"
            y1="2.75"
            x2="21.25"
            y2="19.25"
            pathLength={1}
            stroke="black"
            strokeWidth={strokeWidth + 2.4}
            strokeLinecap="round"
            strokeDasharray="1"
            strokeDashoffset={slashed ? 0 : 1}
            className={cn(
              "transition-[stroke-dashoffset,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
              slashed ? "opacity-100" : "opacity-0",
            )}
          />
        </mask>
      </defs>
      <g mask={`url(#${maskId})`}>
        <path d="M2.75 12C4.6 7.75 8 5.5 12 5.5s7.4 2.25 9.25 6.5c-1.85 4.25-5.25 6.5-9.25 6.5S4.6 16.25 2.75 12Z" />
        <circle
          cx="12"
          cy="12"
          r="3.1"
          fill="currentColor"
          fillOpacity={visible ? 1 : 0}
          className="transition-[fill-opacity] duration-150 ease-ui-out motion-reduce:transition-none"
        />
      </g>
      <line
        x1="3.75"
        y1="3.75"
        x2="20.25"
        y2="20.25"
        pathLength={1}
        strokeDasharray="1"
        strokeDashoffset={slashed ? 0 : 1}
        className={cn(
          "transition-[stroke-dashoffset,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
          slashed ? "opacity-100" : "opacity-0",
        )}
      />
    </svg>
  );
}

/**
 * Unified Notification On ↔ Muted morph icon. Retracts the masked diagonal
 * slash as the bell body fills solid and gentle sound-wave arcs settle in.
 */
export function BellToggleIcon({
  active,
  className,
  strokeWidth = ICON_STROKE_WIDTH,
}: ToggleIconBaseProps & { active: boolean }) {
  const maskId = useId();
  const muted = !active;

  return (
    <svg
      aria-hidden="true"
      data-slot="bell-toggle-icon"
      data-active={active ? "true" : "false"}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={cn("icon icon-bell size-4 shrink-0", className)}
    >
      <defs>
        <mask id={maskId}>
          <rect x="0" y="0" width="24" height="24" fill="white" />
          <line
            x1="4.75"
            y1="2.75"
            x2="21.25"
            y2="19.25"
            pathLength={1}
            stroke="black"
            strokeWidth={strokeWidth + 2.4}
            strokeLinecap="round"
            strokeDasharray="1"
            strokeDashoffset={muted ? 0 : 1}
            className={cn(
              "transition-[stroke-dashoffset,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
              muted ? "opacity-100" : "opacity-0",
            )}
          />
        </mask>
      </defs>
      <g mask={`url(#${maskId})`}>
        <path
          fill="currentColor"
          fillOpacity={active ? 1 : 0}
          className="transition-[fill-opacity] duration-150 ease-ui-out motion-reduce:transition-none"
          d="M5 17.25h14l-1.35-1.95a3 3 0 0 1-.55-1.73V10a5.1 5.1 0 0 0-10.2 0v3.57c0 .62-.19 1.22-.55 1.73Z"
        />
        <path d="M9.5 20.25c.55.95 1.5 1.5 2.5 1.5s1.95-.55 2.5-1.5" />
      </g>
      <path
        d="M3.25 9.2c.2-1.85.95-3.45 2.2-4.6M20.75 9.2c-.2-1.85-.95-3.45-2.2-4.6"
        className={cn(
          "origin-[12px_10px] transition-[opacity,scale] duration-150 ease-ui-out motion-reduce:transition-none",
          active ? "scale-100 opacity-100" : "scale-90 opacity-0",
        )}
      />
      <line
        x1="3.75"
        y1="3.75"
        x2="20.25"
        y2="20.25"
        pathLength={1}
        strokeDasharray="1"
        strokeDashoffset={muted ? 0 : 1}
        className={cn(
          "transition-[stroke-dashoffset,opacity] duration-150 ease-ui-out motion-reduce:transition-none",
          muted ? "opacity-100" : "opacity-0",
        )}
      />
    </svg>
  );
}
