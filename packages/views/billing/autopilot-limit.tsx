"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { autopilotQuotaUsageOptions } from "@multica/core/autopilots/queries";
import {
  AUTOPILOT_LIMIT_TRIGGER_SOURCE,
  autopilotLimitStatus,
  billingAvailabilityOptions,
  capturePaywallSeen,
  resolveAutopilotLimitOffer,
  workspaceSubscriptionSummaryOptions,
  type AutopilotLimitAction,
  type AutopilotLimitOffer,
  type AutopilotLimitStatus,
} from "@multica/core/billing";
import { useFeatureEnabled } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { useWorkspacePaths } from "@multica/core/paths";
import type { AutopilotQuotaUsage, WorkspaceSubscriptionSummary } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Gauge, Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";
import { useNavigation } from "../navigation";
import { AutopilotAddonDialog } from "./autopilot-addon-dialog";
import { LAUNCH_TRIAL_DAYS, useStartTrialAction } from "./launch-offer";

/**
 * What the limit surfaces may offer right now:
 * - `checking`: the plan is still being read.
 * - `failed`: it could not be read; offer a retry.
 * - `no_billing`: this deployment sells no plans, so only the reset helps.
 * - `ready`: `offer` says what the reader can do, null when an admin must act.
 */
type Recovery =
  | { kind: "checking" }
  | { kind: "failed" }
  | { kind: "no_billing" }
  | { kind: "ready"; offer: AutopilotLimitOffer | null };

export interface AutopilotLimit {
  /** The usage has not answered yet, so `status` is not known for good. */
  loading: boolean;
  status: AutopilotLimitStatus;
  usage: AutopilotQuotaUsage | undefined;
  summary: WorkspaceSubscriptionSummary | null | undefined;
  recovery: Recovery;
  /** The trial is starting: buttons stay as they are until its limit applies. */
  startingTrial: boolean;
  startTrial: () => Promise<void>;
  retry: () => void;
}

/**
 * The workspace's autopilot allowance and the way out of a used-up one, shared
 * by the inbox notice and the Autopilots page.
 *
 * `assumeReached` is for a surface that exists because a run was refused: it
 * offers a way out even when the usage itself cannot be read.
 */
