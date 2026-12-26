"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Clock, Moon } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent } from "@multica/ui/components/ui/collapsible";
import { InputGroup, InputGroupAddon, InputGroupTimeInput } from "@multica/ui/components/ui/input-group";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import {
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
  useUpdateWorkspaceAutomationSettings,
} from "@multica/core/autopilots";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { CheckinQuietHours } from "@multica/core/types";
import { useSaveOnLeave } from "../../common/use-save-on-leave";
import { browserTimezone, timezoneOptions } from "../../common/timezone-select";
import { useT } from "../../i18n";
import { TimezonePicker } from "./pickers/timezone-picker";

const DEFAULT_START = "23:00";
const DEFAULT_END = "08:00";

export function formatQuietHoursWindow(hours: CheckinQuietHours | null | undefined): string {
  if (!hours || !hours.enabled) return "";
  return `${hours.start}–${hours.end}`;
}

/**
 * Shared quiet-hours editor supporting workspace-default inheritance + per-item
 * override (including explicit 24/7 opt-out with `enabled: false`, or clearing
 * back to `null` to re-inherit the workspace default).
 */
export function QuietHoursOverrideControl({
  value,
  workspaceDefault,
  disabled = false,
  compact = false,
  onSave,
}: {
  value: CheckinQuietHours | null | undefined;
  workspaceDefault: CheckinQuietHours | null | undefined;
  disabled?: boolean;
  compact?: boolean;
  onSave: (next: CheckinQuietHours | null) => void;
}) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  const reduceMotion = useReducedMotion();
  const hasExplicitOverride = value != null;
  const { hours: effective, inherited } = resolveEffectiveQuietHours(value, workspaceDefault);
  const baseWindow: CheckinQuietHours = effective ?? {
    enabled: false,
    start: workspaceDefault?.start ?? DEFAULT_START,
    end: workspaceDefault?.end ?? DEFAULT_END,
    timezone: workspaceDefault?.timezone ?? browserTimezone(),
  };

  const [draft, setDraft] = useState<Pick<CheckinQuietHours, "start" | "end">>();
  const { start, end } = draft ?? baseWindow;
  const equal = start === end;
  useSaveOnLeave(() => commit(baseWindow));

  function commit(nextBase: CheckinQuietHours) {
    if (!draft || equal || disabled) return;
    if (start !== nextBase.start || end !== nextBase.end) {
      onSave({ ...nextBase, enabled: true, start, end });
    }
    setDraft(undefined);
  }

  return (
    <div className={cn("flex flex-col", compact ? "mt-3" : "gap-1.5")}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <Moon aria-hidden className={cn("size-3.5 shrink-0", effective?.enabled ? "text-brand" : "text-muted-foreground")} />
          <span className="truncate text-label text-foreground">
            {t(($) => $.automation.quiet.column)}
          </span>
          {inherited && workspaceDefault?.enabled && (
            <span className="truncate text-caption text-muted-foreground tabular-nums">
              · {t(($) => $.automation.quiet.inherited_short, { window: formatQuietHoursWindow(workspaceDefault) })}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {hasExplicitOverride && workspaceDefault?.enabled && (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={disabled}
              onClick={() => {
                setDraft(undefined);
                onSave(null);
              }}
              className="h-6 whitespace-nowrap px-1.5 text-caption font-normal text-muted-foreground hover:text-foreground"
            >
              {t(($) => $.automation.quiet.use_default)}
            </Button>
          )}
          {inherited && workspaceDefault?.enabled ? (
            <Button
              type="button"
              variant="ghost"
              size="xs"
              disabled={disabled}
              onClick={() => {
                setDraft(undefined);
                onSave({ ...workspaceDefault });
              }}
              className="h-6 whitespace-nowrap px-1.5 text-caption font-normal text-muted-foreground hover:text-foreground"
            >
              {t(($) => $.automation.quiet.customize)}
            </Button>
          ) : (
            <Switch
              checked={Boolean(effective?.enabled)}
              disabled={disabled}
              aria-label={t(($) => $.automation.quiet.column)}
              data-testid="project-quiet-hours"
              onCheckedChange={(enabled) => {
                setDraft(undefined);
                onSave({ ...baseWindow, enabled });
              }}
            />
          )}
        </div>
      </div>

      {hasExplicitOverride && (
        <Collapsible open={Boolean(value?.enabled)}>
          <CollapsibleContent className={reduceMotion ? "transition-none" : undefined}>
            <div className="flex flex-wrap items-center gap-2 pt-2">
              <InputGroup
                className="h-7 min-w-[174px] flex-1 rounded-md"
                onBlur={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget)) commit(baseWindow);
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    commit(baseWindow);
                  }
                }}
              >
                <InputGroupAddon className="pl-2 pr-0">
                  <Clock className="size-3.5 text-muted-foreground" />
                </InputGroupAddon>
                <InputGroupTimeInput
                  className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
                  disabled={disabled}
                  showIcon={false}
                  value={start}
                  hourLabel={t(($) => $.schedule_editor.a11y.window_start_hour)}
                  minuteLabel={t(($) => $.schedule_editor.a11y.window_start_minute)}
                  onChange={(nextStart) => setDraft({ start: nextStart, end })}
                />
                <span className="text-caption text-muted-foreground">
                  {start > end ? tProjects(($) => $.wakeup.overnight) : "–"}
                </span>
                <InputGroupTimeInput
                  className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
                  disabled={disabled}
                  showIcon={false}
                  value={end}
                  hourLabel={t(($) => $.schedule_editor.a11y.window_end_hour)}
                  minuteLabel={t(($) => $.schedule_editor.a11y.window_end_minute)}
                  onChange={(nextEnd) => setDraft({ start, end: nextEnd })}
                />
              </InputGroup>
              <TimezonePicker
                className="-ml-1 h-7 w-auto max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
                value={baseWindow.timezone}
                options={timezoneOptions(baseWindow.timezone)}
                disabled={disabled || equal}
                ariaLabel={t(($) => $.schedule_editor.a11y.timezone)}
                onChange={(timezone) => {
                  if (timezone !== baseWindow.timezone) {
                    onSave({ ...baseWindow, enabled: true, timezone });
                  }
                }}
              />
            </div>
            {equal && (
              <p role="alert" className="mt-1 text-caption text-destructive">
                {tProjects(($) => $.wakeup.quiet_equal)}
              </p>
            )}
          </CollapsibleContent>
        </Collapsible>
      )}
    </div>
  );
}

