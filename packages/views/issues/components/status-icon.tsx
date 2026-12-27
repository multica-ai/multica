import { useState } from "react";
import { statusCategoryOfKey } from "@multica/core/issues";
import { isBuiltInIssueStatus } from "@multica/core/issue-statuses";
import type {
  BuiltInIssueStatus,
  IssueStatus,
  IssueStatusCategory,
  IssueStatusIcon,
} from "@multica/core/types";
import { STATUS_CONFIG } from "@multica/core/issues/config";
import { paletteColor, paletteSlot } from "@multica/core/appearance";

// Geometry constants (viewBox 0 0 14 14, center 7,7)

const CX = 7;
const CY = 7;
const OUTER_R = 6;
const FILL_R = 3.5;

// Helpers

/** Build a pie-wedge SVG path from 12 o'clock, clockwise */
function piePath(cx: number, cy: number, r: number, progress: number): string {
  const angle = 2 * Math.PI * progress;
  const endX = cx + r * Math.sin(angle);
  const endY = cy - r * Math.cos(angle);
  const largeArc = progress > 0.5 ? 1 : 0;
  return `M${cx},${cy} L${cx},${cy - r} A${r},${r} 0 ${largeArc},1 ${endX},${endY} Z`;
}

// Base component — dashed outer ring + pie fill + optional center icon

function ProgressCircle({
  progress,
  children,
}: {
  progress: number;
  children?: React.ReactNode;
}) {
  return (
    <>
      {/* Outer dashed ring */}
      <circle
        cx={CX}
        cy={CY}
        r={OUTER_R}
        fill="none"
        stroke="currentColor"
        strokeWidth={1.5}
        strokeDasharray="3.14 0"
        strokeDashoffset={-0.7}
      />
      {/* Progress fill */}
      {progress === 1 ? (
        <circle cx={CX} cy={CY} r={OUTER_R} fill="currentColor" />
      ) : progress > 0 ? (
        <path d={piePath(CX, CY, FILL_R, progress)} fill="currentColor" />
      ) : null}
      {children}
    </>
  );
}

// Per-status renderers

/** 16 small dots arranged in a ring */
function BacklogIcon() {
  const count = 16;
  const dotR = 0.55;
  return (
    <g>
      {Array.from({ length: count }, (_, i) => {
        const angle = (i / count) * Math.PI * 2 - Math.PI / 2;
        return (
          <circle
            key={i}
            cx={CX + OUTER_R * Math.cos(angle)}
            cy={CY + OUTER_R * Math.sin(angle)}
            r={dotR}
            fill="currentColor"
          />
        );
      })}
    </g>
  );
}

function TodoIcon() {
  return <ProgressCircle progress={0} />;
}

function InProgressIcon() {
  return <ProgressCircle progress={0.5} />;
}

function InReviewIcon() {
  return <ProgressCircle progress={0.75} />;
}

function DoneIcon() {
  return (
    <ProgressCircle progress={1}>
      <path
        d="M10.951 4.24896C11.283 4.58091 11.283 5.11909 10.951 5.45104L5.95104 10.451C5.61909 10.783 5.0809 10.783 4.74896 10.451L2.74896 8.45104C2.41701 8.11909 2.41701 7.5809 2.74896 7.24896C3.0809 6.91701 3.61909 6.91701 3.95104 7.24896L5.35 8.64792L9.74896 4.24896C10.0809 3.91701 10.6191 3.91701 10.951 4.24896Z"
        fill="white"
        stroke="none"
      />
    </ProgressCircle>
  );
}

/** Outer ring + prohibition slash (🚫 style) */
function BlockedIcon() {
  return (
    <ProgressCircle progress={0}>
      <line
        x1={CX + FILL_R * Math.cos(Math.PI * 0.75)}
        y1={CY - FILL_R * Math.sin(Math.PI * 0.75)}
        x2={CX + FILL_R * Math.cos(-Math.PI * 0.25)}
        y2={CY - FILL_R * Math.sin(-Math.PI * 0.25)}
        stroke="currentColor"
        strokeWidth={1.5}
        strokeLinecap="round"
      />
    </ProgressCircle>
  );
}

function CancelledIcon() {
  return (
    <ProgressCircle progress={0}>
      <path
        d="M5 5 L9 9 M9 5 L5 9"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.5}
        strokeLinecap="round"
      />
    </ProgressCircle>
  );
}

// Renderer map

