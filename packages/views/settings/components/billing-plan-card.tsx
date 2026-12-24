"use client";

import { useState } from "react";
import {
  AlertCircle,
  ArrowDown,
  ArrowUpCircle,
  ChevronRight,
  ExternalLink,
  Eye,
  Info,
  Loader2,
  Lock,
  Plus,
  RefreshCw,
} from "@multica/ui/icons";
import type { IconComponent } from "@multica/ui/icons";
import {
  isFlatRatePlan,
  isPaidPlan,
  isScaleCheaperThan,
  planMonthlyTotalMinorAmount,
  planTotalMinorAmount,
} from "@multica/core/billing";
import type { WorkspaceTrialView } from "@multica/core/billing/trial";
import type {
  PaidFeature,
  WorkspacePlanChangeHold,
  WorkspaceScheduledPlanChange,
  WorkspaceSubscriptionInterval,
  WorkspaceSubscriptionPaidPlan,
  WorkspaceSubscriptionPrices,
} from "@multica/core/types";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Progress } from "@multica/ui/components/ui/progress";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../../i18n";
import { formatStripeMinorAmount } from "./billing-format";
import { flowToken, LocalizedFlowText } from "./billing-number-flow";
import { isPlanUpgrade } from "./billing-state";
import { SettingsCard, SettingsSection } from "./settings-layout";

type TrialFeature = Extract<PaidFeature, "private_projects" | "guests">;
const TRIAL_FEATURE_ICONS: Record<TrialFeature, IconComponent> = {
  private_projects: Lock,
  guests: Eye,
};
const TRIAL_FEATURES = Object.keys(TRIAL_FEATURE_ICONS) as TrialFeature[];

function formatTrialDate(value: number, locale: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(
    new Date(value),
  );
}

function statusBadgeProps(status: string): {
  variant: "default" | "secondary" | "destructive" | "outline";
  className?: string;
} {
  switch (status) {
    case "active":
      return { variant: "secondary", className: "bg-success/10 text-success" };
    case "trialing":
      return { variant: "secondary", className: "bg-brand/10 text-brand" };
    case "past_due":
    case "incomplete":
    case "unpaid":
      return { variant: "destructive" };
    case "inactive":
    case "canceled":
    case "incomplete_expired":
    case "paused":
      return { variant: "secondary" };
    default:
      return { variant: "outline" };
  }
}

