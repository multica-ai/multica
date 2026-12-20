"use client";

import { useState } from "react";
import { CalendarClock } from "@multica/ui/icons";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Switch } from "@multica/ui/components/ui/switch";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import type { Project, UpdateProjectRequest } from "@multica/core/types";

export const PROJECT_CHECKIN_INTERVALS = [
  { seconds: 1800, shortLabel: "30m", pillLabel: "Every 30m" },
  { seconds: 3600, shortLabel: "1h", pillLabel: "Every 1h" },
  { seconds: 14400, shortLabel: "4h", pillLabel: "Every 4h" },
  { seconds: 86400, shortLabel: "Daily", pillLabel: "Daily" },
] as const;

function intervalOption(seconds: number | undefined) {
  return (
    PROJECT_CHECKIN_INTERVALS.find((o) => o.seconds === seconds) ??
    PROJECT_CHECKIN_INTERVALS[2]
  );
}

function formatClockTime(iso: string | null | undefined): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}

function formatNextCheck(iso: string | null | undefined): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  const now = new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  const time = formatClockTime(iso);
  if (sameDay) return `Today ${time}`;
  const tomorrow = new Date(now);
  tomorrow.setDate(now.getDate() + 1);
  const isTomorrow =
    date.getFullYear() === tomorrow.getFullYear() &&
    date.getMonth() === tomorrow.getMonth() &&
    date.getDate() === tomorrow.getDate();
  if (isTomorrow) return `Tomorrow ${time}`;
  return `${date.toLocaleDateString([], { month: "short", day: "numeric" })} ${time}`;
}

function formatLastCheckSummary(project: Project): string {
  if (!project.checkin_last_checked_at) return "Not yet";
  const time = formatClockTime(project.checkin_last_checked_at);
  switch (project.checkin_last_outcome) {
    case "skipped_no_change":
      return `${time} · No changes, skipped`;
    case "checked_in_silent":
      return `${time} · Quiet check-in`;
    case "triggered":
      return `${time} · Sent brief`;
    case "skipped_offline":
      return `${time} · Lead offline, skipped`;
    case "paused_idle":
      return `${time} · Paused (idle)`;
    default:
      return project.checkin_last_note ? `${time} · ${project.checkin_last_note}` : time;
  }
}

/**
 * Menu toggle row inside the Project `...` dropdown menu (Mockup 3 left).
 */
export function ProjectCheckinMenuItem({
  project,
  disabled = false,
  onUpdate,
}: {
  project: Project;
  disabled?: boolean;
  onUpdate: (data: UpdateProjectRequest) => void;
}) {
  const enabled = Boolean(project.checkin_enabled);
  const canToggle = !disabled && Boolean(project.lead_agent_id && project.chat_session_id);
  if (!project.lead_agent_id) return null;

  const toggle = () => {
    if (!canToggle) return;
    onUpdate({
      checkin_enabled: !enabled,
      checkin_interval_seconds: project.checkin_interval_seconds ?? 14400,
    });
  };

  return (
    <DropdownMenuItem
      disabled={!canToggle}
      data-testid="project-checkin-menu-toggle"
      onClick={(e) => {
        e.preventDefault();
        toggle();
      }}
      className="flex items-center justify-between gap-3"
    >
      <span className="flex items-center gap-2">
        <CalendarClock className="h-3.5 w-3.5" />
        <span>Proactive check-in</span>
      </span>
      <Switch
        size="sm"
        checked={enabled}
        disabled={!canToggle}
        aria-label="Toggle proactive check-in"
        onClick={(e) => e.stopPropagation()}
        onCheckedChange={(checked) => {
          if (!canToggle) return;
          onUpdate({
            checkin_enabled: checked,
            checkin_interval_seconds: project.checkin_interval_seconds ?? 14400,
          });
        }}
      />
    </DropdownMenuItem>
  );
}

/**
 * Header cadence pill + frequency/status popover (Mockup 3 right).
 * Shown in the Project workbench chat header whenever proactive check-in is
 * enabled or idle-paused so the user always has 1-click visibility and control.
 */
