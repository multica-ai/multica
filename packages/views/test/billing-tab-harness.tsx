import { vi, type Mock } from "vitest";
import { configStore } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import type {
  AutopilotQuotaUsage,
  Invitation,
  MemberLimit,
  StorageUsage,
  AppCallUsage,
  WorkspaceSubscriptionEntitlements,
  WorkspaceSubscriptionPrices,
  WorkspaceSubscriptionSummary,
} from "@multica/core/types";

const mocks = vi.hoisted(() => ({
  useQuery: (vi.fn() as Mock),
  memberRole: "owner" as "owner" | "admin" | "member" | "guest",
  checkout: (vi.fn() as Mock),
  portal: (vi.fn() as Mock),
  previewSeats: (vi.fn() as Mock),
  purchaseSeats: (vi.fn() as Mock),
  previewPlanChange: (vi.fn() as Mock),
  changePlan: (vi.fn() as Mock),
  checkPlanChange: (vi.fn() as Mock),
  keepCurrentPlan: (vi.fn() as Mock),
  startTrial: (vi.fn() as Mock),
  capturePricingViewed: (vi.fn() as Mock),
  changePlanPending: false,
  refetch: (vi.fn() as Mock),
  refetchSummary: (vi.fn() as Mock),
  refetchUsage: (vi.fn() as Mock),
  refetchPrices: (vi.fn() as Mock),
  openExternal: (vi.fn() as Mock),
  workspaceId: "workspace-1",
  invalidateQueries: vi.fn(() => Promise.resolve()) as Mock,
  memberLimit: { action: "off", limit: null, members: null, pendingInvitations: null } as MemberLimit,
  storageUsage: { action: "off", usedBytes: null, limitBytes: null, reached: null } as StorageUsage,
  refetchStorage: (vi.fn() as Mock),
  appCallUsage: { action: "off", used: null, limit: null, reached: null, resetAt: null, members: [] } as AppCallUsage,
  members: [] as { user_id: string; name: string }[],
  invitations: [] as Invitation[],
  prices: null as WorkspaceSubscriptionPrices | null,
  pricesLoading: false,
  pricesFetching: false,
  pricesError: false,
  summaryPending: false,
  summaryFetching: false,
  summaryError: false,
  // A failed background refresh: the error comes with the last good summary.
  summaryErrorKeepsData: false,
  summaryMalformed: false,
  purchasePending: false,
  usagePending: false,
  usageFetching: false,
  usageError: false,
  summaryDataUpdatedAt: 0,
  summaryFetchedAfterMount: false,
  entitlements: {
    workspaceId: "workspace-1",
    plan: "free",
    status: "inactive",
    seats: 3,
    limits: {
      autopilotRuns: { mode: "limited", limit: 7 },
    },
    currentPeriodEnd: null as string | null,
    snapshotExpiresAt: null as string | null,
    version: 0,
  } as WorkspaceSubscriptionEntitlements,
  summary: {
    entitlement: null as unknown as WorkspaceSubscriptionEntitlements,
    billingInterval: null,
    humanMembers: 3,
    seatCapacity: null as {
      purchased: number;
      used: number;
      reserved: number;
      available: number;
      version: number;
      pendingQuantity: number | null;
      activePurchase: {
        requestId: string;
        targetSeats: number;
        status: "pending" | "processing" | "submitted";
        expiresAt: string | null;
      } | null;
    } | null,
    cancelAtPeriodEnd: false,
    graceUntil: null as string | null,
    hasStripeCustomer: false,
    availableActions: {
      checkout: true,
      portal: false,
      purchaseSeats: false,
      changePlan: false,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
    },
    autopilotAddon: null,
    planChange: null as WorkspaceSubscriptionSummary["planChange"],
    scheduledPlanChange: null as WorkspaceSubscriptionSummary["scheduledPlanChange"],
    trial: null as WorkspaceSubscriptionSummary["trial"],
  } as WorkspaceSubscriptionSummary,
  usage: {
    action: "enforce" as "off" | "observe" | "enforce",
    used: 3 as number | null,
    reserved: 2 as number | null,
    total: 5 as number | null,
    limit: 7 as number | null,
    reached: false as boolean | null,
    period_start: "2030-01-01T00:00:00Z" as string | null,
    period_end: "2030-02-01T00:00:00Z" as string | null,
    reset_at: "2030-02-01T00:00:00Z" as string | null,
    blocked_counts: {} as Record<string, number> | null,
  } as AutopilotQuotaUsage,
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: unknown) => mocks.useQuery(options),
  useQueryClient: () => ({ invalidateQueries: mocks.invalidateQueries }),
  queryOptions: <T,>(options: T) => options,
}));

