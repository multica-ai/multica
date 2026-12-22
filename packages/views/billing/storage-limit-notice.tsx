"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { CircleAlert, CircleCheck, Paperclip, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import type {
  WorkspaceSubscriptionInterval,
  WorkspaceSubscriptionPrices,
  WorkspaceSubscriptionSummary,
} from "@multica/core/types";
import { memberListOptions, workspaceListOptions } from "@multica/core/workspace/queries";
import { paths, useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import {
  capturePaywallSeen,
  formatStorageBytes,
  isScaleCheaperThan,
  planMonthlyTotalMinorAmount,
  planTotalMinorAmount,
  storageLimitReachedFromError,
  storageUsageOptions,
  workspaceSubscriptionPricesOptions,
  workspaceSubscriptionSummaryOptions,
  type StorageLimitReached,
} from "@multica/core/billing";
import { useOptionalNavigation } from "../navigation";
import { useLocale, useT } from "../i18n";
import { formatStripeMinorAmount } from "../settings/components/billing-format";
import { StorageComparison, storageUpgradeHref, type StorageUpload } from "./storage-upgrade";
import { StorageCleanupDialog } from "./storage-cleanup-dialog";
import { LAUNCH_TRIAL_DAYS, useStartTrialAction } from "./launch-offer";

/** An upload the storage limit refused, as the notice shows it. */
export interface StorageLimitRefusal extends StorageLimitReached {
  filename: string;
  /** "copy" when a sub-issue's copy of its source attachments was refused. */
  kind?: "upload" | "copy";
  /** The refused file, kept so it can be uploaded again once there is room. */
  file?: File;
}

/** The refusal behind error, or null when error is any other failure. */
export function storageLimitRefusal(
  error: unknown,
  filename: string,
  file?: File,
): StorageLimitRefusal | null {
  const reached = storageLimitReachedFromError(error);
  return reached ? { ...reached, filename, ...(file ? { file } : {}) } : null;
}

interface ScaleStorageOption {
  upgradeHref: string;
  upload: StorageUpload;
  scaleBytes: number;
  interval: WorkspaceSubscriptionInterval;
  /** Purchased seats plus the minimum extra seats needed to fit this upload. */
  seatsAfterAdd: number;
}

type UpgradeAction =
  | { kind: "manage" | "view_plans"; href: string }
  | { kind: "add_seats"; href: string; bytesPerSeat: number; scaleOption?: ScaleStorageOption }
  | {
      kind: "start_trial" | "upgrade_pro" | "upgrade_business" | "upgrade_scale";
      href: string;
      upgradeHref: string;
      upload: StorageUpload;
      comparison?: WorkspaceSubscriptionSummary["storageUpgrade"];
    };

function storageLimitAction(
  workspaceSlug: string | null,
  role: string | null,
  summary: WorkspaceSubscriptionSummary | null | undefined,
  refusal: StorageLimitRefusal,
): UpgradeAction | null {
  if (!workspaceSlug || (role !== "owner" && role !== "admin")) return null;
  const billing = `${paths.workspace(workspaceSlug).settings()}?tab=billing`;
  switch (summary?.entitlement.plan) {
    case "free":
    case "pro": {
      const changePlan = summary.entitlement.plan === "pro";
      const allowed = changePlan ? summary.availableActions.changePlan : summary.availableActions.checkout;
      const limits = summary.storageUpgrade;
      const bytes = refusal.requestedBytes ?? refusal.file?.size;
      const plans = { kind: "view_plans", href: `${billing}&from=storage_limit` } as const;
      if (!allowed || !limits || bytes == null || refusal.usedBytes == null) return plans;
      const required = refusal.usedBytes + bytes;
      let plan: "pro" | "business" | "scale";
      if (!changePlan && required <= limits.proBytes) {
        plan = "pro";
      } else if (required <= limits.businessBytes) {
        plan = "business";
      } else if (limits.scaleBytes != null && required <= limits.scaleBytes) {
        plan = "scale";
      } else {
        return plans;
      }

      // Pending invitations count at checkout but not for a no-card trial.
      const trial = !changePlan && summary.availableActions.startTrial &&
        limits.trialBytes != null && required <= limits.trialBytes;
      const upgradeHref = `${billing}&upgrade=${plan}`;
      return {
        kind: trial
          ? "start_trial"
          : plan === "pro"
            ? "upgrade_pro"
            : plan === "business"
              ? "upgrade_business"
              : "upgrade_scale",
        href: trial ? plans.href : upgradeHref,
        upgradeHref,
        upload: { workspaceId: summary.entitlement.workspaceId, plan, filename: refusal.filename, bytes, changePlan },
        comparison: !changePlan && plan !== "pro" ? limits : null,
      };
    }
    case "business": {
      const limits = summary.storageUpgrade;
      const bytes = refusal.requestedBytes ?? refusal.file?.size;
      const currentLimit = summary.entitlement.limits.storageBytes?.limit ?? 0;
      // Trial workspaces also report Business; they have no purchased seats.
      const bytesPerSeat = purchasableBytesPerSeat(summary);
      const purchasedSeats = summary.seatCapacity?.purchased ?? summary.humanMembers;
      const additionalSeats =
        bytesPerSeat !== null && bytes != null && refusal.usedBytes != null
          ? minAdditionalSeatsForUpload(purchasedSeats, currentLimit, refusal.usedBytes + bytes)
          : 1;
      const scaleOption: ScaleStorageOption | undefined =
        summary.availableActions.changePlan &&
        limits?.scaleBytes != null &&
        limits.scaleBytes > currentLimit &&
        bytes != null &&
        refusal.usedBytes != null &&
        refusal.usedBytes + bytes <= limits.scaleBytes
          ? {
              upgradeHref: `${billing}&upgrade=scale`,
              upload: {
                workspaceId: summary.entitlement.workspaceId,
                plan: "scale",
                filename: refusal.filename,
                bytes,
                changePlan: true,
              },
              scaleBytes: limits.scaleBytes,
              interval: summary.billingInterval ?? "year",
              seatsAfterAdd: purchasedSeats + additionalSeats,
            }
          : undefined;
      if (bytesPerSeat !== null) {
        return {
          kind: "add_seats",
          href: `${billing}&upgrade=seats`,
          bytesPerSeat,
          ...(scaleOption ? { scaleOption } : {}),
        };
      }
      if (scaleOption) {
        return {
          kind: "upgrade_scale",
          href: scaleOption.upgradeHref,
          upgradeHref: scaleOption.upgradeHref,
          upload: scaleOption.upload,
          comparison: null,
        };
      }
      return { kind: "manage", href: billing };
    }
    case "scale":
      return { kind: "manage", href: billing };
    default:
      return { kind: "view_plans", href: billing };
  }
}

/**
 * Billing with the storage cleanup open (MUL-11338), for an admin who cannot
 * open it in place: the billing tab consumes `cleanup=storage`.
 */
function storageCleanupHref(workspaceSlug: string): string {
  return `${paths.workspace(workspaceSlug).settings()}?tab=billing&cleanup=storage`;
}

/**
 * The storage one more seat adds, when the caller may add seats now. Only
 * purchased seats scale paid storage, so the limit divides by them.
 */
function purchasableBytesPerSeat(summary: WorkspaceSubscriptionSummary): number | null {
  const seats = summary.seatCapacity?.purchased ?? 0;
  const limit = summary.entitlement.limits.storageBytes?.limit;
  if (!summary.availableActions.purchaseSeats || seats <= 0 || limit == null || limit <= 0) return null;
  return limit / seats;
}

/**
 * Minimum extra paid seats Business needs to hold an upload. Uses exact
 * integer arithmetic (`k * currentLimit >= shortfall * purchasedSeats`) so
 * multi-terabyte byte counts never round the seat boundary wrong.
 */
function minAdditionalSeatsForUpload(
  purchasedSeats: number,
  currentLimit: number,
  requiredBytes: number,
): number {
  if (purchasedSeats <= 0 || currentLimit <= 0) return 1;
  const shortfall = requiredBytes - currentLimit;
  if (shortfall <= 0) return 1;
  const numerator = BigInt(Math.ceil(shortfall)) * BigInt(purchasedSeats);
  const denominator = BigInt(Math.floor(currentLimit));
  if (denominator <= 0n) return 1;
  const needed = Number((numerator + denominator - 1n) / denominator);
  return Math.max(1, needed);
}

/**
 * Appends a sentence to the notice body. Chinese and Japanese sentences end
 * in full-width punctuation and are not separated by a space.
 */
function appendSentence(body: string, sentence: string): string {
  return /[。！？]$/.test(body) ? body + sentence : `${body} ${sentence}`;
}

function useStorageLimitCopy() {
  const { t, i18n } = useT("billing");
  const locale = i18n.language;
  return useCallback(
    (
      refusal: StorageLimitRefusal,
      action: UpgradeAction | null,
      prices?: WorkspaceSubscriptionPrices | null,
    ) => {
      const formatPlanRate = (
        plan: "business" | "scale",
        interval: WorkspaceSubscriptionInterval,
      ): string | null => {
        if (!prices) return null;
        const monthly = planMonthlyTotalMinorAmount(plan, prices, interval, 1);
        const amt = monthly ?? planTotalMinorAmount(plan, prices, interval, 1);
        if (!amt) return null;
        const formatted = formatStripeMinorAmount(amt.amount, amt.currency, locale);
        if (!formatted) return null;
        return monthly
          ? interval === "year"
            ? t(($) => $.workspace.upgrade.flat_price_year_monthly, { price: formatted })
            : t(($) => $.workspace.upgrade.flat_price_month, { price: formatted })
          : t(($) => $.workspace.upgrade.flat_price_year, { price: formatted });
      };
      const title =
        refusal.kind === "copy"
          ? t(($) => $.storage_limit.copy_title)
          : t(($) => $.storage_limit.title, { filename: refusal.filename });
      let body: string;
      if (!action) {
        body = t(($) => $.storage_limit.member_body);
      } else if (refusal.usedBytes !== null && refusal.limitBytes !== null) {
        body = t(($) => $.storage_limit.admin_body, {
          used: formatStorageBytes(refusal.usedBytes, locale),
          limit: formatStorageBytes(refusal.limitBytes, locale),
        });
      } else {
        body = t(($) => $.storage_limit.admin_body_no_figures);
      }
      if (action?.kind === "start_trial") {
        body = appendSentence(body, t(($) => $.storage_limit.trial_body, { count: LAUNCH_TRIAL_DAYS }));
      } else if (action?.kind === "add_seats") {
        if (action.scaleOption) {
          const seatStorage = formatStorageBytes(action.bytesPerSeat, locale);
          const scaleStorage = formatStorageBytes(action.scaleOption.scaleBytes, locale);
          const seatPrice = formatPlanRate("business", action.scaleOption.interval);
          const scalePrice = formatPlanRate("scale", action.scaleOption.interval);
          body = appendSentence(
            body,
            seatPrice && scalePrice
              ? t(($) => $.storage_limit.business_seats_or_scale_priced, {
                  storage: seatStorage,
                  seatPrice,
                  scaleStorage,
                  scalePrice,
                })
              : t(($) => $.storage_limit.business_seats_or_scale, {
                  storage: seatStorage,
                  scaleStorage,
                }),
          );
        } else {
          body = appendSentence(body, t(($) => $.storage_limit.business_seats, {
            storage: formatStorageBytes(action.bytesPerSeat, locale),
          }));
        }
      }
      const upgradeProLabel = t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan.pro) });
      const scaleLabel = t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan.scale) });
      const scalePreferred =
        action?.kind === "add_seats" &&
        action.scaleOption != null &&
        isScaleCheaperThan(
          "business",
          prices,
          action.scaleOption.interval,
          action.scaleOption.seatsAfterAdd,
        );
      const label = action
        ? {
            start_trial: action.kind === "start_trial" && action.comparison
              ? t(($) => $.launch.trial_title, { count: LAUNCH_TRIAL_DAYS })
              : t(($) => $.storage_limit.start_trial, { count: LAUNCH_TRIAL_DAYS }),
            upgrade_pro: upgradeProLabel,
            upgrade_business: t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan.business) }),
            upgrade_scale: scaleLabel,
            add_seats: scalePreferred ? scaleLabel : t(($) => $.workspace.actions.add_seats),
            manage: t(($) => $.workspace.actions.manage),
            view_plans: t(($) => $.paid_feature.view_plans),
          }[action.kind]
        : null;
      // Admins can also free space, by deleting old attachments of closed
      // issues, instead of buying more (MUL-11338).
      const cleanupLabel = action ? t(($) => $.storage_cleanup.action) : null;
      const upgradeLabel =
        action?.kind === "start_trial"
          ? t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan[action.upload.plan]) })
          : action?.kind === "add_seats" && action.scaleOption
            ? scalePreferred
              ? t(($) => $.workspace.actions.add_seats)
              : scaleLabel
            : null;
      return { title, body, label, upgradeLabel, cleanupLabel, scalePreferred };
    },
    [locale, t],
  );
}

