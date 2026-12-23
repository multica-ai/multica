"use client";

import { useState } from "react";
import { BellOff, CheckCircle2, Clock, Moon } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent } from "@multica/ui/components/ui/collapsible";
import { InputGroup, InputGroupAddon, InputGroupTimeInput } from "@multica/ui/components/ui/input-group";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import {
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
  useUpdateWorkspaceAutomationSettings,
} from "@multica/core/autopilots";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { CheckinQuietHours } from "@multica/core/types";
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
            {tProjects(($) => $.wakeup.quiet_hours)}
          </span>
          {inherited && workspaceDefault?.enabled && (
            <span className="truncate text-caption text-muted-foreground tabular-nums">
              · {t(($) => $.automation.quiet.inherited_short, { window: formatQuietHoursWindow(workspaceDefault) })}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {hasExplicitOverride && workspaceDefault?.enabled && (
            <button
              type="button"
              disabled={disabled}
              onClick={() => {
                setDraft(undefined);
                onSave(null);
              }}
              className="text-caption text-brand hover:underline disabled:opacity-50"
            >
              {t(($) => $.automation.quiet.use_default)}
            </button>
          )}
          {inherited && workspaceDefault?.enabled ? (
            <button
              type="button"
              disabled={disabled}
              onClick={() => {
                setDraft(undefined);
                onSave({ ...workspaceDefault });
              }}
              className="text-caption text-brand hover:underline disabled:opacity-50"
            >
              {t(($) => $.automation.quiet.customize)}
            </button>
          ) : (
            <Switch
              checked={Boolean(effective?.enabled)}
              disabled={disabled}
              aria-label={tProjects(($) => $.wakeup.quiet_hours)}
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
                className="h-7 w-auto max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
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
 * Workspace-level Automation Quiet Hours & Cross-Entry Silence Rules panel.
 * Persisted inside `workspace.settings` JSONB so all projects, agents, and
 * routines share one consistent set of guardrails.
 */
export function AutomationSilenceSheet({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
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
  const { start, end } = draft ?? savedQuiet;
  const equal = start === end;
  const busy = updateSettings.isPending || !workspace;

  function saveQuiet(next: CheckinQuietHours) {
    void updateSettings
      .mutateAsync({ quietHours: next })
      .catch(() => toast.error(t(($) => $.automation.silence.save_error)));
  }

  function commitQuiet() {
    if (!draft || equal || busy) return;
    if (start !== savedQuiet.start || end !== savedQuiet.end) {
      saveQuiet({ ...savedQuiet, enabled: true, start, end });
    }
    setDraft(undefined);
  }

  function toggleBool(
    field: "silentOnSelfHandled" | "checkinDedupeInbox" | "externalChannelSilence",
    next: boolean,
  ) {
    void updateSettings
      .mutateAsync({ [field]: next })
      .catch(() => toast.error(t(($) => $.automation.silence.save_error)));
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="w-full max-w-[400px] gap-0 overflow-y-auto p-0">
        <SheetHeader className="border-b border-surface-border px-5 py-4">
          <SheetTitle className="text-label font-semibold">
            {t(($) => $.automation.silence.title)}
          </SheetTitle>
          <SheetDescription className="text-caption">
            {t(($) => $.automation.silence.subtitle)}
          </SheetDescription>
        </SheetHeader>

        <div className="flex flex-col divide-y divide-surface-border">
          {/* Section 1: Workspace Default Quiet Hours */}
          <section className="flex flex-col gap-3 px-5 py-4">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Moon aria-hidden className="size-4 text-brand" />
                <span className="text-label font-medium text-foreground">
                  {t(($) => $.automation.silence.quiet_title)}
                </span>
              </div>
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
            <p className="text-caption leading-relaxed text-muted-foreground">
              {t(($) => $.automation.silence.quiet_description)}
            </p>
            <Collapsible open={savedQuiet.enabled}>
              <CollapsibleContent className={reduceMotion ? "transition-none" : undefined}>
                <div className="flex flex-col gap-2.5 pt-1">
                  <InputGroup
                    className="h-8 rounded-md"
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
                    <InputGroupAddon className="pl-2.5 pr-0">
                      <Clock className="size-3.5 text-muted-foreground" />
                    </InputGroupAddon>
                    <InputGroupTimeInput
                      className="gap-0 px-1.5 [&_input]:w-5 [&_input]:text-label"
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
                      className="gap-0 px-1.5 [&_input]:w-5 [&_input]:text-label"
                      disabled={busy}
                      showIcon={false}
                      value={end}
                      hourLabel={t(($) => $.schedule_editor.a11y.window_end_hour)}
                      minuteLabel={t(($) => $.schedule_editor.a11y.window_end_minute)}
                      onChange={(nextEnd) => setDraft({ start, end: nextEnd })}
                    />
                  </InputGroup>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-caption text-muted-foreground">
                      {t(($) => $.schedule_editor.a11y.timezone)}
                    </span>
                    <TimezonePicker
                      className="h-7 w-auto max-w-[230px] gap-1 px-2 text-caption text-foreground"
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
                    <p role="alert" className="text-caption text-destructive">
                      {tProjects(($) => $.wakeup.quiet_equal)}
                    </p>
                  )}
                </div>
              </CollapsibleContent>
            </Collapsible>
          </section>

          {/* Section 2: Cross-entry Silence & Deduplication Rules */}
          <section className="flex flex-col gap-4 px-5 py-4">
            <div className="flex items-center gap-2">
              <BellOff aria-hidden className="size-4 text-brand" />
              <span className="text-label font-medium text-foreground">
                {t(($) => $.automation.silence.cross_entry_title)}
              </span>
            </div>

            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="text-caption font-medium text-foreground">
                  {t(($) => $.automation.silence.self_handled_title)}
                </div>
                <p className="mt-0.5 text-micro leading-relaxed text-muted-foreground">
                  {t(($) => $.automation.silence.self_handled_description)}
                </p>
              </div>
              <Switch
                checked={settings.silentOnSelfHandled}
                disabled={busy}
                aria-label={t(($) => $.automation.silence.self_handled_title)}
                onCheckedChange={(v) => toggleBool("silentOnSelfHandled", v)}
              />
            </div>

            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="text-caption font-medium text-foreground">
                  {t(($) => $.automation.silence.inbox_dedupe_title)}
                </div>
                <p className="mt-0.5 text-micro leading-relaxed text-muted-foreground">
                  {t(($) => $.automation.silence.inbox_dedupe_description)}
                </p>
              </div>
              <Switch
                checked={settings.checkinDedupeInbox}
                disabled={busy}
                aria-label={t(($) => $.automation.silence.inbox_dedupe_title)}
                onCheckedChange={(v) => toggleBool("checkinDedupeInbox", v)}
              />
            </div>

            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="text-caption font-medium text-foreground">
                  {t(($) => $.automation.silence.external_channel_title)}
                </div>
                <p className="mt-0.5 text-micro leading-relaxed text-muted-foreground">
                  {t(($) => $.automation.silence.external_channel_description)}
                </p>
              </div>
              <Switch
                checked={settings.externalChannelSilence}
                disabled={busy}
                aria-label={t(($) => $.automation.silence.external_channel_title)}
                onCheckedChange={(v) => toggleBool("externalChannelSilence", v)}
              />
            </div>
          </section>

          {/* Section 3: Built-in Cost & Runaway Guardrails */}
          <section className="flex flex-col gap-2 px-5 py-4">
            <span className="text-caption font-medium text-foreground">
              {t(($) => $.automation.silence.guardrails_title)}
            </span>
            <ul className="space-y-1.5 text-micro leading-relaxed text-muted-foreground">
              <li className="flex items-center gap-1.5">
                <CheckCircle2 aria-hidden className="size-3 shrink-0 text-success" />
                <span>{t(($) => $.automation.silence.guardrail_precheck)}</span>
              </li>
              <li className="flex items-center gap-1.5">
                <CheckCircle2 aria-hidden className="size-3 shrink-0 text-success" />
                <span>{t(($) => $.automation.silence.guardrail_silent)}</span>
              </li>
              <li className="flex items-center gap-1.5">
                <CheckCircle2 aria-hidden className="size-3 shrink-0 text-success" />
                <span>{t(($) => $.automation.silence.guardrail_circuit)}</span>
              </li>
            </ul>
            <div className="pt-2">
              <Button
                variant="outline"
                size="sm"
                className="w-full text-caption"
                onClick={() => onOpenChange(false)}
              >
                {t(($) => $.automation.silence.done)}
              </Button>
            </div>
          </section>
        </div>
      </SheetContent>
    </Sheet>
  );
}