vi.mock("@multica/core/billing", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/billing")>()),
  workspaceSubscriptionPricesOptions: (wsId: string) => ({
    queryKey: ["workspace-subscriptions", wsId, "prices"],
  }),
  workspaceSubscriptionSummaryOptions: (wsId: string) => ({
    queryKey: ["workspace-subscriptions", wsId, "summary"],
  }),
  useCreateWorkspaceSubscriptionCheckout: () => ({
    mutateAsync: mocks.checkout,
    isPending: false,
  }),
  useCreateWorkspaceSubscriptionPortal: () => ({
    mutateAsync: mocks.portal,
    isPending: false,
  }),
  usePreviewWorkspaceSeatPurchase: () => ({
    mutateAsync: mocks.previewSeats,
    isPending: false,
  }),
  usePurchaseWorkspaceSeats: () => ({
    mutateAsync: mocks.purchaseSeats,
    isPending: mocks.purchasePending,
  }),
  usePreviewWorkspacePlanChange: () => ({
    mutateAsync: mocks.previewPlanChange,
    isPending: false,
  }),
  useChangeWorkspacePlan: () => ({
    mutateAsync: mocks.changePlan,
    isPending: mocks.changePlanPending,
  }),
  useReconcileWorkspaceSubscriptionSeats: () => ({
    mutateAsync: mocks.checkPlanChange,
    isPending: false,
  }),
  useCancelScheduledWorkspacePlanChange: () => ({
    mutateAsync: mocks.keepCurrentPlan,
    isPending: false,
  }),
  useStartWorkspaceTrial: () => ({
    mutateAsync: mocks.startTrial,
    isPending: false,
  }),
  capturePricingViewed: (...args: unknown[]) => mocks.capturePricingViewed(...args),
}));

vi.mock("@multica/core/autopilots", () => ({
  autopilotQuotaUsageOptions: (wsId: string) => ({
    queryKey: ["autopilots", wsId, "usage"],
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: mocks.workspaceId,
    slug: "acme",
    name: "Acme",
  }),
}));

export const navigationState: { search: string; replace: Mock; push: Mock } = {
  search: "tab=billing",
  replace: vi.fn(),
  push: vi.fn(),
};
vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(navigationState.search),
    hash: "",
    push: navigationState.push,
    replace: navigationState.replace,
    back: vi.fn(),
    getShareableUrl: vi.fn(),
  }),
}));

vi.mock("../platform", () => ({ openExternal: mocks.openExternal }));

vi.mock("../billing/autopilot-addon-dialog", () => ({
  AutopilotAddonDialog: ({ open }: { open: boolean }) =>
    open ? <div role="dialog" aria-label="Buy more autopilot runs" /> : null,
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ userId: "user-1", role: mocks.memberRole, member: null, isLoading: false }),
}));

vi.mock("../billing/storage-cleanup-dialog", () => ({
  StorageCleanupDialog: ({ open }: { open: boolean }) =>
    open ? <div role="dialog" aria-label="Free up attachment storage" /> : null,
}));

vi.mock("../billing/autopilot-addon-return-notice", () => ({
  AutopilotAddonReturnNotice: ({ sessionId }: { sessionId: string | null }) => (
    <div role="status" aria-label="Add-on return">{sessionId}</div>
  ),
}));


// The component formats dates in the viewer's own time zone, so a midnight-UTC
// fixture reads as the previous calendar day anywhere behind UTC. Build the
// expected text with the same formatter instead of hard-coding the calendar day.
export function formatExpectedDate(iso: string): string {
  return new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(
    new Date(iso),
  );
}

export const FEB_1_2030 = formatExpectedDate("2030-02-01T00:00:00Z");
export const FEB_15_2030 = formatExpectedDate("2030-02-15T00:00:00Z");
export const MAR_1_2030 = formatExpectedDate("2030-03-01T00:00:00Z");
export const APR_1_2030 = formatExpectedDate("2030-04-01T00:00:00Z");

/**
 * Collects visible text inside `node`, skipping `<style>` and `<template>`
 * elements injected by `<number-flow-react>` SSR markup in jsdom.
 */
