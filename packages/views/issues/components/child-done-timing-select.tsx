"use client";

import type { SubIssueWakeTiming, SystemWakeupInput } from "@multica/core/types";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { useT } from "../../i18n";

type Choice = SubIssueWakeTiming | "off";

interface ChildDoneSetting {
  enabled: boolean;
  /** Missing on a server that only wakes on closing and rejects a timing. */
  timing?: SubIssueWakeTiming;
}

/** What one of the rule's settings is called: when it wakes, or that it doesn't. */
export function useChildDoneSettingLabel(): (setting: ChildDoneSetting) => string {
  const labels = useChoiceLabels();
  return (setting) => labels[choiceOf(setting)];
}

/** When the sub-issue rule wakes the parent's assignee, for one issue or the workspace. */
export function ChildDoneTimingSelect({
  setting,
  label,
  disabled,
  pending,
  className,
  onChange,
}: {
  setting: ChildDoneSetting;
  label: string;
  disabled?: boolean;
  pending?: boolean;
  className?: string;
  onChange: (input: SystemWakeupInput) => void;
}) {
  const { t } = useT("issues");
  const labels = useChoiceLabels();
  const choice = choiceOf(setting);
  const choices: Choice[] = setting.timing ? ["delivered", "closed", "off"] : ["closed", "off"];
  const hints: Partial<Record<Choice, string>> = {
    delivered: t(($) => $.wakeups.system.timing_delivered_hint),
    closed: t(($) => $.wakeups.system.timing_closed_hint),
  };
  return (
    <Select
      items={choices.map((value) => ({ value, label: labels[value] }))}
      value={choice}
      disabled={disabled || pending}
      onValueChange={(next) => {
        if (!next || next === choice) return;
        if (next === "off") onChange({ enabled: false });
        else onChange(setting.timing ? { enabled: true, timing: next } : { enabled: true });
      }}
    >
      <SelectTrigger size="sm" className={className} aria-label={label} aria-busy={pending || undefined}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent align="end" alignItemWithTrigger={false} className="w-auto min-w-(--anchor-width) max-w-72">
        {choices.map((value) => (
          <SelectItem key={value} value={value} aria-label={labels[value]}>
            <span className="grid gap-0.5 whitespace-normal">
              <span>{labels[value]}</span>
              {hints[value] && (
                <span className="text-pretty text-caption text-muted-foreground">{hints[value]}</span>
              )}
            </span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

function choiceOf(setting: ChildDoneSetting): Choice {
  return setting.enabled ? (setting.timing ?? "closed") : "off";
}

function useChoiceLabels(): Record<Choice, string> {
  const { t } = useT("issues");
  return {
    delivered: t(($) => $.wakeups.system.timing_delivered),
    closed: t(($) => $.wakeups.system.timing_closed),
    off: t(($) => $.wakeups.system.timing_off),
  };
}