/** The current user's admin action, from live queries. */
function useStorageLimitAction(refusal: StorageLimitRefusal): {
  action: UpgradeAction | null;
  prices: WorkspaceSubscriptionPrices | null | undefined;
} {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const userId = useAuthStore((state) => state.user?.id ?? null);
  const members = useQuery({ ...memberListOptions(wsId), enabled: wsId.length > 0 });
  const role = members.data?.find((m) => m.user_id === userId)?.role ?? null;
  const isAdmin = role === "owner" || role === "admin";
  const summary = useQuery({ ...workspaceSubscriptionSummaryOptions(wsId), enabled: isAdmin });
  const action = storageLimitAction(workspace?.slug ?? null, role, summary.data, refusal);
  const needsPrices = action?.kind === "add_seats" && action.scaleOption != null;
  const prices = useQuery({
    ...workspaceSubscriptionPricesOptions(wsId),
    enabled: isAdmin && needsPrices && wsId.length > 0,
  });
  return { action, prices: needsPrices ? prices.data : undefined };
}

/**
 * The card a composer shows under its editor when the storage limit refused
 * a file. The file was not uploaded; everything already attached stays.
 *
 * A Free workspace that may still start its Business trial starts it right
 * here (MUL-10771); the card then says so and, when the composer passes
 * `onRetry`, uploads the refused file again on request.
 */
