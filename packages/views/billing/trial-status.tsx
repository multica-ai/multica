"use client";

import { Clock, Hourglass } from "@multica/ui/icons";
import { useWorkspaceTrial } from "@multica/core/billing";
import { useFeatureEnabled } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { BOTTOM_BAR_ITEM_CLASS } from "../layout/bottom-bar-styles";
import { RAIL_ICON_BUTTON_CLASS } from "../layout/rail-styles";

/**
 * The trial's place in the status bar (MUL-9485): a countdown while the
 * Business trial runs, a warning for its last three days, and an upgrade
 * entry for a week after it ends. Members, admins and owners see it and it
 * opens Billing; only owners and admins, who can upgrade, are asked to. Guests
 * have no Billing, so the trial is not read for them. `iconOnly` fits it to the
 * icon rail, with the text in a tooltip.
 */
export function TrialStatus({ wsId, iconOnly = false }: { wsId: string; iconOnly?: boolean }) {
  const { t } = useT("billing");
  const paths = useWorkspacePaths();
  const flagEnabled = useFeatureEnabled(BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG, false);
  const { role } = useCurrentMember(wsId);
  const trial = useWorkspaceTrial(wsId, flagEnabled && role !== null && role !== "guest");
  const isManager = role === "owner" || role === "admin";
  const href = `${paths.settings()}?tab=billing`;

  const active = trial.kind === "active";
  // Past the end on this clock, but Cloud has not confirmed it: the workspace
  // may have subscribed, so say it is ending rather than that it is on Free.
  const ending = trial.kind === "ended" && !trial.confirmed;
  if (!active && !ending && !(trial.kind === "ended" && trial.recent)) return null;

  const warning = ending || (active && trial.warning);
  const Icon = active && !trial.warning ? Clock : Hourglass;
  const label = active
    ? t(($) => $.trial.status.active_label, { count: trial.daysLeft })
    : ending
      ? t(($) => $.trial.status.ending_label)
      : isManager
        ? t(($) => $.trial.status.ended_label)
        : t(($) => $.trial.status.ended_member_label);
  const link = {
    href,
    "data-slot": "trial-status",
    "data-warning": warning ? "" : undefined,
    "aria-label": label,
  };

  if (iconOnly) {
    return (
      <TooltipHint label={label} side="right" delay={0}>
        <AppLink
          {...link}
          className={cn(
            RAIL_ICON_BUTTON_CLASS,
            warning
              ? "text-warning hover:text-warning"
              : active && "text-brand hover:text-brand",
          )}
        >
          <Icon aria-hidden="true" />
        </AppLink>
      </TooltipHint>
    );
  }

  return (
    <AppLink
      {...link}
      className={cn(
        BOTTOM_BAR_ITEM_CLASS,
        warning
          ? "bg-warning/10 text-warning hover:bg-warning/15 hover:text-warning"
          : active && "bg-brand/10 text-brand hover:bg-brand/15 hover:text-brand",
      )}
    >
      {(active || ending) && <Icon aria-hidden="true" />}
      <span className="font-medium text-foreground">
        {active || ending ? t(($) => $.trial.status.active) : t(($) => $.trial.status.free)}
      </span>
      {active && (
        <span className="truncate tabular-nums">
          {t(($) => $.trial.status.days_left, { count: trial.daysLeft })}
        </span>
      )}
      {ending && <span className="truncate">{t(($) => $.trial.status.ending)}</span>}
      {!active && !ending && isManager && <span>{t(($) => $.trial.status.upgrade)}</span>}
    </AppLink>
  );
}
