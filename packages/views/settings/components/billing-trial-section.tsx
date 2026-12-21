"use client";

import { Sparkles } from "@multica/ui/icons";
import type { WorkspaceTrialView } from "@multica/core/billing/trial";
import { useCurrentWorkspace } from "@multica/core/paths";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { useLocale, useT } from "../../i18n";
import { LAUNCH_TRIAL_DAYS, useStartTrialAction } from "../../billing/launch-offer";
import { SettingsCard, SettingsSection } from "./settings-layout";

function formatDate(value: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(
    new Date(value),
  );
}

/**
 * Banners for the non-active states of the no-card trial (MUL-9485):
 * - Once Cloud confirms a trial ended, points managers to the plans below (or
 *   members to an admin).
 * - For a workspace that predates automatic trials and may still start one,
 *   offers the one-click trial card.
 *
 * The active trial itself lives inside `BillingPlanCard` so plan status,
 * countdown, and feature rules stay in one card.
 */
export function BillingTrialNotice({
  trial,
  canStartTrial,
  canChoosePlan,
}: {
  trial: WorkspaceTrialView;
  canStartTrial: boolean;
  canChoosePlan: boolean;
}) {
  const { t } = useT("billing");
  const locale = useLocale();

  if (trial.kind === "ended") {
    // Only Cloud's word ends the trial here; this clock alone does not.
    if (!trial.confirmed) return null;
    const date = formatDate(trial.endsAt, locale);
    return (
      <Alert data-slot="billing-trial-ended">
        <Sparkles />
        <AlertTitle>{t(($) => $.trial.card.ended_title)}</AlertTitle>
        <AlertDescription>
          {canChoosePlan
            ? t(($) => $.trial.card.ended_description, { date })
            : t(($) => $.trial.card.ended_description_member, { date })}
        </AlertDescription>
      </Alert>
    );
  }

  if (trial.kind === "none" && canStartTrial) {
    return <StartTrialCard />;
  }

  return null;
}

/** Where the launch offer stays available after its popup was dismissed. */
function StartTrialCard() {
  const { t } = useT("billing");
  const wsId = useCurrentWorkspace()?.id ?? "";
  const { start, isPending } = useStartTrialAction(wsId);
  return (
    <SettingsSection title={t(($) => $.trial.card.title)}>
      <SettingsCard>
        <div
          className="flex flex-wrap items-start justify-between gap-3 p-4 sm:p-5"
          data-slot="billing-start-trial"
        >
          <div className="flex min-w-0 items-start gap-3">
            <Sparkles
              aria-hidden="true"
              className="mt-0.5 size-4 shrink-0 text-brand"
            />
            <div className="min-w-0 space-y-1">
              <h3 className="text-title-sm font-semibold">
                {t(($) => $.launch.card_title)}
              </h3>
              <p className="max-w-[65ch] text-body text-muted-foreground">
                {t(($) => $.launch.card_description, {
                  count: LAUNCH_TRIAL_DAYS,
                })}
              </p>
            </div>
          </div>
          <Button
            size="sm"
            className="shrink-0"
            disabled={isPending || !wsId}
            onClick={() => void start()}
          >
            {t(($) => $.launch.start)}
          </Button>
        </div>
      </SettingsCard>
    </SettingsSection>
  );
}