export function BillingPlanCard({
  plan,
  planDisplayName,
  status,
  statusDisplayName,
  trial,
  billingInterval,
  summaryPeriodEnd,
  cancelAtPeriodEnd,
  dashboardHistoryDays,
  actualSeats,
  memberLimit,
  hasSeatCapacity,
  usedSeats,
  billedSeats,
  reservedSeats,
  availableSeats,
  membersExceedPurchasedSeats,
  pendingSeatQuantity,
  canAddSeats,
  canUpgrade,
  canManagePortal,
  portalUnavailable,
  portalPending,
  availablePlanChange,
  availablePlanChangeTargets,
  prices,
  planChangeHold,
  canCheckPlanChange,
  checkPlanChangePending,
  scheduledPlanChange,
  scheduledPlanDate,
  canKeepCurrentPlan,
  keepCurrentPlanPending,
  isMutating,
  onChoosePlan,
  onOpenComparePlans,
  onOpenPortal,
  onOpenPlanChange,
  onCheckPlanChange,
  onKeepCurrentPlan,
  onOpenSeatPurchase,
  planLabel,
}: {
  plan: string;
  planDisplayName: string;
  status: string;
  statusDisplayName: string;
  trial: WorkspaceTrialView;
  billingInterval: WorkspaceSubscriptionInterval | null;
  summaryPeriodEnd: string | null;
  cancelAtPeriodEnd: boolean;
  dashboardHistoryDays: number | null;
  actualSeats: number;
  memberLimit: { used: number; limit: number; pending: number } | null;
  hasSeatCapacity: boolean;
  usedSeats: number;
  billedSeats: number | null;
  reservedSeats: number;
  availableSeats: number | null;
  membersExceedPurchasedSeats: boolean;
  pendingSeatQuantity: number | null;
  canAddSeats: boolean;
  canUpgrade: boolean;
  canManagePortal: boolean;
  portalUnavailable: boolean;
  portalPending: boolean;
  availablePlanChange: WorkspaceSubscriptionPaidPlan | null;
  availablePlanChangeTargets?: readonly WorkspaceSubscriptionPaidPlan[];
  prices?: WorkspaceSubscriptionPrices | null;
  planChangeHold: WorkspacePlanChangeHold | null;
  canCheckPlanChange: boolean;
  checkPlanChangePending: boolean;
  scheduledPlanChange: WorkspaceScheduledPlanChange | null;
  scheduledPlanDate: string | null;
  canKeepCurrentPlan: boolean;
  keepCurrentPlanPending: boolean;
  isMutating: boolean;
  onChoosePlan?: () => void;
  onOpenComparePlans: () => void;
  onOpenPortal: () => void;
  onOpenPlanChange: (target: WorkspaceSubscriptionPaidPlan) => void;
  onCheckPlanChange: () => void;
  onKeepCurrentPlan: () => void;
  onOpenSeatPurchase: () => void;
  planLabel: (plan: string) => string;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const numberFormatter = new Intl.NumberFormat(locale);
  const [trialFeaturesOpen, setTrialFeaturesOpen] = useState(false);

  const isActiveTrial = trial.kind === "active";
  const isScalePlan = !isActiveTrial && isFlatRatePlan(plan);
  const showComparePlans =
    !canUpgrade && (hasSeatCapacity || isPaidPlan(plan));

  const switchTargets =
    availablePlanChangeTargets ??
    (availablePlanChange ? [availablePlanChange] : []);
  const scaleSavings = (() => {
    if (
      isActiveTrial ||
      (plan !== "pro" && plan !== "business") ||
      !switchTargets.includes("scale") ||
      !prices?.scale
    ) {
      return null;
    }
    const seats = Math.max(1, billedSeats ?? actualSeats);
    const interval = billingInterval ?? "year";
    if (!isScaleCheaperThan(plan, prices, interval, seats)) return null;
    const scaleMonthly = planMonthlyTotalMinorAmount("scale", prices, interval, seats);
    const currentMonthly = planMonthlyTotalMinorAmount(plan, prices, interval, seats);
    const scaleAmt = scaleMonthly ?? planTotalMinorAmount("scale", prices, interval, seats);
    const currentAmt = currentMonthly ?? planTotalMinorAmount(plan, prices, interval, seats);
    if (!scaleAmt || !currentAmt) return null;
    const scaleFormatted = formatStripeMinorAmount(scaleAmt.amount, scaleAmt.currency, locale);
    const currentFormatted = formatStripeMinorAmount(currentAmt.amount, currentAmt.currency, locale);
    if (!scaleFormatted || !currentFormatted) return null;
    const formatWithCadence = (formatted: string) =>
      scaleMonthly && currentMonthly
        ? interval === "year"
          ? t(($) => $.workspace.upgrade.flat_price_year_monthly, { price: formatted })
          : t(($) => $.workspace.upgrade.flat_price_month, { price: formatted })
        : t(($) => $.workspace.upgrade.flat_price_year, { price: formatted });
    return {
      members: t(($) => $.workspace.current.member_count, { count: seats }),
      scalePrice: formatWithCadence(scaleFormatted),
      currentPrice: formatWithCadence(currentFormatted),
    };
  })();

  // What the renewal would bill if it came now. People can join after the
  // downgrade was confirmed, so the quoted amount may no longer hold.
  const scheduledRenewal = (() => {
    const seats = scheduledPlanChange?.seats;
    if (!scheduledPlanChange || !seats) return null;
    const total =
      billingInterval && isPaidPlan(scheduledPlanChange.targetPlan)
        ? planTotalMinorAmount(
            scheduledPlanChange.targetPlan,
            prices,
            billingInterval,
            seats,
          )
        : null;
    return [
      t(($) => $.workspace.seats.seat_count, { count: seats }),
      total && formatStripeMinorAmount(total.amount, total.currency, locale),
    ]
      .filter(Boolean)
      .join(" · ");
  })();

  const sectionTitle = isActiveTrial
    ? t(($) => $.trial.card.title)
    : hasSeatCapacity
      ? t(($) => $.workspace.current.title_with_seats)
      : t(($) => $.workspace.current.title);

  const metaParts: string[] = [];
  if (!isActiveTrial && billingInterval) {
    metaParts.push(
      billingInterval === "month"
        ? t(($) => $.workspace.upgrade.monthly)
        : t(($) => $.workspace.upgrade.yearly),
    );
  }
  if (!isActiveTrial && summaryPeriodEnd) {
    metaParts.push(
      cancelAtPeriodEnd
        ? t(($) => $.workspace.current.ends_on, { date: summaryPeriodEnd })
        : t(($) => $.workspace.current.renews_on, { date: summaryPeriodEnd }),
    );
  }
  if (dashboardHistoryDays !== null) {
    metaParts.push(
      t(($) => $.workspace.current.dashboard_history_meta, {
        days: dashboardHistoryDays,
      }),
    );
  }

  const occupiedSeats = usedSeats + reservedSeats;
  const purchasedTotal = billedSeats ?? 0;
  const usedPct =
    purchasedTotal > 0 ? Math.min(100, (usedSeats / purchasedTotal) * 100) : 0;
  const reservedPct =
    purchasedTotal > 0
      ? Math.min(Math.max(0, 100 - usedPct), (reservedSeats / purchasedTotal) * 100)
      : 0;

  const badgeProps = statusBadgeProps(status);

  return (
    <SettingsSection title={sectionTitle}>
      <SettingsCard>
        <div
          className="space-y-4 p-4 sm:p-5"
          data-slot={isActiveTrial ? "billing-trial" : "billing-plan-summary"}
        >
          <div className="flex flex-wrap items-start justify-between gap-4 md:flex-nowrap">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-title-lg font-semibold tracking-tight">
                  {isActiveTrial ? t(($) => $.workspace.plan.business) : planDisplayName}
                </h3>
                {isActiveTrial ? (
                  <Badge
                    variant="secondary"
                    className={
                      trial.warning
                        ? "bg-warning/10 text-warning tabular-nums"
                        : "bg-brand/10 text-brand tabular-nums"
                    }
                  >
                    {t(($) => $.trial.card.badge, { count: trial.daysLeft })}
                  </Badge>
                ) : plan === "free" && status === "inactive" ? null : (
                  <Badge variant={badgeProps.variant} className={badgeProps.className}>
                    {statusDisplayName}
                  </Badge>
                )}
              </div>

              {isActiveTrial ? (
                <p className="max-w-[65ch] text-label text-muted-foreground">
                  {t(($) => $.trial.card.description, {
                    date: formatTrialDate(trial.endsAt, locale),
                  })}
                </p>
              ) : metaParts.length > 0 ? (
                <p className="text-label text-muted-foreground tabular-nums">
                  {metaParts.join(" · ")}
                </p>
              ) : null}
            </div>

            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {isActiveTrial && onChoosePlan ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="shrink-0"
                  onClick={onChoosePlan}
                >
                  {t(($) => $.trial.card.choose_plan)}
                </Button>
              ) : null}

              {showComparePlans ? (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={isMutating}
                  onClick={onOpenComparePlans}
                >
                  {t(($) => $.workspace.actions.compare_plans)}
                </Button>
              ) : null}

              {canManagePortal && !portalUnavailable ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={isMutating}
                  onClick={onOpenPortal}
                >
                  {portalPending ? (
                    <Loader2 className="animate-spin motion-reduce:animate-none" />
                  ) : (
                    <ExternalLink />
                  )}
                  {t(($) => $.workspace.actions.billing_and_invoices)}
                </Button>
              ) : null}

              {availablePlanChange ? (
                <Button
                  type="button"
                  size="sm"
                  variant={isPlanUpgrade(plan, availablePlanChange) ? "default" : "outline"}
                  disabled={isMutating}
                  onClick={() => onOpenPlanChange(availablePlanChange)}
                >
                  {isPlanUpgrade(plan, availablePlanChange) ? (
                    <ArrowUpCircle />
                  ) : (
                    <ArrowDown />
                  )}
                  {isPlanUpgrade(plan, availablePlanChange)
                    ? t(($) => $.workspace.actions.upgrade_to, {
                        plan: planLabel(availablePlanChange),
                      })
                    : t(($) => $.workspace.actions.switch_to, {
                        plan: planLabel(availablePlanChange),
                      })}
                </Button>
              ) : null}
            </div>
          </div>

          {isActiveTrial ? (
            <div className="space-y-2">
              <Progress
                value={(trial.day / trial.totalDays) * 100}
                aria-label={t(($) => $.trial.card.progress, {
                  day: trial.day,
                  total: trial.totalDays,
                })}
              />
              <div className="flex flex-wrap justify-between gap-2 text-caption text-muted-foreground tabular-nums">
                <span>
                  {t(($) => $.trial.card.started, {
                    date: formatTrialDate(trial.startedAt, locale),
                  })}
                </span>
                <span>
                  {t(($) => $.trial.card.progress, {
                    day: trial.day,
                    total: trial.totalDays,
                  })}
                </span>
                <span>
                  {t(($) => $.trial.card.ends, {
                    date: formatTrialDate(trial.endsAt, locale),
                  })}
                </span>
              </div>
            </div>
          ) : null}
        </div>

        {portalUnavailable ? (
          <div className="px-4 py-3 text-caption text-muted-foreground sm:px-5">
            {t(($) => $.workspace.management.portal_unavailable)}
          </div>
        ) : null}

        {scaleSavings ? (
          <div
            data-slot="scale-savings-callout"
            className="flex flex-wrap items-center justify-between gap-3 bg-brand/5 px-4 py-3 sm:px-5"
          >
            <div className="min-w-0 flex-1">
              <p className="text-body font-medium">
                {t(($) => $.workspace.current.scale_savings_title)}
              </p>
              <p className="mt-0.5 text-caption leading-5 text-muted-foreground tabular-nums">
                {t(($) => $.workspace.current.scale_savings_description, {
                  members: scaleSavings.members,
                  scalePrice: scaleSavings.scalePrice,
                  currentPrice: scaleSavings.currentPrice,
                  plan: planDisplayName,
                })}
              </p>
            </div>
            <Button
              type="button"
              size="sm"
              disabled={isMutating}
              onClick={() => onOpenPlanChange("scale")}
            >
              <ArrowUpCircle />
              {t(($) => $.workspace.actions.switch_to, {
                plan: planLabel("scale"),
              })}
            </Button>
          </div>
        ) : null}

        {scheduledPlanChange && scheduledPlanDate ? (
          <div
            data-slot="scheduled-plan-change"
            className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-5"
          >
            <div className="min-w-0 flex-1">
              <p className="text-body font-medium tabular-nums">
                {t(($) => $.workspace.current.scheduled_change, {
                  plan: planLabel(scheduledPlanChange.targetPlan),
                  date: scheduledPlanDate,
                })}
              </p>
              <p className="mt-0.5 text-caption leading-5 text-muted-foreground">
                {t(($) => $.workspace.current.scheduled_change_description, {
                  current: planDisplayName,
                  plan: planLabel(scheduledPlanChange.targetPlan),
                })}
              </p>
              {scheduledRenewal ? (
                <p className="text-caption leading-5 text-muted-foreground tabular-nums">
                  {t(($) => $.workspace.current.scheduled_change_renewal, {
                    renewal: scheduledRenewal,
                  })}
                </p>
              ) : null}
            </div>
            {canKeepCurrentPlan ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                aria-busy={keepCurrentPlanPending}
                disabled={isMutating}
                onClick={onKeepCurrentPlan}
              >
                {keepCurrentPlanPending ? (
                  <Loader2 className="animate-spin motion-reduce:animate-none" />
                ) : null}
                {t(($) => $.workspace.actions.keep_plan, {
                  plan: planDisplayName,
                })}
              </Button>
            ) : null}
          </div>
        ) : null}

        {planChangeHold ? (
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-5">
            <div className="min-w-0 flex-1">
              <p className="text-body font-medium">
                {t(($) => $.workspace.current.plan_change_hold)}
              </p>
              <p className="mt-0.5 text-caption leading-5 text-muted-foreground">
                {planChangeHold.state === "unresolved"
                  ? t(($) => $.workspace.current.plan_change_unresolved, {
                      plan: planLabel(planChangeHold.targetPlan),
                    })
                  : t(($) => $.workspace.current.plan_change_confirming, {
                      plan: planLabel(planChangeHold.targetPlan),
                    })}
              </p>
            </div>
            {planChangeHold.state === "confirming" && canCheckPlanChange ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                aria-busy={checkPlanChangePending}
                disabled={checkPlanChangePending || isMutating}
                onClick={onCheckPlanChange}
              >
                {checkPlanChangePending ? (
                  <Loader2 className="animate-spin motion-reduce:animate-none" />
                ) : (
                  <RefreshCw />
                )}
                {t(($) => $.workspace.actions.check_status)}
              </Button>
            ) : (
              <Badge
                variant={
                  planChangeHold.state === "unresolved"
                    ? "destructive"
                    : "secondary"
                }
              >
                {planChangeHold.state === "unresolved"
                  ? t(($) => $.workspace.current.plan_change_state_unresolved)
                  : t(($) => $.workspace.current.plan_change_state_confirming)}
              </Badge>
            )}
          </div>
        ) : null}

        {hasSeatCapacity && billedSeats !== null ? (
          <div className="space-y-2.5 px-4 py-4 sm:px-5" data-slot="billing-seats-strip">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-body font-medium">
                  {t(($) => $.workspace.seats.title)}
                </span>
                <span className="text-body font-semibold tabular-nums">
                  <LocalizedFlowText
                    text={t(($) => $.workspace.seats.occupied_summary, {
                      occupied: flowToken("occupied"),
                      purchased: flowToken("purchased"),
                    })}
                    slots={{
                      occupied: (
                        <NumberFlow
                          value={occupiedSeats}
                          locales={locale}
                          format={{ maximumFractionDigits: 0 }}
                        />
                      ),
                      purchased: (
                        <NumberFlow
                          value={billedSeats}
                          locales={locale}
                          format={{ maximumFractionDigits: 0 }}
                        />
                      ),
                    }}
                  />
                </span>
                <Popover>
                  <PopoverTrigger
                    render={
                      <IconButton
                        variant="ghost"
                        size="icon-xs"
                        label={t(($) => $.workspace.seats.available_help)}
                      >
                        <Info className="size-3.5" />
                      </IconButton>
                    }
                  />
                  <PopoverContent align="start">
                    <PopoverDescription>
                      {t(($) => $.workspace.seats.available_description)}
                    </PopoverDescription>
                  </PopoverContent>
                </Popover>
              </div>
              {canAddSeats ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={isMutating}
                  onClick={onOpenSeatPurchase}
                >
                  <Plus />
                  {t(($) => $.workspace.actions.add_seats)}
                </Button>
              ) : null}
            </div>

            <div
              className="flex h-1.5 w-full overflow-hidden rounded-full bg-muted"
              aria-hidden="true"
            >
              {membersExceedPurchasedSeats ? (
                <div className="h-full w-full bg-destructive transition-[width] duration-200 ease-ui-out motion-reduce:transition-none" />
              ) : (
                <>
                  <div
                    data-slot="billing-seats-used-bar"
                    className="h-full bg-primary transition-[width] duration-200 ease-ui-out motion-reduce:transition-none"
                    style={{ width: `${usedPct}%` }}
                  />
                  <div
                    data-slot="billing-seats-reserved-bar"
                    className="h-full bg-muted-foreground/45 transition-[width] duration-200 ease-ui-out motion-reduce:transition-none"
                    style={{ width: `${reservedPct}%` }}
                  />
                </>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1.5 text-caption text-muted-foreground tabular-nums">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <span className="inline-flex items-center gap-1.5">
                  <span
                    aria-hidden="true"
                    className={cn(
                      "size-1.5 rounded-full",
                      membersExceedPurchasedSeats ? "bg-destructive" : "bg-primary",
                    )}
                  />
                  {t(($) => $.workspace.current.member_count, {
                    count: usedSeats,
                  })}
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span
                    aria-hidden="true"
                    className="size-1.5 rounded-full bg-muted-foreground/45"
                  />
                  {t(($) => $.workspace.seats.pending_short, {
                    count: reservedSeats,
                  })}
                </span>
                {availableSeats !== null ? (
                  <span className="inline-flex items-center gap-1.5">
                    <span
                      aria-hidden="true"
                      className="size-1.5 rounded-full border border-surface-border bg-muted"
                    />
                    {t(($) => $.workspace.seats.available_short, {
                      count: availableSeats,
                    })}
                  </span>
                ) : null}
              </div>

              {pendingSeatQuantity !== null ? (
                <span className="inline-flex items-center gap-1.5 text-foreground">
                  <AlertCircle
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-warning"
                  />
                  {summaryPeriodEnd
                    ? t(($) => $.workspace.seats.pending_with_date, {
                        count: pendingSeatQuantity,
                        date: summaryPeriodEnd,
                      })
                    : t(($) => $.workspace.seats.seat_count, {
                        count: pendingSeatQuantity,
                      })}
                </span>
              ) : (
                <span>{t(($) => $.workspace.seats.agents_free)}</span>
              )}
            </div>
          </div>
        ) : (
          <Collapsible open={trialFeaturesOpen} onOpenChange={setTrialFeaturesOpen}>
            <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-5">
              <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-label text-muted-foreground tabular-nums">
                {memberLimit ? (
                  <>
                    <span className="font-medium text-foreground">
                      {t(($) => $.workspace.limits.members)}
                    </span>
                    <span className="font-medium text-foreground">
                      <LocalizedFlowText
                        text={t(($) => $.workspace.limits.usage_total, {
                          total: flowToken("total"),
                          limit: flowToken("limit"),
                        })}
                        slots={{
                          total: (
                            <NumberFlow
                              value={memberLimit.used}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                          limit: (
                            <NumberFlow
                              value={memberLimit.limit}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                        }}
                      />
                    </span>
                    {memberLimit.pending > 0 ? (
                      <>
                        <span aria-hidden="true">·</span>
                        <span>
                          {t(($) => $.workspace.limits.members_pending, {
                            pending: numberFormatter.format(memberLimit.pending),
                          })}
                        </span>
                      </>
                    ) : null}
                    <span aria-hidden="true">·</span>
                    <span>{t(($) => $.workspace.seats.agents_free)}</span>
                  </>
                ) : (
                  <>
                    <span className="font-medium text-foreground">
                      {t(($) => $.workspace.current.member_count, {
                        count: actualSeats,
                      })}
                    </span>
                    {isScalePlan ? (
                      <>
                        <span aria-hidden="true">·</span>
                        <span>{t(($) => $.workspace.current.unlimited_members)}</span>
                      </>
                    ) : null}
                    <span aria-hidden="true">·</span>
                    <span>{t(($) => $.workspace.seats.agents_free)}</span>
                  </>
                )}
              </div>

              {isActiveTrial ? (
                <CollapsibleTrigger className="inline-flex cursor-pointer items-center gap-1 rounded-md px-1.5 py-1 text-caption font-medium text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">
                  <ChevronRight
                    aria-hidden="true"
                    className={cn(
                      "size-3.5 shrink-0 transition-transform duration-200 ease-ui-out motion-reduce:transition-none",
                      trialFeaturesOpen && "rotate-90",
                    )}
                  />
                  <span>{t(($) => $.trial.features.toggle)}</span>
                </CollapsibleTrigger>
              ) : null}
            </div>

            {isActiveTrial ? (
              <CollapsibleContent>
                <div
                  className="space-y-3 border-t border-surface-border bg-muted/35 px-4 py-3 sm:px-5"
                  data-slot="billing-trial-features"
                >
                  <p className="text-caption leading-5 text-muted-foreground">
                    {t(($) => $.trial.features.description)}
                  </p>
                  <div className="grid gap-3 sm:grid-cols-2">
                    {TRIAL_FEATURES.map((feature) => {
                      const Icon = TRIAL_FEATURE_ICONS[feature];
                      return (
                        <div key={feature} className="flex items-start gap-2">
                          <Icon
                            aria-hidden="true"
                            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                          />
                          <div className="min-w-0">
                            <p className="text-label font-medium">
                              {t(($) => $.trial.features[feature].name)}
                            </p>
                            <p className="mt-0.5 text-caption leading-5 text-muted-foreground">
                              {t(($) => $.trial.features[feature].after)}
                            </p>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              </CollapsibleContent>
            ) : null}
          </Collapsible>
        )}
      </SettingsCard>
    </SettingsSection>
  );
}
