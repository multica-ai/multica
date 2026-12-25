// Mirrors the multica-cloud Billing module response shapes
// (multica-cloud/docs/api/billing.md). These types are the contract our
// frontend consumes via /api/cloud-billing/* — multica-api itself does
// not own the schema, it just proxies bytes. Keep field names verbatim
// with what the cloud sends.
//
// Unit convention (from the cloud doc):
//   - micro-credit (BIGINT): internal storage unit; 1 credit = 1_000_000 micro
//   - credit:                user-facing display unit; 1 USD = 1000 credit
// Always show users `*_credit` fields when present; only do math on
// `*_micro` to avoid float drift.

// GET /balance
export interface BillingBalance {
  owner_id: string;
  balance_micro: number;
  balance_credit: number;
  updated_at: string;
}

// `tx_type` values per the cloud doc's enum. Exported as a union for
// reference / display switches; the actual interface field below is
// typed as plain `string` so a future cloud-side enum widening doesn't
// crash the parser. Frontend should switch on these values when known
// and fall back to a generic display otherwise.
export type BillingTxType =
  | "topup"
  | "deduction"
  | "refund"
  | "expire"
  | "adjustment";

// `source` values per the cloud doc's enum. Same loosening rationale
// as BillingTxType above.
export type BillingTxSource =
  | "gateway"
  | "fleet"
  | "topup"
  | "refund"
  | "admin"
  | "system";

export interface BillingTransaction {
  id: string;
  owner_id: string;
  idempotency_key: string;
  // tx_type / source are widened to string here even though the cloud
  // doc enumerates a fixed set; see comment on BillingTxType. UIs that
  // care should switch on the value and gracefully default.
  tx_type: string;
  source: string;
  // amount_micro is positive for credits, negative for deductions.
  amount_micro: number;
  balance_after: number;
  reference_id: string;
  description: string;
  metadata: Record<string, unknown>;
  created_at: string;
}

export interface BillingTransactionsPage {
  items: BillingTransaction[];
  total: number;
  page: number;
  page_size: number;
}

// `source_type` of a credit batch. `purchase` = paid topup,
// `bonus`   = subscription / promo gift, `adjustment` = ops fix.
// Exported as a union for documentation; the field is widened to
// string in BillingBatch (same rationale as BillingTxType).
export type BillingBatchSourceType = "purchase" | "bonus" | "adjustment";