export function visibleText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? "";
  if (node.nodeType !== Node.ELEMENT_NODE) return "";
  const tag = (node as Element).tagName;
  if (tag === "STYLE" || tag === "TEMPLATE") return "";
  let out = "";
  for (const child of node.childNodes) out += visibleText(child);
  return out;
}

export function byTextContent(expected: string): (_: string, element: Element | null) => boolean {
  const normalize = (value: string) => value.replace(/\s+/g, " ").trim();
  return (_content: string, node: Element | null) => {
    if (!node || normalize(visibleText(node)) !== expected) return false;
    return !Array.from(node.children).some(
      (child) => normalize(visibleText(child)) === expected,
    );
  };
}

export function setSeatCapacity({
  humanMembers = 4,
  purchased = 5,
  used = humanMembers,
  reserved = 0,
  available = Math.max(0, purchased - used - reserved),
  version = 9,
  pendingQuantity = null,
  activePurchase = null,
}: {
  humanMembers?: number;
  purchased?: number;
  used?: number;
  reserved?: number;
  available?: number;
  version?: number;
  pendingQuantity?: number | null;
  activePurchase?: NonNullable<WorkspaceSubscriptionSummary["seatCapacity"]>["activePurchase"];
} = {}) {
  mocks.summary.humanMembers = humanMembers;
  mocks.summary.seatCapacity = {
    purchased,
    used,
    reserved,
    available,
    overcommitted: used > purchased,
    version,
    pendingQuantity,
    activePurchase,
  };
  Object.assign(mocks.summary.availableActions, {
    checkout: false,
    portal: true,
    purchaseSeats: activePurchase === null,
  });
}

export { mocks };