export function ProjectCheckinHeaderButton({
  project,
  leadAgentName,
  disabled = false,
  onUpdate,
}: {
  project: Project;
  leadAgentName?: string;
  disabled?: boolean;
  onUpdate: (data: UpdateProjectRequest) => void;
}) {
  const [open, setOpen] = useState(false);
  const enabled = Boolean(project.checkin_enabled);
  const idlePaused = !enabled && project.checkin_paused_reason === "idle_paused";
  if (!enabled && !idlePaused) return null;

  const currentInterval = intervalOption(project.checkin_interval_seconds);
  const agentLabel = leadAgentName || "Lead Agent";

  const handleToggle = (checked: boolean) => {
    if (disabled) return;
    onUpdate({
      checkin_enabled: checked,
      checkin_interval_seconds: currentInterval.seconds,
    });
  };

  const handleSelectInterval = (seconds: number) => {
    if (disabled || (enabled && seconds === currentInterval.seconds)) return;
    onUpdate({
      checkin_enabled: true,
      checkin_interval_seconds: seconds,
    });
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            data-testid="project-checkin-header-btn"
            className={cn(
              "inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md px-2 text-caption transition-colors cursor-pointer outline-none focus-visible:ring-1 focus-visible:ring-brand",
              open
                ? "bg-surface-selected text-foreground"
                : idlePaused
                  ? "text-warning hover:bg-surface-hover"
                  : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
            )}
          >
            <CalendarClock className="size-3.5 shrink-0" />
            <span className="hidden @sm:inline">
              {idlePaused ? "Paused" : currentInterval.pillLabel}
            </span>
          </button>
        }
      />
      <PopoverContent
        align="end"
        side="bottom"
        sideOffset={6}
        data-testid="project-checkin-popover"
        className="w-80 gap-0 p-3.5"
      >
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="text-label font-semibold text-foreground">
              Proactive check-in
            </div>
            <p className="mt-1 text-caption leading-relaxed text-muted-foreground">
              {agentLabel} checks issues, comments, and overview — only sends a brief when something needs attention.
            </p>
          </div>
          <Switch
            checked={enabled}
            disabled={disabled}
            aria-label="Enable proactive check-in"
            data-testid="project-checkin-popover-switch"
            onCheckedChange={handleToggle}
          />
        </div>

        <div className="mt-3 border-t border-border/70 pt-3">
          <div className="text-caption font-medium text-muted-foreground">
            Check-in frequency
          </div>
          <div
            role="radiogroup"
            aria-label="Check-in frequency"
            className="mt-2 grid grid-cols-4 gap-1 rounded-lg bg-surface p-1 ring-1 ring-border/70"
          >
            {PROJECT_CHECKIN_INTERVALS.map((opt) => {
              const selected = currentInterval.seconds === opt.seconds;
              return (
                <button
                  key={opt.seconds}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={disabled}
                  data-testid={`project-checkin-interval-${opt.seconds}`}
                  onClick={() => handleSelectInterval(opt.seconds)}
                  className={cn(
                    "h-7 rounded-md text-caption transition-colors cursor-pointer",
                    selected
                      ? "bg-background font-medium text-foreground shadow-2xs ring-1 ring-border"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {opt.shortLabel}
                </button>
              );
            })}
          </div>
        </div>

        <div className="mt-3 space-y-1.5 border-t border-border/70 pt-3 text-caption">
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted-foreground">Last check</span>
            <span className="truncate text-right text-foreground">
              {formatLastCheckSummary(project)}
            </span>
          </div>
          <div className="flex items-center justify-between gap-2">
            <span className="text-muted-foreground">Next check</span>
            <span className="truncate text-right text-foreground">
              {enabled
                ? formatNextCheck(project.checkin_next_at) || "Scheduled"
                : idlePaused
                  ? "Paused until next message"
                  : "Off"}
            </span>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
