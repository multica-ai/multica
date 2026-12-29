"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  CheckCircle2,
  ExternalLink,
  Info,
  Loader2,
  Plus,
  RefreshCw,
} from "@multica/ui/icons";
import { ApiError, errorCode } from "@multica/core/api";
import { prefersReducedMotion } from "@multica/core/appearance";
import { autopilotQuotaUsageOptions } from "@multica/core/autopilots";
import {
  capturePricingViewed,
  isFlatRatePlan,
  isPaidPlan,
  invalidatePlanReads,
  isScaleCheaperThan,
  planMonthlyTotalMinorAmount,
  planTotalMinorAmount,
  useChangeWorkspacePlan,
  useCreateWorkspaceSubscriptionCheckout,
  useCreateWorkspaceSubscriptionPortal,
  usePreviewWorkspacePlanChange,
  useCancelScheduledWorkspacePlanChange,
  useReconcileWorkspaceSubscriptionSeats,
  usePreviewWorkspaceSeatPurchase,
  usePurchaseWorkspaceSeats,
  bindUpgradeInviteCheckout,
  clearUpgradeInvite,
  heldInvitesToOffer,
  listCheckoutHeldInvites,
  memberLimitKeys,
  memberLimitOptions,
  appCallUsageOptions,
  resolveAppCallRow,
  resolveStorageRow,
  storageUsageOptions,
  readUpgradeInvite,
  type HeldInvite,
  workspaceSubscriptionPricesOptions,
  workspaceSubscriptionSummaryOptions,
} from "@multica/core/billing";
import { resolveWorkspaceTrial } from "@multica/core/billing/trial";
import { useFeatureEnabled } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { invitationListOptions } from "@multica/core/workspace/queries";
import type {
  Invitation,
  PurchaseWorkspaceSeatsRequest,
  WorkspacePlanChangePreview,
  WorkspaceSeatPurchasePreview,
  WorkspaceSubscriptionInterval,
  WorkspaceSubscriptionPaidPlan,
  WorkspaceSubscriptionSummary,
} from "@multica/core/types";
import {
  Alert,
  AlertDescription,
  AlertTitle,
} from "@multica/ui/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useLocale, useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { openExternal } from "../../platform";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsCard,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";
import {
  discountedMinorAmount,
  hasActiveWorkspaceSeatCapacity,
  isPlanUpgrade,
  resolveAutopilotUsage,
  resolvePlanChangeTarget,
  resolvePlanChangeTargets,
} from "./billing-state";
import { formatStripeMinorAmount } from "./billing-format";
import { flowToken, LocalizedFlowText, StripeAmountFlow } from "./billing-number-flow";
import { AutopilotAddonDialog } from "../../billing/autopilot-addon-dialog";
import { AutopilotAddonReturnNotice } from "../../billing/autopilot-addon-return-notice";
import { readStorageUpload, StorageReviewPanel, useStorageReview } from "../../billing/storage-upgrade";
import { StorageCleanupDialog } from "../../billing/storage-cleanup-dialog";
import { BillingTrialNotice } from "./billing-trial-section";
import { BillingPlanCard } from "./billing-plan-card";
import {
  BillingComparePlansDialog,
  BillingIntervalToggle,
  BillingPlanCards,
} from "./billing-plan-cards";
import { BillingUsageSection } from "./billing-usage-section";
import { settingsHref } from "./settings-navigation";

export { formatStripeMinorAmount } from "./billing-format";

const CHECKOUT_SYNC_TIMEOUT_MS = 30_000;
const HELD_CHECKOUT_POLL_TIMEOUT_MS = 2 * 60_000;
const UPGRADE_SECTION_ANCHOR = "billing-upgrade";

function latestHeldCheckoutAt(invites: HeldInvite[]): number | null {
  return invites.reduce<number | null>(
    (latest, { checkout }) =>
      checkout ? Math.max(latest ?? checkout.boundAt, checkout.boundAt) : latest,
    null,
  );
}

/**
 * Pending member and admin invitations that have not expired: Cloud reserves a
 * paid seat for each at checkout. Guest invitations never take a seat.
 */
export function countPendingSeatInvitations(invitations: Invitation[], now: number): number {
  return invitations.filter(
    (inv) =>
      inv.status === "pending" &&
      inv.role !== "guest" &&
      Date.parse(inv.expires_at) > now,
  ).length;
}

/** Brings the plan cards into view, as a settings deep link would. */
function scrollToUpgrade() {
  const target = document.querySelector<HTMLElement>(
    `[${SETTINGS_ANCHOR_ATTR}="${UPGRADE_SECTION_ANCHOR}"]`,
  );
  target?.scrollIntoView?.({ block: "start", behavior: prefersReducedMotion() ? "auto" : "smooth" });
}
const SEAT_PURCHASE_POLL_TIMEOUT_MS = 2 * 60_000;
const SEAT_PURCHASE_PREVIEW_DEBOUNCE_MS = 800;

type WorkspaceBillingReturnResult =
  | "success"
  | "cancel"
  | "portal"
  | "autopilot_addon"
  | "autopilot_addon_cancel";

function parseReturnResult(
  value: string | null,
): WorkspaceBillingReturnResult | null {
  switch (value) {
    case "success":
    case "cancel":
    case "portal":
    case "autopilot_addon":
    case "autopilot_addon_cancel":
      return value;
    default:
      return null;
  }
}