export interface BillingBatch {
  id: string;
  owner_id: string;
  source_tx_id: string;
  // Widened to string; see BillingBatchSourceType comment above.
  source_type: string;
  total_micro: number;
  remaining_micro: number;
  // expires_at omitted means the batch never expires. Bonus batches
  // typically carry an expiry; purchase batches typically don't.
  expires_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface BillingBatchesPage {
  items: BillingBatch[];
  total: number;
  page: number;
  page_size: number;
}

// Topup order lifecycle. `pending` = checkout open, `paid` = Stripe
// confirmed payment but credit not yet booked, `credited` = wallet
// updated, `failed`/`canceled` = terminal failures. Exported as a
// union for documentation; the field is widened to string in
// BillingTopup / BillingCheckoutSessionStatus.
export type BillingTopupStatus =
  | "pending"
  | "paid"
  | "credited"
  | "failed"
  | "canceled";

export interface BillingTopup {
  id: string;
  owner_id: string;
  amount_cents: number;
  currency: string;
  credits: number;
  bonus_credits: number;
  // Widened to string; see BillingTopupStatus comment.
  status: string;
  tier_id: string;
  stripe_checkout_id: string;
  // Set when status reaches `credited` and the purchase batch was
  // minted; before that the field is empty.
  purchase_batch_id?: string;
  created_at: string;
  updated_at: string;
}

export interface BillingTopupsPage {
  items: BillingTopup[];
  total: number;
  page: number;
  page_size: number;
}

// GET /price-tiers — returns server-authoritative purchasable tiers.
// Frontend should NEVER hard-code amount/credits; the upstream is the
// source of truth so prices can be updated without a frontend ship.
export interface BillingPriceTier {
  id: string;
  display_name: string;
  amount_cents: number;
  credits: number;
  // Both bonus fields are optional: when omitted, no bonus is granted.
  // When `bonus_expires_in` is omitted but `bonus_credits` is present,
  // the bonus credits never expire.
  bonus_credits?: number;
  // Go time.Duration string, e.g. "720h0m0s" = 30 days.
  bonus_expires_in?: string;
}

// POST /checkout-sessions
export interface CreateBillingCheckoutSessionRequest {
  tier_id: string;
  // Optional caller-provided email; only used by Stripe Checkout when
  // the owner doesn't yet have a Stripe customer record. Pass it when
  // we already know the user's email and want it pre-filled.
  customer_email?: string;
}

export interface CreateBillingCheckoutSessionResponse {
  order_id: string;
  session_id: string;
  // Stripe-hosted Checkout URL. Frontend redirects the browser here.
  url: string;
}

// GET /checkout-sessions/{session_id} — frontend polls this after
// returning from Stripe with `?session_id=...` to surface the credit
// status before the user navigates away.
export interface BillingCheckoutSessionStatus {
  order_id: string;
  // Widened to string; see BillingTopupStatus comment.
  status: string;
  amount_cents: number;
  credits: number;
  bonus_credits: number;
  currency: string;
  tier_id: string;
}

// POST /portal-sessions
export interface CreateBillingPortalSessionResponse {
  url: string;
}

// Workspace subscriptions (`/api/cloud-subscriptions/*`)
//
// Workspace-scoped, unlike the account-level wallet types above. The server
// injects the workspace from the authenticated request context. Clients never
// name a workspace, amount, or Price ID. Seat purchases use additive counts;
// Cloud validates and converts them to an absolute Stripe quantity.
//
// Every field the server may not know is nullable rather than defaulted. A
// missing value has to stay visibly unknown: rendering an absent plan as Free
// would turn an upstream outage into a silent downgrade of a paying workspace.

export type WorkspaceSubscriptionInterval = "month" | "year";

/**
 * A plan a workspace can buy or switch to. Free is not purchasable: it is what
 * a workspace has without an active subscription. `entitlement.plan` stays an
 * open string because Cloud may report plans this client does not know.
 */
export type WorkspaceSubscriptionPaidPlan = "pro" | "business" | "scale";

export type WorkspaceEntitlementLimit =
  | { mode: "limited"; limit: number }
  | { mode: "unlimited"; limit: null };

export type WorkspaceEntitlementLimitMode =
  WorkspaceEntitlementLimit["mode"];

export interface WorkspaceSubscriptionEntitlements {
  workspaceId: string;
  // Deliberately open strings: cloud may add plans and Stripe statuses without
  // a client release, and an unknown value must read as unknown, not as Free.
  plan: string;
  status: string;
  seats: number;
  limits: {
    autopilotRuns: WorkspaceEntitlementLimit;
    /** Attachment storage in bytes (MUL-9489); absent from older Cloud. */
    storageBytes?: WorkspaceEntitlementLimit | null;
    /** Dashboard history range in days. Null when Cloud did not send it. */
    dashboardHistoryDays?: WorkspaceEntitlementLimit | null;
    /** Monthly app calls (MUL-10047); absent from older Cloud. */
    appToolCalls?: WorkspaceEntitlementLimit | null;
  };
  currentPeriodEnd: string | null;
  snapshotExpiresAt: string | null;
  version: number;
}

/**
 * Everything the workspace Billing settings page needs about the current
 * subscription, served from cloud's own database — never a synchronous Stripe
 * call, so it stays readable while Stripe is degraded.
 */
export interface WorkspaceSubscriptionSummary {
  /**
   * Storage at checkout (including pending seats) or on a paid plan switch.
   * `trialBytes` is the trial's own allowance, whatever the member count.
   */
  storageUpgrade?: {
    seats: number;
    proBytes: number;
    businessBytes: number;
    scaleBytes?: number | null;
    trialBytes: number | null;
  } | null;
  entitlement: WorkspaceSubscriptionEntitlements;
  billingInterval: WorkspaceSubscriptionInterval | null;
  /** Authoritative current human-member count. Agents never take a seat. */
  humanMembers: number;
  /** Null when the workspace has no currently effective purchased capacity. */
  seatCapacity: WorkspaceSeatCapacity | null;
  cancelAtPeriodEnd: boolean;
  graceUntil: string | null;
  /** Whether a local Stripe customer exists; never use this as an action gate. */
  hasStripeCustomer: boolean;
  /** Cloud-authorized actions for this exact caller and effective snapshot. */
  availableActions: {
    checkout: boolean;
    portal: boolean;
    purchaseSeats: boolean;
    /** Switch the active subscription between Pro and Business. */
    changePlan: boolean;
    /** Ask Cloud to settle a plan change that is still confirming. */
    checkPlanChange: boolean;
    /**
     * Keep the current plan instead of the scheduled one. False on a cloud
     * that predates scheduled plan changes.
     */
    cancelScheduledPlanChange: boolean;
    /**
     * Buy autopilot run add-on packs for the current month. False on a cloud
     * that predates add-ons.
     */
    purchaseAutopilotRuns: boolean;
    /**
     * Start the Business trial of a workspace created before automatic trials
     * launched: once per workspace, once per person, never after paying. It is
     * answered for the caller. False on a cloud that predates it.
     */
    startTrial: boolean;
  };
  /**
   * This month's autopilot add-ons. Null on Free, without a subscription, and
   * on a cloud that predates add-ons. `entitlement.limits.autopilotRuns`
   * already includes `purchasedRuns`.
   */
  autopilotAddon: WorkspaceAutopilotAddonSummary | null;
  /**
   * The monthly autopilot run limit the workspace would have right after
   * starting its trial. Null when it cannot start one, and on a cloud that
   * predates the field.
   */
  autopilotTrialRuns?: number | null;
  /**
   * When the autopilot usage being counted now began: the month's start, or the
   * workspace's first payment in the month it first pays, which restarts the
   * count. Null on a cloud that predates the field.
   */
  autopilotPeriodStart?: string | null;
  /**
   * A plan change that still holds the subscription. While present, seat
   * purchases and other plan changes are unavailable.
   */
  planChange: WorkspacePlanChangeHold | null;
  /**
   * The lower plan the subscription renews on. The current plan stays in effect
   * until then. Null when it renews on the current plan, and on a cloud that
   * predates scheduled plan changes.
   */
  scheduledPlanChange: WorkspaceScheduledPlanChange | null;
  /**
   * The workspace's no-card trial. Null when it never had one, while a paid
   * subscription is in effect, and on a cloud that predates trials.
   */
  trial: WorkspaceTrial | null;
}

export interface WorkspaceScheduledPlanChange {
  targetPlan: string;
  /** End of the paid period, when the target plan starts. */
  effectiveAt: string;
  /**
   * Seats the renewal would bill with the members and pending invitations as
   * they are now. Null when Cloud does not say.
   */
  seats: number | null;
}

/**
 * A no-card trial of a paid plan. Only `active` grants the plan; the
 * entitlement, not this object, decides access. Clients count days from
 * `endsAt` and refresh when it passes.
 */
export interface WorkspaceTrial {
  plan: string;
  state: WorkspaceTrialState;
  startedAt: string;
  endsAt: string;
}

/** `converted`: the trial ended because the workspace subscribed. */
export type WorkspaceTrialState = "active" | "expired" | "converted";

export interface WorkspacePlanChangeHold {
  targetPlan: string;
  /**
   * "confirming": Cloud is establishing Stripe's outcome. "unresolved": Cloud
   * could not, and support has to settle it.
   */
  state: "confirming" | "unresolved";
  since: string;
}

export interface WorkspaceSeatCapacity {
  purchased: number;
  used: number;
  reserved: number;
  /** Server-computed purchased capacity not currently used or reserved. */
  available: number;
  /** Cloud-computed human-seat overcommit state. */
  overcommitted: boolean;
  version: number;
  /** A lower quantity already scheduled for the next period, if any. */
  pendingQuantity: number | null;
  activePurchase: WorkspaceSeatPurchaseSummary | null;
}

export interface WorkspaceSeatPurchaseSummary {
  requestId: string;
  targetSeats: number;
  status: "pending" | "processing" | "submitted";
  expiresAt: string | null;
}

/** Display-safe subset of a configured Stripe Price. IDs stay server-side. */
export interface WorkspaceSubscriptionPrice {
  currency: string;
  /** Minor currency units per licensed seat, e.g. 2000 for $20.00. */
  unitAmount: number;
  interval: WorkspaceSubscriptionInterval;
  intervalCount: number;
}

export interface WorkspaceSubscriptionPlanPrices {
  month: WorkspaceSubscriptionPrice;
  year: WorkspaceSubscriptionPrice;
}

export interface WorkspaceSubscriptionPrices {
  pro: WorkspaceSubscriptionPlanPrices;
  business: WorkspaceSubscriptionPlanPrices;
  /**
   * Flat-rate unlimited-seat Business tier. Null when Cloud has not configured
   * Scale Stripe Prices yet or on an older Cloud.
   */
  scale?: WorkspaceSubscriptionPlanPrices | null;
  /**
   * The one-time autopilot add-on pack. Null when Cloud does not sell one, or
   * on a cloud that predates add-ons.
   */
  autopilotAddon: WorkspaceAutopilotAddonPrice | null;
  /**
   * The discount a yearly checkout started now gets. Null when there is none,
   * and on a cloud that predates launch discounts. Checkout applies it exactly
   * when Cloud sends it here.
   */
  launchDiscount?: WorkspaceLaunchDiscount | null;
  /**
   * Each plan's limits, from the same configuration Cloud enforces. Null when
   * Cloud did not send them (an older Cloud) or they could not be read.
   */
  planLimits?: WorkspacePlanLimits | null;
}

/** A Stripe Coupon on yearly subscriptions bought before `endsAt`. */
export interface WorkspaceLaunchDiscount {
  interval: "year";
  /** Percent off each discounted invoice, above 0 and below 100. */
  percentOff: number;
  /** Stripe's Coupon duration: `repeating` lasts `durationInMonths`. */
  duration: "once" | "repeating" | "forever";
  durationInMonths: number | null;
  /** Checkouts started from this time on are not discounted. */
  endsAt: string;
}

export type WorkspacePlanLimitPlan = "free" | WorkspaceSubscriptionPaidPlan;

export interface WorkspacePlanLimit {
  /** Calendar days the dashboard can read on this plan; null when unknown. */
  dashboardHistoryDays: number | null;
  /** Fixed workspace-wide monthly autopilot runs (populated for flat-rate plans). */
  autopilotRuns?: number | null;
  /** Fixed workspace-wide monthly app calls (populated for flat-rate plans). */
  appToolCalls?: number | null;
  /** Fixed workspace-wide storage in bytes (populated for flat-rate plans). */
  storageBytes?: number | null;
}

export interface WorkspacePlanLimits {
  free: WorkspacePlanLimit;
  pro: WorkspacePlanLimit;
  business: WorkspacePlanLimit;
  scale?: WorkspacePlanLimit;
}

/** Autopilot runs bought this month, valid until the month ends. */
export interface WorkspaceAutopilotAddonSummary {
  purchasedRuns: number;
  periodStart: string;
  periodEnd: string;
}

/** The price of one autopilot add-on pack. */
export interface WorkspaceAutopilotAddonPrice {
  currency: string;
  /** Minor currency units per pack, e.g. 1000 for $10.00. */
  unitAmount: number;
  runsPerPack: number;
}

export interface CreateWorkspaceAutopilotAddonCheckoutRequest {
  packs: number;
  /** The pack price the payer saw; Cloud refuses a checkout at another price. */
  expectedUnitAmount: number;
  currency: string;
  idempotencyKey: string;
  /** Optional funnel attribution for analytics (never forwarded to Cloud). */
  triggerSource?: string;
}

export interface CreateWorkspaceAutopilotAddonCheckoutResponse {
  sessionId: string;
  /** Stripe Checkout page the payer completes the payment on. */
  url: string;
}

/**
 * paid: the runs are in this month's limit. open: Stripe has not finished the
 * payment yet. unpaid: the session completed without a payment. expired: the
 * payer left and nothing was charged.
 */
export type WorkspaceAutopilotAddonCheckoutStatus =
  | "paid"
  | "open"
  | "unpaid"
  | "expired";

export interface WorkspaceAutopilotAddonCheckout {
  sessionId: string;
  status: WorkspaceAutopilotAddonCheckoutStatus;
  packs: number;
  runs: number;
  currency: string;
  amount: number;
}

export interface CreateWorkspaceSubscriptionCheckoutRequest {
  /** Optional precondition only. The server still chooses the seat count. */
  expectedStorageBytes?: number;
  plan: WorkspaceSubscriptionPaidPlan;
  interval: WorkspaceSubscriptionInterval;
  idempotencyKey: string;
  /**
   * Seats to buy beyond the current members and pending invitations, so an
   * invitation held back by the Free member limit fits right after checkout.
   */
  additionalSeats?: number;
  /** Optional funnel attribution for analytics (never forwarded to Cloud). */
  triggerSource?: string;
}

export interface CreateWorkspaceSubscriptionCheckoutResponse {
  requestId: string;
  sessionId: string;
  url: string;
}

export interface PreviewWorkspaceSeatPurchaseRequest {
  additionalSeats: number;
}

export interface WorkspaceSeatPurchasePreview {
  currentSeats: number;
  additionalSeats: number;
  resultingSeats: number;
  purchaseVersion: number;
  currency: string;
  /** Estimated immediate proration in Stripe's minor currency unit. */
  prorationAmount: number;
  /** Estimated next full recurring invoice in minor currency units. */
  nextInvoiceAmount: number;
  quotedAt: string;
}

export interface PurchaseWorkspaceSeatsRequest {
  additionalSeats: number;
  expectedCurrentSeats: number;
  expectedPurchaseVersion: number;
  acceptedProrationAmount: number;
  currency: string;
  idempotencyKey: string;
}

export interface PurchaseWorkspaceSeatsResponse {
  requestId: string;
  currentSeats: number;
  additionalSeats: number;
  resultingSeats: number;
  currency: string;
  prorationAmount: number;
  nextInvoiceAmount: number;
  status: "pending" | "submitted" | "confirmed";
}

export interface PreviewWorkspacePlanChangeRequest {
  plan: WorkspaceSubscriptionPaidPlan;
}

/**
 * Cloud's quote for switching the active subscription to another plan. Seats
 * and the billing interval stay the same.
 */
export interface WorkspacePlanChangePreview {
  currentPlan: WorkspaceSubscriptionPaidPlan;
  targetPlan: WorkspaceSubscriptionPaidPlan;
  interval: WorkspaceSubscriptionInterval;
  seats: number;
  subscriptionVersion: number;
  currency: string;
  /**
   * Proration in minor currency units. Positive for an upgrade, charged now;
   * negative when the difference is credited against the next invoice; zero
   * when the change waits for `effectiveAt`.
   */
  prorationAmount: number;
  /** Next full recurring invoice on the target plan, in minor units. */
  nextInvoiceAmount: number;
  /** True when the proration is invoiced immediately (upgrades). */
  invoiceNow: boolean;
  quotedAt: string;
  /**
   * When the change takes effect: the end of the paid period for a downgrade.
   * Null when it applies on confirmation, always so on a cloud that predates
   * scheduled plan changes.
   */
  effectiveAt: string | null;
  /**
   * The monthly autopilot run limit right after the change, including this
   * month's add-ons. Null on a cloud that predates add-ons.
   */
  autopilotRunsLimitAfter: number | null;
}

export interface ChangeWorkspacePlanRequest {
  plan: WorkspaceSubscriptionPaidPlan;
  expectedSubscriptionVersion: number;
  quotedAt: string;
  acceptedProrationAmount: number;
  currency: string;
  idempotencyKey: string;
  /** The quote's `effectiveAt`, unchanged. */
  effectiveAt: string | null;
}

export interface ChangeWorkspacePlanResponse {
  plan: WorkspaceSubscriptionPaidPlan;
  previousPlan: WorkspaceSubscriptionPaidPlan;
  interval: WorkspaceSubscriptionInterval;
  seats: number;
  currency: string;
  prorationAmount: number;
  invoiceNow: boolean;
  /** Set when the change was only scheduled; `plan` starts then. */
  effectiveAt: string | null;
}

export interface WorkspaceSubscriptionSeatReconcileResult {
  workspaceId: string;
  action: string;
  version: number;
}

export interface CreateWorkspaceSubscriptionPortalResponse {
  url: string;
}

/**
 * Paid features (MUL-9482). The server evaluates each feature for the
 * workspace: `available` means it can be used and extended, `locked` means
 * the plan does not include it, so existing configuration keeps working and
 * can be reduced, but nothing can be added. The server enforces on every
 * write; this is only for rendering.
 */
export type PaidFeature =
  | "private_projects"
  | "guests"
  | "agent_invocation_members"
  | "runtime_member_sharing"
  | "team_app_accounts"
  | "skill_access_members"
  | "secret_scanning";

export type WorkspaceFeatureState = "available" | "locked";

export interface WorkspaceFeatures {
  features: Partial<Record<PaidFeature, WorkspaceFeatureState>>;
  /**
   * Numeric plan limits the server applies. The API client always fills it;
   * optional so hand-built values (tests, older caches) need not.
   */
  limits?: WorkspaceFeatureLimits;
}

export interface WorkspaceFeatureLimits {
  /**
   * How many calendar days back the dashboard can read (MUL-9490). Null when
   * nothing is enforced: off, observed, or self-hosted.
   */
  dashboardHistoryDays: number | null;
}

/**
 * The plan's member limit (MUL-9488). `off` means no limit applies, which is
 * also every self-hosted workspace; the counts are null then. Members and
 * pending invitations both take a slot; guests take none.
 */
/**
 * The plan's attachment storage limit (MUL-9489). `off` means no limit
 * applies, which is also every self-hosted workspace; the figures are null
 * then. Bytes are counted across every attachment in the workspace.
 */
export interface StorageUsage {
  action: "off" | "observe" | "enforce";
  /** Null also while a limit applies, when the server could not read usage in time. */
  usedBytes: number | null;
  limitBytes: number | null;
  /** Set only under enforce: observe never refuses an upload. */
  reached: boolean | null;
}

/**
 * What a storage cleanup would delete (MUL-11338): attachments uploaded
 * before `createdBefore` to issues that are done or closed. The cleanup is
 * run against this same `createdBefore`, so it deletes what was previewed.
 */
/** What a cleanup of attachments older than `olderThanDays` would delete. */
export interface StorageCleanupOption {
  olderThanDays: number;
  attachmentCount: number;
  /** How many done or closed issues those attachments belong to. */
  issueCount: number;
  totalBytes: number;
}

/**
 * A storage cleanup preview. The server pins the attachments it counted under
 * `previewId`; a cleanup run against it deletes only those.
 */
export interface StorageCleanupPreview {
  previewId: string;
  options: StorageCleanupOption[];
}

/**
 * One cleanup request. `hasMore` means call again for the rest;
 * `remainingCount` is what the previewed set still holds once the server is
 * done, rows it skipped because someone else was writing them.
 */
export interface StorageCleanupResult {
  deletedCount: number;
  freedBytes: number;
  hasMore: boolean;
  remainingCount: number;
}

/**
 * The plan's monthly app call limit (MUL-10047): calls agents send to
 * connected apps, shared by the workspace. `off` means no limit applies,
 * which is also every self-hosted workspace; the figures are null then.
 */
export interface AppCallUsage {
  action: "off" | "observe" | "enforce";
  used: number | null;
  limit: number | null;
  /** Set only under enforce: observe never refuses a call. */
  reached: boolean | null;
  resetAt: string | null;
  /** This period's calls per person, for owners and admins; empty otherwise. */
  members: AppCallMemberUsage[];
}

export interface AppCallMemberUsage {
  /** Null for runs no person started. */
  userId: string | null;
  calls: number;
}

export interface MemberLimit {
  action: "off" | "observe" | "enforce";
  limit: number | null;
  members: number | null;
  pendingInvitations: number | null;
}

/** The plan's guest limit (MUL-10513), which grows with paid seats. */
export interface GuestLimit {
  action: "off" | "observe" | "enforce";
  limit: number | null;
  guests: number | null;
  /** Pending guest invitations; each holds a guest slot. */
  pendingInvitations: number | null;
}