/**
 * Lightweight header popover for configuring the workspace's default quiet
 * hours window. Silence & deduplication guardrails stay active silently by
 * default without exposing noisy switches.
 */
export function WorkspaceQuietHoursPopover() {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  const wsId = useWorkspaceId();
  const currentUserId = useAuthStore((s) => s.user?.id);
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });
  const role = members.find((m) => m.user_id === currentUserId)?.role;
  const isAdmin = role === "owner" || role === "admin";
  const workspace = useCurrentWorkspace();
  const settings = parseWorkspaceAutomationSettings(workspace?.settings);
  const updateSettings = useUpdateWorkspaceAutomationSettings(workspace);
  const reduceMotion = useReducedMotion();

  const savedQuiet: CheckinQuietHours = settings.quietHours ?? {
    enabled: false,
    start: DEFAULT_START,
    end: DEFAULT_END,
    timezone: browserTimezone(),
  };
  const [draft, setDraft] = useState<Pick<CheckinQuietHours, "start" | "end">>();
  const [saveError, setSaveError] = useState(false);
  const { start, end } = draft ?? savedQuiet;
  const equal = start === end;
  const busy = updateSettings.isPending || !workspace || !isAdmin;
  const quietSummary = formatQuietHoursWindow(settings.quietHours);
  useSaveOnLeave(() => commitQuiet());

  if (!isAdmin) {
    if (!quietSummary) return null;
    return (
      <span
        data-testid="automation-quiet-hours-readonly"
        className="inline-flex h-7 min-w-0 items-center gap-1.5 whitespace-nowrap px-2 text-caption text-muted-foreground tabular-nums"
      >
        <Moon className="size-3.5 shrink-0 text-brand" aria-hidden="true" />
        <span className="hidden truncate @min-[680px]/header:inline">
          {t(($) => $.automation.quiet.header_badge, { window: quietSummary })}
        </span>
      </span>
    );
  }

  function saveQuiet(next: CheckinQuietHours) {
    setSaveError(false);
    void updateSettings
      .mutateAsync({ quietHours: next })
      .catch(() => {
        setSaveError(true);
        toast.error(t(($) => $.automation.silence.save_error));
      });
  }

  function commitQuiet() {
    if (!draft || equal || busy) return;
    if (start !== savedQuiet.start || end !== savedQuiet.end) {
      saveQuiet({ ...savedQuiet, enabled: true, start, end });
    }
    setDraft(undefined);
  }

  const triggerLabel = quietSummary
    ? t(($) => $.automation.quiet.header_badge, { window: quietSummary })
    : t(($) => $.automation.quiet.column);

  return (
    <Popover>
      <PopoverTrigger
        data-testid="automation-quiet-hours-trigger"
        aria-label={triggerLabel}
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 min-w-7 shrink gap-1.5 whitespace-nowrap px-2 text-caption font-normal text-muted-foreground data-[popup-open]:bg-surface-selected data-[popup-open]:text-foreground"
          />
        }
      >
        {updateSettings.isPending ? (
          <Spinner aria-hidden className="size-3.5" />
        ) : (
          <Moon aria-hidden className={cn("size-3.5", quietSummary && "text-brand")} />
        )}
        <span className="hidden truncate tabular-nums @min-[680px]/header:inline">
          {triggerLabel}
        </span>
      </PopoverTrigger>
      <PopoverContent align="end" sideOffset={6} className="w-[336px] p-4">
        <div className="flex items-center justify-between gap-3">
          <span className="text-label font-medium text-foreground">
            {t(($) => $.automation.silence.quiet_title)}
          </span>
          <Switch
            checked={savedQuiet.enabled}
            disabled={busy}
            aria-label={t(($) => $.automation.silence.quiet_title)}
            onCheckedChange={(enabled) => {
              setDraft(undefined);
              saveQuiet({ ...savedQuiet, enabled });
            }}
          />
        </div>
        <p className="mt-1.5 text-pretty text-caption leading-relaxed text-muted-foreground">
          {t(($) => $.automation.silence.quiet_description)}
        </p>
        <Collapsible open={savedQuiet.enabled}>
          <CollapsibleContent className={reduceMotion ? "transition-none" : undefined}>
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <InputGroup
                className="h-7 min-w-[174px] flex-1 rounded-md"
                onBlur={(e) => {
                  if (!e.currentTarget.contains(e.relatedTarget)) commitQuiet();
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    commitQuiet();
                  }
                }}
              >
                <InputGroupAddon className="pl-2 pr-0">
                  <Clock className="size-3.5 text-muted-foreground" />
                </InputGroupAddon>
                <InputGroupTimeInput
                  className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
                  disabled={busy}
                  showIcon={false}
                  value={start}
                  hourLabel={t(($) => $.schedule_editor.a11y.window_start_hour)}
                  minuteLabel={t(($) => $.schedule_editor.a11y.window_start_minute)}
                  onChange={(nextStart) => setDraft({ start: nextStart, end })}
                />
                <span className="text-caption text-muted-foreground">
                  {start > end ? tProjects(($) => $.wakeup.overnight) : "–"}
                </span>
                <InputGroupTimeInput
                  className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
                  disabled={busy}
                  showIcon={false}
                  value={end}
                  hourLabel={t(($) => $.schedule_editor.a11y.window_end_hour)}
                  minuteLabel={t(($) => $.schedule_editor.a11y.window_end_minute)}
                  onChange={(nextEnd) => setDraft({ start, end: nextEnd })}
                />
              </InputGroup>
              <TimezonePicker
                className="-ml-1 h-7 w-auto max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
                value={savedQuiet.timezone}
                options={timezoneOptions(savedQuiet.timezone)}
                disabled={busy || equal}
                ariaLabel={t(($) => $.schedule_editor.a11y.timezone)}
                onChange={(timezone) => {
                  if (timezone !== savedQuiet.timezone) {
                    saveQuiet({ ...savedQuiet, enabled: true, timezone });
                  }
                }}
              />
            </div>
            {equal && (
              <p role="alert" className="mt-2 text-caption text-destructive">
                {tProjects(($) => $.wakeup.quiet_equal)}
              </p>
            )}
          </CollapsibleContent>
        </Collapsible>
        {saveError && (
          <p role="alert" className="mt-2 text-caption text-destructive">
            {t(($) => $.automation.silence.save_error)}
          </p>
        )}
      </PopoverContent>
    </Popover>
  );
}