function createIdempotencyKey(prefix: string, wsId: string): string {
  const suffix =
    globalThis.crypto?.randomUUID?.() ??
    `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return `${prefix}-${wsId}-${suffix}`.slice(0, 255);
}

interface PlanChangeMessage {
  title: string;
  description: string;
}

function formatDate(value: string | null, locale: string): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(date);
}

function formatDateTime(value: string | null, locale: string): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return new Intl.DateTimeFormat(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

/**
 * A second gate inside the tab keeps direct/test mounts fail-closed. The
 * Settings shell also omits this component and its navigation entry while the
 * flag is absent, so no subscription request is issued in either path.
 */
export function BillingTab() {
  const enabled = useFeatureEnabled(
    BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
    false,
  );
  return enabled ? <BillingTabContent /> : null;
}

function BillingTabContent() {
  const { t } = useT("billing");
  const locale = useLocale();
  const navigation = useNavigation();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const hasReturnParams =
    navigation.searchParams.has("result") ||
    navigation.searchParams.has("session_id");
  // Cloud stamps every Stripe return with the workspace it authorized. A
  // return URL configured with a fixed workspace slug lands here for every
  // workspace, so a return that belongs to another one is handed to
  // /billing/return, which opens the workspace that started it.
  const returnWorkspaceId = navigation.searchParams.get("workspace_id");
  const returnBelongsElsewhere =
    hasReturnParams && !!wsId && !!returnWorkspaceId && returnWorkspaceId !== wsId;
  const returnResultParam = returnBelongsElsewhere
    ? null
    : parseReturnResult(navigation.searchParams.get("result"));
  const returnSessionId = returnBelongsElsewhere
    ? null
    : navigation.searchParams.get("session_id");
  const callbackKey =
    hasReturnParams && !returnBelongsElsewhere
      ? `${navigation.searchParams.get("result") ?? ""}:${returnSessionId ?? ""}`
      : null;
  const [returnState, setReturnState] = useState<{
    workspaceId: string | null;
    result: WorkspaceBillingReturnResult | null;
    observedAt: number | null;
    sessionId: string | null;
  }>(() => ({
    workspaceId: wsId || null,
    result: returnResultParam,
    observedAt: returnResultParam === "success" ? Date.now() : null,
    sessionId: returnSessionId,
  }));
  const returnStateMatchesWorkspace =
    returnState.workspaceId === null || returnState.workspaceId === wsId;
  const returnResult = returnStateMatchesWorkspace ? returnState.result : null;
  const returnObservedAt = returnStateMatchesWorkspace
    ? returnState.observedAt
    : null;
  const initialIntervalParam = navigation.searchParams.get("interval");
  // Opens on Yearly like the pricing page: the launch discount only applies to
  // yearly plans, so Monthly would show regular prices first.
  const [interval, setInterval] = useState<WorkspaceSubscriptionInterval>(() =>
    initialIntervalParam === "month" ? "month" : "year",
  );
  const [comparePlansOpen, setComparePlansOpen] = useState(false);
  const [compareInterval, setCompareInterval] =
    useState<WorkspaceSubscriptionInterval>("month");
  const [checkoutPlan, setCheckoutPlan] =
    useState<WorkspaceSubscriptionPaidPlan>("pro");
  const [checkoutConfirmOpen, setCheckoutConfirmOpen] = useState(false);
  const [planChangeTarget, setPlanChangeTarget] =
    useState<WorkspaceSubscriptionPaidPlan | null>(null);
  const [planChangePreview, setPlanChangePreview] =
    useState<WorkspacePlanChangePreview | null>(null);
  const [planChangePreviewRevision, setPlanChangePreviewRevision] =
    useState(0);
  const [planChangeError, setPlanChangeError] = useState<string | null>(null);
  const [planChangeQuoteChanged, setPlanChangeQuoteChanged] = useState(false);
  const [planChangeMessage, setPlanChangeMessage] = useState<PlanChangeMessage | null>(
    null,
  );
  const [seatPurchaseOpen, setSeatPurchaseOpen] = useState(false);
  const [additionalSeatsInput, setAdditionalSeatsInput] = useState("1");
  const [seatPreview, setSeatPreview] =
    useState<WorkspaceSeatPurchasePreview | null>(null);
  const [seatPreviewRevision, setSeatPreviewRevision] = useState(0);
  const [seatPreviewRefreshing, setSeatPreviewRefreshing] = useState(false);
  const [seatPurchaseError, setSeatPurchaseError] = useState<string | null>(
    null,
  );
  const [seatPurchasePollingTimedOut, setSeatPurchasePollingTimedOut] =
    useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [portalUnavailable, setPortalUnavailable] = useState(false);
  const [seatPurchaseMessage, setSeatPurchaseMessage] = useState<string | null>(
    null,
  );
  const [isSyncingCheckout, setIsSyncingCheckout] = useState(
    returnResult === "success",
  );
  const [syncTimedOut, setSyncTimedOut] = useState(false);
  const pricingViewedRef = useRef<string | null>(null);
  const billingTriggerSource = navigation.searchParams.get("from")?.trim() || undefined;
  const checkoutIntentRef = useRef<{
    wsId: string;
    plan: WorkspaceSubscriptionPaidPlan;
    interval: WorkspaceSubscriptionInterval;
    heldToken: string | null;
    key: string;
  } | null>(null);
  const planChangeIntentRef = useRef<{
    wsId: string;
    key: string;
    preview: WorkspacePlanChangePreview;
  } | null>(null);
  const planChangePreviewKeyRef = useRef("");
  const portalIntentKeyRef = useRef<string | null>(null);
  const seatPurchaseIntentRef = useRef<{
    wsId: string;
    key: string;
    preview: WorkspaceSeatPurchasePreview;
    request: PurchaseWorkspaceSeatsRequest;
  } | null>(null);
  const seatPreviewInputRef = useRef("");
  const seatPreviewCapacityRetryRef = useRef<{
    inputKey: string;
    attempts: number;
  } | null>(null);
  // Set when a purchase was refused because another seat purchase or plan
  // change holds the subscription. The refetched summary would otherwise start
  // a new quote at once and replace that explanation; the user retries by
  // editing the seat count or reopening the dialog.
  const seatPurchaseBlockedRef = useRef(false);
  const blockSeatPurchase = () => {
    seatPurchaseBlockedRef.current = true;
    // A quote already in flight must not clear the explanation either.
    seatPreviewInputRef.current = "";
  };
  const consumedCallbackKeyRef = useRef<string | null>(null);
  const queryClient = useQueryClient();
  // The invitation Members held back for the checkout this page is about to
  // start ("Upgrade and invite"). Only that checkout buys a seat for it.
  const workspaceSlug = workspace?.slug ?? "";
  const [heldInvite, setHeldInvite] = useState<HeldInvite | null>(null);
  const [awaitingHeldCheckoutAt, setAwaitingHeldCheckoutAt] = useState<number | null>(null);
  const [heldCheckoutPollUntil, setHeldCheckoutPollUntil] = useState(0);
  useEffect(() => {
    setHeldInvite(null);
    setAwaitingHeldCheckoutAt(
      workspaceSlug ? latestHeldCheckoutAt(listCheckoutHeldInvites(workspaceSlug)) : null,
    );
  }, [workspaceSlug]);

  // Use the checkout timestamp so reopening Billing does not restart polling.
  // The invitation can still be sent after this window.
  useEffect(() => {
    const deadline =
      awaitingHeldCheckoutAt === null
        ? 0
        : awaitingHeldCheckoutAt + HELD_CHECKOUT_POLL_TIMEOUT_MS;
    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      setHeldCheckoutPollUntil(0);
      return;
    }
    setHeldCheckoutPollUntil(deadline);
    const timeout = window.setTimeout(() => setHeldCheckoutPollUntil(0), remaining);
    return () => window.clearTimeout(timeout);
  }, [awaitingHeldCheckoutAt]);

  // Held invitations the paid plan may have bought a seat for, offered for
  // the person to send or discard.
  const [heldInvitesToConfirm, setHeldInvitesToConfirm] = useState<HeldInvite[]>([]);
  const memberLimitQuery = useQuery(memberLimitOptions(wsId));
  const storageUsageQuery = useQuery(storageUsageOptions(wsId));
  const appCallUsageQuery = useQuery(appCallUsageOptions(wsId));

  useEffect(() => {
    checkoutIntentRef.current = null;
    portalIntentKeyRef.current = null;
    seatPurchaseIntentRef.current = null;
    seatPreviewInputRef.current = "";
    seatPreviewCapacityRetryRef.current = null;
    planChangeIntentRef.current = null;
    planChangePreviewKeyRef.current = "";
    setCheckoutConfirmOpen(false);
    setPlanChangeTarget(null);
    setPlanChangePreview(null);
    setPlanChangeError(null);
    setPlanChangeQuoteChanged(false);
    setPlanChangeMessage(null);
    setSeatPurchaseOpen(false);
    setSeatPreview(null);
    setSeatPreviewRevision(0);
    setSeatPreviewRefreshing(false);
    setSeatPurchaseError(null);
    setSeatPurchasePollingTimedOut(false);
    setPortalUnavailable(false);
    setActionError(null);
    setSeatPurchaseMessage(null);
    setComparePlansOpen(false);
  }, [wsId]);

  useEffect(() => {
    if (!returnBelongsElsewhere) return;
    const forward = new URLSearchParams();
    for (const key of ["workspace_id", "result", "session_id"]) {
      const value = navigation.searchParams.get(key);
      if (value) forward.set(key, value);
    }
    const destination = `/billing/return?${forward.toString()}`;
    if (consumedCallbackKeyRef.current === destination) return;
    consumedCallbackKeyRef.current = destination;
    navigation.replace(destination);
  }, [navigation, returnBelongsElsewhere]);

  // Consume Stripe callback params once, then remove them with replace so a
  // refresh, copied URL, or settings-tab round trip cannot replay a banner or
  // restart subscription polling. Keep unrelated params, especially `tab`.
  useEffect(() => {
    if (!callbackKey || consumedCallbackKeyRef.current === callbackKey) return;
    consumedCallbackKeyRef.current = callbackKey;
    setReturnState({
      workspaceId: wsId || null,
      result: returnResultParam,
      observedAt: returnResultParam === "success" ? Date.now() : null,
      sessionId: returnSessionId,
    });
    if (returnResultParam === "cancel") checkoutIntentRef.current = null;

    const params = new URLSearchParams(navigation.searchParams);
    params.delete("result");
    params.delete("session_id");
    const query = params.toString();
    navigation.replace(
      query ? `${navigation.pathname}?${query}` : navigation.pathname,
    );
  }, [callbackKey, navigation, returnResultParam, returnSessionId, wsId]);

  useEffect(() => {
    if (returnResult !== "success") {
      setIsSyncingCheckout(false);
      setSyncTimedOut(false);
      return;
    }
    setIsSyncingCheckout(true);
    setSyncTimedOut(false);
    const timeout = window.setTimeout(() => {
      setIsSyncingCheckout(false);
      setSyncTimedOut(true);
    }, CHECKOUT_SYNC_TIMEOUT_MS);
    return () => window.clearTimeout(timeout);
  }, [returnResult, wsId]);

  const summaryQuery = useQuery({
    ...workspaceSubscriptionSummaryOptions(wsId),
    // Stripe webhooks may update the summary after the customer returns.
    refetchInterval: (query) =>
      isSyncingCheckout ||
      (query.state.data?.seatCapacity?.activePurchase &&
        !seatPurchasePollingTimedOut)
        ? 2_000
        : heldCheckoutPollUntil > Date.now()
          ? 5_000
          : false,
  });
  const refetchSummary = summaryQuery.refetch;
  const storage = useStorageReview(wsId, refetchSummary, storageUsageQuery.refetch);
  const consumedUpload = useRef<string | null>(null);
  useEffect(() => {
    consumedUpload.current = null;
  }, [wsId]);
  // Checkout and switching off a flat-rate plan both charge a seat for every
  // pending member or admin invitation (MUL-10573), so plan totals and
  // confirmations have to count them. Only workspace admins who can check out
  // or change off Scale read the list; it is admin-only on the server.
  const canCheckout = summaryQuery.data?.availableActions.checkout === true;
  const canSwitchFromFlatRate =
    summaryQuery.data?.entitlement.plan != null &&
    isFlatRatePlan(summaryQuery.data.entitlement.plan) &&
    summaryQuery.data.availableActions.changePlan === true;
  const invitationsQuery = useQuery({
    ...invitationListOptions(wsId),
    enabled: (canCheckout || canSwitchFromFlatRate) && wsId.length > 0,
  });
  useEffect(() => {
    if (awaitingHeldCheckoutAt === null) return;
    // Electron can regain focus from the system browser without a visibility change.
    const refresh = () => {
      void refetchSummary({ cancelRefetch: false });
    };
    window.addEventListener("focus", refresh);
    // Reopening Billing after the polling window may still hit a fresh cache.
    if (Date.now() >= awaitingHeldCheckoutAt + HELD_CHECKOUT_POLL_TIMEOUT_MS) refresh();
    return () => window.removeEventListener("focus", refresh);
  }, [awaitingHeldCheckoutAt, refetchSummary]);

  const entitlements = summaryQuery.data?.entitlement;
  useEffect(() => {
    if (!wsId || !summaryQuery.data) return;
    if (pricingViewedRef.current === wsId) return;
    pricingViewedRef.current = wsId;
    capturePricingViewed({
      surface: "billing_tab",
      workspaceId: wsId,
      plan: summaryQuery.data.entitlement.plan,
      trialState: summaryQuery.data.trial?.state,
      humanMembers: summaryQuery.data.humanMembers,
      triggerSource: billingTriggerSource,
    });
  }, [billingTriggerSource, summaryQuery.data, wsId]);
  // Absent from an older Cloud; the row is then left out.
  const dashboardHistoryLimit = entitlements?.limits.dashboardHistoryDays;
  const dashboardHistoryDays =
    dashboardHistoryLimit?.mode === "limited" ? dashboardHistoryLimit.limit : null;
  // A confirmed upgrade, plan switch or seat purchase changes the plan's
  // limits; the entitlement already carries the new ones, and this refreshes
  // the usage and feature reads behind them.
  const subscriptionVersion = summaryQuery.data?.entitlement.version;
  const seenSubscriptionVersionRef = useRef(subscriptionVersion);
  useEffect(() => {
    const seen = seenSubscriptionVersionRef.current;
    seenSubscriptionVersionRef.current = subscriptionVersion;
    if (seen === undefined || subscriptionVersion === undefined || seen === subscriptionVersion) return;
    invalidatePlanReads(queryClient, wsId);
  }, [queryClient, subscriptionVersion, wsId]);
  // Checkout is done once paid seats are in effect — or, for flat-rate Scale
  // (which intentionally has no seat capacity), once the active Scale plan is
  // in effect without an active trial.
  const isCheckoutConfirmed =
    returnResult === "success" &&
    returnObservedAt !== null &&
    (hasActiveWorkspaceSeatCapacity(summaryQuery.data) ||
      (summaryQuery.data != null &&
        isFlatRatePlan(summaryQuery.data.entitlement.plan) &&
        summaryQuery.data.entitlement.status === "active" &&
        summaryQuery.data.trial?.state !== "active")) &&
    summaryQuery.isFetchedAfterMount &&
    summaryQuery.dataUpdatedAt >= returnObservedAt;
  const activeSeatPurchaseRequestId =
    summaryQuery.data?.seatCapacity?.activePurchase?.requestId ?? null;

  useEffect(() => {
    if (!activeSeatPurchaseRequestId) {
      setSeatPurchasePollingTimedOut(false);
      return;
    }
    setSeatPurchasePollingTimedOut(false);
    const timeout = window.setTimeout(
      () => setSeatPurchasePollingTimedOut(true),
      SEAT_PURCHASE_POLL_TIMEOUT_MS,
    );
    return () => window.clearTimeout(timeout);
  }, [activeSeatPurchaseRequestId]);
  const quotaUsageQuery = useQuery(autopilotQuotaUsageOptions(wsId));
  const hasSeatCapacity = hasActiveWorkspaceSeatCapacity(summaryQuery.data);
  const canUpgrade = summaryQuery.data?.availableActions.checkout === true;
  const [autopilotAddonOpen, setAutopilotAddonOpen] = useState(false);
  const [storageCleanupOpen, setStorageCleanupOpen] = useState(false);
  // Freeing storage deletes files across the workspace, so it is offered to
  // owners and admins only; the server checks the role again (MUL-11338).
  const { role: currentRole, isLoading: memberLoading } = useCurrentMember(wsId);
  const canCleanUpStorage = currentRole === "owner" || currentRole === "admin";
  const canCheckScaleSavings =
    summaryQuery.data?.availableActions.changePlan === true &&
    (entitlements?.plan === "pro" || entitlements?.plan === "business");
  const pricesQuery = useQuery({
    ...workspaceSubscriptionPricesOptions(wsId),
    // Also read for the add-on pack price shown on the Buy button, for active
    // Pro/Business managers who may save by switching to Scale, for the renewal
    // amount of a scheduled plan change, and lazily when Compare plans is open.
    enabled:
      wsId.length > 0 &&
      (canUpgrade ||
        summaryQuery.data?.availableActions.purchaseAutopilotRuns === true ||
        canCheckScaleSavings ||
        summaryQuery.data?.scheduledPlanChange != null ||
        comparePlansOpen),
  });
  const checkoutMutation = useCreateWorkspaceSubscriptionCheckout(wsId);
  const portalMutation = useCreateWorkspaceSubscriptionPortal(wsId);
  const previewSeatPurchaseMutation = usePreviewWorkspaceSeatPurchase();
  const purchaseSeatsMutation = usePurchaseWorkspaceSeats(wsId);
  const previewPlanChangeMutation = usePreviewWorkspacePlanChange();
  const changePlanMutation = useChangeWorkspacePlan(wsId);
  const checkPlanChangeMutation = useReconcileWorkspaceSubscriptionSeats(wsId);
  const cancelScheduledPlanMutation = useCancelScheduledWorkspacePlanChange(wsId);
  const previewSeatPurchase = previewSeatPurchaseMutation.mutateAsync;
  const previewPlanChange = previewPlanChangeMutation.mutateAsync;

  // Each open of the plan change dialog, and each explicit refresh, asks Cloud
  // for a new quote. A response for an older request is ignored so a slow
  // quote can never replace the one the user is looking at.
  useEffect(() => {
    if (!planChangeTarget) return;
    const requestKey = `${wsId}:${planChangeTarget}:${planChangePreviewRevision}`;
    planChangePreviewKeyRef.current = requestKey;
    planChangeIntentRef.current = null;
    setPlanChangePreview(null);
    setPlanChangeError(null);
    void previewPlanChange({ plan: planChangeTarget })
      .then((preview) => {
        if (planChangePreviewKeyRef.current !== requestKey) return;
        if (!preview || preview.targetPlan !== planChangeTarget) {
          setPlanChangeError(t(($) => $.workspace.plan_change.preview_failed));
          return;
        }
        setPlanChangePreview(preview);
      })
      .catch((error: unknown) => {
        if (planChangePreviewKeyRef.current !== requestKey) return;
        const status = error instanceof ApiError ? error.status : null;
        const code = errorCode(error);
        if (
          status === 400 ||
          status === 403 ||
          code === "subscription_not_active"
        ) {
          // The plan this dialog was opened for is no longer a valid switch,
          // for example because it already changed in another tab.
          planChangePreviewKeyRef.current = "";
          setPlanChangeTarget(null);
          setActionError(
            status === 403
              ? t(($) => $.workspace.errors.permission_changed)
              : t(($) => $.workspace.plan_change.not_active),
          );
          void refetchSummary();
          return;
        }
        setPlanChangeError(
          code === "plan_change_rate_limited"
            ? t(($) => $.workspace.plan_change.rate_limited)
            : code === "seat_purchase_in_progress"
              ? t(($) => $.workspace.plan_change.in_progress)
              : code === "plan_change_in_progress"
                ? t(($) => $.workspace.plan_change.change_in_progress)
                : code === "plan_change_unresolved"
                  ? t(($) => $.workspace.plan_change.unresolved)
                  : t(($) => $.workspace.plan_change.preview_failed),
        );
      });
  }, [
    planChangeTarget,
    planChangePreviewRevision,
    previewPlanChange,
    refetchSummary,
    t,
    wsId,
  ]);

  useEffect(() => {
    if (!seatPurchaseOpen || seatPurchaseBlockedRef.current) return;
    const value = additionalSeatsInput.trim();
    const additionalSeats = /^\d+$/.test(value) ? Number(value) : 0;
    const currentSeats = summaryQuery.data?.seatCapacity?.purchased ?? null;
    const purchaseVersion = summaryQuery.data?.seatCapacity?.version ?? null;
    const retryInputKey = `${wsId}:${value}`;
    if (seatPreviewCapacityRetryRef.current?.inputKey !== retryInputKey) {
      seatPreviewCapacityRetryRef.current = {
        inputKey: retryInputKey,
        attempts: 0,
      };
    }
    const requestKey = `${retryInputKey}:${currentSeats ?? ""}:${purchaseVersion ?? ""}:${seatPreviewRevision}`;
    seatPreviewInputRef.current = requestKey;
    const intent = seatPurchaseIntentRef.current;
    if (
      intent?.wsId === wsId &&
      intent.request.additionalSeats === additionalSeats &&
      intent.request.expectedCurrentSeats === currentSeats &&
      intent.request.expectedPurchaseVersion === purchaseVersion
    ) {
      setSeatPreview(intent.preview);
      setSeatPreviewRefreshing(false);
      setSeatPurchaseError(null);
      return;
    }
    seatPurchaseIntentRef.current = null;
    setSeatPreview(null);
    if (
      !Number.isSafeInteger(additionalSeats) ||
      additionalSeats < 1 ||
      currentSeats === null ||
      purchaseVersion === null
    ) {
      if (
        seatPreviewCapacityRetryRef.current?.inputKey === retryInputKey &&
        seatPreviewCapacityRetryRef.current.attempts > 0
      ) {
        setSeatPurchaseError(
          t(($) => $.workspace.seat_purchase.preview_failed),
        );
      }
      setSeatPreviewRefreshing(false);
      return;
    }

    const timeout = window.setTimeout(() => {
      void previewSeatPurchase({ additionalSeats })
        .then((preview) => {
          if (seatPreviewInputRef.current !== requestKey) return;
          if (
            !preview ||
            preview.additionalSeats !== additionalSeats ||
            preview.currentSeats !== currentSeats ||
            preview.purchaseVersion !== purchaseVersion ||
            preview.resultingSeats !== currentSeats + additionalSeats
          ) {
            setSeatPreviewRefreshing(false);
            setSeatPurchaseError(
              t(($) => $.workspace.seat_purchase.preview_unreadable),
            );
            return;
          }
          setSeatPreviewRefreshing(false);
          setSeatPreview(preview);
          setSeatPurchaseError(null);
        })
        .catch(async (error: unknown) => {
          if (seatPreviewInputRef.current !== requestKey) return;
          const previewErrorCode =
            error instanceof ApiError && error.status === 409
              ? errorCode(error)
              : null;
          if (previewErrorCode === "seat_capacity_changed") {
            const retry = seatPreviewCapacityRetryRef.current;
            if (retry?.inputKey !== retryInputKey || retry.attempts >= 1) {
              setSeatPreviewRefreshing(false);
              setSeatPurchaseError(
                t(($) => $.workspace.seat_purchase.capacity_out_of_sync),
              );
              return;
            }
            retry.attempts += 1;
            setSeatPreviewRefreshing(true);
            setSeatPurchaseError(null);
            try {
              const refreshed = await refetchSummary();
              if (seatPreviewInputRef.current !== requestKey) return;
              if (refreshed.isError === true) {
                setSeatPreviewRefreshing(false);
                setSeatPurchaseError(
                  t(($) => $.workspace.seat_purchase.preview_failed),
                );
                return;
              }
              const refreshedSeats =
                refreshed.data?.seatCapacity?.purchased ?? null;
              const refreshedVersion =
                refreshed.data?.seatCapacity?.version ?? null;
              if (
                refreshedSeats === currentSeats &&
                refreshedVersion === purchaseVersion
              ) {
                setSeatPreviewRefreshing(false);
                setSeatPurchaseError(
                  t(($) => $.workspace.seat_purchase.capacity_out_of_sync),
                );
                return;
              }
            } catch {
              if (seatPreviewInputRef.current === requestKey) {
                setSeatPreviewRefreshing(false);
                setSeatPurchaseError(
                  t(($) => $.workspace.seat_purchase.preview_failed),
                );
              }
              return;
            }
            if (seatPreviewInputRef.current !== requestKey) return;
            setSeatPreviewRevision((revision) => revision + 1);
            return;
          }
          setSeatPreviewRefreshing(false);
          setSeatPurchaseError(
            previewErrorCode === "seat_purchase_in_progress"
              ? t(($) => $.workspace.seat_purchase.in_progress)
              : previewErrorCode === "plan_change_in_progress"
                ? t(($) => $.workspace.seat_purchase.plan_change_in_progress)
                : previewErrorCode === "plan_change_unresolved"
                  ? t(($) => $.workspace.seat_purchase.plan_change_unresolved)
                  : t(($) => $.workspace.seat_purchase.preview_failed),
          );
        });
    }, SEAT_PURCHASE_PREVIEW_DEBOUNCE_MS);
    return () => window.clearTimeout(timeout);
  }, [
    additionalSeatsInput,
    previewSeatPurchase,
    refetchSummary,
    seatPurchaseOpen,
    seatPreviewRevision,
    summaryQuery.data?.seatCapacity?.purchased,
    summaryQuery.data?.seatCapacity?.version,
    t,
    wsId,
  ]);

  useEffect(() => {
    if (isSyncingCheckout && isCheckoutConfirmed) {
      setIsSyncingCheckout(false);
      setSyncTimedOut(false);
      checkoutIntentRef.current = null;
      // The paid plan is now recorded: re-read the paid features and plan
      // limits so nothing stays locked under the plan the user just left.
      invalidatePlanReads(queryClient, wsId);
    }
  }, [isCheckoutConfirmed, isSyncingCheckout, queryClient, wsId]);

  const sendHeldInvite = (held: HeldInvite) => {
    setHeldInvitesToConfirm([]);
    void queryClient.invalidateQueries({ queryKey: memberLimitKeys.all(wsId) });
    // The Stripe callback params are still in this render's URL; leaving
    // them on would replay the checkout banner the next time Billing opens.
    const params = new URLSearchParams(navigation.searchParams);
    params.delete("result");
    params.delete("session_id");
    navigation.push(
      `${settingsHref(navigation.pathname, params, "members")}&invite=resume&held_invite=${encodeURIComponent(held.token)}`,
    );
  };

  // A paid plan in effect: an incomplete first payment still reads as Free,
  // and a no-card trial is not a purchase.
  const subscriptionForHeldInvites = (summary: WorkspaceSubscriptionSummary) => ({
    version: summary.entitlement.version,
    paid:
      isPaidPlan(summary.entitlement.plan) &&
      summary.trial?.state !== "active",
  });

  // Bumped whenever held invitations change in storage, to re-read them.
  const [heldInvitesRevision, setHeldInvitesRevision] = useState(0);

  // Once the plan is paid, offer every held invitation it may have paid for,
  // for the person to send or discard. None is sent on its own (see
  // heldInvitesToOffer); reading the plan change rather than the Stripe return
  // is what lets Desktop, which pays in the system browser, get here too.
  useEffect(() => {
    const summary = summaryQuery.data;
    if (!summary || !workspaceSlug) return;
    const waiting = listCheckoutHeldInvites(workspaceSlug);
    const offers = heldInvitesToOffer(waiting, subscriptionForHeldInvites(summary));
    setAwaitingHeldCheckoutAt(offers.length === 0 ? latestHeldCheckoutAt(waiting) : null);
    setHeldInvitesToConfirm(offers);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- re-check on each summary read
  }, [summaryQuery.dataUpdatedAt, workspaceSlug, heldInvitesRevision]);

  const discardHeldInvite = (held: HeldInvite) => {
    clearUpgradeInvite(workspaceSlug, held.token);
    setHeldInvitesRevision((revision) => revision + 1);
  };

  // Members links here with `?upgrade=pro` from a full invite dialog, and the
  // trial-ended dialog links with `?upgrade=scale&interval=year`: apply any
  // requested billing interval and open the checkout or plan-change dialog once
  // the summary says it is available. `held_invite` names the invitation that
  // checkout is for. The intent waits for a summary that can decide it: a
  // failed read keeps it, and the email and role with it, for the summary retry.
  const upgradeRequest = navigation.searchParams.get("upgrade");
  const intervalRequest = navigation.searchParams.get("interval");
  const heldInviteToken = navigation.searchParams.get("held_invite");
  useEffect(() => {
    const requestedInterval: WorkspaceSubscriptionInterval | null =
      intervalRequest === "year" || intervalRequest === "month"
        ? intervalRequest
        : null;
    if (upgradeRequest === null) {
      if (intervalRequest === null) return;
      const params = new URLSearchParams(navigation.searchParams);
      params.delete("interval");
      navigation.replace(`${navigation.pathname}?${params.toString()}`);
      if (requestedInterval) {
        setInterval(requestedInterval);
        checkoutIntentRef.current = null;
      }
      return;
    }
    const summary = summaryQuery.data;
    // Same condition as the load-failed card below: a failed refresh keeps the
    // cached summary, but the page then has no plans or dialogs to act on.
    if (summaryQuery.isError || !summary?.entitlement) return;
    const params = new URLSearchParams(navigation.searchParams);
    const token = params.get("storage_upload");
    if (token !== null && consumedUpload.current === token) return;
    params.delete("storage_upload");
    params.delete("upgrade");
    params.delete("interval");
    params.delete("held_invite");
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
    if (requestedInterval) {
      setInterval(requestedInterval);
      checkoutIntentRef.current = null;
    }
    const canSwitchTo = (target: WorkspaceSubscriptionPaidPlan) =>
      summary.availableActions.changePlan === true &&
      isPaidPlan(summary.entitlement.plan) &&
      summary.entitlement.plan !== target;
    if (token !== null) {
      consumedUpload.current = token;
      const item = readStorageUpload(token, wsId, upgradeRequest);
      if (!item || heldInviteToken) return;
      if (item.changePlan) {
        if (!canSwitchTo(item.plan)) return;
        handlePlanChangeOpenChange(true, item.plan);
      } else {
        if (!summary.availableActions.checkout) return;
        setHeldInvite(null);
        checkoutIntentRef.current = null;
        openCheckoutConfirm(item.plan);
      }
      storage.open(item);
      return;
    }
    const held =
      heldInviteToken && workspaceSlug
        ? readUpgradeInvite(workspaceSlug, heldInviteToken)
        : null;
    storage.open(null);
    if (upgradeRequest === "pro" && summary.availableActions.checkout === true) {
      setHeldInvite(held);
      openCheckoutConfirm("pro");
    } else if (upgradeRequest === "business" && !held && canSwitchTo("business")) {
      // A full workspace's storage notice (MUL-9489): Pro moves up to Business.
      handlePlanChangeOpenChange(true, "business");
    } else if (upgradeRequest === "business" && !held && summary.availableActions.checkout === true) {
      openCheckoutConfirm("business");
    } else if (upgradeRequest === "scale" && !held && canSwitchTo("scale")) {
      handlePlanChangeOpenChange(true, "scale");
    } else if (upgradeRequest === "scale" && summary.availableActions.checkout === true) {
      setHeldInvite(held);
      openCheckoutConfirm("scale");
    } else if (
      upgradeRequest === "seats" && !held && summary.entitlement.plan === "business" &&
      summary.availableActions.purchaseSeats && summary.seatCapacity
    ) {
      handleSeatPurchaseOpenChange(true);
    } else if (held) {
      clearUpgradeInvite(workspaceSlug, held.token);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume the intent once the summary is known
  }, [upgradeRequest, intervalRequest, summaryQuery.dataUpdatedAt, summaryQuery.isError]);

  // A full workspace's storage toast links here with `?cleanup=storage` to
  // open the storage cleanup once the caller's role is known; a member just
  // lands on billing.
  const cleanupRequest = navigation.searchParams.get("cleanup");
  useEffect(() => {
    if (cleanupRequest === null || memberLoading) return;
    const params = new URLSearchParams(navigation.searchParams);
    params.delete("cleanup");
    navigation.replace(`${navigation.pathname}?${params.toString()}`);
    if (cleanupRequest === "storage" && canCleanUpStorage) setStorageCleanupOpen(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume the intent once the role is known
  }, [cleanupRequest, memberLoading]);

  const planLabel = (plan: string) => {
    switch (plan) {
      case "free":
        return t(($) => $.workspace.plan.free);
      case "pro":
        return t(($) => $.workspace.plan.pro);
      case "business":
        return t(($) => $.workspace.plan.business);
      case "scale":
        return t(($) => $.workspace.plan.scale);
      default:
        return t(($) => $.workspace.plan.unknown);
    }
  };

  const statusLabel = (status: string) => {
    switch (status) {
      case "inactive":
        return t(($) => $.workspace.status.inactive);
      case "active":
        return t(($) => $.workspace.status.active);
      case "trialing":
        return t(($) => $.workspace.status.trialing);
      case "past_due":
        return t(($) => $.workspace.status.past_due);
      case "canceled":
        return t(($) => $.workspace.status.canceled);
      case "incomplete":
        return t(($) => $.workspace.status.incomplete);
      case "incomplete_expired":
        return t(($) => $.workspace.status.incomplete_expired);
      case "paused":
        return t(($) => $.workspace.status.paused);
      case "unpaid":
        return t(($) => $.workspace.status.unpaid);
      default:
        return t(($) => $.workspace.status.unknown);
    }
  };

  const reportActionError = (error: unknown, fallback: string) => {
    const code = errorCode(error);
    if (
      code === "workspace_subscriptions_disabled" ||
      code === "cloud_runtime_not_configured"
    ) {
      setActionError(t(($) => $.workspace.errors.not_enabled));
      return;
    }
    if (error instanceof ApiError && error.status === 503) {
      setActionError(t(($) => $.workspace.errors.temporarily_unavailable));
      return;
    }
    if (error instanceof ApiError && error.status === 403) {
      setActionError(t(($) => $.workspace.errors.permission_changed));
      return;
    }
    setActionError(fallback);
  };

  const handleCheckout = async () => {
    if (storage.upload && !(await storage.verify())) return;
    setActionError(null);
    const existing = checkoutIntentRef.current;
    // A retry reuses the key only for the same checkout: same plan, interval
    // and held invitation (or none), so a plain upgrade never replays one that
    // bought a seat for an invitation.
    const heldToken = heldInvite?.token ?? null;
    const intent =
      existing?.wsId === wsId &&
      existing.plan === checkoutPlan &&
      existing.interval === interval &&
      existing.heldToken === heldToken
        ? existing
        : {
            wsId,
            plan: checkoutPlan,
            interval,
            heldToken,
            key: createIdempotencyKey("workspace-checkout", wsId),
          };
    checkoutIntentRef.current = intent;
    try {
      const response = await checkoutMutation.mutateAsync({
        plan: intent.plan,
        interval: intent.interval,
        idempotencyKey: intent.key,
        ...(heldInvite && !isFlatRatePlan(intent.plan) ? { additionalSeats: 1 } : {}),
        ...(storage.review ? { expectedStorageBytes: storage.review.limit } : {}),
        ...(billingTriggerSource ? { triggerSource: billingTriggerSource } : {}),
      });
      if (!response?.url) {
        setCheckoutConfirmOpen(false);
        setActionError(t(($) => $.workspace.errors.checkout_response));
        return;
      }
      setCheckoutConfirmOpen(false);
      if (heldInvite && workspaceSlug) {
        bindUpgradeInviteCheckout(workspaceSlug, heldInvite.token, {
          requestId: response.requestId,
          baseVersion: summaryQuery.data?.entitlement.version ?? 0,
        });
        setAwaitingHeldCheckoutAt(Date.now());
        // The invitation now belongs to that checkout. Any later checkout
        // from this page (Desktop returns here after closing the browser) is
        // a plain one and buys no seat for it.
        setHeldInvite(null);
        checkoutIntentRef.current = null;
      }
      openExternal(response.url, { webTarget: "same-tab" });
    } catch (error) {
      setCheckoutConfirmOpen(false);
      // A failed checkout for a held invitation ends it here: the buttons on
      // this page only start plain checkouts, and the invitation is held
      // again from Members if it is still wanted.
      if (heldInvite && workspaceSlug) {
        clearUpgradeInvite(workspaceSlug, heldInvite.token);
        setHeldInvite(null);
        checkoutIntentRef.current = null;
      }
      if (error instanceof ApiError && error.status === 409) {
        checkoutIntentRef.current = null;
        setActionError(storage.upload && errorCode(error) === "seat_capacity_changed"
          ? t(($) => $.storage_limit.unverified)
          : t(($) => $.workspace.errors.already_subscribed));
        await summaryQuery.refetch();
        return;
      }
      reportActionError(error, t(($) => $.workspace.errors.checkout_failed));
    }
  };

  const handleCheckoutConfirmOpenChange = (open: boolean) => {
    setCheckoutConfirmOpen(open);
    if (open) return;
    storage.open(null);
    checkoutIntentRef.current = null;
    // Cancelled before any checkout: the held invitation goes with it, so a
    // later upgrade from this page does not buy a seat for it.
    if (heldInvite && !checkoutMutation.isPending && workspaceSlug) {
      clearUpgradeInvite(workspaceSlug, heldInvite.token);
      setHeldInvite(null);
    }
  };

  // The plan buttons always start a checkout of their own, never one for a
  // held invitation an earlier checkout from this page was opened for.
  const openPlainCheckoutConfirm = (plan: WorkspaceSubscriptionPaidPlan) => {
    setHeldInvite(null);
    storage.open(null);
    openCheckoutConfirm(plan);
  };

  const openCheckoutConfirm = (plan: WorkspaceSubscriptionPaidPlan) => {
    if (checkoutIntentRef.current?.plan !== plan) {
      checkoutIntentRef.current = null;
    }
    setCheckoutPlan(plan);
    setCheckoutConfirmOpen(true);
  };

  const handlePlanChangeOpenChange = (
    open: boolean,
    target: WorkspaceSubscriptionPaidPlan | null = null,
  ) => {
    if (!open && changePlanMutation.isPending) return;
    storage.open(null);
    planChangeIntentRef.current = null;
    setPlanChangeError(null);
    setPlanChangeQuoteChanged(false);
    setPlanChangePreview(null);
    if (!open) {
      planChangePreviewKeyRef.current = "";
      setPlanChangeTarget(null);
      return;
    }
    setActionError(null);
    setPlanChangeMessage(null);
    setPlanChangePreviewRevision((revision) => revision + 1);
    setPlanChangeTarget(target);
  };

  const handlePlanChange = async () => {
    const preview = planChangePreview;
    if (!preview) return;
    const seatMismatch =
      !isFlatRatePlan(preview.targetPlan) &&
      storage.review?.seats !== preview.seats;
    if (storage.upload && (seatMismatch || !(await storage.verify()))) return;
    setPlanChangeError(null);
    const existing = planChangeIntentRef.current;
    // A retry of the same quote reuses its key, so an ambiguous failure can
    // never become a second Stripe change.
    const key =
      existing?.wsId === wsId && existing.preview === preview
        ? existing.key
        : createIdempotencyKey("workspace-plan-change", wsId).slice(0, 200);
    planChangeIntentRef.current = { wsId, key, preview };
    try {
      const response = await changePlanMutation.mutateAsync({
        plan: preview.targetPlan,
        expectedSubscriptionVersion: preview.subscriptionVersion,
        quotedAt: preview.quotedAt,
        acceptedProrationAmount: preview.prorationAmount,
        currency: preview.currency,
        idempotencyKey: key,
        effectiveAt: preview.effectiveAt,
      });
      if (!response || response.plan !== preview.targetPlan) {
        setPlanChangeError(t(($) => $.workspace.plan_change.unreadable));
        return;
      }
      planChangeIntentRef.current = null;
      planChangePreviewKeyRef.current = "";
      setPlanChangeTarget(null);
      setPlanChangePreview(null);
      setPlanChangeQuoteChanged(false);
      const startsOn = formatDate(response.effectiveAt, locale);
      setPlanChangeMessage(
        startsOn
          ? {
              title: t(($) => $.workspace.plan_change.scheduled_title),
              description: t(($) => $.workspace.plan_change.scheduled_description, {
                plan: planLabel(response.plan),
                date: startsOn,
              }),
            }
          : {
              title: t(($) => $.workspace.plan_change.success_title),
              description: t(($) => $.workspace.plan_change.success_description, {
                plan: planLabel(response.plan),
              }),
            },
      );
      await summaryQuery.refetch();
    } catch (error) {
      const status = error instanceof ApiError ? error.status : null;
      const code = errorCode(error);
      if (status === 409) {
        planChangeIntentRef.current = null;
        if (code === "subscription_not_active") {
          planChangePreviewKeyRef.current = "";
          setPlanChangeTarget(null);
          setActionError(t(($) => $.workspace.plan_change.not_active));
          await summaryQuery.refetch();
          return;
        }
        if (code === "seat_purchase_in_progress") {
          setPlanChangePreview(null);
          setPlanChangeError(t(($) => $.workspace.plan_change.in_progress));
          return;
        }
        if (
          code === "plan_change_in_progress" ||
          code === "plan_change_unresolved"
        ) {
          setPlanChangePreview(null);
          setPlanChangeError(
            code === "plan_change_unresolved"
              ? t(($) => $.workspace.plan_change.unresolved)
              : t(($) => $.workspace.plan_change.change_in_progress),
          );
          await summaryQuery.refetch();
          return;
        }
        setPlanChangeQuoteChanged(true);
        await summaryQuery.refetch();
        setPlanChangePreviewRevision((revision) => revision + 1);
        return;
      }
      if (status === 402) {
        planChangeIntentRef.current = null;
        setPlanChangePreview(null);
        setPlanChangeError(t(($) => $.workspace.plan_change.payment_failed));
        return;
      }
      if (status === 403) {
        planChangeIntentRef.current = null;
        planChangePreviewKeyRef.current = "";
        setPlanChangeTarget(null);
        reportActionError(error, t(($) => $.workspace.plan_change.failed));
        return;
      }
      setPlanChangeError(t(($) => $.workspace.plan_change.failed));
    }
  };

  // Asks Cloud to settle a plan change that is still being confirmed now,
  // rather than at its next reconcile pass, then shows the result.
  const handleCheckPlanChange = async () => {
    setActionError(null);
    try {
      await checkPlanChangeMutation.mutateAsync();
    } catch (error) {
      reportActionError(error, t(($) => $.workspace.plan_change.check_failed));
    }
    await summaryQuery.refetch();
  };

  const handleKeepCurrentPlan = async (currentPlan: string) => {
    setActionError(null);
    setPlanChangeMessage(null);
    try {
      await cancelScheduledPlanMutation.mutateAsync();
      setPlanChangeMessage({
        title: t(($) => $.workspace.plan_change.kept_title),
        description: t(($) => $.workspace.plan_change.kept_description, {
          plan: planLabel(currentPlan),
        }),
      });
    } catch (error) {
      reportActionError(error, t(($) => $.workspace.plan_change.keep_failed));
    }
    await summaryQuery.refetch();
  };

  const handlePortal = async () => {
    setActionError(null);
    const key =
      portalIntentKeyRef.current ??
      createIdempotencyKey("workspace-portal", wsId);
    portalIntentKeyRef.current = key;
    try {
      const response = await portalMutation.mutateAsync(key);
      if (!response?.url) {
        setActionError(t(($) => $.workspace.errors.portal_response));
        return;
      }
      openExternal(response.url, { webTarget: "same-tab" });
      // A Portal URL is single-use. A later click is a new intent, while a
      // network failure above deliberately retains the key for safe retry.
      portalIntentKeyRef.current = null;
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) {
        portalIntentKeyRef.current = null;
        setPortalUnavailable(true);
        setActionError(t(($) => $.workspace.errors.portal_unavailable));
        await summaryQuery.refetch();
        return;
      }
      reportActionError(error, t(($) => $.workspace.errors.portal_failed));
    }
  };

  const handleSeatPurchase = async () => {
    const confirmedPreview = seatPreview;
    if (!confirmedPreview) return;
    setSeatPurchaseError(null);
    const request: PurchaseWorkspaceSeatsRequest = {
      additionalSeats: confirmedPreview.additionalSeats,
      expectedCurrentSeats: confirmedPreview.currentSeats,
      expectedPurchaseVersion: confirmedPreview.purchaseVersion,
      acceptedProrationAmount: confirmedPreview.prorationAmount,
      currency: confirmedPreview.currency,
      idempotencyKey: "",
    };
    const existing = seatPurchaseIntentRef.current;
    const key =
      existing?.wsId === wsId &&
      existing.request.additionalSeats === request.additionalSeats &&
      existing.request.expectedCurrentSeats === request.expectedCurrentSeats &&
      existing.request.expectedPurchaseVersion ===
        request.expectedPurchaseVersion &&
      existing.request.acceptedProrationAmount ===
        request.acceptedProrationAmount &&
      existing.request.currency === request.currency
        ? existing.key
        : createIdempotencyKey("workspace-seat-purchase", wsId).slice(0, 200);
    request.idempotencyKey = key;
    seatPurchaseIntentRef.current = {
      wsId,
      key,
      preview: confirmedPreview,
      request,
    };
    try {
      const response = await purchaseSeatsMutation.mutateAsync(request);
      if (
        !response ||
        response.currentSeats !== confirmedPreview.currentSeats ||
        response.additionalSeats !== confirmedPreview.additionalSeats ||
        response.resultingSeats !== confirmedPreview.resultingSeats ||
        response.currency !== confirmedPreview.currency
      ) {
        setSeatPurchaseError(
          t(($) => $.workspace.seat_purchase.purchase_unreadable),
        );
        return;
      }
      seatPurchaseIntentRef.current = null;
      seatPreviewInputRef.current = "";
      setSeatPurchaseOpen(false);
      setSeatPreview(null);
      setSeatPurchaseMessage(
        t(($) => $.workspace.seat_purchase.submitted, {
          count: response.resultingSeats,
        }),
      );
      await summaryQuery.refetch();
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) {
        const purchaseErrorCode = errorCode(error);
        seatPurchaseIntentRef.current = null;
        setSeatPreview(null);
        if (purchaseErrorCode === "seat_purchase_in_progress") {
          blockSeatPurchase();
          setSeatPurchaseError(
            t(($) => $.workspace.seat_purchase.in_progress),
          );
          await summaryQuery.refetch();
          return;
        }
        if (
          purchaseErrorCode === "plan_change_in_progress" ||
          purchaseErrorCode === "plan_change_unresolved"
        ) {
          blockSeatPurchase();
          setSeatPurchaseError(
            purchaseErrorCode === "plan_change_unresolved"
              ? t(($) => $.workspace.seat_purchase.plan_change_unresolved)
              : t(($) => $.workspace.seat_purchase.plan_change_in_progress),
          );
          await summaryQuery.refetch();
          return;
        }
        setSeatPurchaseError(t(($) => $.workspace.seat_purchase.quote_changed));
        await summaryQuery.refetch();
        setSeatPreviewRevision((revision) => revision + 1);
        return;
      }
      if (error instanceof ApiError && error.status === 402) {
        seatPurchaseIntentRef.current = null;
        setSeatPreview(null);
        setSeatPurchaseError(
          t(($) => $.workspace.seat_purchase.payment_failed),
        );
        return;
      }
      if (error instanceof ApiError && error.status === 403) {
        seatPurchaseIntentRef.current = null;
        reportActionError(
          error,
          t(($) => $.workspace.seat_purchase.purchase_failed),
        );
        return;
      }
      setSeatPurchaseError(
        t(($) => $.workspace.seat_purchase.purchase_failed),
      );
    }
  };

  const handleSeatPurchaseOpenChange = (open: boolean) => {
    if (!open && purchaseSeatsMutation.isPending) return;
    setSeatPurchaseOpen(open);
    seatPurchaseBlockedRef.current = false;
    seatPreviewCapacityRetryRef.current = null;
    setSeatPreviewRefreshing(false);
    if (!open) {
      seatPreviewInputRef.current = "";
      return;
    }
    setSeatPurchaseError(null);
    const intent = seatPurchaseIntentRef.current;
    if (intent?.wsId === wsId) {
      setAdditionalSeatsInput(String(intent.request.additionalSeats));
      setSeatPreview(intent.preview);
      return;
    }
    setAdditionalSeatsInput("1");
    setSeatPreview(null);
  };

  if (summaryQuery.isPending) {
    return (
      <SettingsTab
        title={t(($) => $.workspace.title)}
        scope="workspace"
      >
        <SettingsCard>
          <div
            className="space-y-4 p-4 motion-reduce:[&_[data-slot=skeleton]]:animate-none"
            aria-label={t(($) => $.workspace.loading)}
          >
            <Skeleton className="h-5 w-40" />
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        </SettingsCard>
      </SettingsTab>
    );
  }

  if (summaryQuery.isError || !entitlements) {
    return (
      <SettingsTab
        title={t(($) => $.workspace.title)}
        scope="workspace"
      >
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.workspace.load_failed.title)}</AlertTitle>
          <AlertDescription>
            <p>{t(($) => $.workspace.load_failed.description)}</p>
            <Button
              className="mt-3"
              variant="outline"
              size="sm"
              onClick={() => void summaryQuery.refetch()}
            >
              <RefreshCw />
              {t(($) => $.workspace.actions.retry)}
            </Button>
          </AlertDescription>
        </Alert>
      </SettingsTab>
    );
  }

  const summaryPeriodEnd = formatDate(
    summaryQuery.data?.entitlement.currentPeriodEnd ?? null,
    locale,
  );
  const graceUntilValue = summaryQuery.data?.graceUntil ?? null;
  const graceUntil = formatDate(graceUntilValue, locale);
  const actualSeats = summaryQuery.data?.humanMembers ?? entitlements.seats;
  const pendingSeatInvitations = invitationsQuery.data
    ? countPendingSeatInvitations(invitationsQuery.data, Date.now())
    : null;
  const seatCapacity = summaryQuery.data?.seatCapacity ?? null;
  const usedSeats = seatCapacity?.used ?? actualSeats;
  const billedSeats = seatCapacity?.purchased ?? null;
  const pendingSeatQuantity = seatCapacity?.pendingQuantity ?? null;
  const reservedSeats = seatCapacity?.reserved ?? 0;
  const membersExceedPurchasedSeats = seatCapacity?.overcommitted === true;
  const availableSeats = seatCapacity?.available ?? null;
  const activeSeatPurchase = seatCapacity?.activePurchase ?? null;
  const activeSeatPurchaseExpiry = formatDateTime(
    activeSeatPurchase?.expiresAt ?? null,
    locale,
  );
  const canAddSeats =
    summaryQuery.data?.availableActions.purchaseSeats === true;
  const quotaUsage = resolveAutopilotUsage(
    entitlements,
    quotaUsageQuery.data,
    quotaUsageQuery.isError,
  );
  const numberFormatter = new Intl.NumberFormat(locale);
  const storageRow = resolveStorageRow(
    storageUsageQuery.data,
    storageUsageQuery.isError,
    entitlements?.limits.storageBytes,
  );
  const appCallRow = resolveAppCallRow(
    appCallUsageQuery.data,
    appCallUsageQuery.isError,
    entitlements?.limits.appToolCalls,
  );
  // This month's add-on runs, already part of the limit Cloud reports.
  const autopilotAddon = summaryQuery.data?.autopilotAddon ?? null;
  const canBuyAutopilotAddon =
    summaryQuery.data?.availableActions.purchaseAutopilotRuns === true;
  const autopilotAddonPrice = pricesQuery.data?.autopilotAddon ?? null;
  // Members and pending invitations against the plan's member limit, shown
  // whenever Cloud applies one (observed or enforced).
  const memberLimitData = memberLimitQuery.data;
  const memberLimit =
    (memberLimitData?.action === "observe" || memberLimitData?.action === "enforce") &&
    memberLimitData.limit !== null
      ? {
          used: (memberLimitData.members ?? 0) + (memberLimitData.pendingInvitations ?? 0),
          limit: memberLimitData.limit,
          pending: memberLimitData.pendingInvitations ?? 0,
        }
      : null;
  const isMutating =
    checkoutMutation.isPending ||
    portalMutation.isPending ||
    purchaseSeatsMutation.isPending ||
    changePlanMutation.isPending ||
    cancelScheduledPlanMutation.isPending;
  // Checkout applies the discount exactly when Cloud sends it; the end check
  // only hides it once a cached price list outlives the window.
  const launchDiscount =
    pricesQuery.data?.launchDiscount &&
    Date.parse(pricesQuery.data.launchDiscount.endsAt) > Date.now()
      ? pricesQuery.data.launchDiscount
      : null;
  const trial = resolveWorkspaceTrial(summaryQuery.data, Date.now());
  const availablePlanChange = resolvePlanChangeTarget(summaryQuery.data);
  const availablePlanChangeTargets = resolvePlanChangeTargets(
    summaryQuery.data,
    pricesQuery.data,
  );
  const checkoutPendingInvitations = pendingSeatInvitations ?? 0;
  const comparePendingInvitations =
    billedSeats === null && isFlatRatePlan(entitlements.plan)
      ? (pendingSeatInvitations ?? 0)
      : 0;
  const compareMemberCount = billedSeats ?? actualSeats;
  const planChangeHold = summaryQuery.data?.planChange ?? null;
  const scheduledPlanChange = summaryQuery.data?.scheduledPlanChange ?? null;
  const scheduledPlanDate = formatDate(
    scheduledPlanChange?.effectiveAt ?? null,
    locale,
  );
  const planChangeIsUpgrade =
    planChangeTarget !== null &&
    isPlanUpgrade(entitlements.plan, planChangeTarget);
  const planChangeLosesBusiness =
    (entitlements.plan === "business" || entitlements.plan === "scale") &&
    planChangeTarget === "pro";
  const planChangeFromScale =
    entitlements.plan === "scale" &&
    planChangeTarget !== null &&
    !isFlatRatePlan(planChangeTarget);
  const planChangeBillingDescription = (() => {
    if (planChangePreview) {
      const startsOn = formatDate(planChangePreview.effectiveAt, locale);
      if (startsOn) {
        return t(($) => $.workspace.plan_change.period_end_description, {
          current: planLabel(planChangePreview.currentPlan),
          plan: planLabel(planChangePreview.targetPlan),
          date: startsOn,
        });
      }
      if (planChangePreview.invoiceNow && planChangePreview.prorationAmount > 0) {
        return t(($) => $.workspace.plan_change.upgrade_description);
      }
      if (planChangePreview.prorationAmount < 0) {
        return t(($) => $.workspace.plan_change.credit_description);
      }
      if (planChangePreview.prorationAmount > 0) {
        return t(($) => $.workspace.plan_change.next_invoice_charge_description);
      }
      return t(($) => $.workspace.plan_change.immediate_description);
    }
    if (entitlements.plan === "pro" && planChangeTarget === "business") {
      return t(($) => $.workspace.plan_change.upgrade_description);
    }
    // Only the quote says whether a lower plan waits for the period to end.
    if (!planChangeIsUpgrade) return null;
    return t(($) => $.workspace.plan_change.immediate_description);
  })();
  const planChangeFeatureNotes: string[] = [];
  if (planChangeLosesBusiness) {
    planChangeFeatureNotes.push(
      t(($) => $.workspace.plan_change.business_features_retained),
    );
  }
  if (planChangeFromScale) {
    if (planChangePreview?.effectiveAt) {
      if (planChangeTarget === "business") {
        planChangeFeatureNotes.push(
          t(($) => $.workspace.plan_change.business_features_stay),
        );
      }
      planChangeFeatureNotes.push(
        t(($) => $.workspace.plan_change.per_seat_at_renewal),
      );
    } else if (planChangePreview) {
      planChangeFeatureNotes.push(
        planChangeTarget === "business"
          ? t(($) => $.workspace.plan_change.scale_to_business_note)
          : t(($) => $.workspace.plan_change.per_seat_resumes),
      );
    }
    if (pendingSeatInvitations) {
      planChangeFeatureNotes.push(
        t(($) => $.workspace.confirm.pending, {
          pending: pendingSeatInvitations,
        }),
      );
    }
  } else if (planChangeTarget === "scale") {
    planChangeFeatureNotes.push(
      t(($) => $.workspace.plan_change.scale_flat_note),
    );
  }
  const planChangeSeatMismatch =
    planChangePreview !== null &&
    !isFlatRatePlan(planChangePreview.targetPlan) &&
    storage.review?.seats !== planChangePreview.seats;
  const confirmSeats =
    pendingSeatInvitations === null
      ? actualSeats
      : actualSeats + pendingSeatInvitations + (heldInvite ? 1 : 0);
  const confirmSeatLabel =
    confirmSeats !== actualSeats
      ? t(($) => $.workspace.seats.seat_count, { count: confirmSeats })
      : t(($) => $.workspace.current.member_count, { count: confirmSeats });
  const formatCheckoutEstimate = (
    plan: WorkspaceSubscriptionPaidPlan,
    seats: number,
  ): string | null => {
    const prices = pricesQuery.data;
    if (!prices || (!isFlatRatePlan(plan) && seats <= 0)) return null;
    const applyDiscount = interval === "year" && launchDiscount !== null;
    const monthly = planMonthlyTotalMinorAmount(plan, prices, interval, Math.max(1, seats));
    const amt = monthly ?? planTotalMinorAmount(plan, prices, interval, Math.max(1, seats));
    if (!amt) return null;
    const effective =
      (applyDiscount && launchDiscount
        ? discountedMinorAmount(amt.amount, launchDiscount.percentOff)
        : null) ?? amt.amount;
    const formatted = formatStripeMinorAmount(effective, amt.currency, locale);
    if (!formatted) return null;
    return monthly
      ? interval === "year"
        ? t(($) => $.workspace.upgrade.flat_price_year_monthly, { price: formatted })
        : t(($) => $.workspace.upgrade.flat_price_month, { price: formatted })
      : t(($) => $.workspace.upgrade.flat_price_year, { price: formatted });
  };
  const confirmEstimatedTotal = formatCheckoutEstimate(checkoutPlan, confirmSeats);
  const confirmScaleAlternative =
    !storage.upload &&
    (checkoutPlan === "pro" || checkoutPlan === "business") &&
    confirmSeats > 0 &&
    pricesQuery.data?.scale &&
    isScaleCheaperThan(checkoutPlan, pricesQuery.data, interval, confirmSeats)
      ? {
          scalePrice: formatCheckoutEstimate("scale", confirmSeats),
          planPrice: confirmEstimatedTotal,
          members: confirmSeatLabel,
        }
      : null;
  const formattedPlanChangeProration = planChangePreview
    ? formatStripeMinorAmount(
        Math.abs(planChangePreview.prorationAmount),
        planChangePreview.currency,
        locale,
      )
    : null;
  const formattedPlanChangeNextInvoice = planChangePreview
    ? formatStripeMinorAmount(
        planChangePreview.nextInvoiceAmount,
        planChangePreview.currency,
        locale,
      )
    : null;
  const formattedSeatProration = seatPreview
    ? formatStripeMinorAmount(
        seatPreview.prorationAmount,
        seatPreview.currency,
        locale,
      )
    : null;
  const formattedNextSeatInvoice = seatPreview
    ? formatStripeMinorAmount(
        seatPreview.nextInvoiceAmount,
        seatPreview.currency,
        locale,
      )
    : null;

  return (
    <SettingsTab
      title={t(($) => $.workspace.title)}
      scope="workspace"
    >
      {heldInvitesToConfirm.length > 0 ? (
        <Alert>
          <Info />
          <AlertTitle>
            {t(($) => $.workspace.held_invite.title, {
              plan: planLabel(entitlements.plan),
            })}
          </AlertTitle>
          <ul className="col-start-2 mt-1 space-y-3">
            {heldInvitesToConfirm.map((held) => (
              <li key={held.token} className="space-y-2">
                <AlertDescription id={`held-invite-${held.token}`}>
                  {t(($) => $.workspace.held_invite.description, {
                    email: held.email,
                    role:
                      held.role === "admin"
                        ? t(($) => $.workspace.held_invite.role_admin)
                        : t(($) => $.workspace.held_invite.role_member),
                  })}
                </AlertDescription>
                <div className="flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    aria-describedby={`held-invite-${held.token}`}
                    onClick={() => sendHeldInvite(held)}
                  >
                    {t(($) => $.workspace.held_invite.send)}
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    aria-describedby={`held-invite-${held.token}`}
                    onClick={() => discardHeldInvite(held)}
                  >
                    {t(($) => $.workspace.held_invite.discard)}
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        </Alert>
      ) : null}

      {returnResult === "cancel" ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>{t(($) => $.workspace.return.cancel_title)}</AlertTitle>
          <AlertDescription>
            {t(($) => $.workspace.return.cancel_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {returnResult === "autopilot_addon" ? (
        <AutopilotAddonReturnNotice wsId={wsId} sessionId={returnState.sessionId} />
      ) : null}

      {returnResult === "autopilot_addon_cancel" ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>{t(($) => $.autopilot_addon.cancel_title)}</AlertTitle>
          <AlertDescription>
            {t(($) => $.autopilot_addon.cancel_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {returnResult === "portal" ? (
        <Alert>
          <CheckCircle2 />
          <AlertTitle>{t(($) => $.workspace.return.portal_title)}</AlertTitle>
        </Alert>
      ) : null}

      {returnResult === "success" ? (
        <Alert>
          {isCheckoutConfirmed ? (
            <CheckCircle2 />
          ) : (
            <Loader2
              className={
                isSyncingCheckout
                  ? "animate-spin motion-reduce:animate-none"
                  : undefined
              }
            />
          )}
          <AlertTitle>
            {isCheckoutConfirmed
              ? t(($) => $.workspace.return.active_title, {
                  plan: planLabel(entitlements.plan),
                })
              : t(($) => $.workspace.return.syncing_title)}
          </AlertTitle>
          <AlertDescription>
            {isCheckoutConfirmed
              ? t(($) => $.workspace.return.active_description, {
                  plan: planLabel(entitlements.plan),
                })
              : syncTimedOut
                ? t(($) => $.workspace.return.timeout_description)
                : t(($) => $.workspace.return.syncing_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {summaryQuery.data?.cancelAtPeriodEnd ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.subscription_notice.canceling_title)}
          </AlertTitle>
          <AlertDescription>
            {summaryPeriodEnd
              ? t(
                  ($) =>
                    $.workspace.subscription_notice.canceling_description,
                  { date: summaryPeriodEnd },
                )
              : t(
                  ($) =>
                    $.workspace.subscription_notice
                      .canceling_description_without_date,
                )}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "past_due" ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.workspace.past_due.title)}</AlertTitle>
          <AlertDescription>
            {graceUntil
              ? t(($) => $.workspace.past_due.grace_description, {
                  date: graceUntil,
                })
              : t(($) => $.workspace.past_due.description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "incomplete" ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.subscription_notice.incomplete_title)}
          </AlertTitle>
          <AlertDescription>
            {t(($) => $.workspace.subscription_notice.incomplete_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "incomplete_expired" ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>
            {t(
              ($) => $.workspace.subscription_notice.incomplete_expired_title,
            )}
          </AlertTitle>
          <AlertDescription>
            {t(
              ($) =>
                $.workspace.subscription_notice
                  .incomplete_expired_description,
            )}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "paused" ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.subscription_notice.paused_title)}
          </AlertTitle>
          <AlertDescription>
            {t(($) => $.workspace.subscription_notice.paused_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "unpaid" ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.subscription_notice.unpaid_title)}
          </AlertTitle>
          <AlertDescription>
            {t(($) => $.workspace.subscription_notice.unpaid_description)}
          </AlertDescription>
        </Alert>
      ) : null}

      {entitlements.status === "canceled" ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.subscription_notice.canceled_title)}
          </AlertTitle>
        </Alert>
      ) : null}

      {actionError ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>{t(($) => $.workspace.errors.action_title)}</AlertTitle>
          <AlertDescription>{actionError}</AlertDescription>
        </Alert>
      ) : null}

      {planChangeMessage ? (
        <Alert>
          <CheckCircle2 />
          <AlertTitle>{planChangeMessage.title}</AlertTitle>
          <AlertDescription>{planChangeMessage.description}</AlertDescription>
        </Alert>
      ) : null}

      {seatPurchaseMessage ? (
        <Alert>
          <CheckCircle2 />
          <AlertTitle>{t(($) => $.workspace.seats.updated)}</AlertTitle>
          <AlertDescription>{seatPurchaseMessage}</AlertDescription>
        </Alert>
      ) : null}

      {membersExceedPurchasedSeats ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>
            {t(($) => $.workspace.seats.members_over_capacity_title)}
          </AlertTitle>
          <AlertDescription>
            <p>
              {t(($) => $.workspace.seats.members_over_capacity_description, {
                actual: actualSeats,
                purchased: billedSeats,
              })}
            </p>
            {canAddSeats ? (
              <Button
                className="mt-3"
                type="button"
                variant="outline"
                size="sm"
                disabled={isMutating}
                onClick={() => handleSeatPurchaseOpenChange(true)}
              >
                <Plus />
                {t(($) => $.workspace.actions.add_seats)}
              </Button>
            ) : null}
          </AlertDescription>
        </Alert>
      ) : null}

      {activeSeatPurchase ? (
        <Alert>
          {seatPurchasePollingTimedOut ? (
            <AlertCircle />
          ) : (
            <Loader2 className="animate-spin motion-reduce:animate-none" />
          )}
          <AlertTitle>
            {seatPurchasePollingTimedOut
              ? t(($) => $.workspace.seat_purchase.delayed_title)
              : t(($) => $.workspace.seat_purchase.pending_title)}
          </AlertTitle>
          <AlertDescription>
            {seatPurchasePollingTimedOut
              ? activeSeatPurchaseExpiry
                ? t(
                    ($) =>
                      $.workspace.seat_purchase
                        .delayed_description_with_expiry,
                    { date: activeSeatPurchaseExpiry },
                  )
                : t(($) => $.workspace.seat_purchase.delayed_description)
              : t(($) => $.workspace.seat_purchase.pending_description, {
                  count: activeSeatPurchase.targetSeats,
                })}
          </AlertDescription>
        </Alert>
      ) : null}

      <BillingTrialNotice
        trial={trial}
        canStartTrial={summaryQuery.data?.availableActions.startTrial === true}
        canChoosePlan={canUpgrade}
      />

      <BillingPlanCard
        plan={entitlements.plan}
        planDisplayName={planLabel(entitlements.plan)}
        status={entitlements.status}
        statusDisplayName={statusLabel(entitlements.status)}
        trial={trial}
        billingInterval={summaryQuery.data?.billingInterval ?? null}
        summaryPeriodEnd={summaryPeriodEnd}
        cancelAtPeriodEnd={summaryQuery.data?.cancelAtPeriodEnd === true}
        dashboardHistoryDays={dashboardHistoryDays}
        actualSeats={actualSeats}
        memberLimit={memberLimit}
        hasSeatCapacity={hasSeatCapacity}
        usedSeats={usedSeats}
        billedSeats={billedSeats}
        reservedSeats={reservedSeats}
        availableSeats={availableSeats}
        membersExceedPurchasedSeats={membersExceedPurchasedSeats}
        pendingSeatQuantity={pendingSeatQuantity}
        canAddSeats={canAddSeats}
        canUpgrade={canUpgrade}
        canManagePortal={summaryQuery.data?.availableActions.portal === true}
        portalUnavailable={portalUnavailable}
        portalPending={portalMutation.isPending}
        availablePlanChange={availablePlanChange}
        availablePlanChangeTargets={availablePlanChangeTargets}
        prices={pricesQuery.data}
        planChangeHold={planChangeHold}
        canCheckPlanChange={
          summaryQuery.data?.availableActions.checkPlanChange === true
        }
        checkPlanChangePending={checkPlanChangeMutation.isPending}
        scheduledPlanChange={scheduledPlanChange}
        scheduledPlanDate={scheduledPlanDate}
        canKeepCurrentPlan={
          summaryQuery.data?.availableActions.cancelScheduledPlanChange === true
        }
        keepCurrentPlanPending={cancelScheduledPlanMutation.isPending}
        isMutating={isMutating}
        onChoosePlan={canUpgrade ? scrollToUpgrade : undefined}
        onOpenComparePlans={() => {
          setCompareInterval(summaryQuery.data?.billingInterval ?? "month");
          setComparePlansOpen(true);
        }}
        onOpenPortal={() => void handlePortal()}
        onOpenPlanChange={(target) => handlePlanChangeOpenChange(true, target)}
        onCheckPlanChange={() => void handleCheckPlanChange()}
        onKeepCurrentPlan={() => void handleKeepCurrentPlan(entitlements.plan)}
        onOpenSeatPurchase={() => handleSeatPurchaseOpenChange(true)}
        planLabel={planLabel}
      />

      {canUpgrade ? (
        <SettingsSection
          title={t(($) => $.workspace.upgrade.title)}
          anchor={UPGRADE_SECTION_ANCHOR}
          action={
            <BillingIntervalToggle
              interval={interval}
              onChange={(value) => {
                setInterval(value);
                checkoutIntentRef.current = null;
              }}
              launchDiscount={launchDiscount}
            />
          }
        >
          <BillingPlanCards
            mode="checkout"
            currentPlan={entitlements.plan}
            availablePlanChange={availablePlanChange}
            availablePlanChangeTargets={availablePlanChangeTargets}
            memberCount={actualSeats}
            pendingInvitationCount={checkoutPendingInvitations}
            interval={interval}
            prices={pricesQuery.data}
            pricesLoading={pricesQuery.isLoading}
            pricesFetching={pricesQuery.isFetching}
            launchDiscount={launchDiscount}
            isMutating={isMutating}
            onSelectCheckout={openPlainCheckoutConfirm}
            onRetryPrices={() => void pricesQuery.refetch()}
          />
        </SettingsSection>
      ) : null}

      <BillingUsageSection
        wsId={wsId}
        quotaUsage={quotaUsage}
        quotaPending={quotaUsageQuery.isPending}
        quotaFetching={quotaUsageQuery.isFetching}
        autopilotLimit={entitlements.limits.autopilotRuns}
        autopilotAddon={autopilotAddon}
        canBuyAutopilotAddon={canBuyAutopilotAddon}
        autopilotAddonPrice={autopilotAddonPrice}
        storageRow={storageRow}
        storageFetching={storageUsageQuery.isFetching}
        appCallRow={appCallRow}
        appCallFetching={appCallUsageQuery.isFetching}
        onRetryAutopilots={() => void quotaUsageQuery.refetch()}
        onRetryStorage={() => void storageUsageQuery.refetch()}
        onRetryAppCalls={() => void appCallUsageQuery.refetch()}
        onOpenAutopilotAddon={() => setAutopilotAddonOpen(true)}
        onOpenStorageCleanup={
          canCleanUpStorage ? () => setStorageCleanupOpen(true) : undefined
        }
      />

      <BillingComparePlansDialog
        open={comparePlansOpen}
        onOpenChange={setComparePlansOpen}
        currentPlan={entitlements.plan}
        availablePlanChange={availablePlanChange}
        availablePlanChangeTargets={availablePlanChangeTargets}
        scheduledPlan={scheduledPlanChange?.targetPlan ?? null}
        scheduledPlanDate={scheduledPlanDate}
        memberCount={compareMemberCount}
        pendingInvitationCount={comparePendingInvitations}
        interval={compareInterval}
        onIntervalChange={setCompareInterval}
        prices={pricesQuery.data}
        pricesLoading={pricesQuery.isLoading}
        pricesFetching={pricesQuery.isFetching}
        isMutating={isMutating}
        onSelectPlanChange={(target) => handlePlanChangeOpenChange(true, target)}
        onRetryPrices={() => void pricesQuery.refetch()}
      />

      <Dialog
        open={seatPurchaseOpen}
        onOpenChange={handleSeatPurchaseOpenChange}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {t(($) => $.workspace.seat_purchase.title)}
            </DialogTitle>
            <DialogDescription>
              {t(($) => $.workspace.seat_purchase.description)}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4">
            <div className="space-y-2">
              <label
                className="text-body font-medium"
                htmlFor="workspace-additional-seats"
              >
                {t(($) => $.workspace.seat_purchase.additional_label)}
              </label>
              <Input
                id="workspace-additional-seats"
                type="number"
                inputMode="numeric"
                min={1}
                step={1}
                value={additionalSeatsInput}
                disabled={purchaseSeatsMutation.isPending}
                onChange={(event) => {
                  seatPurchaseBlockedRef.current = false;
                  seatPreviewCapacityRetryRef.current = null;
                  setSeatPreviewRefreshing(false);
                  setAdditionalSeatsInput(event.currentTarget.value);
                  setSeatPurchaseError(null);
                }}
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.workspace.seat_purchase.additional_hint)}
              </p>
            </div>
            <AnimatedHeight contentClassName="space-y-4">
              {previewSeatPurchaseMutation.isPending ||
              seatPreviewRefreshing ? (
                <div
                  className="flex items-center gap-2 text-body text-muted-foreground"
                  role="status"
                >
                  <Loader2 className="animate-spin motion-reduce:animate-none" />
                  {t(($) => $.workspace.seat_purchase.preview_loading)}
                </div>
              ) : null}
              {seatPurchaseError ? (
                <Alert variant="destructive">
                  <AlertCircle />
                  <AlertTitle>
                    {t(($) => $.workspace.seat_purchase.error_title)}
                  </AlertTitle>
                  <AlertDescription>{seatPurchaseError}</AlertDescription>
                </Alert>
              ) : null}
              {seatPreview &&
              formattedSeatProration !== null &&
              formattedNextSeatInvoice !== null ? (
                <div className="space-y-3 rounded-lg border border-surface-border p-4">
                  <div className="flex items-center justify-between gap-4 text-body">
                    <span className="text-muted-foreground">
                      {t(($) => $.workspace.seat_purchase.seats_after)}
                    </span>
                    <span className="font-medium tabular-nums">
                      <LocalizedFlowText
                        text={t(($) => $.workspace.seats.seat_count, {
                          count: seatPreview.resultingSeats,
                        }).replace(
                          String(seatPreview.resultingSeats),
                          flowToken("count"),
                        )}
                        slots={{
                          count: (
                            <NumberFlow
                              value={seatPreview.resultingSeats}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                        }}
                      />
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-4 text-body">
                    <span className="text-muted-foreground">
                      {t(($) => $.workspace.seat_purchase.charge_today)}
                    </span>
                    <span className="font-medium tabular-nums">
                      <StripeAmountFlow
                        amount={seatPreview.prorationAmount}
                        currency={seatPreview.currency}
                        locale={locale}
                      />
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-4 text-body">
                    <span className="text-muted-foreground">
                      {t(($) => $.workspace.seat_purchase.next_invoice)}
                    </span>
                    <span className="font-medium tabular-nums">
                      <StripeAmountFlow
                        amount={seatPreview.nextInvoiceAmount}
                        currency={seatPreview.currency}
                        locale={locale}
                      />
                    </span>
                  </div>
                  <p className="text-caption leading-5 text-muted-foreground">
                    {t(($) => $.workspace.seat_purchase.renewal_note)}
                  </p>
                  <p className="text-caption leading-5 text-muted-foreground">
                    {t(($) => $.workspace.seat_purchase.tax_notice)}
                  </p>
                </div>
              ) : null}
            </AnimatedHeight>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={purchaseSeatsMutation.isPending}
              onClick={() => handleSeatPurchaseOpenChange(false)}
            >
              {t(($) => $.workspace.actions.cancel)}
            </Button>
            <Button
              type="button"
              disabled={
                !seatPreview ||
                formattedSeatProration === null ||
                formattedNextSeatInvoice === null ||
                previewSeatPurchaseMutation.isPending ||
                seatPreviewRefreshing ||
                purchaseSeatsMutation.isPending
              }
              onClick={() => void handleSeatPurchase()}
            >
              {purchaseSeatsMutation.isPending ? (
                <Loader2 className="animate-spin motion-reduce:animate-none" />
              ) : (
                <Plus />
              )}
              {seatPreview
                ? t(($) => $.workspace.seat_purchase.confirm, {
                    count: seatPreview.additionalSeats,
                  })
                : t(($) => $.workspace.actions.add_seats)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={planChangeTarget !== null}
        onOpenChange={(open) => handlePlanChangeOpenChange(open)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {planChangeTarget === null
                ? null
                : planChangeIsUpgrade
                  ? t(($) => $.workspace.actions.upgrade_to, {
                      plan: planLabel(planChangeTarget),
                    })
                  : t(($) => $.workspace.actions.switch_to, {
                      plan: planLabel(planChangeTarget),
                    })}
            </DialogTitle>
            <DialogDescription>
              {planChangeBillingDescription ? (
                <span>{planChangeBillingDescription}</span>
              ) : null}
              {planChangeFeatureNotes.map((note) => (
                <span key={note} className="mt-1.5 block">
                  {note}
                </span>
              ))}
            </DialogDescription>
          </DialogHeader>
          <AnimatedHeight contentClassName="space-y-4">
            {storage.upload && (
              <StorageReviewPanel
                review={planChangeSeatMismatch ? null : storage.review}
                checking={storage.checking}
              />
            )}
            {planChangeQuoteChanged ? (
              <Alert>
                <AlertCircle />
                <AlertDescription>
                  {t(($) => $.workspace.plan_change.quote_changed)}
                </AlertDescription>
              </Alert>
            ) : null}
            {previewPlanChangeMutation.isPending ? (
              <div
                className="flex items-center gap-2 text-body text-muted-foreground"
                role="status"
              >
                <Loader2 className="animate-spin motion-reduce:animate-none" />
                {t(($) => $.workspace.plan_change.preview_loading)}
              </div>
            ) : null}
            {planChangeError ? (
              <Alert variant="destructive">
                <AlertCircle />
                <AlertTitle>
                  {t(($) => $.workspace.plan_change.error_title)}
                </AlertTitle>
                <AlertDescription>
                  <p>{planChangeError}</p>
                  {!planChangePreview ? (
                    <Button
                      className="mt-3"
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={previewPlanChangeMutation.isPending}
                      onClick={() =>
                        setPlanChangePreviewRevision(
                          (revision) => revision + 1,
                        )
                      }
                    >
                      <RefreshCw />
                      {t(($) => $.workspace.actions.retry)}
                    </Button>
                  ) : null}
                </AlertDescription>
              </Alert>
            ) : null}
            {planChangePreview &&
            formattedPlanChangeProration !== null &&
            formattedPlanChangeNextInvoice !== null ? (
              <div className="space-y-3 rounded-lg border border-surface-border p-4">
                <div className="flex items-center justify-between gap-4 text-body">
                  <span className="text-muted-foreground">
                    {t(($) => $.workspace.plan_change.seats)}
                  </span>
                  <span className="font-medium tabular-nums">
                    {isFlatRatePlan(planChangePreview.targetPlan) ? (
                      t(($) => $.workspace.plan_change.unlimited_members)
                    ) : (
                      <LocalizedFlowText
                        text={t(($) => $.workspace.seats.seat_count, {
                          count: planChangePreview.seats,
                        }).replace(
                          String(planChangePreview.seats),
                          flowToken("count"),
                        )}
                        slots={{
                          count: (
                            <NumberFlow
                              value={planChangePreview.seats}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                        }}
                      />
                    )}
                  </span>
                </div>
                {!planChangePreview.effectiveAt ? (
                  <div className="flex items-center justify-between gap-4 text-body">
                    <span className="text-muted-foreground">
                      {planChangePreview.prorationAmount < 0
                        ? t(($) => $.workspace.plan_change.credit)
                        : planChangePreview.invoiceNow
                          ? t(($) => $.workspace.plan_change.charge_today)
                          : t(($) => $.workspace.plan_change.next_invoice_adjustment)}
                    </span>
                    <span className="font-medium tabular-nums">
                      <StripeAmountFlow
                        amount={Math.abs(planChangePreview.prorationAmount)}
                        currency={planChangePreview.currency}
                        locale={locale}
                      />
                    </span>
                  </div>
                ) : null}
                <div className="flex items-center justify-between gap-4 text-body">
                  <span className="text-muted-foreground">
                    {t(($) => $.workspace.plan_change.next_invoice)}
                  </span>
                  <span className="font-medium tabular-nums">
                    <StripeAmountFlow
                      amount={planChangePreview.nextInvoiceAmount}
                      currency={planChangePreview.currency}
                      locale={locale}
                    />
                  </span>
                </div>
                <p className="text-caption leading-5 text-muted-foreground">
                  {t(($) => $.workspace.plan_change.tax_notice)}
                </p>
              </div>
            ) : null}
            {planChangePreview &&
            !planChangePreview.effectiveAt &&
            (autopilotAddon?.purchasedRuns ?? 0) > 0 &&
            planChangePreview.autopilotRunsLimitAfter !== null &&
            (!planChangeIsUpgrade ||
              (entitlements.limits.autopilotRuns.mode === "limited" &&
                planChangePreview.autopilotRunsLimitAfter <
                  entitlements.limits.autopilotRuns.limit)) ? (
              <Alert>
                <AlertCircle />
                <AlertDescription>
                  {quotaUsage.kind === "metered"
                    ? t(($) => $.workspace.plan_change.addon_downgrade_notice, {
                        limit: numberFormatter.format(planChangePreview.autopilotRunsLimitAfter),
                        used: numberFormatter.format(quotaUsage.total),
                      })
                    : t(($) => $.workspace.plan_change.addon_downgrade_notice_limit_only, {
                        limit: numberFormatter.format(planChangePreview.autopilotRunsLimitAfter),
                      })}
                </AlertDescription>
              </Alert>
            ) : null}
          </AnimatedHeight>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={changePlanMutation.isPending}
              onClick={() => handlePlanChangeOpenChange(false)}
            >
              {t(($) => $.workspace.actions.cancel)}
            </Button>
            <Button
              type="button"
              disabled={
                !planChangePreview ||
                storage.blocked ||
                (storage.upload !== null && planChangeSeatMismatch) ||
                formattedPlanChangeProration === null ||
                formattedPlanChangeNextInvoice === null ||
                previewPlanChangeMutation.isPending ||
                changePlanMutation.isPending
              }
              onClick={() => void handlePlanChange()}
            >
              {changePlanMutation.isPending ? (
                <Loader2 className="animate-spin motion-reduce:animate-none" />
              ) : null}
              {planChangeTarget === null
                ? null
                : planChangeIsUpgrade
                  ? t(($) => $.workspace.actions.upgrade_to, {
                      plan: planLabel(planChangeTarget),
                    })
                  : t(($) => $.workspace.actions.switch_to, {
                      plan: planLabel(planChangeTarget),
                    })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={checkoutConfirmOpen}
        onOpenChange={handleCheckoutConfirmOpenChange}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {storage.upload
                ? t(($) => $.workspace.actions.upgrade_to, { plan: planLabel(checkoutPlan) })
                : t(($) => $.workspace.confirm.title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {storage.upload ? (
                <>
                  {workspace?.name} · {interval === "month" ? t(($) => $.workspace.upgrade.monthly) : t(($) => $.workspace.upgrade.yearly)}
                  {isFlatRatePlan(checkoutPlan) ? (
                    <> · {t(($) => $.workspace.plan_change.unlimited_members)}</>
                  ) : (
                    <>
                      {storage.review && <> · {t(($) => $.workspace.seats.seat_count, { count: storage.review.seats })}</>}
                      {storage.review?.pending ? (
                        <span className="mt-2 block">
                          {t(($) => $.workspace.confirm.pending, { pending: storage.review.pending })}
                        </span>
                      ) : null}
                    </>
                  )}
                </>
              ) : isFlatRatePlan(checkoutPlan) ? (
                t(($) => $.workspace.confirm.description_scale, {
                  plan: planLabel(checkoutPlan),
                  interval:
                    interval === "month"
                      ? t(($) => $.workspace.upgrade.monthly)
                      : t(($) => $.workspace.upgrade.yearly),
                })
              ) : pendingSeatInvitations === null ? (
                t(($) => $.workspace.confirm.description_members, {
                  plan: planLabel(checkoutPlan),
                  interval:
                    interval === "month"
                      ? t(($) => $.workspace.upgrade.monthly)
                      : t(($) => $.workspace.upgrade.yearly),
                  count: actualSeats,
                })
              ) : (
                t(($) => $.workspace.confirm.description, {
                  plan: planLabel(checkoutPlan),
                  interval:
                    interval === "month"
                      ? t(($) => $.workspace.upgrade.monthly)
                      : t(($) => $.workspace.upgrade.yearly),
                  count: confirmSeats,
                })
              )}
              {!storage.upload && confirmEstimatedTotal && (isFlatRatePlan(checkoutPlan) || confirmSeats > 0) ? (
                <span className="mt-2 block font-medium text-foreground tabular-nums">
                  {isFlatRatePlan(checkoutPlan)
                    ? confirmEstimatedTotal
                    : t(($) => $.workspace.confirm.estimated_total, {
                        members: confirmSeatLabel,
                        price: confirmEstimatedTotal,
                      })}
                </span>
              ) : null}
              {!storage.upload && !isFlatRatePlan(checkoutPlan) && pendingSeatInvitations ? (
                <span className="mt-2 block">
                  {t(($) => $.workspace.confirm.pending, {
                    pending: pendingSeatInvitations,
                  })}
                </span>
              ) : null}
              {heldInvite ? (
                <span className="mt-2 block">
                  {isFlatRatePlan(checkoutPlan)
                    ? t(($) => $.workspace.confirm.held_invite_scale, {
                        email: heldInvite.email,
                      })
                    : t(($) => $.workspace.confirm.held_invite, {
                        email: heldInvite.email,
                      })}
                </span>
              ) : null}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {confirmScaleAlternative?.scalePrice && confirmScaleAlternative.planPrice ? (
            <div
              data-slot="confirm-scale-recommendation"
              className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-brand/30 bg-brand/5 p-3 text-label"
            >
              <span className="min-w-0 flex-1 text-foreground tabular-nums">
                {t(($) => $.workspace.confirm.scale_cheaper_hint, {
                  members: confirmScaleAlternative.members,
                  scalePrice: confirmScaleAlternative.scalePrice,
                  planPrice: confirmScaleAlternative.planPrice,
                })}
              </span>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={checkoutMutation.isPending}
                onClick={() => openCheckoutConfirm("scale")}
              >
                {t(($) => $.workspace.actions.switch_to, {
                  plan: planLabel("scale"),
                })}
              </Button>
            </div>
          ) : null}
          {storage.upload && (
            <>
              <StorageReviewPanel review={storage.review} checking={storage.checking} />
              {storage.review?.fits && (
                <p className="text-label leading-relaxed text-muted-foreground">{t(($) => $.storage_limit.checkout_note)}</p>
              )}
            </>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel
              disabled={checkoutMutation.isPending}
            >
              {t(($) => $.workspace.actions.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={checkoutMutation.isPending || storage.blocked}
              onClick={() => void handleCheckout()}
            >
              {checkoutMutation.isPending ? (
                <Loader2 className="animate-spin motion-reduce:animate-none" />
              ) : (
                <ExternalLink />
              )}
              {t(($) => $.workspace.actions.continue_to_stripe)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {autopilotAddonOpen ? (
        <AutopilotAddonDialog
          wsId={wsId}
          open={autopilotAddonOpen}
          onOpenChange={setAutopilotAddonOpen}
        />
      ) : null}
      {storageCleanupOpen ? (
        <StorageCleanupDialog
          wsId={wsId}
          open={storageCleanupOpen}
          onOpenChange={setStorageCleanupOpen}
        />
      ) : null}
    </SettingsTab>
  );
}
