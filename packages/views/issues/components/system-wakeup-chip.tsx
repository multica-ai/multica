"use client";

import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Pencil } from "@multica/ui/icons";
import { BellToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { issueSystemWakeupsOptions, useUpdateIssueSystemWakeup } from "@multica/core/issues";
import { useWorkspacePaths } from "@multica/core/paths";
import type { SubIssueWait, SystemWakeup, SystemWakeupInput } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { wakeupsHref } from "../../autopilots/components/wakeups-tab";
import { useStatusLabel } from "../utils/status-label";
import { ChildDoneTimingSelect, useChildDoneSettingLabel } from "./child-done-timing-select";
import { useWakeupText } from "./wakeup-presentation";

const MAX_INSTRUCTION_BYTES = 4000;

/**
 * The platform's sub-issue wakeups, as chips beside the sub-issue heading.
 * A turned-off rule keeps a quiet chip so it can be turned back on.
 */
export function SystemWakeupChips({
  workspaceId,
  issueId,
  issueStatus = "backlog",
}: {
  workspaceId: string;
  issueId: string;
  issueStatus?: string;
}) {
  const { data: rules = [] } = useQuery(issueSystemWakeupsOptions(workspaceId, issueId));
  if (rules.length === 0) return null;
  return (
    <>
      {rules.map((rule) => (
        <SystemWakeupChip
          key={rule.rule}
          rule={rule}
          workspaceId={workspaceId}
          issueId={issueId}
          issueStatus={issueStatus}
        />
      ))}
    </>
  );
}

function SystemWakeupChip({
  rule,
  workspaceId,
  issueId,
  issueStatus,
}: {
  rule: SystemWakeup;
  workspaceId: string;
  issueId: string;
  issueStatus: string;
}) {
  const { t } = useT("issues");
  const statusLabel = useStatusLabel(workspaceId);
  const text = useWakeupText();
  const paths = useWorkspacePaths();
  const update = useUpdateIssueSystemWakeup(workspaceId, issueId);
  const settingLabel = useChildDoneSettingLabel();
  const delivered = rule.timing === "delivered";
  const title = delivered
    ? t(($) => $.wakeups.system.title_delivered)
    : rule.staged && rule.stage !== null
      ? t(($) => $.wakeups.system.title_stage, { stage: rule.stage })
      : t(($) => $.wakeups.system.title_all);
  const paused = rule.paused_reason
    ? t(($) => $.wakeups.system.paused, {
        reason: text.pausedReason({ paused_reason: rule.paused_reason, max_fires: null, fire_count: 0 }) ?? "",
      })
    : null;
  // Why an enabled rule will not wake anyone right now. A member assignee is
  // already named on the chip ("Notifies …").
  const blocked = rule.enabled && !paused
    ? rule.blocked === "backlog"
      ? t(($) => $.wakeups.system.blocked_backlog, { status: statusLabel(issueStatus) })
      : rule.blocked === "no_assignee"
        ? t(($) => $.wakeups.system.blocked_none)
        : null
    : null;
  const label = !rule.enabled
    ? t(($) => $.wakeups.system.chip_off)
    : !rule.target
      ? delivered
        ? t(($) => $.wakeups.system.chip_assignee_delivered)
        : t(($) => $.wakeups.system.chip_assignee)
      : rule.target.type === "member"
        ? delivered
          ? t(($) => $.wakeups.system.chip_notify_delivered, { name: rule.target.name })
          : t(($) => $.wakeups.system.chip_notify, { name: rule.target.name })
        : delivered
          ? t(($) => $.wakeups.system.chip_wake_delivered, { name: rule.target.name })
          : t(($) => $.wakeups.system.chip_wake, { name: rule.target.name });
  const save = (input: SystemWakeupInput) => update.mutateAsync({ rule: rule.rule, ...input });
  const waitingFor = (wait: SubIssueWait) =>
    wait.reason
      ? t(($) => $.wakeups.system.waiting_item, {
          id: wait.identifier,
          reason: t(($) => $.wakeups.system.waiting_reason[wait.reason as Exclude<SubIssueWait["reason"], "">]),
        })
      : wait.identifier;
  const waiting = delivered && rule.waiting_on ? rule.waiting_on.map(waitingFor) : rule.waiting;
  const undelivered = delivered ? (rule.undelivered ?? 0) : 0;
  const counts = { done: rule.total - rule.remaining - undelivered, total: rule.total };
  const progress: string[] = [];
  if (!delivered) progress.push(t(($) => $.wakeups.system.progress, counts));
  else if (rule.total > 0) progress.push(t(($) => $.wakeups.system.progress_delivered, counts));
  if (undelivered > 0) progress.push(t(($) => $.wakeups.system.undelivered, { count: undelivered }));
  if (waiting.length > 0) progress.push(t(($) => $.wakeups.system.waiting_on, { ids: waiting.join(", ") }));
  if (rule.not_started) progress.push(t(($) => $.wakeups.system.not_started, { count: rule.not_started }));
  return (
    <Popover>
      <PopoverTrigger
        render={
          <button
            type="button"
            aria-busy={update.isPending}
            className={cn(
              "inline-flex h-6 min-w-0 shrink items-center gap-1 rounded-md px-1.5 text-caption transition-colors hover:bg-accent/50 focus-visible:outline-2 focus-visible:outline-ring data-popup-open:bg-accent",
              paused ? "text-warning" : "text-muted-foreground",
            )}
          />
        }
      >
        <BellToggleIcon
          active={rule.enabled}
          className={cn("size-3.5 shrink-0", !rule.enabled && "text-faint-foreground")}
        />
        <span className="truncate">{label}</span>
      </PopoverTrigger>
      <PopoverContent align="start" className="max-h-[70dvh] w-80 max-w-[calc(100vw-2rem)] overflow-y-auto" keepMounted>
        <div className="flex items-start gap-2">
          <PopoverTitle className="flex-1">{title}</PopoverTitle>
          <SystemBadge />
        </div>
        {paused && <p className="break-words text-caption text-warning">{paused}</p>}
        {blocked && <p className="break-words text-caption text-muted-foreground">{blocked}</p>}
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-2 text-caption">
          <dt className="text-muted-foreground">{t(($) => $.wakeups.system.target_title)}</dt>
          <dd>
            {rule.target
              ? t(($) => $.wakeups.system.target_current, { name: rule.target.name })
              : t(($) => $.wakeups.system.target_none)}
          </dd>
          <dt className="text-muted-foreground">{t(($) => $.wakeups.system.progress_title)}</dt>
          <dd>{progress.join(" · ")}</dd>
          <dt className="text-muted-foreground">{t(($) => $.wakeups.system.skip_title)}</dt>
          <dd>{t(($) => $.wakeups.system.skip)}</dd>
          <dt className="text-muted-foreground">{t(($) => $.wakeups.source_title)}</dt>
          <dd>{t(($) => $.wakeups.system.source)}</dd>
        </dl>
        <InstructionEditor rule={rule} pending={update.isPending} onSave={save} />
        <div className="flex items-center gap-2 border-t border-border pt-3">
          <span className="flex-1 text-caption">{t(($) => $.wakeups.system.timing)}</span>
          <ChildDoneTimingSelect
            setting={rule}
            label={t(($) => $.wakeups.system.timing)}
            pending={update.isPending}
            onChange={(input) =>
              void save(input).catch(() => toast.error(t(($) => $.wakeups.system.save_error)))
            }
          />
        </div>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.wakeups.system.workspace_default, {
            value: settingLabel({ enabled: rule.workspace_default, timing: rule.workspace_timing }),
          })}{" "}
          <AppLink
            href={wakeupsHref(paths.autopilots())}
            className="rounded-xs font-medium text-brand hover:underline focus-visible:outline-2 focus-visible:outline-ring"
          >
            {t(($) => $.wakeups.system.default_change)}
          </AppLink>
        </p>
      </PopoverContent>
    </Popover>
  );
}

