"use client";

import { useId } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import {
  ArrowDown,
  ArrowUpCircle,
  Check,
  CreditCard,
  ExternalLink,
  Loader2,
  RefreshCw,
} from "@multica/ui/icons";
import type {
  WorkspaceLaunchDiscount,
  WorkspaceSubscriptionInterval,
  WorkspaceSubscriptionPaidPlan,
  WorkspaceSubscriptionPrices,
} from "@multica/core/types";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../../i18n";
import { PRICING_URL } from "../../layout/help-links";
import { useOfficialLinksHidden } from "../../common/public-links";
import { PanelDisclosure } from "../../layout/panel-nav";
import { openExternal } from "../../platform";
import {
  formatDiscountEnd,
  formatLaunchDiscountLabel,
  isFirstYearDiscount,
} from "../../billing/launch-offer";
import { formatStripeMinorAmount } from "./billing-format";
import { flowToken, LocalizedFlowText, StripeAmountFlow } from "./billing-number-flow";
import {
  discountedMinorAmount,
  yearlyPriceMonthlyEquivalent,
} from "./billing-state";

const PAID_PLANS = ["pro", "business"] as const;

export function BillingIntervalToggle({
  interval,
  onChange,
  launchDiscount,
}: {
  interval: WorkspaceSubscriptionInterval;
  onChange: (value: WorkspaceSubscriptionInterval) => void;
  launchDiscount: WorkspaceLaunchDiscount | null;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const indicatorId = useId();
  const reduceMotion = useReducedMotion();
  const discountBadge = launchDiscount
    ? formatLaunchDiscountLabel(
        launchDiscount.percentOff,
        locale,
        t(($) => $.workspace.upgrade.launch_discount_badge, {
          percent: launchDiscount.percentOff,
        }),
      )
    : null;
  return (
    <div
      className="inline-flex w-full items-center gap-0.5 rounded-lg bg-muted p-0.5 sm:w-auto"
      role="group"
      aria-label={t(($) => $.workspace.upgrade.interval_label)}
    >
      {(["month", "year"] as const).map((value) => {
        const active = interval === value;
        return (
          <button
            key={value}
            type="button"
            aria-pressed={active}
            className={cn(
              "relative inline-flex h-7 flex-1 items-center justify-center rounded-md px-3 text-label font-medium whitespace-nowrap transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring sm:flex-none",
              active ? "text-foreground" : "text-muted-foreground",
            )}
            onClick={() => onChange(value)}
          >
            {active && (
              <motion.span
                layoutId={indicatorId}
                transition={reduceMotion ? { duration: 0 } : UI_INDICATOR_SPRING}
                aria-hidden="true"
                data-slot="billing-interval-indicator"
                className="pointer-events-none absolute inset-0 rounded-md bg-background shadow-surface dark:bg-input/60"
              />
            )}
            <span className="relative z-10 inline-flex items-center justify-center gap-1.5">
              {value === "month" ? (
                t(($) => $.workspace.upgrade.monthly)
              ) : (
                <>
                  {t(($) => $.workspace.upgrade.yearly)}
                  {discountBadge ? (
                    <Badge
                      variant="secondary"
                      className="bg-brand/10 text-brand tabular-nums"
                    >
                      {discountBadge}
                    </Badge>
                  ) : null}
                </>
              )}
            </span>
          </button>
        );
      })}
    </div>
  );
}

export function BillingPlanCards({
  mode,
  currentPlan,
  availablePlanChange,
  interval,
  prices,
  pricesLoading,
  pricesFetching,
  launchDiscount,
  isMutating,
  onSelectCheckout,
  onSelectPlanChange,
  onRetryPrices,
  showCheckoutFootnote = true,
}: {
  mode: "checkout" | "compare";
  currentPlan: string;
  availablePlanChange: WorkspaceSubscriptionPaidPlan | null;
  interval: WorkspaceSubscriptionInterval;
  prices: WorkspaceSubscriptionPrices | null | undefined;
  pricesLoading: boolean;
  pricesFetching: boolean;
  launchDiscount: WorkspaceLaunchDiscount | null;
  isMutating: boolean;
  onSelectCheckout?: (plan: WorkspaceSubscriptionPaidPlan) => void;
  onSelectPlanChange?: (plan: WorkspaceSubscriptionPaidPlan) => void;
  onRetryPrices: () => void;
  showCheckoutFootnote?: boolean;
}) {
  const { t } = useT("billing");
  const officialLinksHidden = useOfficialLinksHidden();
  const locale = useLocale();

  const planLabel = (plan: WorkspaceSubscriptionPaidPlan) =>
    plan === "pro"
      ? t(($) => $.workspace.plan.pro)
      : t(($) => $.workspace.plan.business);

  const discountLabel = launchDiscount
    ? formatLaunchDiscountLabel(
        launchDiscount.percentOff,
        locale,
        t(($) => $.workspace.upgrade.launch_discount_badge, {
          percent: launchDiscount.percentOff,
        }),
      )
    : null;

  const launchDiscountNote =
    launchDiscount && discountLabel
      ? isFirstYearDiscount(launchDiscount)
        ? t(($) => $.workspace.upgrade.launch_discount_first_year, {
            discount: discountLabel,
            date: formatDiscountEnd(launchDiscount, locale),
          })
        : t(($) => $.workspace.upgrade.launch_discount_yearly, {
            discount: discountLabel,
            date: formatDiscountEnd(launchDiscount, locale),
          })
      : null;

  const applyYearlyDiscount =
    mode === "checkout" && interval === "year" && launchDiscount !== null;

  const planUnitPrice = (plan: WorkspaceSubscriptionPaidPlan) => {
    const price = prices?.[plan][interval] ?? null;
    if (!price || price.intervalCount !== 1) return null;
    const pricePlaceholder = flowToken("price");
    const withDiscount = (amount: number, template: string) => {
      const discounted = applyYearlyDiscount
        ? discountedMinorAmount(amount, launchDiscount.percentOff)
        : null;
      const regularFormatted =
        discounted !== null
          ? formatStripeMinorAmount(amount, price.currency, locale)
          : null;
      return {
        amount: discounted ?? amount,
        regularFormatted,
        currency: price.currency,
        template,
      };
    };
    if (price.interval === "year") {
      const monthly = yearlyPriceMonthlyEquivalent(price);
      if (monthly !== null) {
        const formatted = formatStripeMinorAmount(
          monthly,
          price.currency,
          locale,
        );
        if (formatted !== null) {
          return withDiscount(
            monthly,
            t(($) => $.workspace.upgrade.unit_price_year_monthly, {
              price: pricePlaceholder,
            }),
          );
        }
      }
      const formatted = formatStripeMinorAmount(
        price.unitAmount,
        price.currency,
        locale,
      );
      return formatted === null
        ? null
        : withDiscount(
            price.unitAmount,
            t(($) => $.workspace.upgrade.unit_price_year, {
              price: pricePlaceholder,
            }),
          );
    }
    const formatted = formatStripeMinorAmount(
      price.unitAmount,
      price.currency,
      locale,
    );
    return formatted === null
      ? null
      : {
          amount: price.unitAmount,
          regularFormatted: null,
          currency: price.currency,
          template: t(($) => $.workspace.upgrade.unit_price_month, {
            price: pricePlaceholder,
          }),
        };
  };

  const planFeatures: Record<WorkspaceSubscriptionPaidPlan, string[]> = {
    pro: [
      t(($) => $.workspace.upgrade.features.pro_members),
      t(($) => $.workspace.upgrade.features.pro_autopilots),
      t(($) => $.workspace.upgrade.features.pro_app_calls),
      t(($) => $.workspace.upgrade.features.pro_storage),
      t(($) => $.workspace.upgrade.features.pro_dashboard),
    ],
    business: [
      t(($) => $.workspace.upgrade.features.business_everything),
      t(($) => $.workspace.upgrade.features.business_access),
      t(($) => $.workspace.upgrade.features.business_guests),
      t(($) => $.workspace.upgrade.features.business_apps),
      t(($) => $.workspace.upgrade.features.business_autopilots),
      t(($) => $.workspace.upgrade.features.business_app_calls),
      t(($) => $.workspace.upgrade.features.business_storage),
      t(($) => $.workspace.upgrade.features.business_dashboard),
      t(($) => $.workspace.upgrade.features.business_secret_scanning),
    ],
  };

  const canRetryPrice = !pricesLoading && (prices ?? null) === null;

  return (
    <div className="space-y-3">
      <div className="grid gap-3 md:grid-cols-2">
        {PAID_PLANS.map((plan) => {
          const isCurrent = mode === "compare" && currentPlan === plan;
          const recommended = plan === "business" && !isCurrent;
          const unitPrice = planUnitPrice(plan);
          const canSwitchTo =
            mode === "compare" && availablePlanChange === plan && onSelectPlanChange;
          return (
            <div
              key={plan}
              className={cn(
                "flex flex-col gap-4 rounded-card border bg-surface p-4 sm:p-5",
                recommended ? "border-foreground" : "border-surface-border",
                isCurrent && "bg-muted/35",
              )}
            >
              <div className="space-y-1">
                <div className="flex items-center gap-2">
                  <h3 className="text-title-sm font-semibold">
                    {planLabel(plan)}
                  </h3>
                  {isCurrent ? (
                    <Badge variant="secondary">
                      {t(($) => $.workspace.compare.current_badge)}
                    </Badge>
                  ) : recommended ? (
                    <Badge>
                      {t(($) => $.workspace.upgrade.recommended)}
                    </Badge>
                  ) : null}
                </div>
                {pricesLoading ? (
                  <Skeleton
                    aria-hidden="true"
                    className="h-5 w-48 max-w-full motion-reduce:animate-none"
                  />
                ) : unitPrice ? (
                  <p className="text-body font-semibold tabular-nums">
                    <LocalizedFlowText
                      text={unitPrice.template}
                      slots={{
                        price: (
                          <>
                            <StripeAmountFlow
                              amount={unitPrice.amount}
                              currency={unitPrice.currency}
                              locale={locale}
                            />
                            {unitPrice.regularFormatted ? (
                              <s
                                className="ml-1.5 font-normal text-muted-foreground"
                                data-slot="regular-price"
                              >
                                {unitPrice.regularFormatted}
                              </s>
                            ) : null}
                          </>
                        ),
                      }}
                    />
                  </p>
                ) : null}
                <PanelDisclosure
                  open={Boolean(
                    mode === "checkout" &&
                      interval === "year" &&
                      unitPrice &&
                      launchDiscountNote,
                  )}
                >
                  {launchDiscountNote ? (
                    <p
                      className="text-label text-brand"
                      data-slot="launch-discount"
                    >
                      {launchDiscountNote}
                    </p>
                  ) : null}
                </PanelDisclosure>
              </div>
              <ul className="flex-1 space-y-2">
                {planFeatures[plan].map((feature) => (
                  <li
                    key={feature}
                    className="flex items-start gap-2 text-body"
                  >
                    <Check
                      aria-hidden="true"
                      className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                    />
                    <span>{feature}</span>
                  </li>
                ))}
              </ul>
              {mode === "checkout" && onSelectCheckout ? (
                <Button
                  className="w-full"
                  variant={recommended ? "default" : "outline"}
                  disabled={isMutating}
                  onClick={() => onSelectCheckout(plan)}
                >
                  <CreditCard />
                  {t(($) => $.workspace.actions.upgrade_to, {
                    plan: planLabel(plan),
                  })}
                </Button>
              ) : isCurrent ? (
                <Button className="w-full" variant="outline" disabled>
                  {t(($) => $.workspace.compare.active_plan)}
                </Button>
              ) : canSwitchTo ? (
                <Button
                  className="w-full"
                  variant={plan === "business" ? "default" : "outline"}
                  disabled={isMutating}
                  onClick={() => onSelectPlanChange(plan)}
                >
                  {plan === "business" ? <ArrowUpCircle /> : <ArrowDown />}
                  {plan === "business"
                    ? t(($) => $.workspace.actions.upgrade_to, {
                        plan: planLabel(plan),
                      })
                    : t(($) => $.workspace.actions.switch_to, {
                        plan: planLabel(plan),
                      })}
                </Button>
              ) : null}
            </div>
          );
        })}
      </div>

      {pricesLoading ? (
        <span
          className="sr-only"
          role="status"
          aria-label={t(($) => $.workspace.upgrade.price_loading)}
        >
          {t(($) => $.workspace.upgrade.price_loading)}
        </span>
      ) : null}

      <div className="space-y-2 px-0.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          {showCheckoutFootnote ? (
            <p className="max-w-[65ch] text-caption leading-5 text-muted-foreground">
              {t(($) => $.workspace.upgrade.price_at_checkout)}
            </p>
          ) : (
            <span />
          )}
          {officialLinksHidden ? null : (
            <a
              href={PRICING_URL}
              target="_blank"
              rel="noopener noreferrer"
              onClick={(event) => {
                event.preventDefault();
                openExternal(PRICING_URL);
              }}
              className="inline-flex shrink-0 items-center gap-1 text-caption font-medium text-muted-foreground transition-colors hover:text-foreground"
            >
              {t(($) => $.workspace.actions.compare_all_plans)}
              <ExternalLink className="size-3" aria-hidden="true" />
            </a>
          )}
        </div>
        {canRetryPrice ? (
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              aria-busy={pricesFetching}
              disabled={pricesFetching}
              onClick={onRetryPrices}
            >
              {pricesFetching ? (
                <Loader2 className="animate-spin motion-reduce:animate-none" />
              ) : (
                <RefreshCw />
              )}
              {t(($) => $.workspace.actions.retry)}
            </Button>
            {pricesFetching ? (
              <span
                className="sr-only"
                role="status"
                aria-label={t(($) => $.workspace.upgrade.price_loading)}
              >
                {t(($) => $.workspace.upgrade.price_loading)}
              </span>
            ) : null}
          </>
        ) : null}
      </div>
    </div>
  );
}

