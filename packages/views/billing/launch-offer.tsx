"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError, errorCode } from "@multica/core/api";
import { autopilotQuotaUsageOptions } from "@multica/core/autopilots";
import {
  captureLaunchOfferAction,
  hasSeenLaunchOffer,
  launchOfferNoticeKey,
  memberLimitOptions,
  storageUsageOptions,
  useStartWorkspaceTrial,
  useTrialNoticeStore,
  workspaceSubscriptionPricesOptions,
  workspaceSubscriptionSummaryOptions,
} from "@multica/core/billing";
import { useModalStore } from "@multica/core/modals";
import { useWorkspacePaths } from "@multica/core/paths";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { WorkspaceLaunchDiscount } from "@multica/core/types";
import { Gauge, Gift, Shield, Sparkles } from "@multica/ui/icons";
import type { IconComponent } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useLocale, useT } from "../i18n";
import { useNavigation } from "../navigation";

/**
 * Cloud's default trial length. The summary carries a trial's real dates once
 * it has started; before that the offer can only name the default.
 */
export const LAUNCH_TRIAL_DAYS = 14;

/** Once or for twelve months on a yearly plan both mean the first year. */
export function isFirstYearDiscount(discount: WorkspaceLaunchDiscount): boolean {
  return (
    discount.duration === "once" ||
    (discount.duration === "repeating" && discount.durationInMonths === 12)
  );
}

/**
 * Formats a percent-off launch discount in the locale's natural notation:
 * Chinese expresses 30% off as "7 折" (10 - percent/10) when clean to one
 * decimal place; other locales use their translated badge template.
 */
export function formatLaunchDiscountLabel(
  percentOff: number,
  locale: string,
  fallback: string,
): string {
  if (
    locale.toLowerCase().startsWith("zh") &&
    Number.isFinite(percentOff) &&
    percentOff > 0 &&
    percentOff < 100
  ) {
    const zheTenths = Math.round((100 - percentOff) * 10);
    if (Math.abs((100 - percentOff) * 10 - zheTenths) < 1e-6 && zheTenths % 10 === 0) {
      return `${zheTenths / 100} 折`;
    }
  }
  return fallback;
}

/**
 * The discount window's last moment is exclusive, so "before" the local date
 * of `endsAt` is never later than the real end, whatever the time zone.
 */
export function formatDiscountEnd(discount: WorkspaceLaunchDiscount, locale: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: "long" }).format(new Date(discount.endsAt));
}

/**
 * What Free's limits do to this workspace: `enforced` once any of them
 * blocks, `counted` while every one is only observed or off, and `unknown`
 * until all three have answered, so the dialog never promises either.
 */
export function resolveLimitsMode(
  actions: ("off" | "observe" | "enforce" | undefined)[],
): "counted" | "enforced" | "unknown" {
  if (actions.some((action) => action === "enforce")) return "enforced";
  return actions.every((action) => action !== undefined) ? "counted" : "unknown";
}

/**
 * Starts the trial and reports the outcome. Resolves true once the trial
 * started, and also when Cloud refused because the offer was out of date
 * (another manager started it, the workspace paid): either way there is
 * nothing left to offer. `triggerSource` names the surface offering it.
 */
export function useStartTrialAction(wsId: string, triggerSource?: string) {
  const { t } = useT("billing");
  const mutation = useStartWorkspaceTrial(wsId);
  const start = async (): Promise<boolean> => {
    try {
      await mutation.mutateAsync(triggerSource);
      toast.success(t(($) => $.launch.started, { count: LAUNCH_TRIAL_DAYS }));
      return true;
    } catch (error) {
      if (error instanceof ApiError && error.status === 409 && errorCode(error) === "trial_unavailable") {
        toast(t(($) => $.launch.unavailable_title), {
          description: t(($) => $.launch.unavailable_body),
        });
        return true;
      }
      toast.error(t(($) => $.launch.failed));
      return false;
    }
  };
  return { start, isPending: mutation.isPending };
}