export function StorageLimitNotice({
  refusal,
  onDismiss,
  onRetry,
  className,
}: {
  refusal: StorageLimitRefusal;
  onDismiss: () => void;
  /** Uploads the refused file again, the way the composer attaches one. */
  onRetry?: (file: File) => void;
  className?: string;
}) {
  const { t } = useT("billing");
  const workspace = useCurrentWorkspace();
  const navigation = useOptionalNavigation();
  const describe = useStorageLimitCopy();
  const trackedRef = useRef<StorageLimitRefusal | null>(null);
  const [cleanupOpen, setCleanupOpen] = useState(false);
  const { start: startTrial, isPending: trialPending } = useStartTrialAction(
    workspace?.id ?? "",
    "storage_limit",
  );
  const [lastAttempt, setAttempt] = useState<{
    refusal: StorageLimitRefusal;
    result: "started" | "unavailable" | "cleaned";
    freedBytes?: number;
    trialRefused?: boolean;
    settledAt: number;
  } | null>(null);
  const attempt = lastAttempt?.refusal === refusal ? lastAttempt : null;
  // Another admin may have changed plans. Check the actual upload budget
  // before offering a retry, even if a previous usage read is cached.
  const checkSpace = attempt?.result === "unavailable" || attempt?.result === "cleaned";
  const usage = useQuery({
    ...storageUsageOptions(workspace?.id ?? ""),
    enabled: checkSpace && !!workspace,
    staleTime: 0,
  });
  // Ignore pre-conflict cache entries, but keep confirmed usage during background refreshes.
  const current =
    checkSpace && usage.isSuccess && usage.dataUpdatedAt >= attempt.settledAt
      ? usage.data
      : null;
  const fileFits =
    refusal.file !== undefined &&
    current?.usedBytes != null &&
    current.limitBytes != null &&
    current.usedBytes + refusal.file.size <= current.limitBytes;
  const effective = current ? { ...refusal, usedBytes: current.usedBytes, limitBytes: current.limitBytes } : refusal;
  const { action: planAction, prices: businessPrices } = useStorageLimitAction(effective);
  const trialRefused = attempt?.result === "unavailable" || attempt?.trialRefused;
  // Don't offer the refused trial again if the summary refresh fails.
  const action: UpgradeAction | null =
    trialRefused && planAction?.kind === "start_trial"
      ? { kind: "view_plans", href: planAction.href }
      : planAction;
  const { title, body, label, upgradeLabel, cleanupLabel, scalePreferred } = describe(
    effective,
    action,
    businessPrices,
  );
  const comparison = action && "comparison" in action && action.comparison;
  const locale = useLocale();

  useEffect(() => {
    if (trackedRef.current === refusal) return;
    trackedRef.current = refusal;
    capturePaywallSeen({
      workspaceId: workspace?.id,
      gate: "storage_bytes",
      mode: "enforce",
      state: "reached",
      triggerSource: "storage_limit",
    });
  }, [refusal, workspace?.id]);

  const dismissButton = (
    <Button
      type="button"
      size="icon-xs"
      variant="ghost"
      aria-label={t(($) => $.storage_limit.dismiss)}
      className="text-muted-foreground"
      onClick={onDismiss}
    >
      <X />
    </Button>
  );

  if (attempt?.result === "started" || fileFits) {
    const retryFile = refusal.kind !== "copy" && onRetry ? refusal.file : undefined;
    return (
      <div
        role="status"
        className={cn(
          "flex items-start gap-3 rounded-md border border-success/30 bg-success/5 px-3 py-2",
          className,
        )}
      >
        <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" aria-hidden />
        <div className="min-w-0 flex-1">
          <p className="truncate text-body font-medium text-foreground">
            {attempt?.result === "started"
              ? t(($) => $.storage_limit.trial_started_title)
              : t(($) => $.storage_limit.space_available)}
          </p>
          <p className="text-caption text-muted-foreground">
            {retryFile && attempt?.result === "cleaned" && current?.limitBytes != null && current.usedBytes != null
              ? t(($) => $.storage_limit.cleaned, {
                  freed: formatStorageBytes(attempt.freedBytes ?? 0, locale),
                  available: formatStorageBytes(current.limitBytes - current.usedBytes, locale),
                  filename: retryFile.name,
                  size: formatStorageBytes(retryFile.size, locale),
                })
              : retryFile
              ? t(($) => $.storage_limit.trial_started_retry_body, { filename: refusal.filename })
              : refusal.kind === "copy"
                ? t(($) => $.storage_limit.trial_started_copy_body)
                : t(($) => $.storage_limit.trial_started_body)}
          </p>
          {retryFile && onRetry ? (
            <div className="mt-2 flex flex-wrap gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => {
                  // Dismiss first: the retry may be refused again, and that
                  // refusal must not be cleared by this click.
                  onDismiss();
                  onRetry(retryFile);
                }}
              >
                {t(($) => $.storage_limit.retry)}
              </Button>
            </div>
          ) : null}
        </div>
        {dismissButton}
      </div>
    );
  }

  const primary =
    action?.kind === "start_trial" && workspace
      ? {
          label,
          onClick: async () => {
            const result = await startTrial();
            if (result !== "failed") setAttempt({ refusal, result, settledAt: Date.now() });
          },
        }
      : action?.kind === "add_seats" && action.scaleOption && scalePreferred && label && navigation
        ? {
            label,
            onClick: () =>
              navigation.push(
                storageUpgradeHref(action.scaleOption!.upgradeHref, action.scaleOption!.upload),
              ),
          }
        : action && label && navigation
          ? { label, onClick: () => navigation.push(actionHref(action)) }
          : null;
  const upgrade =
    action?.kind === "start_trial" && upgradeLabel && navigation
      ? { label: upgradeLabel, onClick: () => navigation.push(storageUpgradeHref(action.upgradeHref, action.upload)) }
      : action?.kind === "add_seats" && action.scaleOption && upgradeLabel && navigation
        ? {
            label: upgradeLabel,
            onClick: () =>
              navigation.push(
                scalePreferred
                  ? action.href
                  : storageUpgradeHref(action.scaleOption!.upgradeHref, action.scaleOption!.upload),
              ),
          }
        : null;
  return (
    <div
      role="alert"
      className={cn(
        "flex items-start gap-3 rounded-md border px-3 py-2",
        comparison ? "bg-muted/40" : "border-destructive/30 bg-destructive/5",
        className,
      )}
    >
      {comparison ? <CircleAlert className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden /> :
        <Paperclip className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />}
      <div className="min-w-0 flex-1">
        <p className="truncate text-body font-medium text-foreground">{title}</p>
        {comparison && effective.usedBytes != null ? (
          <>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.storage_limit.compare, {
                used: formatStorageBytes(effective.usedBytes, locale),
                size: formatStorageBytes(action.upload.bytes, locale),
              })}
            </p>
            <StorageComparison limits={comparison} required={effective.usedBytes + action.upload.bytes} />
          </>
        ) : <p className="text-caption text-muted-foreground">{body}</p>}
        {/* Actions sit under the copy so a narrow composer keeps it readable. */}
        {(cleanupLabel && workspace) || primary ? (
          <div className="mt-2 flex flex-wrap gap-2">
            {primary ? (
              <Button
                type="button"
                size="sm"
                disabled={trialPending}
                onClick={() => void primary.onClick()}
              >
                {primary.label}
              </Button>
            ) : null}
            {upgrade ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={trialPending}
                onClick={upgrade.onClick}
              >
                {upgrade.label}
              </Button>
            ) : null}
            {cleanupLabel && workspace ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={trialPending}
                onClick={() => setCleanupOpen(true)}
              >
                {cleanupLabel}
              </Button>
            ) : null}
          </div>
        ) : null}
      </div>
      {dismissButton}
      {cleanupOpen && workspace ? (
        <StorageCleanupDialog
          wsId={workspace.id}
          open={cleanupOpen}
          onOpenChange={setCleanupOpen}
          onCleaned={(freedBytes) => {
            setAttempt({ refusal, result: "cleaned", freedBytes, trialRefused, settledAt: Date.now() });
            // A second cleanup leaves the query enabled. Join its invalidation
            // request, or read again if that request already finished.
            if (checkSpace) void usage.refetch({ cancelRefetch: false });
          }}
        />
      ) : null}
    </div>
  );
}