function SystemBadge() {
  const { t } = useT("issues");
  return (
    <span className="mt-px shrink-0 rounded-xs bg-muted px-1.5 text-micro font-medium text-muted-foreground">
      {t(($) => $.wakeups.system.badge)}
    </span>
  );
}

function InstructionEditor({
  rule,
  pending,
  onSave,
}: {
  rule: SystemWakeup;
  pending: boolean;
  onSave: (input: SystemWakeupInput) => Promise<unknown>;
}) {
  const { t } = useT("issues");
  const id = useId();
  const [editing, setEditing] = useState(false);
  const [value, setValue] = useState(rule.instruction);
  const [error, setError] = useState("");
  const label = t(($) => $.wakeups.system.instruction);
  if (!editing) {
    return (
      <div>
        <div className="flex items-center justify-between gap-2">
          <p className="text-caption font-medium">{label}</p>
          <IconButton
            variant="ghost"
            size="icon-xs"
            className="text-muted-foreground"
            label={t(($) => $.wakeups.system.instruction_edit)}
            onClick={() => {
              setValue(rule.instruction);
              setError("");
              setEditing(true);
            }}
          >
            <Pencil aria-hidden="true" />
          </IconButton>
        </div>
        {rule.instruction ? (
          <p className="whitespace-pre-wrap break-words text-caption">{rule.instruction}</p>
        ) : (
          <div className="text-caption text-muted-foreground">
            <p>{t(($) => $.wakeups.system.instruction_default)}</p>
            <TruncatedTooltip content={rule.default_instruction} focusable>
              <p className="mt-1 line-clamp-4 whitespace-pre-wrap break-words">
                {rule.default_instruction}
              </p>
            </TruncatedTooltip>
          </div>
        )}
      </div>
    );
  }
  return (
    <form
      className="space-y-2"
      onSubmit={async (event) => {
        event.preventDefault();
        const instruction = value.trim();
        if (new TextEncoder().encode(instruction).length > MAX_INSTRUCTION_BYTES) {
          setError(t(($) => $.wakeups.system.instruction_invalid));
          return;
        }
        try {
          await onSave({ enabled: rule.enabled, instruction });
          setEditing(false);
        } catch (err) {
          setError(
            err instanceof ApiError && err.status === 403
              ? t(($) => $.wakeups.system.instruction_denied)
              : t(($) => $.wakeups.system.save_error),
          );
        }
      }}
    >
      <label htmlFor={id} className="text-caption font-medium">
        {label}
      </label>
      <Textarea
        id={id}
        rows={5}
        value={value}
        placeholder={rule.default_instruction || t(($) => $.wakeups.system.instruction_placeholder)}
        className="resize-y text-base md:text-caption"
        disabled={pending}
        aria-invalid={!!error}
        aria-describedby={error ? `${id}-error` : undefined}
        onChange={(event) => {
          setValue(event.target.value);
          setError("");
        }}
        onKeyDown={(event) => {
          if ((event.metaKey || event.ctrlKey) && event.key === "Enter" && !isImeComposing(event)) {
            event.preventDefault();
            event.currentTarget.form?.requestSubmit();
          }
        }}
      />
      {error && (
        <p id={`${id}-error`} role="alert" className="text-caption text-destructive">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="ghost" size="sm" disabled={pending} onClick={() => setEditing(false)}>
          {t(($) => $.wakeups.instruction_cancel)}
        </Button>
        <Button type="submit" size="sm" disabled={pending || value.trim() === rule.instruction}>
          {t(($) => (pending ? $.wakeups.instruction_saving : $.wakeups.instruction_save))}
        </Button>
      </div>
    </form>
  );
}
