"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowRight, SlidersHorizontal } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { useUpdateWorkspaceSystemWakeup, workspaceSystemWakeupsOptions } from "@multica/core/issues";
import { useCurrentMember } from "@multica/core/permissions";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { useT } from "../../i18n";
import { ChildDoneTimingSelect } from "../../issues/components/child-done-timing-select";
import { SystemWakeupInstructionDialog, useInstructionLabel } from "./system-wakeup-defaults";

/** The workspace's sub-issue rule, and whether the viewer may change it. */
function useChildDoneRule() {
  const wsId = useWorkspaceId();
  const { data: rules = [], isError } = useQuery(workspaceSystemWakeupsOptions(wsId));
  const { role } = useCurrentMember(wsId);
  return {
    rule: rules.find((candidate) => candidate.rule === "child_done"),
    isError,
    canManage: role === "owner" || role === "admin",
  };
}

/** Rules the platform follows by default, one click away in the page header. */
export function AutomationDefaultRules({
  open,
  onOpenChange,
  onShowCustomized,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Lists the issues that set their own rule. */
  onShowCustomized: () => void;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const { rule, isError, canManage } = useChildDoneRule();
  const update = useUpdateWorkspaceSystemWakeup(wsId);
  const instructionLabel = useInstructionLabel(canManage);
  const [editing, setEditing] = useState(false);
  const label = t(($) => $.automation.rules.title);
  return (
    <>
      <Popover open={open} onOpenChange={onOpenChange}>
        <PopoverTrigger
          render={
            <Button
              type="button"
              variant="ghost"
              size="sm"
              aria-label={label}
              className="h-7 min-w-7 shrink gap-1.5 whitespace-nowrap px-2 text-caption font-normal text-muted-foreground data-popup-open:bg-surface-selected data-popup-open:text-foreground"
            />
          }
        >
          <SlidersHorizontal aria-hidden="true" className="size-3.5" />
          <span className="hidden truncate @min-[680px]/header:inline">{label}</span>
        </PopoverTrigger>
        <PopoverContent align="end" sideOffset={6} className="w-[336px] gap-0 p-4">
          {rule ? (
            <>
              <PopoverTitle className="text-label font-medium text-foreground">
                {t(($) => $.wakeups.defaults.title)}
              </PopoverTitle>
              <ChildDoneTimingSelect
                setting={rule}
                label={t(($) => $.wakeups.defaults.title)}
                disabled={!canManage}
                pending={update.isPending}
                className="mt-2 w-full"
                onChange={(input) =>
                  void update
                    .mutateAsync({ rule: rule.rule, ...input })
                    .catch(() => toast.error(t(($) => $.wakeups.defaults.save_error)))
                }
              />
              <p className="mt-2 text-pretty text-caption leading-relaxed text-muted-foreground">
                {rule.timing === "delivered"
                  ? t(($) => $.wakeups.defaults.description_delivered)
                  : t(($) => $.wakeups.defaults.description)}
              </p>
              {!canManage && (
                <p className="mt-1.5 text-pretty text-caption leading-relaxed text-muted-foreground">
                  {t(($) => $.wakeups.defaults.admin_only)}
                </p>
              )}
              {rule.customized > 0 && (
                <button
                  type="button"
                  onClick={onShowCustomized}
                  className="mt-2 inline-flex items-start gap-1 rounded-xs text-left text-caption text-brand hover:underline focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {t(($) => $.wakeups.defaults.customized, { count: rule.customized })}
                  <ArrowRight aria-hidden="true" className="mt-0.5 size-3 shrink-0" />
                </button>
              )}
              <div className="mt-3 flex justify-end">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    onOpenChange(false);
                    setEditing(true);
                  }}
                >
                  {instructionLabel}
                </Button>
              </div>
            </>
          ) : (
            <p role={isError ? "alert" : "status"} className="text-caption text-muted-foreground">
              {isError ? t(($) => $.wakeups.defaults.load_error) : t(($) => $.automation.rules.loading)}
            </p>
          )}
        </PopoverContent>
      </Popover>
      {rule && (
        <SystemWakeupInstructionDialog rule={rule} canManage={canManage} open={editing} onOpenChange={setEditing} />
      )}
    </>
  );
}

/** One quiet line under the follow-ups: what the default does right now. */
export function AutomationDefaultRulesNote({ onOpen }: { onOpen: () => void }) {
  const { t } = useT("autopilots");
  const { rule, canManage } = useChildDoneRule();
  if (!rule) return null;
  return (
    <div className="mx-3 flex items-center justify-between gap-4 border-t border-surface-border/70 pt-4 text-caption text-muted-foreground">
      <span className="min-w-0 text-pretty">
        {!rule.enabled
          ? t(($) => $.automation.rules.child_done_off)
          : rule.timing === "delivered"
            ? t(($) => $.automation.rules.child_done_delivered)
            : t(($) => $.automation.rules.child_done_on)}
      </span>
      <button
        type="button"
        onClick={onOpen}
        className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-xs transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        {canManage ? t(($) => $.automation.rules.adjust) : t(($) => $.automation.rules.view)}
        <ArrowRight aria-hidden="true" className="size-3" />
      </button>
    </div>
  );
}