export function BillingComparePlansDialog({
  open,
  onOpenChange,
  currentPlan,
  availablePlanChange,
  interval,
  onIntervalChange,
  prices,
  pricesLoading,
  pricesFetching,
  isMutating,
  onSelectPlanChange,
  onRetryPrices,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  currentPlan: string;
  availablePlanChange: WorkspaceSubscriptionPaidPlan | null;
  interval: WorkspaceSubscriptionInterval;
  onIntervalChange: (value: WorkspaceSubscriptionInterval) => void;
  prices: WorkspaceSubscriptionPrices | null | undefined;
  pricesLoading: boolean;
  pricesFetching: boolean;
  isMutating: boolean;
  onSelectPlanChange: (plan: WorkspaceSubscriptionPaidPlan) => void;
  onRetryPrices: () => void;
}) {
  const { t } = useT("billing");
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <div className="flex flex-wrap items-start justify-between gap-3 pr-9">
            <div className="space-y-1">
              <DialogTitle>{t(($) => $.workspace.compare.title)}</DialogTitle>
              <DialogDescription>
                {t(($) => $.workspace.compare.description)}
              </DialogDescription>
            </div>
            <BillingIntervalToggle
              interval={interval}
              onChange={onIntervalChange}
              launchDiscount={null}
            />
          </div>
        </DialogHeader>
        <BillingPlanCards
          mode="compare"
          currentPlan={currentPlan}
          availablePlanChange={availablePlanChange}
          interval={interval}
          prices={prices}
          pricesLoading={pricesLoading}
          pricesFetching={pricesFetching}
          launchDiscount={null}
          isMutating={isMutating}
          onSelectPlanChange={(plan) => {
            onOpenChange(false);
            onSelectPlanChange(plan);
          }}
          onRetryPrices={onRetryPrices}
          showCheckoutFootnote={false}
        />
      </DialogContent>
    </Dialog>
  );
}
