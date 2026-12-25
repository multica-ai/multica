"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Bot, Hourglass, Lock, Users } from "@multica/ui/icons";
import { autopilotQuotaUsageOptions } from "@multica/core/autopilots";
import {
  hasSeenTrialNotice,
  planMonthlyTotalMinorAmount,
  planTotalMinorAmount,
  recommendedFeaturedPlan,
  trialNoticeKey,
  useTrialNoticeStore,
  useWorkspaceTrial,
  workspaceFeaturesOptions,
  workspaceSubscriptionPricesOptions,
  workspaceSubscriptionSummaryOptions,
  type TrialNotice,
  type WorkspaceTrialView,
} from "@multica/core/billing";
import { useChatStore } from "@multica/core/chat";
import { useFeatureEnabled } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { isWorkspaceMulticaV1Enabled } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { SETUP_DIALOG, useSessionPromptStore } from "@multica/core/session-prompt";
import { Button } from "@multica/ui/components/ui/button";
import {
  CORNER_NOTICE_WIDTH_CLASS,
  CornerNoticeCard,
  useCornerNoticeStackSlot,
} from "@multica/ui/components/ui/corner-notice";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import { isFloatingChatRouteSuppressed } from "../chat/floating-chat-visibility";
import { useLocale, useT } from "../i18n";
import { useNavigation } from "../navigation";
import { formatStripeMinorAmount } from "../settings/components/billing-format";
import { resolveSettingsLocation } from "../settings/components/settings-navigation";
import { FirstResultDialog, useFirstResult } from "./first-result-dialog";
import { LaunchOfferDialog } from "./launch-offer";

type ActiveTrial = Extract<WorkspaceTrialView, { kind: "active" }>;
type EndedTrial = Extract<WorkspaceTrialView, { kind: "ended" }>;

function useNoticeSeen(
  wsId: string,
  endsAt: number,
  notice: TrialNotice,
  userId?: string | null,
) {
  const key = trialNoticeKey(wsId, endsAt, notice, userId);
  const seen = useTrialNoticeStore((s) => hasSeenTrialNotice(s.seen, wsId, endsAt, notice, userId));
  const markSeenKey = useTrialNoticeStore((s) => s.markSeen);
  const markSeen = useCallback(() => markSeenKey(key), [key, markSeenKey]);
  return [seen, markSeen] as const;
}

function formatDate(value: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(new Date(value));
}

/**
 * The trial's one-time notices (MUL-9485), mounted at the top of the content
 * column so the reminder banner pushes the page down instead of covering it:
 *
 * - day 1: a welcome card in the corner, for everyone;
 * - halfway, three days left and the last day: a dismissible banner for
 *   owners and admins;
 * - after Cloud confirms the end: a dialog for owners and admins, a toast for
 *   members.
 *
 * A workspace that predates automatic trials and has never had one gets the
 * launch offer instead, for owners and admins.
 *
 * Each shows once per device. Nothing here decides access; the server does.
 */