/**
 * For uploads outside an editor (avatars, feedback, docs): returns a handler
 * that toasts the same notice and reports true for a storage refusal, false
 * for anything else so the caller shows its usual failure.
 *
 * It subscribes to no query, so a host pays nothing until a refusal happens;
 * the caller's role and plan are looked up then, from the cache when it has
 * them.
 */
export function useStorageLimitToast() {
  const client = useQueryClient();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  const describe = useStorageLimitCopy();
  return useCallback(
    (error: unknown, filename: string): boolean => {
      const refusal = storageLimitRefusal(error, filename);
      if (!refusal) return false;
      capturePaywallSeen({
        gate: "storage_bytes",
        mode: "enforce",
        state: "reached",
        triggerSource: "storage_limit",
      });
      void resolveAction(client, slug, refusal).then(({ action, prices }) => {
        const { title, body, label, cleanupLabel, scalePreferred } = describe(refusal, action, prices);
        toast.error(title, {
          description: body,
          action:
            action && label && navigation
              ? {
                  label,
                  // Defer storageUpgradeHref until click: it holds only the
                  // latest pending upload, so showing two notices must not let
                  // the second clobber the first before the user clicks it.
                  onClick: () =>
                    navigation.push(
                      action.kind === "add_seats" && action.scaleOption && scalePreferred
                        ? storageUpgradeHref(action.scaleOption.upgradeHref, action.scaleOption.upload)
                        : actionHref(action),
                    ),
                }
              : undefined,
          cancel:
            cleanupLabel && slug && navigation
              ? { label: cleanupLabel, onClick: () => navigation.push(storageCleanupHref(slug)) }
              : undefined,
        });
      });
      return true;
    },
    [client, describe, navigation, slug],
  );
}

