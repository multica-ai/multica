"use client";

import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { autopilotQuotaUsageOptions } from "@multica/core/autopilots";
import {
  launchOfferNoticeKey,
  memberLimitOptions,
  storageUsageOptions,
  useTrialNoticeStore,
  workspaceSubscriptionPricesOptions,
} from "@multica/core/billing";
import { useWorkspacePaths } from "@multica/core/paths";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { WorkspaceLaunchDiscount } from "@multica/core/types";
import { Gauge, Gift, Shield, Sparkles } from "@multica/ui/icons";
import type { IconComponent } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useLocale, useT } from "../i18n";
import { useNavigation } from "../navigation";

/** Once or for twelve months on a yearly plan both mean the first year. */
export function isFirstYearDiscount(discount: WorkspaceLaunchDiscount): boolean {
  return (
    discount.duration === "once" ||
    (discount.duration === "repeating" && discount.durationInMonths === 12)
  );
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
 * The launch announcement (MUL-9416 §6) for an owner or admin of a workspace
 * created before automatic trials: the plans, the Business trial Cloud has
 * already given it and until when, whether Free's limits block yet, and the
 * launch discount while it lasts. There is nothing to claim, so it only
 * informs.
 *
 * The host mounts it while that trial is active. It appears once per
 * workspace on this device, and never on top of another prompt this session:
 * a later session shows it instead.
 */
export function LaunchOfferDialog({ wsId, trialEndsAt }: { wsId: string; trialEndsAt: number }) {
  const { t } = useT("billing");
  const locale = useLocale();
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const key = launchOfferNoticeKey(wsId);
  const seen = useTrialNoticeStore((s) => s.seen.includes(key));
  const markSeenKey = useTrialNoticeStore((s) => s.markSeen);
  const markSeen = () => markSeenKey(key);
  const surveyPending = useSessionPromptStore((s) => s.surveyPending);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (open || seen || surveyPending) return;
    const session = useSessionPromptStore.getState();
    if (session.prompted) return;
    session.markPrompted();
    setOpen(true);
  }, [open, seen, surveyPending]);

  const { data: prices } = useQuery({ ...workspaceSubscriptionPricesOptions(wsId), enabled: open && !seen });
  // Whether Free's limits block yet decides what the dialog promises about
  // them (MUL-10573). Read from mount on, so the row is usually there when
  // the dialog opens.
  const readLimits = !seen;
  const limitReads = [
    useQuery({ ...memberLimitOptions(wsId), enabled: readLimits }),
    useQuery({ ...storageUsageOptions(wsId), enabled: readLimits }),
    useQuery({ ...autopilotQuotaUsageOptions(wsId), enabled: readLimits }),
  ];
  if (!open || seen) return null;
  const limitsMode = resolveLimitsMode(limitReads.map((read) => read.data?.action));

  const discount = prices?.launchDiscount ?? null;
  const showDiscount = discount !== null && Date.parse(discount.endsAt) > Date.now();
  const rows: { icon: IconComponent; title: string; body: string }[] = [
    {
      icon: Sparkles,
      title: t(($) => $.launch.trial_title, {
        date: new Intl.DateTimeFormat(locale, { dateStyle: "long" }).format(new Date(trialEndsAt)),
      }),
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
    rows.push({
      icon: Gift,
      title: isFirstYearDiscount(discount)
        ? t(($) => $.launch.discount_title_first_year, { percent: discount.percentOff })
        : t(($) => $.launch.discount_title_yearly, { percent: discount.percentOff }),
      body: t(($) => $.launch.discount_body, { date: formatDiscountEnd(discount, locale) }),
    });
  }

  return (
    <Dialog open onOpenChange={(next) => (next ? undefined : markSeen())}>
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
                  {/* The trial is what the dialog announces, so its terms describe it. */}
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
            onClick={() => {
              markSeen();
              navigation.push(`${paths.settings()}?tab=billing`);
            }}
          >
            {t(($) => $.launch.view_plans)}
          </Button>
          <Button onClick={markSeen}>{t(($) => $.launch.got_it)}</Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
