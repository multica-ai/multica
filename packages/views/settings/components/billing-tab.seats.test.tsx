import {
  mocks,
  navigationState,
  FEB_1_2030,
  FEB_15_2030,
  MAR_1_2030,
  APR_1_2030,
  byTextContent,
  setSeatCapacity,
  resetBillingTabTestState,
} from "../../test/billing-tab-harness";
import { BillingTab } from "./billing-tab";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";

describe("BillingTab (seats and checkout)", () => {
  beforeEach(() => {
    resetBillingTabTestState();
  });

  it("reuses the Checkout idempotency key after an ambiguous failure", async () => {
    const user = userEvent.setup();
    mocks.checkout
      .mockRejectedValueOnce(new Error("network lost after submit"))
      .mockResolvedValueOnce({
        requestId: "request-1",
        sessionId: "cs_test_1",
        url: "https://checkout.stripe.com/test-session",
      });
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
    await screen.findByText("Billing action failed");

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(2));
    expect(mocks.checkout.mock.calls[1]?.[0].idempotencyKey).toBe(
      mocks.checkout.mock.calls[0]?.[0].idempotencyKey,
    );
  });

  it("starts a new Checkout intent after explicit cancellation", async () => {
    const user = userEvent.setup();
    mocks.checkout
      .mockRejectedValueOnce(new Error("network lost after submit"))
      .mockResolvedValueOnce({
        requestId: "request-2",
        sessionId: "cs_test_2",
        url: "https://checkout.stripe.com/test-session-2",
      });
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
    await screen.findByText("Billing action failed");

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(2));
    expect(mocks.checkout.mock.calls[1]?.[0].idempotencyKey).not.toBe(
      mocks.checkout.mock.calls[0]?.[0].idempotencyKey,
    );
  });

  it.each([
    [503, "Billing is temporarily unavailable. Retry in a moment."],
    [
      403,
      "Your workspace role no longer allows this action. Refresh the page to see your current access.",
    ],
  ])("maps a %s Checkout response to actionable copy", async (status, copy) => {
    const user = userEvent.setup();
    mocks.checkout.mockRejectedValue(
      new ApiError("request failed", status, "Request Failed"),
    );
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    expect(await screen.findByText(copy)).toBeInTheDocument();
  });

  it("explains that a disabled billing capability requires an administrator", async () => {
    const user = userEvent.setup();
    mocks.checkout.mockRejectedValue(
      new ApiError("request failed", 403, "Forbidden", {
        code: "workspace_subscriptions_disabled",
      }),
    );
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    expect(
      await screen.findByText(
        "Workspace subscriptions are not enabled for this deployment. Contact your administrator.",
      ),
    ).toBeInTheDocument();
  });

  it("consumes cancel callback params once while preserving the active tab", () => {
    navigationState.search =
      "tab=billing&result=cancel&session_id=cs_test_1&source=email";

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Checkout cancelled")).toBeInTheDocument();
    expect(navigationState.replace).toHaveBeenCalledOnce();
    expect(navigationState.replace).toHaveBeenCalledWith(
      "/acme/settings?tab=billing&source=email",
    );
  });

  it("hands a return for another workspace to the billing return page", () => {
    navigationState.search =
      "tab=billing&workspace_id=22222222-2222-2222-2222-222222222222&result=autopilot_addon&session_id=cs_test_9";

    renderWithI18n(<BillingTab />);

    expect(screen.queryByRole("status", { name: "Add-on return" })).not.toBeInTheDocument();
    expect(navigationState.replace).toHaveBeenCalledOnce();
    expect(navigationState.replace).toHaveBeenCalledWith(
      "/billing/return?workspace_id=22222222-2222-2222-2222-222222222222&result=autopilot_addon&session_id=cs_test_9",
    );
  });

  it("consumes a return stamped with this workspace in place", () => {
    navigationState.search = "tab=billing&workspace_id=workspace-1&result=cancel";

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Checkout cancelled")).toBeInTheDocument();
    expect(navigationState.replace).toHaveBeenCalledWith(
      "/acme/settings?tab=billing&workspace_id=workspace-1",
    );
  });

  it("hands an add-on return's Checkout Session to the return notice after clearing the URL", () => {
    navigationState.search = "tab=billing&result=autopilot_addon&session_id=cs_test_7";

    renderWithI18n(<BillingTab />);

    expect(screen.getByRole("status", { name: "Add-on return" })).toHaveTextContent("cs_test_7");
    expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
  });

  it("says nothing was charged when an add-on Checkout is canceled", () => {
    navigationState.search = "tab=billing&result=autopilot_addon_cancel";

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Payment cancelled")).toBeInTheDocument();
    expect(screen.getByText("Nothing was charged.")).toBeInTheDocument();
  });

  it("polls after a success callback and surfaces a bounded sync timeout", () => {
    vi.useFakeTimers();
    navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
    try {
      renderWithI18n(<BillingTab />);

      expect(
        screen.getByText("Activating your subscription"),
      ).toBeInTheDocument();
      const summaryOptions = mocks.useQuery.mock.calls
        .map(([options]) => options)
        .find(
          (options) =>
            options.queryKey?.[options.queryKey.length - 1] === "summary",
        );
      expect(
        summaryOptions.refetchInterval({ state: { data: mocks.summary } }),
      ).toBe(2_000);
      expect(navigationState.replace).toHaveBeenCalledWith(
        "/acme/settings?tab=billing",
      );

      act(() => vi.advanceTimersByTime(30_000));

      expect(
        screen.getByText(
          "Payment was received, but the subscription is still syncing. Refresh this page in a moment.",
        ),
      ).toBeInTheDocument();
      expect(navigationState.replace).toHaveBeenCalledOnce();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps Checkout syncing while Cloud still exposes Checkout", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2030-01-01T00:00:00Z"));
    navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summaryDataUpdatedAt = Date.now() - 1;
    mocks.summaryFetchedAfterMount = true;
    try {
      renderWithI18n(<BillingTab />);

      expect(
        screen.getByText("Activating your subscription"),
      ).toBeInTheDocument();
      expect(screen.queryByText("Pro is active")).not.toBeInTheDocument();
      expect(screen.queryByText("Unlimited")).not.toBeInTheDocument();
      expect(screen.getByText(byTextContent("5 / 7"))).toBeInTheDocument();
      const summaryOptions = mocks.useQuery.mock.calls
        .map(([options]) => options)
        .find(
          (options) =>
            options.queryKey?.[options.queryKey.length - 1] === "summary",
        );
      expect(
        summaryOptions.refetchInterval({ state: { data: mocks.summary } }),
      ).toBe(2_000);
    } finally {
      vi.useRealTimers();
    }
  });

  it("confirms Checkout from refreshed Cloud actions and limit modes", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2030-01-01T00:00:00Z"));
    navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      limits: {
        autopilotRuns: { mode: "unlimited", limit: null },
      },
    });
    setSeatCapacity({ humanMembers: 3, purchased: 3 });
    mocks.summaryDataUpdatedAt = Date.now() + 1;
    mocks.summaryFetchedAfterMount = true;
    try {
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Pro is active")).toBeInTheDocument();
      expect(screen.getByText("Unlimited")).toBeInTheDocument();
      expect(screen.queryByText("5 / 7")).not.toBeInTheDocument();
      expect(screen.queryByText(/Runs a member starts with Run now/)).not.toBeInTheDocument();
      // The paid plan is recorded: paid features and plan limits are re-read.
      expect(mocks.invalidateQueries).toHaveBeenCalledWith({
        queryKey: ["workspace-features", "workspace-1"],
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps syncing a checkout started during a trial until paid seats take effect", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2030-01-01T00:00:00Z"));
    navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
    // Still on the Business trial while the first Pro payment is incomplete:
    // the plan is paid and Checkout is gone, but nothing has been paid for.
    Object.assign(mocks.entitlements, {
      plan: "business",
      status: "trialing",
      limits: { autopilotRuns: { mode: "unlimited", limit: null } },
    });
    mocks.summary.trial = {
      plan: "business",
      state: "active",
      startedAt: "2029-12-25T00:00:00Z",
      endsAt: "2030-01-08T00:00:00Z",
    };
    mocks.summary.availableActions.checkout = false;
    mocks.summaryDataUpdatedAt = Date.now() + 1;
    mocks.summaryFetchedAfterMount = true;
    try {
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Activating your subscription")).toBeInTheDocument();
      expect(screen.queryByText("Business is active")).not.toBeInTheDocument();
      const summaryOptions = mocks.useQuery.mock.calls
        .map(([options]) => options)
        .find(
          (options) =>
            options.queryKey?.[options.queryKey.length - 1] === "summary",
        );
      expect(
        summaryOptions.refetchInterval({ state: { data: mocks.summary } }),
      ).toBe(2_000);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps plan facts visible but hides mutations denied by Cloud", () => {
    Object.assign(mocks.summary.availableActions, {
      checkout: false,
      portal: false,
      purchaseSeats: false,
    });

    renderWithI18n(<BillingTab />);

    expect(screen.getAllByText("3 members")).toHaveLength(1);
    expect(screen.queryByText("Purchased seats")).not.toBeInTheDocument();
    expect(screen.queryByText(/per human seat/)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Upgrade to Pro" }),
    ).not.toBeInTheDocument();
  });

  it("renders authoritative subscription seat facts and opens their calculation help", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      currentPeriodEnd: "2030-02-01T00:00:00Z",
    });
    Object.assign(mocks.usage, {
      action: "off",
      used: null,
      reserved: null,
      limit: null,
      reset_at: null,
    });
    Object.assign(mocks.summary, {
      billingInterval: "month",
      hasStripeCustomer: true,
    });
    setSeatCapacity({
      humanMembers: 4,
      purchased: 5,
      used: 4,
      reserved: 1,
      available: 0,
      pendingQuantity: 4,
    });

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByText(`Monthly · Renews ${FEB_1_2030}`),
    ).toBeInTheDocument();
    expect(screen.getByText(byTextContent("5 / 5 used"))).toBeInTheDocument();
    expect(screen.getAllByText("4 members")).toHaveLength(1);
    expect(screen.getByText("1 pending")).toBeInTheDocument();
    expect(screen.getByText("0 available")).toBeInTheDocument();
    expect(
      screen.getByText(new RegExp(`4 seats from ${FEB_1_2030}`)),
    ).toBeInTheDocument();
    const formula = "Purchased seats minus members and reserved invitations.";
    expect(screen.queryByText(formula)).not.toBeInTheDocument();
    const help = screen.getByRole("button", { name: "How available seats are calculated" });
    help.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByText(formula)).toBeVisible();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByText(formula)).not.toBeInTheDocument());
    expect(help).toHaveFocus();
  });

  it("opens a quote from a Business storage notice without buying seats", async () => {
    navigationState.search = "tab=billing&upgrade=seats";
    Object.assign(mocks.entitlements, { plan: "business", status: "active" });
    setSeatCapacity();
    renderWithI18n(<BillingTab />);
    expect(await screen.findByRole("dialog", { name: "Add seats" })).toBeInTheDocument();
    await waitFor(() => expect(mocks.previewSeats).toHaveBeenCalledWith({ additionalSeats: 1 }));
    expect(mocks.purchaseSeats).not.toHaveBeenCalled();
    expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
  });

  it("checks seat purchase availability again on arrival", () => {
    navigationState.search = "tab=billing&upgrade=seats";
    Object.assign(mocks.entitlements, { plan: "business", status: "active" });
    setSeatCapacity();
    mocks.summary.availableActions.purchaseSeats = false;
    renderWithI18n(<BillingTab />);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
  });

  it("renders Cloud's completed, reserved, total, and reached facts", () => {
    Object.assign(mocks.usage, {
      used: 5,
      reserved: 2,
      total: 7,
      limit: 7,
      reached: true,
    });

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Limit reached")).toBeInTheDocument();
    expect(screen.getByText(byTextContent("7 / 7"))).toBeInTheDocument();
    expect(screen.getByText("5 completed · 2 in progress")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Runs from schedules, webhooks, and agents count. Runs a member starts with Run now don't.",
      ),
    ).toBeInTheDocument();
  });

  it("shows this month's add-on runs and lets a manager buy more", async () => {
    Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
    Object.assign(mocks.summary, {
      autopilotAddon: {
        purchasedRuns: 2000,
        periodStart: "2030-01-01T00:00:00Z",
        periodEnd: "2030-02-01T00:00:00Z",
      },
    });
    Object.assign(mocks.summary.availableActions, {
      checkout: false,
      purchaseAutopilotRuns: true,
    });
    mocks.prices = {
      ...mocks.prices!,
      autopilotAddon: { currency: "usd", unitAmount: 1000, runsPerPack: 1000 },
    };

    const user = userEvent.setup();
    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Includes 2,000 add-on runs")).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: "Buy · $10.00 / 1,000 runs" }),
    );
    expect(
      await screen.findByRole("dialog", { name: "Buy more autopilot runs" }),
    ).toBeInTheDocument();
  });

  it("hides add-on noise and purchase button for a member with zero add-on runs", () => {
    Object.assign(mocks.entitlements, { plan: "business", status: "active" });
    Object.assign(mocks.summary, {
      autopilotAddon: {
        purchasedRuns: 0,
        periodStart: "2030-01-01T00:00:00Z",
        periodEnd: "2030-02-01T00:00:00Z",
      },
    });
    Object.assign(mocks.summary.availableActions, {
      checkout: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
    });

    renderWithI18n(<BillingTab />);

    expect(screen.queryByText(/Includes .* add-on runs/)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /^Buy/ }),
    ).not.toBeInTheDocument();
  });

  it("hides add-on runs on a cloud that predates them", () => {
    renderWithI18n(<BillingTab />);

    expect(screen.queryByText("Add-on runs")).not.toBeInTheDocument();
  });

  it("shows observed usage over the limit without reporting it reached", () => {
    Object.assign(mocks.usage, {
      action: "observe",
      used: 9,
      reserved: 0,
      total: 9,
      limit: 7,
      reached: null,
    });

    renderWithI18n(<BillingTab />);

    expect(screen.getByText(byTextContent("9 / 7"))).toBeInTheDocument();
    expect(screen.queryByText("Limit reached")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Usage is temporarily unavailable"),
    ).not.toBeInTheDocument();
  });

  it("does not render missing limited usage as zero or unlimited", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.usage, {
      action: "off",
      used: null,
      reserved: null,
      limit: null,
      reset_at: null,
    });

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByText("Usage is temporarily unavailable"),
    ).toBeInTheDocument();
    expect(screen.getByText("7 / month")).toBeInTheDocument();
    expect(screen.queryByText("Unlimited")).not.toBeInTheDocument();
    expect(screen.queryByText(/0 \/ 7/)).not.toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "Retry autopilot usage" }),
    );
    expect(mocks.refetchUsage).toHaveBeenCalledOnce();
  });

  it.each([
    ["request fails", true, false],
    ["response is malformed", false, true],
  ])(
    "fails closed when the authoritative subscription summary %s",
    (_case, isError, isMalformed) => {
      mocks.summaryError = isError;
      mocks.summaryMalformed = isMalformed;

      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Billing is temporarily unavailable")).toBeInTheDocument();
      expect(screen.queryByText("Free")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    },
  );

  it.each([
    ["incomplete", "Subscription setup is incomplete"],
    ["incomplete_expired", "Subscription setup expired"],
    ["paused", "Subscription is paused"],
    ["unpaid", "Subscription is unpaid"],
    ["canceled", "Subscription is cancelled"],
  ])("renders a recovery notice for %s", (status, title) => {
    mocks.entitlements.status = status;

    renderWithI18n(<BillingTab />);

    expect(screen.getByText(title)).toBeInTheDocument();
  });

  it("shows grace and scheduled-cancellation dates from subscription facts", () => {
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "past_due",
      currentPeriodEnd: "2030-03-01T00:00:00Z",
      snapshotExpiresAt: "2030-02-15T00:00:00Z",
    });
    Object.assign(mocks.summary, {
      graceUntil: "2030-02-15T00:00:00Z",
      cancelAtPeriodEnd: true,
      hasStripeCustomer: true,
    });
    setSeatCapacity();

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByText(
        new RegExp(`Update your payment method by ${FEB_15_2030}`),
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("Cancellation is scheduled")).toBeInTheDocument();
    expect(
      screen.getByText(new RegExp(`subscription will cancel on ${MAR_1_2030}`)),
    ).toBeInTheDocument();
  });

  it("renders Cloud-resolved Free access without deriving from past_due", () => {
    Object.assign(mocks.entitlements, {
      plan: "free",
      status: "past_due",
    });
    Object.assign(mocks.summary, {
      graceUntil: null,
      availableActions: {
        checkout: false,
        portal: true,
        purchaseSeats: false,
      },
    });

    renderWithI18n(<BillingTab />);

    expect(screen.queryByText("Unlimited")).not.toBeInTheDocument();
    expect(screen.getByText(byTextContent("5 / 7"))).toBeInTheDocument();
    expect(
      screen.getByText(
        "Update your payment method in billing management.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/keep Pro access/)).not.toBeInTheDocument();
  });

  it("keeps cancellation and pending-seat dates on one summary snapshot", () => {
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      currentPeriodEnd: "2030-03-01T00:00:00Z",
    });
    Object.assign(mocks.summary, {
      entitlement: {
        ...mocks.entitlements,
        currentPeriodEnd: "2030-04-01T00:00:00Z",
      },
      cancelAtPeriodEnd: true,
      hasStripeCustomer: true,
    });
    setSeatCapacity({ pendingQuantity: 4 });

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByText(new RegExp(`subscription will cancel on ${APR_1_2030}`)),
    ).toBeInTheDocument();
    expect(
      screen.getByText(new RegExp(`4 seats from ${APR_1_2030}`)),
    ).toBeInTheDocument();
    expect(screen.getByText(`Ends ${APR_1_2030}`)).toBeInTheDocument();
    expect(screen.queryByText(new RegExp(MAR_1_2030))).not.toBeInTheDocument();
    expect(
      screen.queryByText(new RegExp(`subscription will cancel on ${MAR_1_2030}`)),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/Pro remains available/)).not.toBeInTheDocument();
  });

  it("shows Cloud's explicit unlimited limits on a normal load", () => {
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      limits: {
        autopilotRuns: { mode: "unlimited", limit: null },
      },
      currentPeriodEnd: "2026-09-13T00:00:00Z",
      version: 3,
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity({ humanMembers: 3, purchased: 3 });

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByRole("button", { name: "Billing & invoices" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Unlimited")).toBeInTheDocument();
    expect(screen.queryByText("5 / 7")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Upgrade to Pro" }),
    ).not.toBeInTheDocument();
    expect(mocks.useQuery).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
        enabled: false,
      }),
    );
  });

  it("warns when actual members exceed purchased seats", () => {
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      version: 3,
    });
    setSeatCapacity({ humanMembers: 5, purchased: 4, used: 5 });

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Members exceed purchased seats")).toBeInTheDocument();
    expect(
      screen.getByText(
        "This workspace has 5 members but only 4 purchased seats. Add enough seats or remove members before sending more invitations.",
      ),
    ).toBeInTheDocument();
  });

  it("does not expose a transient used-seat ledger delay to customers", () => {
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
      version: 3,
    });
    setSeatCapacity({ humanMembers: 5, purchased: 5, used: 5 });

    renderWithI18n(<BillingTab />);

    expect(
      screen.queryByText("Members exceed purchased seats"),
    ).not.toBeInTheDocument();
  });

  it.each(["canceled", "incomplete_expired"])(
    "keeps management and self-service repurchase available for %s Free",
    (status) => {
      Object.assign(mocks.entitlements, {
        plan: "free",
        status,
        currentPeriodEnd: "2026-09-13T00:00:00Z",
        version: 4,
      });
      Object.assign(mocks.summary, {
        seatCapacity: null,
        hasStripeCustomer: true,
        availableActions: {
          checkout: true,
          portal: true,
          purchaseSeats: false,
        },
      });

      renderWithI18n(<BillingTab />);

      expect(
        screen.getByRole("button", { name: "Billing & invoices" }),
      ).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Upgrade to Pro" }),
      ).toBeInTheDocument();
      expect(screen.queryByText("Purchased seats")).not.toBeInTheDocument();
      expect(mocks.useQuery).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
          enabled: true,
        }),
      );
    },
  );

  it("keeps payment recovery available when past-due grace has resolved to Free", () => {
    Object.assign(mocks.entitlements, {
      plan: "free",
      status: "past_due",
      snapshotExpiresAt: null,
      version: 4,
    });
    Object.assign(mocks.summary, {
      graceUntil: null,
      hasStripeCustomer: true,
      availableActions: {
        checkout: false,
        portal: true,
        purchaseSeats: false,
      },
    });

    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Payment needs attention")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Update your payment method in billing management.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/keep Pro access/)).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Billing & invoices" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Upgrade to Pro" }),
    ).not.toBeInTheDocument();
  });

  it("checks out Business for the selected interval", async () => {
    const user = userEvent.setup();
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Yearly" }));
    await user.click(
      screen.getByRole("button", { name: "Upgrade to Business" }),
    );
    expect(screen.getByText(/^Plan: Business\./)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    await waitFor(() => expect(mocks.checkout).toHaveBeenCalledOnce());
    expect(mocks.checkout.mock.calls[0]?.[0]).toMatchObject({
      plan: "business",
      interval: "year",
    });
  });

  it("starts a new Checkout intent when the plan changes", async () => {
    const user = userEvent.setup();
    mocks.checkout.mockRejectedValueOnce(new Error("network lost"));
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
    await screen.findByText("Billing action failed");
    await user.click(
      screen.getByRole("button", { name: "Upgrade to Business" }),
    );
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(2));
    expect(mocks.checkout.mock.calls[1]?.[0].plan).toBe("business");
    expect(mocks.checkout.mock.calls[1]?.[0].idempotencyKey).not.toBe(
      mocks.checkout.mock.calls[0]?.[0].idempotencyKey,
    );
  });
});