function actionHref(action: UpgradeAction) {
  return action.kind === "upgrade_pro" ||
    action.kind === "upgrade_business" ||
    action.kind === "upgrade_scale"
    ? storageUpgradeHref(action.href, action.upload)
    : action.href;
}

async function resolveAction(
  client: QueryClient,
  slug: string | null,
  refusal: StorageLimitRefusal,
): Promise<{ action: UpgradeAction | null; prices?: WorkspaceSubscriptionPrices | null }> {
  if (!slug) return { action: null };
  try {
    const workspace = client
      .getQueryData(workspaceListOptions().queryKey)
      ?.find((w) => w.slug === slug);
    const userId = useAuthStore.getState?.()?.user?.id ?? null;
    if (!workspace || !userId) return { action: null };
    const members = await client.ensureQueryData(memberListOptions(workspace.id));
    const role = members.find((m) => m.user_id === userId)?.role ?? null;
    if (role !== "owner" && role !== "admin") return { action: null };
    const summary = await client
      .ensureQueryData(workspaceSubscriptionSummaryOptions(workspace.id))
      .catch(() => undefined);
    const action = storageLimitAction(slug, role, summary, refusal);
    const prices =
      action?.kind === "add_seats" && action.scaleOption != null
        ? await client
            .ensureQueryData(workspaceSubscriptionPricesOptions(workspace.id))
            .catch(() => undefined)
        : undefined;
    return { action, prices };
  } catch {
    return { action: null };
  }
}
