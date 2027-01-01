"use client";

import type { IssueNotifyLevel, IssueSubscriberDelivery } from "@multica/core/types";
import { Bell, Settings2 } from "@multica/ui/icons";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { PillButton } from "../../common/pill-button";
import { useT } from "../../i18n";

export function IssueNotifyLevelPicker({
  value,
  onChange,
  disabled,
  delivery,
  onSettings,
}: {
  value: IssueNotifyLevel;
  onChange: (level: IssueNotifyLevel) => void;
  disabled?: boolean;
  delivery?: IssueSubscriberDelivery;
  onSettings?: () => void;
}) {
  const { t } = useT("issues");
  const { t: tSettings } = useT("settings");
  const title = t(($) => $.detail.notify_title);
  const inherited = delivery === "key_updates"
    ? t(($) => $.detail.key_updates_subscription_badge)
    : delivery === "delegated" ? t(($) => $.detail.delegated_subscription_badge) : title;
  const hint = delivery === "key_updates"
    ? t(($) => $.detail.key_updates_subscription_hint)
    : delivery === "delegated"
      ? t(($) => $.detail.delegated_subscription_hint)
      : t(($) => $.detail.notify_default_hint);
  const options = [
    ["default", t(($) => $.detail.notify_default), hint],
    ["all", t(($) => $.detail.key_updates_follow_all), t(($) => $.detail.notify_all_hint)],
    ["mentions", t(($) => $.detail.notify_mentions), t(($) => $.detail.notify_mentions_hint)],
    ["mute", t(($) => $.detail.notify_mute), t(($) => $.detail.notify_mute_hint)],
  ] as const;
  const label = value === "default"
    ? inherited
    : value === "all"
      ? tSettings(($) => $.notifications.others_issues.all)
      : options.find(([level]) => level === value)?.[1];

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<PillButton />}
        disabled={disabled}
        aria-label={label === title ? title : `${title} · ${label}`}
      >
        <Bell className="size-3.5 shrink-0" />
        <span className="truncate">{label}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-80 max-w-[calc(100vw-2rem)]">
        <DropdownMenuGroup>
          <DropdownMenuLabel>{title}</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={value}
            onValueChange={(next) => {
              const option = options.find(([level]) => level === next);
              if (option && option[0] !== value) onChange(option[0]);
            }}
          >
            {options.map(([level, name, hint]) => (
              <DropdownMenuRadioItem key={level} value={level} aria-label={name}>
                <span className="flex flex-col gap-0.5 whitespace-normal">
                  <span>{name}</span>
                  <span className="text-caption text-muted-foreground">{hint}</span>
                </span>
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuGroup>
        {onSettings && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={onSettings}>
              <Settings2 />
              {t(($) => $.detail.key_updates_settings)}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
