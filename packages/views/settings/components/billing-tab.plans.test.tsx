import {
  mocks,
  navigationState,
  byTextContent,
  setSeatCapacity,
  resetBillingTabTestState,
} from "../../test/billing-tab-harness";
import { storageUpgradeHref } from "../../billing/storage-upgrade";
import { BillingTab } from "./billing-tab";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";

describe("BillingTab (plans and trials)", () => {
  beforeEach(() => {
    resetBillingTabTestState();
  });

  describe("plan switching", () => {
    function setPaidPlan(plan: "pro" | "business") {
      Object.assign(mocks.entitlements, {
        plan,
        status: "active",
        limits: { autopilotRuns: { mode: "unlimited", limit: null } },
        currentPeriodEnd: "2030-02-01T00:00:00Z",
      });
      setSeatCapacity({ humanMembers: 4, purchased: 4 });
      mocks.summary.billingInterval = "month";
      mocks.summary.availableActions.changePlan = true;
    }

    it("verifies storage against the paid seats before changing from Pro", async () => {
      setPaidPlan("pro");
      mocks.summary.storageUpgrade = { seats: 4, proBytes: 40e9, businessBytes: 400e9, trialBytes: null };
      mocks.refetchStorage.mockResolvedValue({ data: { usedBytes: 50e9 } });
      navigationState.search = storageUpgradeHref("tab=billing&upgrade=business", {
        workspaceId: "workspace-1", filename: "draft.png", bytes: 15e6, plan: "business", changePlan: true,
      });
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("350 GB available");
      await within(dialog).findByText("$30.00");
      mocks.refetchStorage.mockResolvedValue({ data: { usedBytes: 400e9 } });
      await user.click(within(dialog).getByRole("button", { name: "Upgrade to Business" }));
      await within(dialog).findByText(/Still 15 MB short/);
      expect(mocks.changePlan).not.toHaveBeenCalled();
      expect(mocks.checkout).not.toHaveBeenCalled();
    });

    it("shows a confirming plan change and lets a manager check it now", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.summary.availableActions.changePlan = false;
      mocks.summary.availableActions.checkPlanChange = true;
      mocks.summary.planChange = {
        targetPlan: "business",
        state: "confirming",
        since: "2030-01-15T00:00:00Z",
      };
      mocks.checkPlanChange.mockResolvedValue({
        workspaceId: "workspace-1",
        action: "none",
        version: 8,
      });
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Plan change")).toBeInTheDocument();
      expect(
        screen.getByText(
          "Switching to Business. Waiting for Stripe to confirm; seats and the plan can't be changed until then.",
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText("Change plan")).not.toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Check status" }));

      await waitFor(() => expect(mocks.checkPlanChange).toHaveBeenCalledOnce());
      expect(mocks.refetchSummary).toHaveBeenCalled();
    });

    it("tells the user to contact support when a plan change is unresolved", () => {
      setPaidPlan("pro");
      mocks.summary.availableActions.changePlan = false;
      mocks.summary.planChange = {
        targetPlan: "business",
        state: "unresolved",
        since: "2030-01-15T00:00:00Z",
      };
      renderWithI18n(<BillingTab />);

      expect(
        screen.getByText(
          "The switch to Business could not be confirmed. Contact support to settle it; seats and the plan can't be changed until then.",
        ),
      ).toBeInTheDocument();
      expect(screen.getByText("Needs support")).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Check status" }),
      ).not.toBeInTheDocument();
    });

    it("explains a plan change refused by an unresolved one", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "plan_change_unresolved",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );

      expect(
        await within(dialog).findByText(
          "The previous plan change could not be confirmed. Contact support before changing plans.",
        ),
      ).toBeInTheDocument();
      expect(mocks.refetchSummary).toHaveBeenCalled();
    });

    it("offers no switch unless Cloud allows it", () => {
      setPaidPlan("pro");
      mocks.summary.availableActions.changePlan = false;

      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Pro")).toBeInTheDocument();
      expect(screen.queryByText("Change plan")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Upgrade to Business" }),
      ).not.toBeInTheDocument();
    });

    it("quotes and confirms an upgrade from Pro to Business", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      expect(mocks.previewPlanChange).toHaveBeenCalledWith({
        plan: "business",
      });
      expect(await within(dialog).findByText("$30.00")).toBeInTheDocument();
      expect(within(dialog).getByText("Charged today")).toBeInTheDocument();
      expect(within(dialog).getByText("$120.00")).toBeInTheDocument();
      expect(within(dialog).getByText(byTextContent("4 seats"))).toBeInTheDocument();

      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );

      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledOnce());
      const request = mocks.changePlan.mock.calls[0]?.[0];
      expect(request).toMatchObject({
        plan: "business",
        expectedSubscriptionVersion: 7,
        quotedAt: "2030-01-15T00:00:00Z",
        acceptedProrationAmount: 3000,
        currency: "usd",
      });
      expect(request.idempotencyKey).toMatch(
        /^workspace-plan-change-workspace-1-/,
      );
      expect(
        await screen.findByText("This workspace is now on Business."),
      ).toBeInTheDocument();
      expect(mocks.refetchSummary).toHaveBeenCalled();
    });

    it("shows a downgrade credit and says Business settings keep working but take no additions", async () => {
      const user = userEvent.setup();
      setPaidPlan("business");
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "business",
        targetPlan: "pro",
        interval: "month",
        seats: 4,
        subscriptionVersion: 8,
        currency: "usd",
        prorationAmount: -3000,
        nextInvoiceAmount: 6000,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
      });
      mocks.changePlan.mockResolvedValue({
        plan: "pro",
        previousPlan: "business",
        interval: "month",
        seats: 4,
        currency: "usd",
        prorationAmount: -3000,
        invoiceNow: false,
      });
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Switch to Pro" }));
      const dialog = await screen.findByRole("dialog");
      expect(
        within(dialog).getByText(/you can still remove from them, but adding needs Business/),
      ).toBeInTheDocument();
      expect(
        await within(dialog).findByText("Credit on next invoice"),
      ).toBeInTheDocument();
      expect(within(dialog).getByText("$30.00")).toBeInTheDocument();

      await user.click(
        within(dialog).getByRole("button", { name: "Switch to Pro" }),
      );

      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledOnce());
      expect(mocks.changePlan.mock.calls[0]?.[0]).toMatchObject({
        plan: "pro",
        acceptedProrationAmount: -3000,
      });
      expect(
        await screen.findByText("This workspace is now on Pro."),
      ).toBeInTheDocument();
    });

    it("tells a downgrading manager this month's limit when add-ons were bought", async () => {
      const user = userEvent.setup();
      setPaidPlan("business");
      mocks.entitlements.limits = {
        autopilotRuns: { mode: "limited", limit: 4000 },
      };
      Object.assign(mocks.summary, {
        autopilotAddon: {
          purchasedRuns: 1000,
          periodStart: "2030-01-01T00:00:00Z",
          periodEnd: "2030-02-01T00:00:00Z",
        },
      });
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "business",
        targetPlan: "pro",
        interval: "month",
        seats: 1,
        subscriptionVersion: 8,
        currency: "usd",
        prorationAmount: -1200,
        nextInvoiceAmount: 1500,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
        autopilotRunsLimitAfter: 2000,
      });
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Switch to Pro" }));
      const dialog = await screen.findByRole("dialog");
      expect(
        await within(dialog).findByText(
          "This month's limit becomes 2,000 runs after the switch, including runs you bought. 5 runs are used this month.",
        ),
      ).toBeInTheDocument();
    });

    it("requests a fresh quote when Cloud reports the quote changed", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "plan_change_quote_changed",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );

      expect(
        await within(dialog).findByText(
          "The subscription or price changed. Review the refreshed quote before confirming again.",
        ),
      ).toBeInTheDocument();
      await waitFor(() =>
        expect(mocks.previewPlanChange).toHaveBeenCalledTimes(2),
      );
      expect(mocks.refetchSummary).toHaveBeenCalled();
    });

    it("explains that another plan change holds the subscription", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "plan_change_in_progress",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );

      expect(
        await within(dialog).findByText(
          "A plan change is still being processed. Try again in a few minutes.",
        ),
      ).toBeInTheDocument();
      expect(mocks.refetchSummary).toHaveBeenCalled();
      // Not treated as a changed quote: no new preview is requested.
      expect(mocks.previewPlanChange).toHaveBeenCalledTimes(1);
    });

    it("recovers after a lost confirmation once the dialog is reopened", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(
        new ApiError("request failed", 503, "Service Unavailable", {}),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      let dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );
      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledOnce());
      const lostKey = mocks.changePlan.mock.calls[0]?.[0].idempotencyKey;
      // Closing the dialog drops the retry key, as a reload would.
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
      );

      // Right after the timeout Cloud still holds the change.
      mocks.previewPlanChange.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "plan_change_in_progress",
        }),
      );
      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      dialog = await screen.findByRole("dialog");
      expect(
        await within(dialog).findByText(
          "A plan change is still being processed. Try again in a few minutes.",
        ),
      ).toBeInTheDocument();
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
      );

      // Once Cloud has settled it, a fresh quote goes through under a new key.
      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );
      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledTimes(2));
      expect(mocks.changePlan.mock.calls[1]?.[0].idempotencyKey).not.toBe(
        lostKey,
      );
      expect(
        await screen.findByText("This workspace is now on Business."),
      ).toBeInTheDocument();
    });

    it("explains a quote refused while another plan change is in flight", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.previewPlanChange.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "plan_change_in_progress",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");

      expect(
        await within(dialog).findByText(
          "A plan change is still being processed. Try again in a few minutes.",
        ),
      ).toBeInTheDocument();
    });

    it("keeps the subscription unchanged and explains a declined upgrade payment", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(
        new ApiError("request failed", 402, "Payment Required", {
          code: "plan_change_payment_failed",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      await user.click(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      );

      expect(
        await within(dialog).findByText(
          "Payment could not be completed. Update the payment method in billing management, then try again.",
        ),
      ).toBeInTheDocument();
      expect(
        within(dialog).getByRole("button", { name: "Upgrade to Business" }),
      ).toBeDisabled();
    });

    it("reuses the idempotency key when retrying the same quote", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.changePlan.mockRejectedValueOnce(new Error("network lost"));
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );
      const dialog = await screen.findByRole("dialog");
      await within(dialog).findByText("$30.00");
      const confirm = within(dialog).getByRole("button", {
        name: "Upgrade to Business",
      });
      await user.click(confirm);
      await within(dialog).findByText(
        "The plan could not be changed. Retry with the same quote.",
      );
      await user.click(confirm);

      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledTimes(2));
      expect(mocks.changePlan.mock.calls[1]?.[0].idempotencyKey).toBe(
        mocks.changePlan.mock.calls[0]?.[0].idempotencyKey,
      );
    });

    it("closes the dialog and refreshes when the plan can no longer change", async () => {
      const user = userEvent.setup();
      setPaidPlan("pro");
      mocks.previewPlanChange.mockRejectedValueOnce(
        new ApiError("request failed", 409, "Conflict", {
          code: "subscription_not_active",
        }),
      );
      renderWithI18n(<BillingTab />);

      await user.click(
        screen.getByRole("button", { name: "Upgrade to Business" }),
      );

      expect(
        await screen.findByText(
          "This subscription can't change plans right now. The current plan has been refreshed.",
        ),
      ).toBeInTheDocument();
      await waitFor(() =>
        expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
      );
      expect(mocks.refetchSummary).toHaveBeenCalled();
    });
  });
  describe("no-card trial", () => {
    const DAY = 24 * 60 * 60 * 1000;

    function setTrial(state: "active" | "expired", startedAt: number, days = 14) {
      const endsAt = startedAt + days * DAY;
      mocks.summary.trial = {
        plan: "business",
        state,
        startedAt: new Date(startedAt).toISOString(),
        endsAt: new Date(endsAt).toISOString(),
      };
      if (state === "active") {
        Object.assign(mocks.entitlements, {
          plan: "business",
          status: "trialing",
          limits: { autopilotRuns: { mode: "unlimited", limit: null } },
          currentPeriodEnd: new Date(endsAt).toISOString(),
        });
      }
      return endsAt;
    }

    it("shows where the trial stands and expands post-trial Business feature rules on demand", async () => {
      const user = userEvent.setup();
      const endsAt = setTrial("active", Date.now() - 4.5 * DAY);
      renderWithI18n(<BillingTab />);

      expect(screen.getByRole("heading", { name: "Business trial" })).toBeInTheDocument();
      expect(screen.getByText("Trial · 10 days left")).toBeInTheDocument();
      expect(
        screen.getByText(
          `Trial until ${new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(new Date(endsAt))}. No payment method is on file, so the workspace moves to Free afterwards and is not charged.`,
        ),
      ).toBeInTheDocument();
      expect(screen.getAllByText("Day 5 of 14").length).toBeGreaterThan(0);
      expect(screen.queryByText("Private projects")).not.toBeInTheDocument();

      const toggle = screen.getByRole("button", { name: "What happens after the trial?" });
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      await user.click(toggle);
      expect(toggle).toHaveAttribute("aria-expanded", "true");

      expect(screen.getByText("Private projects")).toBeInTheDocument();
      expect(
        screen.getByText("Stay private after the trial. You can remove people but not add them."),
      ).toBeInTheDocument();
      // A trialling manager subscribes through the same plan cards.
      expect(screen.getByRole("button", { name: "Upgrade to Business" })).toBeInTheDocument();
    });

    it("takes a manager from the trial card to the plan cards", async () => {
      setTrial("active", Date.now() - 4.5 * DAY);
      const scrollIntoView = vi.fn();
      const original = Element.prototype.scrollIntoView;
      Element.prototype.scrollIntoView = scrollIntoView;
      try {
        renderWithI18n(<BillingTab />);
        await userEvent.setup().click(screen.getByRole("button", { name: "Choose a plan" }));

        expect(scrollIntoView).toHaveBeenCalledOnce();
        expect(scrollIntoView.mock.contexts[0]).toHaveAttribute("data-settings-anchor", "billing-upgrade");
      } finally {
        Element.prototype.scrollIntoView = original;
      }
    });

    it("offers no plan choice to a member who cannot subscribe", () => {
      setTrial("active", Date.now() - 4.5 * DAY);
      mocks.summary.availableActions.checkout = false;
      renderWithI18n(<BillingTab />);

      expect(screen.queryByRole("button", { name: "Choose a plan" })).not.toBeInTheDocument();
    });

    it("points an ended trial at the plans below", () => {
      const endsAt = setTrial("expired", Date.now() - 20 * DAY);
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Business trial ended")).toBeInTheDocument();
      expect(
        screen.getByText(
          `The trial ended on ${new Intl.DateTimeFormat("en", { dateStyle: "medium" }).format(new Date(endsAt))}. Choose a plan below to get Business features back.`,
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(/days? left/)).not.toBeInTheDocument();
    });

    it("does not send a member to plan cards that are hidden after trial expiry", () => {
      setTrial("expired", Date.now() - 15 * DAY);
      mocks.summary.availableActions.checkout = false;
      renderWithI18n(<BillingTab />);
      expect(screen.getByText("Business trial ended")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Upgrade to Pro" })).not.toBeInTheDocument();
      expect(screen.queryByText(/Choose a plan below/)).not.toBeInTheDocument();
      expect(screen.getByText(/Ask a workspace admin to upgrade/)).toBeInTheDocument();
    });

    it("says nothing about an end that only this clock has seen", () => {
      // Cloud still reports the trial active, a moment past its end here.
      setTrial("active", Date.now() - 14 * DAY - 1000);
      renderWithI18n(<BillingTab />);
      expect(screen.queryByText("Business trial ended")).not.toBeInTheDocument();
    });
  });

  describe("compare plans dialog on paid plans", () => {
    it("loads prices lazily when a paid manager opens Compare plans and transitions to plan change", async () => {
      const user = userEvent.setup();
      Object.assign(mocks.entitlements, {
        plan: "pro",
        status: "active",
        currentPeriodEnd: "2030-02-01T00:00:00Z",
      });
      mocks.summary.billingInterval = "year";
      mocks.summary.hasStripeCustomer = true;
      setSeatCapacity({ humanMembers: 4, purchased: 5 });
      mocks.summary.availableActions.changePlan = true;
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "pro",
        targetPlan: "business",
        interval: "year",
        seats: 5,
        subscriptionVersion: 1,
        currency: "usd",
        prorationAmount: 4200,
        nextInvoiceAmount: 144000,
        invoiceNow: true,
        quotedAt: "2030-01-01T00:00:00Z",
        autopilotRunsLimitAfter: null,
      });

      renderWithI18n(<BillingTab />);

      expect(mocks.useQuery).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
          enabled: false,
        }),
      );
      expect(screen.queryByText("No scheduled change")).not.toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Compare plans" }));

      const dialog = await screen.findByRole("dialog", { name: "Compare plans" });
      expect(mocks.useQuery).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
          enabled: true,
        }),
      );
      expect(within(dialog).getByText(byTextContent("$12.00 per human seat / month, billed yearly"))).toBeInTheDocument();
      expect(within(dialog).getByText(byTextContent("$24.00 per human seat / month, billed yearly"))).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Current plan" })).toBeDisabled();

      await user.click(within(dialog).getByRole("button", { name: "Monthly" }));
      expect(within(dialog).getByText(byTextContent("$15.00 per human seat / month"))).toBeInTheDocument();
      expect(within(dialog).getByText(byTextContent("$30.00 per human seat / month"))).toBeInTheDocument();

      await user.click(within(dialog).getByRole("button", { name: "Upgrade to Business" }));
      expect(await screen.findByRole("dialog", { name: "Upgrade to Business" })).toBeInTheDocument();
      expect(mocks.previewPlanChange).toHaveBeenCalledWith({ plan: "business" });
    });

    it("lets a paid member compare plans read-only without exposing plan mutations", async () => {
      const user = userEvent.setup();
      Object.assign(mocks.entitlements, { plan: "business", status: "active" });
      mocks.summary.billingInterval = "month";
      setSeatCapacity({ humanMembers: 4, purchased: 5 });
      mocks.summary.availableActions.portal = false;
      mocks.summary.availableActions.purchaseSeats = false;
      mocks.summary.availableActions.changePlan = false;

      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      const dialog = await screen.findByRole("dialog", { name: "Compare plans" });
      expect(within(dialog).getByRole("button", { name: "Current plan" })).toBeDisabled();
      expect(within(dialog).queryByRole("button", { name: "Switch to Pro" })).not.toBeInTheDocument();
    });
  });

  describe("billing motion & NumberFlow linkage", () => {
    it("uses NumberFlow for unit prices and seat bar width transitions", async () => {
      const user = userEvent.setup();
      Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
      mocks.summary.billingInterval = "month";
      setSeatCapacity({ humanMembers: 3, purchased: 5, reserved: 1, available: 1 });
      mocks.summary.availableActions.checkout = true;

      const { container } = renderWithI18n(<BillingTab />);

      const usedBar = container.querySelector("[data-slot='billing-seats-used-bar']");
      const reservedBar = container.querySelector("[data-slot='billing-seats-reserved-bar']");
      expect(usedBar).toHaveClass("transition-[width]");
      expect(reservedBar).toHaveClass("transition-[width]");
      expect(usedBar).toHaveStyle({ width: "60%" });
      expect(reservedBar).toHaveStyle({ width: "20%" });

      const flowsBefore = Array.from(container.querySelectorAll("number-flow-react"));
      expect(flowsBefore.some((el) => el.getAttribute("aria-label") === "$15.00")).toBe(true);
      expect(flowsBefore.some((el) => el.getAttribute("aria-label") === "$30.00")).toBe(true);

      await user.click(screen.getByRole("button", { name: "Yearly" }));
      const flowsAfter = Array.from(container.querySelectorAll("number-flow-react"));
      expect(flowsAfter.some((el) => el.getAttribute("aria-label") === "$12.00")).toBe(true);
      expect(flowsAfter.some((el) => el.getAttribute("aria-label") === "$24.00")).toBe(true);
    });

    it("expands trial features with Collapsible and wraps quote dialogs in AnimatedHeight", async () => {
      const user = userEvent.setup();
      const now = Date.now();
      Object.assign(mocks.entitlements, { plan: "business", status: "trialing" });
      mocks.summary.trial = {
        plan: "business",
        state: "active",
        startedAt: new Date(now - 2 * 86_400_000).toISOString(),
        endsAt: new Date(now + 12 * 86_400_000).toISOString(),
      };
      const { container, unmount } = renderWithI18n(<BillingTab />);

      const trigger = screen.getByRole("button", { name: "What happens after the trial?" });
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      await user.click(trigger);
      expect(trigger).toHaveAttribute("aria-expanded", "true");
      expect(container.querySelector("[data-slot='billing-trial-features']")).not.toBeNull();
      unmount();

      // Paid plan seat purchase dialog uses AnimatedHeight around the async estimate body.
      mocks.summary.trial = null;
      Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
      setSeatCapacity({ humanMembers: 4, purchased: 5 });
      mocks.summary.availableActions.purchaseSeats = true;
      mocks.previewSeats.mockResolvedValue({
        additionalSeats: 1,
        resultingSeats: 6,
        prorationAmount: 750,
        nextInvoiceAmount: 9000,
        currency: "usd",
        subscriptionVersion: 9,
      });

      renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Add seats" }));
      const dialog = await screen.findByRole("dialog", { name: "Add seats" });
      expect(dialog.querySelector("[data-slot='animated-height']")).not.toBeNull();
    });
  });

  describe("commercialization analytics", () => {
    it("emits pricing_viewed once per workspace and forwards ?from= triggerSource to checkout", async () => {
      const user = userEvent.setup();
      navigationState.search = "tab=billing&from=private_projects";
      mocks.checkout.mockResolvedValueOnce({ url: "https://checkout.stripe.com/c/pay/cs_1" });

      renderWithI18n(<BillingTab />);

      await waitFor(() => expect(mocks.capturePricingViewed).toHaveBeenCalledTimes(1));
      expect(mocks.capturePricingViewed).toHaveBeenCalledWith({
        surface: "billing_tab",
        workspaceId: "workspace-1",
        plan: "free",
        trialState: undefined,
        humanMembers: 3,
        triggerSource: "private_projects",
      });

      await user.click(screen.getByRole("button", { name: "Upgrade to Business" }));
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));
      expect(mocks.checkout).toHaveBeenCalledWith(
        expect.objectContaining({
          plan: "business",
          interval: "month",
          triggerSource: "private_projects",
        }),
      );
    });
  });
});