/**
 * The launch announcement (MUL-9416 §6) for an owner or admin of a workspace
 * created before automatic trials: the plans, the Business trial it can start,
 * whether Free's limits block yet, and the launch discount while it lasts.
 *
 * It appears once per workspace per user on this device, only while Cloud says
 * the workspace may start a trial. It is workspace-scoped, so it neither reads
 * nor spends the account-level `session.prompted` budget (switching workspaces
 * in the same session still offers each eligible workspace its own trial), and
 * it waits while the source survey or another app modal is active so dialogs
 * never stack.
 */
export function LaunchOfferDialog({ wsId, userId }: { wsId: string; userId?: string | null }) {
  const { t } = useT("billing");
  const locale = useLocale();
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const seen = useTrialNoticeStore((s) => hasSeenLaunchOffer(s.seen, wsId, userId));
  const markSeenKey = useTrialNoticeStore((s) => s.markSeen);
  const markSeen = () => markSeenKey(launchOfferNoticeKey(wsId, userId));
  const surveyPending = useSessionPromptStore((s) => s.surveyPending);
  const sessionDialogOpen = useSessionPromptStore((s) => s.activeDialogs.length > 0);
  const modalOpen = useModalStore((s) => s.modal !== null || s.limitRecoveryWorkspaceId !== null);
  const blocked = surveyPending || sessionDialogOpen || modalOpen;
  const { data: summary } = useQuery(workspaceSubscriptionSummaryOptions(wsId));
  const eligible = summary?.availableActions.startTrial === true;
  const [open, setOpen] = useState(false);
  const shownTrackedRef = useRef<string | null>(null);
  const { start, isPending } = useStartTrialAction(wsId, "launch_offer");

  useEffect(() => {
    if (seen || !eligible || blocked) {
      if (open) setOpen(false);
      return;
    }
    if (!open) setOpen(true);
  }, [blocked, eligible, open, seen]);

  const visible = open && !seen && !blocked;

  const { data: prices } = useQuery({ ...workspaceSubscriptionPricesOptions(wsId), enabled: visible });
  // Whether Free's limits block yet decides what the dialog promises about
  // them (MUL-10573): the rollout starts with every limit observed. Read from
  // eligibility on, so the row is usually there when the dialog opens.
  const readLimits = eligible && !seen;
  const limitReads = [
    useQuery({ ...memberLimitOptions(wsId), enabled: readLimits }),
    useQuery({ ...storageUsageOptions(wsId), enabled: readLimits }),
    useQuery({ ...autopilotQuotaUsageOptions(wsId), enabled: readLimits }),
  ];
  const limitsMode = resolveLimitsMode(limitReads.map((read) => read.data?.action));
  const discount = prices?.launchDiscount ?? null;
  const showDiscount = discount !== null && Date.parse(discount.endsAt) > Date.now();
  const humanMembers = summary?.humanMembers ?? null;

  useEffect(() => {
    if (!visible || shownTrackedRef.current === wsId) return;
    shownTrackedRef.current = wsId;
    captureLaunchOfferAction({
      workspaceId: wsId,
      action: "shown",
      limitsMode,
      hasLaunchDiscount: showDiscount,
      humanMembers,
    });
  }, [humanMembers, limitsMode, showDiscount, visible, wsId]);

  if (!visible) return null;
  const rows: { icon: IconComponent; title: string; body: string }[] = [
    {
      icon: Sparkles,
      title: t(($) => $.launch.trial_title, { count: LAUNCH_TRIAL_DAYS }),
      body: t(($) => $.launch.trial_body),
    },
  ];
  if (limitsMode === "counted") {
    rows.push({
      icon: Shield,
      title: t(($) => $.launch.unchanged_title),
      body: t(($) => $.launch.unchanged_body),
    });
  } else if (limitsMode === "enforced") {
    rows.push({
      icon: Gauge,
      title: t(($) => $.launch.enforced_title),
      body: t(($) => $.launch.enforced_body),
    });
  }
  if (showDiscount && discount) {
    const discountLabel = formatLaunchDiscountLabel(
      discount.percentOff,
      locale,
      t(($) => $.workspace.upgrade.launch_discount_badge, {
        percent: discount.percentOff,
      }),
    );
    rows.push({
      icon: Gift,
      title: isFirstYearDiscount(discount)
        ? t(($) => $.launch.discount_title_first_year, { discount: discountLabel })
        : t(($) => $.launch.discount_title_yearly, { discount: discountLabel }),
      body: t(($) => $.launch.discount_body, { date: formatDiscountEnd(discount, locale) }),
    });
  }

  const dismiss = () => {
    captureLaunchOfferAction({
      workspaceId: wsId,
      action: "dismiss",
      limitsMode,
      hasLaunchDiscount: showDiscount,
      humanMembers,
    });
    markSeen();
  };

  return (
    <Dialog open onOpenChange={(next) => (next || isPending ? undefined : dismiss())}>
      <DialogContent
        data-slot="launch-offer"
        showCloseButton={false}
        className="gap-0 overflow-hidden p-0 sm:max-w-lg"
      >
        <div className="flex items-start justify-between gap-6 bg-foreground px-6 py-6 text-background">
          <div className="min-w-0 space-y-2">
            <p className="text-caption font-medium tracking-wide uppercase opacity-70">
              {t(($) => $.launch.eyebrow)}
            </p>
            <DialogTitle className="text-title-sm font-semibold text-balance text-background">
              {t(($) => $.launch.headline)}
            </DialogTitle>
            <p className="text-label text-balance opacity-70">{t(($) => $.launch.subtitle)}</p>
          </div>
          <div aria-hidden="true" className="grid shrink-0 grid-cols-4 gap-1.5">
            {Array.from({ length: 16 }, (_, i) => (
              <span
                key={i}
                className={i % 5 === 3 || i % 7 === 0 ? "size-4 rounded-sm bg-brand/70" : "size-4 rounded-sm bg-background/20"}
              />
            ))}
          </div>
        </div>
        <div className="px-6 py-5">
          <ul className="space-y-4">
            {rows.map(({ icon: Icon, title, body }, index) => (
              <li key={title} className="flex items-start gap-3">
                <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-muted">
                  <Icon aria-hidden="true" className="size-4 text-muted-foreground" />
                </span>
                <div className="min-w-0">
                  <p className="text-body font-medium">{title}</p>
                  {/* The trial is what the dialog offers, so its terms describe it. */}
                  {index === 0 ? (
                    <DialogDescription className="text-label">{body}</DialogDescription>
                  ) : (
                    <p className="text-label text-muted-foreground">{body}</p>
                  )}
                </div>
              </li>
            ))}
          </ul>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-surface-border bg-muted/40 px-4 py-3">
          <Button
            variant="ghost"
            disabled={isPending}
            onClick={() => {
              captureLaunchOfferAction({
                workspaceId: wsId,
                action: "view_plans",
                limitsMode,
                hasLaunchDiscount: showDiscount,
                humanMembers,
              });
              markSeen();
              navigation.push(`${paths.settings()}?tab=billing&from=launch_offer`);
            }}
          >
            {t(($) => $.launch.view_plans)}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="outline" disabled={isPending} onClick={dismiss}>
              {t(($) => $.launch.later)}
            </Button>
            <Button
              disabled={isPending}
              onClick={async () => {
                captureLaunchOfferAction({
                  workspaceId: wsId,
                  action: "start_trial",
                  limitsMode,
                  hasLaunchDiscount: showDiscount,
                  humanMembers,
                });
                if (await start()) markSeen();
              }}
            >
              {t(($) => $.launch.start)}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