export function WorkspaceTrialNotices() {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const enabled = useFeatureEnabled(BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG, false);
  const { userId, role, isLoading } = useCurrentMember(wsId);
  // Guests have no Billing and the server refuses them the summary.
  const trial = useWorkspaceTrial(wsId, enabled && role !== null && role !== "guest");
  const isManager = role === "owner" || role === "admin";
  const firstResult = useFirstResult(trial.kind === "active" && isManager);
  const setupOpen = useSessionPromptStore((s) => s.activeDialogs.includes(SETUP_DIALOG));
  if (setupOpen) return null;
  // Who sees what depends on the role, and the notices are recorded as seen
  // per device: wait until the role is known rather than guess "member".
  if (!wsId || isLoading || role === null) return null;
  if (trial.kind === "none") {
    // Keyed by workspace + user: a desktop window switches workspaces without
    // remounting, and each workspace decides on its own offer.
    return enabled && isManager ? (
      <LaunchOfferDialog key={`${wsId}:${userId ?? ""}`} wsId={wsId} userId={userId} />
    ) : null;
  }

  if (trial.kind === "active") {
    return (
      <>
        {isManager && trial.reminder !== null ? (
          <TrialReminderBanner
            key={`${wsId}:${trial.endsAt}:${trial.reminder}`}
            wsId={wsId}
            userId={userId}
            trial={trial}
          />
        ) : null}
        {firstResult === "accepted" ? (
          <FirstResultDialog
            key={`${wsId}:${trial.endsAt}:first-result`}
            wsId={wsId}
            userId={userId}
            endsAt={trial.endsAt}
          />
        ) : null}
        {/* In Multica 1.0 the guided project ends with this news, once there is a result to weigh it
            by, and people who were invited are not greeted with a plan they do not manage. */}
        {trial.day === 1 && firstResult === "none" && (isManager || !isWorkspaceMulticaV1Enabled(workspace)) ? (
          <TrialWelcomeCard key={`${wsId}:${trial.endsAt}`} wsId={wsId} userId={userId} trial={trial} />
        ) : null}
      </>
    );
  }
  // Announce the downgrade only once Cloud confirms it: when this clock
  // passes the end, the workspace may already have subscribed elsewhere.
  if (!trial.recent || !trial.confirmed) return null;
  if (!isManager) return <TrialEndedToast wsId={wsId} userId={userId} trial={trial} />;
  // The dialog lists what is restricted now; until the end has settled, the
  // server may still answer with the trial's Business policy.
  return trial.settled ? (
    <TrialEndedDialog key={`${wsId}:${trial.endsAt}`} wsId={wsId} userId={userId} trial={trial} />
  ) : null;
}

function useOpenBilling() {
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  return (query = "") => navigation.push(`${paths.settings()}?tab=billing${query}`);
}