export function resetBillingTabTestState(): void {
  vi.clearAllMocks();
  navigationState.search = "tab=billing";
  mocks.workspaceId = "workspace-1";
  mocks.memberRole = "owner";
  mocks.prices = {
    pro: {
      month: {
        currency: "usd",
        unitAmount: 1500,
        interval: "month",
        intervalCount: 1,
      },
      year: {
        currency: "usd",
        unitAmount: 14400,
        interval: "year",
        intervalCount: 1,
      },
    },
    business: {
      month: {
        currency: "usd",
        unitAmount: 3000,
        interval: "month",
        intervalCount: 1,
      },
      year: {
        currency: "usd",
        unitAmount: 28800,
        interval: "year",
        intervalCount: 1,
      },
    },
    autopilotAddon: null,
  };
  mocks.changePlanPending = false;
  mocks.pricesLoading = false;
  mocks.pricesFetching = false;
  mocks.pricesError = false;
  mocks.summaryPending = false;
  mocks.summaryFetching = false;
  mocks.summaryError = false;
  mocks.summaryErrorKeepsData = false;
  mocks.summaryMalformed = false;
  mocks.purchasePending = false;
  mocks.usagePending = false;
  mocks.usageFetching = false;
  mocks.usageError = false;
  mocks.summaryDataUpdatedAt = 0;
  mocks.summaryFetchedAfterMount = false;
  Object.assign(mocks.entitlements, {
    plan: "free",
    status: "inactive",
    seats: 3,
    limits: {
      autopilotRuns: { mode: "limited", limit: 7 },
    },
    currentPeriodEnd: null,
    snapshotExpiresAt: null,
    version: 0,
  });
  Object.assign(mocks.summary, {
    storageUpgrade: null,
    entitlement: mocks.entitlements,
    billingInterval: null,
    humanMembers: 3,
    seatCapacity: null,
    cancelAtPeriodEnd: false,
    graceUntil: null,
    hasStripeCustomer: false,
    availableActions: {
      checkout: true,
      portal: false,
      purchaseSeats: false,
      changePlan: false,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
    },
    autopilotAddon: null,
    planChange: null,
    scheduledPlanChange: null,
    trial: null,
  });
  Object.assign(mocks.usage, {
    action: "enforce",
    used: 3,
    reserved: 2,
    total: 5,
    limit: 7,
    reached: false,
    period_start: "2030-01-01T00:00:00Z",
    period_end: "2030-02-01T00:00:00Z",
    reset_at: "2030-02-01T00:00:00Z",
    blocked_counts: {},
  });
  localStorage.clear();
  mocks.memberLimit = { action: "off", limit: null, members: null, pendingInvitations: null };
  mocks.storageUsage = { action: "off", usedBytes: null, limitBytes: null, reached: null };
  mocks.appCallUsage = { action: "off", used: null, limit: null, reached: null, resetAt: null, members: [] };
  mocks.members = [];
  mocks.invitations = [];
  mocks.useQuery.mockImplementation((options: unknown) => {
    const queryKey = (options as { queryKey?: readonly unknown[] }).queryKey;
    if (queryKey?.[0] === "workspace-storage-usage") {
      return { data: mocks.storageUsage, isPending: false, isError: false, refetch: mocks.refetchStorage };
    }
    if (queryKey?.[0] === "workspace-app-call-usage") {
      return { data: mocks.appCallUsage, isPending: false, isError: false, isFetching: false, refetch: vi.fn() };
    }
    if (queryKey?.length === 3 && queryKey[0] === "workspaces" && queryKey[2] === "members") {
      return { data: mocks.members, isPending: false, isError: false };
    }
    if (queryKey?.length === 3 && queryKey[0] === "workspaces" && queryKey[2] === "invitations") {
      if ((options as { enabled?: boolean }).enabled === false) {
        return { data: undefined, isPending: false, isError: false };
      }
      return { data: mocks.invitations, isPending: false, isError: false };
    }
    if (queryKey?.[queryKey.length - 1] === "limit") {
      return { data: mocks.memberLimit, isPending: false, isError: false };
    }
    if (queryKey?.[queryKey.length - 1] === "prices") {
      return {
        data: mocks.prices,
        isLoading: mocks.pricesLoading,
        isFetching: mocks.pricesFetching,
        isError: mocks.pricesError,
        refetch: mocks.refetchPrices,
      };
    }
    if (queryKey?.[queryKey.length - 1] === "summary") {
      return {
        data: mocks.summaryError && !mocks.summaryErrorKeepsData
          ? undefined
          : mocks.summaryMalformed
            ? null
            : mocks.summary,
        isPending: mocks.summaryPending,
        isFetching: mocks.summaryFetching,
        isError: mocks.summaryError,
        dataUpdatedAt: mocks.summaryDataUpdatedAt,
        isFetchedAfterMount: mocks.summaryFetchedAfterMount,
        refetch: mocks.refetchSummary,
      };
    }
    if (queryKey?.[queryKey.length - 1] === "usage") {
      return {
        data: mocks.usageError ? undefined : mocks.usage,
        isPending: mocks.usagePending,
        isFetching: mocks.usageFetching,
        isError: mocks.usageError,
      refetch: mocks.refetchUsage,
    };
  }
    return {
      data: mocks.entitlements,
      isPending: false,
      isError: false,
      refetch: mocks.refetch,
    };
  });
  mocks.checkout.mockResolvedValue({
    requestId: "request-1",
    sessionId: "cs_test_1",
    url: "https://checkout.stripe.com/test-session",
  });
  mocks.portal.mockResolvedValue({
    url: "https://billing.stripe.com/test-session",
  });
  mocks.refetchSummary.mockResolvedValue({ data: mocks.summary });
  mocks.previewSeats.mockResolvedValue({
    currentSeats: 5,
    additionalSeats: 1,
    resultingSeats: 6,
    purchaseVersion: 9,
    currency: "usd",
    prorationAmount: 250,
    nextInvoiceAmount: 6000,
    quotedAt: "2030-01-01T00:00:00Z",
  });
  mocks.purchaseSeats.mockResolvedValue({
    requestId: "seat-request-1",
    currentSeats: 5,
    additionalSeats: 1,
    resultingSeats: 6,
    currency: "usd",
    prorationAmount: 250,
    nextInvoiceAmount: 6000,
    status: "submitted",
  });
  mocks.previewPlanChange.mockResolvedValue({
    currentPlan: "pro",
    targetPlan: "business",
    interval: "month",
    seats: 4,
    subscriptionVersion: 7,
    currency: "usd",
    prorationAmount: 3000,
    nextInvoiceAmount: 12000,
    invoiceNow: true,
    quotedAt: "2030-01-15T00:00:00Z",
  });
  mocks.changePlan.mockResolvedValue({
    plan: "business",
    previousPlan: "pro",
    interval: "month",
    seats: 4,
    currency: "usd",
    prorationAmount: 3000,
    invoiceNow: true,
  });
  configStore.getState().setFeatureFlags({
    [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
  });
}