export function useAutopilotLimit(
  wsId: string,
  { assumeReached = false }: { assumeReached?: boolean } = {},
): AutopilotLimit {
  const usageQuery = useQuery(autopilotQuotaUsageOptions(wsId));
  const usage = usageQuery.data;
  const billingEnabled = useFeatureEnabled(BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG, false);
  // Kept with the workspace it is about: a page can switch workspaces in place.
  const [trialStartedIn, setTrialStartedIn] = useState<string | null>(null);
  const [trialRefusedIn, setTrialRefusedIn] = useState<string | null>(null);
  const [frozenOffer, setFrozenOffer] = useState<AutopilotLimitOffer | null>(null);

  const reportedStatus = autopilotLimitStatus(usage);
  const blocked =
    reportedStatus === "reached" || (assumeReached && reportedStatus === "unknown");

  // A window open since before billing launched still has the switch off:
  // confirm it before saying there is nothing to buy.
  const availabilityQuery = useQuery({
    ...billingAvailabilityOptions(),
    enabled: blocked && !billingEnabled,
  });
  const summaryQuery = useQuery({
    ...workspaceSubscriptionSummaryOptions(wsId),
    enabled: (blocked || assumeReached) && billingEnabled && wsId.length > 0,
  });
  const summary = summaryQuery.data;

  // The trial's limit is in the summary at once, while the usage read may
  // still carry the previous one for up to a minute. Runs are already admitted
  // then: the server re-reads the limit before it refuses one.
  const trialLimit = summary?.entitlement.limits.autopilotRuns.limit ?? null;
  const trialApplies =
    trialStartedIn === wsId &&
    summary?.trial?.state === "active" &&
    typeof usage?.total === "number" &&
    trialLimit !== null &&
    usage.total < trialLimit;
  const status: AutopilotLimitStatus = trialApplies ? "available" : reportedStatus;

  let recovery: Recovery;
  if (frozenOffer) {
    recovery = { kind: "ready", offer: frozenOffer };
  } else if (!billingEnabled) {
    recovery = availabilityQuery.isFetching
      ? { kind: "checking" }
      : { kind: availabilityQuery.isError ? "failed" : "no_billing" };
  } else if (summary) {
    // A refused trial is not offered again, even if the summary is still stale.
    const known = trialRefusedIn === wsId
      ? { ...summary, availableActions: { ...summary.availableActions, startTrial: false } }
      : summary;
    recovery = {
      kind: "ready",
      offer: resolveAutopilotLimitOffer(known, usage?.total ?? null),
    };
  } else {
    recovery = { kind: summaryQuery.isFetching ? "checking" : "failed" };
  }

  const { start } = useStartTrialAction(wsId, AUTOPILOT_LIMIT_TRIGGER_SOURCE);
  const startTrial = async () => {
    if (frozenOffer || recovery.kind !== "ready" || !recovery.offer) return;
    setFrozenOffer(recovery.offer);
    try {
      const result = await start();
      if (result === "started") setTrialStartedIn(wsId);
      if (result === "unavailable") setTrialRefusedIn(wsId);
      if (result !== "failed") await usageQuery.refetch();
    } finally {
      setFrozenOffer(null);
    }
  };

  const settled = blocked && !usageQuery.isPending && recovery.kind !== "checking";
  const trackedRef = useRef<string | null>(null);
  useEffect(() => {
    if (!settled || trackedRef.current === wsId) return;
    trackedRef.current = wsId;
    capturePaywallSeen({
      workspaceId: wsId,
      gate: "autopilot_runs",
      mode: "enforce",
      state: "reached",
      plan: summary?.entitlement.plan,
      humanMembers: summary?.humanMembers,
      triggerSource: AUTOPILOT_LIMIT_TRIGGER_SOURCE,
    });
  }, [settled, summary?.entitlement.plan, summary?.humanMembers, wsId]);

  return {
    loading: usageQuery.isPending,
    status,
    usage,
    summary,
    recovery,
    startingTrial: frozenOffer !== null,
    startTrial,
    retry: () => {
      void (billingEnabled ? summaryQuery.refetch() : availabilityQuery.refetch());
    },
  };
}

/** The day an allowance resets, in the reader's time zone, or "" if unknown. */
export function useFormatLimitDate() {
  const locale = useLocale();
  return (value: string | null | undefined): string => {
    const date = value ? new Date(value) : null;
    if (!date || Number.isNaN(date.getTime())) return "";
    return new Intl.DateTimeFormat(locale, { month: "short", day: "numeric" }).format(date);
  };
}

/**
 * The buttons that lift the limit for this reader. The notice leads with the
 * primary action and explains it; the page banner is one line, primary last.
 */