function TrialReminderBanner({
  wsId,
  userId,
  trial,
}: {
  wsId: string;
  userId?: string | null;
  trial: ActiveTrial;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const reminder = trial.reminder ?? 7;
  const [seen, markSeen] = useNoticeSeen(wsId, trial.endsAt, `reminder:${reminder}`, userId);
  const openBilling = useOpenBilling();
  if (seen) return null;

  const title =
    reminder === 7
      ? t(($) => $.trial.reminder.halfway_title, { count: trial.daysLeft })
      : reminder === 3
        ? t(($) => $.trial.reminder.days_left_title, { count: trial.daysLeft })
        : t(($) => $.trial.reminder.last_day_title);

  return (
    <section
      role="status"
      data-slot="trial-reminder"
      className="mx-3 mt-3 flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 rounded-lg bg-warning/10 px-4 py-3 ring-1 ring-warning/30"
    >
      <Hourglass aria-hidden="true" className="size-4 shrink-0 text-warning" />
      <p className="min-w-0 flex-1 text-body">
        <span className="font-semibold">{title}</span>{" "}
        <span className="text-muted-foreground">
          {t(($) => $.trial.reminder.body, { date: formatDate(trial.endsAt, locale) })}
        </span>
      </p>
      <div className="flex shrink-0 items-center gap-2">
        <Button variant="ghost" size="sm" onClick={markSeen}>
          {t(($) => $.trial.reminder.later)}
        </Button>
        <Button
          size="sm"
          onClick={() => {
            markSeen();
            openBilling();
          }}
        >
          {t(($) => $.trial.reminder.choose_plan)}
        </Button>
      </div>
    </section>
  );
}

function TrialWelcomeCard({
  wsId,
  userId,
  trial,
}: {
  wsId: string;
  userId?: string | null;
  trial: ActiveTrial;
}) {
  const { t } = useT("billing");
  const titleId = useId();
  const cardRef = useRef<HTMLElement>(null);
  const [seen, markSeen] = useNoticeSeen(wsId, trial.endsAt, "welcome", userId);
  const openBilling = useOpenBilling();
  const chatOpen = useChatStore((s) => s.isOpen);
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname, searchParams } = useNavigation();
  const paths = useWorkspacePaths();
  const corner = useSessionPromptStore((s) => s.corner);
  const cornerStack = useSessionPromptStore((s) => s.cornerStack);
  const updatePending = useSessionPromptStore((s) => s.updatePending);
  const updateExiting = useSessionPromptStore((s) => s.updateExiting);
  const launcherVisible =
    floatingChatEnabled && !chatOpen && !isFloatingChatRouteSuppressed(pathname, paths.chat());
  // Billing opens with the trial's own section, and its plan buttons sit under this corner.
  const onBilling =
    pathname === paths.settings() && resolveSettingsLocation(searchParams).tab === "billing";

  // Join the corner notice stack whenever eligible (stacks behind higher-priority
  // update cards once mounted, yields to What's New); release once seen or unmounted.
  useEffect(() => {
    const store = useSessionPromptStore.getState();
    if (seen) store.releaseCorner("trial");
    else if (store.canClaimCorner("trial")) store.claimCorner("trial");
  }, [corner, cornerStack, seen, updatePending, updateExiting]);
  useEffect(() => () => useSessionPromptStore.getState().releaseCorner("trial"), []);

  const inStack =
    corner !== null &&
    corner !== "whats-new" &&
    (corner === "trial" || cornerStack.includes("trial"));
  const visible = !seen && inStack && !chatOpen && !onBilling;
  const stackSlot = useCornerNoticeStackSlot("trial", 1, cardRef, visible);

  // Another exclusive card holds the corner, the chat window covers it, or Billing needs it clear.
  if (!visible) return null;

  return (
    <section
      ref={cardRef}
      aria-labelledby={titleId}
      aria-live={stackSlot.isFront ? "polite" : undefined}
      aria-hidden={!stackSlot.isFront || undefined}
      inert={!stackSlot.isFront ? true : undefined}
      data-slot="trial-welcome"
      data-depth={stackSlot.depth}
      style={stackSlot.style}
      className={cn(
        "mc-notice-stack-card absolute right-[var(--chat-launcher-inset)]",
        CORNER_NOTICE_WIDTH_CLASS,
        stackSlot.isFront
          ? "animate-in fade-in-0 slide-in-from-bottom-2 duration-200 ease-ui-out motion-reduce:animate-none"
          : "animate-in fade-in-0 duration-200 ease-ui-out motion-reduce:animate-none",
        launcherVisible ? "above-chat-launcher" : "bottom-[var(--chat-launcher-inset)]",
      )}
    >
      <CornerNoticeCard
        badge={t(($) => $.trial.status.active)}
        badgeTone="brand"
        pattern="grid"
        titleId={titleId}
        title={t(($) => $.trial.welcome.title, { count: trial.totalDays })}
        body={t(($) => $.trial.welcome.body)}
        closeLabel={t(($) => $.trial.welcome.close)}
        onClose={markSeen}
        footerActions={
          <Button
            variant="outline"
            size="sm"
            className="mc-toast-btn border-0 text-caption"
            onClick={() => {
              markSeen();
              openBilling();
            }}
          >
            {t(($) => $.trial.welcome.action)}
          </Button>
        }
      />
    </section>
  );
}

/**
 * Lists only what is restricted right now. While limits are still observed
 * rather than enforced, the end of the trial blocks nothing, and the dialog
 * must not say otherwise.
 */