const STATUS_RENDERERS: Record<BuiltInIssueStatus, () => React.ReactNode> = {
  backlog: BacklogIcon,
  todo: TodoIcon,
  in_progress: InProgressIcon,
  in_review: InReviewIcon,
  done: DoneIcon,
  blocked: BlockedIcon,
  cancelled: CancelledIcon,
};

const CATEGORY_RENDERER: Record<IssueStatusCategory, BuiltInIssueStatus> = {
  unstarted: "todo",
  started: "in_progress",
  done: "done",
  closed: "cancelled",
};

const ICON_RENDERERS: Record<IssueStatusIcon, () => React.ReactNode> = {
  dotted: BacklogIcon,
  circle: TodoIcon,
  half: InProgressIcon,
  three_quarters: InReviewIcon,
  check: DoneIcon,
  slash: BlockedIcon,
  cross: CancelledIcon,
};

const BUILT_IN_ICON_COLOR: Record<BuiltInIssueStatus, string> = {
  backlog: "text-status-backlog",
  todo: "text-status-todo",
  in_progress: "text-status-in-progress",
  in_review: "text-status-in-review",
  done: "text-status-done",
  blocked: "text-status-blocked",
  cancelled: "text-status-cancelled",
};

// Public component

interface StatusIconProps {
  status: IssueStatus | string;
  /**
   * Resolved category, for callers that hold the workspace catalog. Without it
   * the key resolves on its own, which is exact for the 7 built-ins and falls
   * back to `unstarted` for a custom key this render has no catalog for.
   */
  category?: IssueStatusCategory;
  /** A custom status's `#rrggbb`. Built-ins keep their semantic token color. */
  color?: string | null;
  /** Custom geometry, independent of category. Unknown/absent uses the default. */
  icon?: string | null;
  className?: string;
  inheritColor?: boolean;
  /**
   * Play a subtle 150ms spring confirmation pop when `status` changes in place
   * after mount (never on initial render or virtualized scroll mount).
   */
  animateChange?: boolean;
}

function StaticStatusIcon({
  status,
  category: categoryProp,
  color,
  icon,
  className = "h-4 w-4",
  inheritColor = false,
}: Omit<StatusIconProps, "animateChange">) {
  // Built-ins stay locked; custom geometry never determines lifecycle behavior.
  const category = categoryProp ?? statusCategoryOfKey(status);
  const builtIn = isBuiltInIssueStatus(status) ? status : null;
  const customRenderer = icon && Object.hasOwn(ICON_RENDERERS, icon)
    ? ICON_RENDERERS[icon as IssueStatusIcon]
    : null;
  const Renderer = (builtIn ? STATUS_RENDERERS[builtIn] : customRenderer)
    ?? STATUS_RENDERERS[CATEGORY_RENDERER[category]] ?? TodoIcon;
  // A custom color wins over the category's token, but only when the caller
  // isn't already forcing the glyph to inherit (selected rows, dark chips).
  const useCustomColor = !builtIn && !inheritColor && Boolean(color);
  const customColor = !builtIn && color ? color : undefined;

  return (
    <svg
      data-mc="status-icon"
      data-color={customColor}
      data-palette={customColor ? (paletteSlot(customColor) ?? undefined) : undefined}
      viewBox="0 0 14 14"
      fill="none"
      style={useCustomColor ? { color: paletteColor(color) } : undefined}
      className={`${className} ${
        inheritColor || useCustomColor
          ? ""
          : builtIn
            ? BUILT_IN_ICON_COLOR[builtIn]
            : STATUS_CONFIG[category]?.iconColor ?? "text-muted-foreground"
      } shrink-0`}
    >
      <Renderer />
    </svg>
  );
}

function AnimatedStatusIcon({
  status,
  className = "h-4 w-4",
  ...rest
}: Omit<StatusIconProps, "animateChange">) {
  const [prevStatus, setPrevStatus] = useState(status);
  const [swapped, setSwapped] = useState(false);

  if (status !== prevStatus) {
    setPrevStatus(status);
    setSwapped(true);
  }

  return (
    <StaticStatusIcon
      key={status}
      status={status}
      className={
        swapped
          ? `${className} animate-in fade-in-0 zoom-in-75 duration-150 ease-ui-spring motion-reduce:animate-none`
          : className
      }
      {...rest}
    />
  );
}

export function StatusIcon({ animateChange = false, ...props }: StatusIconProps) {
  if (animateChange) {
    return <AnimatedStatusIcon {...props} />;
  }
  return <StaticStatusIcon {...props} />;
}