export function AutopilotLimitActions({
  wsId,
  limit,
  variant,
}: {
  wsId: string;
  limit: AutopilotLimit;
  variant: "notice" | "banner";
}) {
  const { t } = useT("billing");
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const [addonOpen, setAddonOpen] = useState(false);
  const { recovery, startingTrial } = limit;
  const banner = variant === "banner";

  if (limit.loading || recovery.kind === "checking") {
    return <Skeleton className={cn("h-7 w-40", !banner && "mt-6")} />;
  }
  if (recovery.kind === "no_billing") return null;
  if (recovery.kind === "failed") {
    return (
      <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-2", !banner && "mt-6")}>
        <span className="text-label text-muted-foreground">
          {t(($) => $.autopilot_limit.check_failed)}
        </span>
        <Button type="button" size="sm" variant="outline" onClick={limit.retry}>
          {t(($) => $.workspace.actions.retry)}
        </Button>
      </div>
    );
  }
  if (!recovery.offer) {
    return (
      <p className={cn("text-label text-muted-foreground", !banner && "mt-4")}>
        {t(($) => $.autopilot_limit.admins_notified)}
      </p>
    );
  }

  const upgradeTo = (plan: "pro" | "business") =>
    t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan[plan]) });
  const label: Record<AutopilotLimitAction, string> = {
    start_trial: banner
      ? t(($) => $.storage_limit.start_trial, { count: LAUNCH_TRIAL_DAYS })
      : t(($) => $.launch.trial_title, { count: LAUNCH_TRIAL_DAYS }),
    upgrade_pro: upgradeTo("pro"),
    upgrade_business: upgradeTo("business"),
    subscribe_business: t(($) => $.autopilot_limit.subscribe_business),
    buy_runs: t(($) => $.autopilot_limit.buy_runs),
    view_plans: t(($) => $.paid_feature.view_plans),
    manage_billing: t(($) => $.workspace.actions.manage),
  };
  const openBilling = (upgrade?: "pro" | "business") =>
    navigation.push(
      `${paths.settings()}?tab=billing&from=${AUTOPILOT_LIMIT_TRIGGER_SOURCE}${
        upgrade ? `&upgrade=${upgrade}` : ""
      }`,
    );
  const run = (action: AutopilotLimitAction) => {
    switch (action) {
      case "start_trial":
        void limit.startTrial();
        return;
      case "buy_runs":
        setAddonOpen(true);
        return;
      case "upgrade_pro":
        openBilling("pro");
        return;
      case "upgrade_business":
      case "subscribe_business":
        openBilling("business");
        return;
      case "view_plans":
      case "manage_billing":
        openBilling();
    }
  };
  const { primary, secondary } = recovery.offer;
  const primaryButton = (
    <Button type="button" size="sm" disabled={startingTrial} onClick={() => run(primary)}>
      {startingTrial ? (
        <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden />
      ) : null}
      {label[primary]}
    </Button>
  );
  const secondaryButton = secondary ? (
    <Button
      type="button"
      size="sm"
      variant={banner ? "ghost" : "outline"}
      disabled={startingTrial}
      onClick={() => run(secondary)}
    >
      {label[secondary]}
    </Button>
  ) : null;
  const note =
    primary === "start_trial"
      ? t(($) => $.autopilot_limit.trial_note)
      : primary === "subscribe_business"
        ? t(($) => $.autopilot_limit.subscribe_note)
        : null;

  return (
    <>
      <div className={cn("flex flex-wrap items-center gap-2", banner ? "ml-auto" : "mt-6")}>
        {banner ? secondaryButton : primaryButton}
        {banner ? primaryButton : secondaryButton}
      </div>
      {!banner && note ? (
        <p className="mt-2 text-label text-muted-foreground">{note}</p>
      ) : null}
      {addonOpen ? (
        <AutopilotAddonDialog
          wsId={wsId}
          open={addonOpen}
          onOpenChange={setAddonOpen}
          triggerSource={AUTOPILOT_LIMIT_TRIGGER_SOURCE}
        />
      ) : null}
    </>
  );
}

/** Above the Autopilots list while the allowance is used up. */
export function AutopilotLimitBanner({ wsId, limit }: { wsId: string; limit: AutopilotLimit }) {
  const { t } = useT("billing");
  const locale = useLocale();
  const formatDate = useFormatLimitDate();
  if (limit.status !== "reached") return null;
  const runs = limit.usage?.limit;
  const date = formatDate(limit.usage?.reset_at);
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b bg-muted/40 px-4 py-2"
    >
      <Gauge className="size-4 shrink-0 text-warning" aria-hidden />
      <p className="min-w-0 flex-1 basis-64 text-body text-pretty tabular-nums">
        {typeof runs === "number"
          ? t(($) => $.autopilot_limit.stopped, {
              limit: new Intl.NumberFormat(locale).format(runs),
            })
          : t(($) => $.autopilot_limit.stopped_no_figures)}{" "}
        <span className="text-muted-foreground">
          {date
            ? t(($) => $.autopilot_limit.resumes, { date })
            : t(($) => $.autopilot_limit.manual_runs)}
        </span>
      </p>
      <AutopilotLimitActions wsId={wsId} limit={limit} variant="banner" />
    </div>
  );
}