function TrialEndedDialog({
  wsId,
  userId,
  trial,
}: {
  wsId: string;
  userId?: string | null;
  trial: EndedTrial;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const workspaceName = useCurrentWorkspace()?.name ?? "";
  const [seen, markSeen] = useNoticeSeen(wsId, trial.endsAt, "ended", userId);
  const openBilling = useOpenBilling();
  // Read both again on mount and use only answers received after the end
  // settled, so a cached Business answer never leaves a restriction out. The
  // host renders this only once settled, so settledAt is set.
  const settledAt = trial.settledAt ?? Number.POSITIVE_INFINITY;
  const featuresQuery = useQuery({
    ...workspaceFeaturesOptions(wsId),
    enabled: !seen,
    refetchOnMount: "always",
  });
  const usageQuery = useQuery({
    ...autopilotQuotaUsageOptions(wsId),
    enabled: !seen,
    refetchOnMount: "always",
  });
  const summaryQuery = useQuery({
    ...workspaceSubscriptionSummaryOptions(wsId),
    enabled: !seen,
  });
  const pricesQuery = useQuery({
    ...workspaceSubscriptionPricesOptions(wsId),
    enabled: !seen,
  });
  const current = (query: { isPending: boolean; dataUpdatedAt: number }) =>
    !query.isPending && query.dataUpdatedAt >= settledAt;
  // Cloud has confirmed the downgrade; the details only add to it. A detail
  // read that failed does not hold the dialog back: it opens without that
  // line, which appears if a later read succeeds while it is open.
  const answered = (query: {
    isPending: boolean;
    isError: boolean;
    isFetching: boolean;
    dataUpdatedAt: number;
  }) => current(query) || (query.isError && !query.isFetching);
  const ready = answered(featuresQuery) && answered(usageQuery);
  // Once open, it stays open while a detail read retries (on refocus, say);
  // the retry only fills in its line.
  const [opened, setOpened] = useState(false);
  useEffect(() => {
    if (ready) setOpened(true);
  }, [ready]);
  if (seen || !(opened || ready)) return null;

  const count = new Intl.NumberFormat(locale);
  const privateProjectsLocked =
    current(featuresQuery) && featuresQuery.data?.features?.private_projects === "locked";
  const usage = current(usageQuery) ? usageQuery.data : undefined;
  const autopilotEnforced =
    usage?.action === "enforce" && usage.limit !== null && usage.used !== null;

  // Show actual headcount totals and recommend Scale when it beats Business
  // (MUL-11754). Non-blocking: missing summary or prices fall back cleanly.
  const humanMembers = summaryQuery.data?.humanMembers;
  const prices = pricesQuery.data;
  const formatYearlyPrice = (plan: "pro" | "business" | "scale", seats: number): string | null => {
    const monthly = planMonthlyTotalMinorAmount(plan, prices, "year", seats);
    const amt = monthly ?? planTotalMinorAmount(plan, prices, "year", seats);
    if (!amt) return null;
    const formatted = formatStripeMinorAmount(amt.amount, amt.currency, locale);
    if (!formatted) return null;
    return monthly
      ? t(($) => $.workspace.upgrade.flat_price_year_monthly, { price: formatted })
      : t(($) => $.workspace.upgrade.flat_price_year, { price: formatted });
  };
  const pricingRecommendation = (() => {
    if (typeof humanMembers !== "number" || humanMembers <= 0 || !prices?.pro || !prices?.business) {
      return null;
    }
    const recommended = recommendedFeaturedPlan(prices, "year", humanMembers);
    const proPrice = formatYearlyPrice("pro", humanMembers);
    const businessPrice = formatYearlyPrice("business", humanMembers);
    const scalePrice = prices.scale ? formatYearlyPrice("scale", humanMembers) : null;
    if (!proPrice || !businessPrice) return null;
    return {
      recommended,
      members: t(($) => $.workspace.current.member_count, { count: humanMembers }),
      proPrice,
      businessPrice,
      scalePrice,
    };
  })();

  return (
    <Dialog open onOpenChange={(open) => (open ? undefined : markSeen())}>
      <DialogContent data-slot="trial-ended">
        <DialogHeader>
          <DialogTitle>{t(($) => $.trial.ended.title)}</DialogTitle>
          <DialogDescription>
            {workspaceName
              ? t(($) => $.trial.ended.description, { workspace: workspaceName })
              : t(($) => $.trial.ended.description_without_name)}
          </DialogDescription>
        </DialogHeader>
        <ul className="space-y-2.5 text-body">
          <li className="flex items-start gap-2">
            <Users aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <span>{t(($) => $.trial.ended.kept)}</span>
          </li>
          {privateProjectsLocked ? (
            <li className="flex items-start gap-2">
              <Lock aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
              <span>{t(($) => $.trial.ended.private_projects)}</span>
            </li>
          ) : null}
          {autopilotEnforced && usage ? (
            <li className="flex items-start gap-2">
              <Bot aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
              <span>
                {usage.reached && usage.reset_at
                  ? t(($) => $.trial.ended.autopilot_paused, {
                      limit: count.format(usage.limit ?? 0),
                      used: count.format(usage.used ?? 0),
                      date: formatDate(Date.parse(usage.reset_at ?? ""), locale),
                    })
                  : t(($) => $.trial.ended.autopilot, {
                      limit: count.format(usage.limit ?? 0),
                      used: count.format(usage.used ?? 0),
                    })}
              </span>
            </li>
          ) : null}
        </ul>
        {pricingRecommendation ? (
          pricingRecommendation.recommended === "scale" && pricingRecommendation.scalePrice ? (
            <div
              data-slot="trial-ended-scale-recommendation"
              className="space-y-1 rounded-lg border border-brand/30 bg-brand/5 p-3 text-label tabular-nums"
            >
              <p className="font-semibold text-foreground">
                {t(($) => $.trial.ended.scale_recommended_title, {
                  members: pricingRecommendation.members,
                  scalePrice: pricingRecommendation.scalePrice,
                })}
              </p>
              <p className="text-muted-foreground">
                {t(($) => $.trial.ended.scale_recommended_body, {
                  members: pricingRecommendation.members,
                  businessPrice: pricingRecommendation.businessPrice,
                })}
              </p>
            </div>
          ) : (
            <p
              data-slot="trial-ended-team-prices"
              className="rounded-lg border border-surface-border bg-muted/35 px-3 py-2 text-caption text-muted-foreground tabular-nums"
            >
              {pricingRecommendation.scalePrice
                ? t(($) => $.trial.ended.team_prices_summary_with_scale, {
                    members: pricingRecommendation.members,
                    businessPrice: pricingRecommendation.businessPrice,
                    proPrice: pricingRecommendation.proPrice,
                    scalePrice: pricingRecommendation.scalePrice,
                  })
                : t(($) => $.trial.ended.team_prices_summary, {
                    members: pricingRecommendation.members,
                    businessPrice: pricingRecommendation.businessPrice,
                    proPrice: pricingRecommendation.proPrice,
                  })}
            </p>
          )
        ) : null}
        <DialogFooter>
          <Button variant="outline" onClick={markSeen}>
            {t(($) => $.trial.ended.keep_free)}
          </Button>
          <Button
            onClick={() => {
              markSeen();
              openBilling(
                pricingRecommendation?.recommended === "scale"
                  ? "&upgrade=scale&interval=year"
                  : pricingRecommendation
                    ? "&interval=year"
                    : "",
              );
            }}
          >
            {pricingRecommendation?.recommended === "scale"
              ? t(($) => $.trial.ended.upgrade_to, {
                  plan: t(($) => $.workspace.plan.scale),
                })
              : t(($) => $.trial.ended.upgrade)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function TrialEndedToast({
  wsId,
  userId,
  trial,
}: {
  wsId: string;
  userId?: string | null;
  trial: EndedTrial;
}) {
  const { t } = useT("billing");
  const [seen, markSeen] = useNoticeSeen(wsId, trial.endsAt, "ended", userId);
  // Per trial, not per mount: switching workspaces keeps this mounted.
  const key = trialNoticeKey(wsId, trial.endsAt, "ended", userId);
  const shownFor = useRef<string | null>(null);

  useEffect(() => {
    if (seen || shownFor.current === key) return;
    shownFor.current = key;
    markSeen();
    toast(t(($) => $.trial.ended.member_title), {
      description: t(($) => $.trial.ended.member_description),
    });
  }, [key, markSeen, seen, t]);

  return null;
}
