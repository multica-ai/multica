import {
  mocks,
  navigationState,
  byTextContent,
  setSeatCapacity,
  resetBillingTabTestState,
  FEB_15_2030,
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
    function setPaidPlan(plan: "pro" | "business" | "scale") {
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

    it("schedules a downgrade for the end of the period and offers no credit", async () => {
      const user = userEvent.setup();
      setPaidPlan("business");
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
        seats: 4,
        subscriptionVersion: 8,
        currency: "usd",
        prorationAmount: 0,
        nextInvoiceAmount: 6000,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
        effectiveAt: "2030-02-15T00:00:00Z",
        autopilotRunsLimitAfter: 2000,
      });
      mocks.changePlan.mockResolvedValue({
        plan: "pro",
        previousPlan: "business",
        interval: "month",
        seats: 4,
        currency: "usd",
        prorationAmount: 0,
        invoiceNow: false,
        effectiveAt: "2030-02-15T00:00:00Z",
      });
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Switch to Pro" }));
      const dialog = await screen.findByRole("dialog");
      expect(
        await within(dialog).findByText(
          `Business stays active until ${FEB_15_2030}, then the next renewal is billed as Pro. Nothing is refunded or credited for the current period.`,
        ),
      ).toBeInTheDocument();
      expect(within(dialog).getByText("$60.00")).toBeInTheDocument();
      expect(within(dialog).queryByText("Credit on next invoice")).toBeNull();
      expect(within(dialog).queryByText(/Takes effect immediately/)).toBeNull();
      // This month's limit does not change, so there is nothing to warn about.
      expect(within(dialog).queryByText(/This month's limit becomes/)).toBeNull();

      await user.click(
        within(dialog).getByRole("button", { name: "Switch to Pro" }),
      );
      await waitFor(() => expect(mocks.changePlan).toHaveBeenCalledOnce());
      expect(mocks.changePlan.mock.calls[0]?.[0]).toMatchObject({
        plan: "pro",
        acceptedProrationAmount: 0,
        effectiveAt: "2030-02-15T00:00:00Z",
      });
      expect(
        await screen.findByText(`This workspace changes to Pro on ${FEB_15_2030}.`),
      ).toBeInTheDocument();
      expect(screen.queryByText("This workspace is now on Pro.")).toBeNull();
    });

    it("shows a scheduled downgrade and lets a manager keep the current plan", async () => {
      const user = userEvent.setup();
      setPaidPlan("business");
      mocks.summary.scheduledPlanChange = {
        targetPlan: "pro",
        effectiveAt: "2030-02-15T00:00:00Z",
        seats: null,
      };
      mocks.summary.availableActions.cancelScheduledPlanChange = true;
      mocks.keepCurrentPlan.mockResolvedValue(undefined);
      renderWithI18n(<BillingTab />);

      expect(
        screen.getByText(`Changes to Pro on ${FEB_15_2030}`),
      ).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Switch to Pro" })).toBeNull();

      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      const compare = await screen.findByRole("dialog");
      expect(
        within(compare).getByRole("button", { name: `Starts ${FEB_15_2030}` }),
      ).toBeDisabled();
      await user.keyboard("{Escape}");

      await user.click(
        await screen.findByRole("button", { name: "Keep Business" }),
      );
      expect(mocks.keepCurrentPlan).toHaveBeenCalledOnce();
      expect(
        await screen.findByText("This workspace stays on Business."),
      ).toBeInTheDocument();
    });

    it("shows a scheduled downgrade without the action to someone who cannot cancel it", () => {
      setPaidPlan("scale");
      mocks.summary.scheduledPlanChange = {
        targetPlan: "pro",
        effectiveAt: "2030-02-15T00:00:00Z",
        seats: null,
      };
      renderWithI18n(<BillingTab />);
      expect(
        screen.getByText(`Changes to Pro on ${FEB_15_2030}`),
      ).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Keep Scale" })).toBeNull();
    });

    it("shows what the renewal would bill after people join a downgrading Scale workspace", () => {
      setPaidPlan("scale");
      mocks.summary.scheduledPlanChange = {
        targetPlan: "pro",
        effectiveAt: "2030-02-15T00:00:00Z",
        seats: 30,
      };
      const { rerender } = renderWithI18n(<BillingTab />);
      expect(screen.getByText(/As of now: 30 seats · \$450\.00\./)).toBeInTheDocument();

      // Without prices the seats still show.
      mocks.prices = null;
      rerender(<BillingTab />);
      expect(screen.getByText(/As of now: 30 seats\./)).toBeInTheDocument();
    });

    it("says a scheduled move off Scale counts people at the renewal, not now", async () => {
      const user = userEvent.setup();
      setPaidPlan("scale");
      mocks.summary.seatCapacity = null;
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "scale",
        targetPlan: "business",
        interval: "month",
        seats: 2,
        subscriptionVersion: 8,
        currency: "usd",
        prorationAmount: 0,
        nextInvoiceAmount: 6000,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
        effectiveAt: "2030-02-15T00:00:00Z",
        autopilotRunsLimitAfter: null,
      });
      renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      await user.click(await screen.findByRole("button", { name: "Switch to Business" }));
      const dialog = await screen.findByRole("dialog", { name: "Switch to Business" });
      expect(
        await within(dialog).findByText(/adding people before then raises the amount/),
      ).toBeInTheDocument();
      expect(within(dialog).getByText("All Business features stay active.")).toBeInTheDocument();
      expect(within(dialog).queryByText(/based on current members/)).toBeNull();
    });

    it("tells the manager when the scheduled change could not be cancelled", async () => {
      const user = userEvent.setup();
      setPaidPlan("business");
      mocks.summary.scheduledPlanChange = {
        targetPlan: "pro",
        effectiveAt: "2030-02-15T00:00:00Z",
        seats: null,
      };
      mocks.summary.availableActions.cancelScheduledPlanChange = true;
      mocks.keepCurrentPlan.mockRejectedValue(new Error("offline"));
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Keep Business" }));
      expect(
        await screen.findByText(
          "The scheduled change could not be cancelled. Try again.",
        ),
      ).toBeInTheDocument();
      expect(mocks.refetchSummary).toHaveBeenCalled();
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

      const notice = screen.getByText("Business trial ended").closest('[role="alert"]');
      expect(notice).toBeInTheDocument();
      expect(notice?.querySelector("svg")).toBeNull();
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
    it("loads prices for a paid manager and transitions from Compare plans to plan change", async () => {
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
          enabled: true,
        }),
      );
      expect(screen.queryByText("No scheduled change")).not.toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Compare plans" }));

      const dialog = await screen.findByRole("dialog", { name: "Compare plans" });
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

    it("loads prices lazily when a paid member opens Compare plans read-only", async () => {
      const user = userEvent.setup();
      Object.assign(mocks.entitlements, { plan: "business", status: "active" });
      mocks.summary.billingInterval = "month";
      setSeatCapacity({ humanMembers: 4, purchased: 5 });
      mocks.summary.availableActions.portal = false;
      mocks.summary.availableActions.purchaseSeats = false;
      mocks.summary.availableActions.changePlan = false;

      renderWithI18n(<BillingTab />);

      expect(mocks.useQuery).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
          enabled: false,
        }),
      );

      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      expect(mocks.useQuery).toHaveBeenCalledWith(
        expect.objectContaining({
          queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
          enabled: true,
        }),
      );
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
      expect(flowsBefore.some((el) => el.getAttribute("aria-label") === "$12.00")).toBe(true);
      expect(flowsBefore.some((el) => el.getAttribute("aria-label") === "$24.00")).toBe(true);

      await user.click(screen.getByRole("button", { name: "Monthly" }));
      const flowsAfter = Array.from(container.querySelectorAll("number-flow-react"));
      expect(flowsAfter.some((el) => el.getAttribute("aria-label") === "$15.00")).toBe(true);
      expect(flowsAfter.some((el) => el.getAttribute("aria-label") === "$30.00")).toBe(true);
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
          interval: "year",
          triggerSource: "private_projects",
        }),
      );
    });
  });

  describe("Scale flat-rate plan (MUL-11768)", () => {
    // Synthetic example flat-rate prices ($180/mo monthly, $120/mo billed yearly)
    // and example shared quotas returned by Cloud's GET /prices endpoint.
    const scalePrices = {
      month: { currency: "usd", unitAmount: 18000, interval: "month" as const, intervalCount: 1 },
      year: { currency: "usd", unitAmount: 144000, interval: "year" as const, intervalCount: 1 },
    };
    const scalePlanLimits = {
      free: { dashboardHistoryDays: 30 },
      pro: { dashboardHistoryDays: 90 },
      business: { dashboardHistoryDays: 365 },
      scale: {
        dashboardHistoryDays: 365,
        autopilotRuns: 10000,
        appToolCalls: 5000,
        storageBytes: 500_000_000_000,
      },
    };

    it("recommends Scale when cheaper than Business, renders live shared quotas, and confirms Scale return with null seatCapacity", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices, planLimits: scalePlanLimits };
      mocks.summary.humanMembers = 10;
      mocks.entitlements.seats = 10;

      const { container, unmount } = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Yearly" }));

      expect(container.querySelector("[data-slot='billing-plan-card-scale']")).toHaveAttribute(
        "data-recommended",
        "true",
      );
      expect(container.querySelector("[data-slot='billing-plan-card-business']")).not.toHaveAttribute(
        "data-recommended",
      );
      expect(container.querySelector("[data-slot='plan-total-pro']")).toHaveTextContent(
        "10 members · $120.00 / mo total",
      );
      expect(container.querySelector("[data-slot='plan-total-business']")).toHaveTextContent(
        "10 members · $240.00 / mo total",
      );
      expect(screen.getByText(byTextContent("$120.00 / month, billed yearly"))).toBeInTheDocument();
      expect(screen.getByText("10,000 autopilot runs / month (shared)")).toBeInTheDocument();
      expect(screen.getByText("5,000 app calls / month (shared)")).toBeInTheDocument();
      expect(screen.getByText("500 GB of attachment storage (shared)")).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Flat workspace price with unlimited members");
      expect(confirm).not.toHaveTextContent("Pending invitations take a paid seat");
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() =>
        expect(mocks.checkout).toHaveBeenCalledWith(
          expect.objectContaining({ plan: "scale", interval: "year" }),
        ),
      );
      expect(mocks.checkout.mock.calls[0]?.[0]).not.toHaveProperty("additionalSeats");
      unmount();

      // Returning from Stripe on Scale confirms without seatCapacity.
      navigationState.search = "tab=billing&result=success";
      Object.assign(mocks.entitlements, { plan: "scale", status: "active", seats: 1 });
      mocks.summary.billingInterval = "year";
      mocks.summary.seatCapacity = null;
      mocks.summary.availableActions.checkout = false;
      mocks.summary.availableActions.portal = true;
      mocks.summary.availableActions.changePlan = true;
      mocks.summary.availableActions.purchaseAutopilotRuns = true;
      mocks.summaryFetchedAfterMount = true;
      mocks.summaryDataUpdatedAt = Date.now() + 10_000;

      renderWithI18n(<BillingTab />);
      expect(screen.getByText("Scale is active")).toBeInTheDocument();
      expect(screen.getByText("Unlimited members, flat price")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Add seats" })).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Compare plans" })).toBeInTheDocument();
    });

    it("carries interval=year from the trial-ended link directly into Scale yearly checkout", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices, planLimits: scalePlanLimits };
      mocks.summary.humanMembers = 10;
      mocks.entitlements.seats = 10;
      navigationState.search = "tab=billing&upgrade=scale&interval=year";

      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Billing interval: Yearly.");
      expect(confirm).toHaveTextContent("$120.00 / month, billed yearly");

      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() =>
        expect(mocks.checkout).toHaveBeenCalledWith(
          expect.objectContaining({ plan: "scale", interval: "year" }),
        ),
      );
    });

    it.each([
      { members: 3, recommended: "business" },
      { members: 10, recommended: "scale" },
    ])("opens on Yearly with $members members, where $recommended is recommended", async ({ members, recommended }) => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices, planLimits: scalePlanLimits };
      mocks.summary.humanMembers = members;
      mocks.entitlements.seats = members;

      const { container } = renderWithI18n(<BillingTab />);
      const toggle = screen.getByRole("group", { name: "Billing interval" });
      expect(within(toggle).getByRole("button", { name: /^Yearly/ })).toHaveAttribute("aria-pressed", "true");
      expect(container.querySelector(`[data-slot='billing-plan-card-${recommended}']`)).toHaveAttribute(
        "data-recommended",
        "true",
      );
      expect(screen.getByText(byTextContent("$120.00 / month, billed yearly"))).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Billing interval: Yearly.");
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() =>
        expect(mocks.checkout).toHaveBeenCalledWith(
          expect.objectContaining({ plan: "scale", interval: "year" }),
        ),
      );
    });

    // One live member invitation, enough to move a 5-member team past the point
    // where Scale is the cheaper yearly total too.
    const lateInvitation = {
      id: "inv-late",
      workspace_id: "workspace-1",
      inviter_id: "user-1",
      invitee_email: "late@example.com",
      invitee_user_id: null,
      role: "member" as const,
      status: "pending" as const,
      created_at: "2030-01-01T00:00:00Z",
      updated_at: "2030-01-01T00:00:00Z",
      expires_at: "2099-01-01T00:00:00Z",
    };

    it("checks out the interval the admin picked, including after switching to Scale inside the dialog", async () => {
      const user = userEvent.setup();
      // Scale is the cheaper monthly total at 5 members but not the cheaper
      // yearly one, so the dialog offers it once the admin picks Monthly.
      mocks.prices = {
        ...mocks.prices!,
        scale: { ...scalePrices, month: { ...scalePrices.month, unitAmount: 14000 } },
        planLimits: scalePlanLimits,
      };
      mocks.summary.humanMembers = 5;
      mocks.entitlements.seats = 5;

      const { rerender } = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Monthly" }));
      await user.click(screen.getByRole("button", { name: "Upgrade to Business" }));
      let confirm = await screen.findByRole("alertdialog");
      mocks.invitations = [lateInvitation];
      rerender(<BillingTab />);

      confirm = screen.getByRole("alertdialog");
      await user.click(within(confirm).getByRole("button", { name: "Switch to Scale" }));
      confirm = screen.getByRole("alertdialog");
      expect(confirm).toHaveTextContent("Billing interval: Monthly.");
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() =>
        expect(mocks.checkout).toHaveBeenCalledWith(
          expect.objectContaining({ plan: "scale", interval: "month" }),
        ),
      );
    });

    it("opens the confirmation on the interval a link asks for, over the Yearly default", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices, planLimits: scalePlanLimits };
      mocks.summary.humanMembers = 3;
      mocks.entitlements.seats = 3;

      const { rerender } = renderWithI18n(<BillingTab />);
      const toggle = screen.getByRole("group", { name: "Billing interval" });
      expect(within(toggle).getByRole("button", { name: /^Yearly/ })).toHaveAttribute("aria-pressed", "true");

      navigationState.search = "tab=billing&upgrade=scale&interval=month";
      rerender(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Billing interval: Monthly.");
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() =>
        expect(mocks.checkout).toHaveBeenCalledWith(
          expect.objectContaining({ plan: "scale", interval: "month" }),
        ),
      );
    });

    it("recommends switching to Scale on an active Business workspace when Scale is cheaper and quotes unlimited members", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices };
      Object.assign(mocks.entitlements, { plan: "business", status: "active" });
      mocks.summary.billingInterval = "year";
      setSeatCapacity({ humanMembers: 8, purchased: 8 });
      mocks.summary.availableActions.changePlan = true;
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "business",
        targetPlan: "scale",
        interval: "year",
        seats: 1,
        subscriptionVersion: 10,
        currency: "usd",
        prorationAmount: -43200,
        nextInvoiceAmount: 144000,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
        autopilotRunsLimitAfter: 10000,
      });

      const { container } = renderWithI18n(<BillingTab />);
      const callout = container.querySelector("[data-slot='scale-savings-callout']");
      expect(callout).not.toBeNull();
      expect(callout).toHaveTextContent("Save with Scale");

      await user.click(within(callout as HTMLElement).getByRole("button", { name: "Switch to Scale" }));
      const dialog = await screen.findByRole("dialog");
      expect(mocks.previewPlanChange).toHaveBeenCalledWith({ plan: "scale" });
      expect(await within(dialog).findByText("Unlimited members")).toBeInTheDocument();
      expect(within(dialog).getByText("Credit on next invoice")).toBeInTheDocument();
      expect(within(dialog).getByText(/unused difference is credited/)).toBeInTheDocument();
      expect(within(dialog).getByText("$432.00")).toBeInTheDocument();
    });

    it("shows immediate charge copy alongside feature retention when Scale -> Pro increases total price", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices };
      Object.assign(mocks.entitlements, { plan: "scale", status: "active", seats: 1 });
      mocks.summary.billingInterval = "year";
      mocks.summary.humanMembers = 15;
      mocks.summary.seatCapacity = null;
      mocks.summary.availableActions.checkout = false;
      mocks.summary.availableActions.portal = true;
      mocks.summary.availableActions.changePlan = true;
      // 15 yearly Pro seats ($2,160/yr) > flat Scale ($1,440/yr), so Stripe charges now.
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "scale",
        targetPlan: "pro",
        interval: "year",
        seats: 15,
        subscriptionVersion: 12,
        currency: "usd",
        prorationAmount: 36000,
        nextInvoiceAmount: 216000,
        invoiceNow: true,
        quotedAt: "2030-01-15T00:00:00Z",
        autopilotRunsLimitAfter: 15000,
      });

      renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      const compare = await screen.findByRole("dialog", { name: "Compare plans" });
      await user.click(within(compare).getByRole("button", { name: "Switch to Pro" }));

      const confirm = await screen.findByRole("dialog", { name: "Switch to Pro" });
      expect(await within(confirm).findByText("Charged today")).toBeInTheDocument();
      expect(within(confirm).getByText("$360.00")).toBeInTheDocument();
      expect(
        within(confirm).getByText(/difference for the rest of this billing period is charged now/),
      ).toBeInTheDocument();
      expect(within(confirm).queryByText(/credited to your next invoice/)).not.toBeInTheDocument();
      expect(
        within(confirm).getByText(/you can still remove from them, but adding needs Business/),
      ).toBeInTheDocument();
      expect(
        within(confirm).getByText(/Billing switches back to per-seat pricing/),
      ).toBeInTheDocument();
      expect(within(confirm).getByText(byTextContent("15 seats"))).toBeInTheDocument();
    });

    it("lets an active Scale workspace switch back to Business via Compare plans with seat count", async () => {
      const user = userEvent.setup();
      mocks.prices = { ...mocks.prices!, scale: scalePrices };
      Object.assign(mocks.entitlements, { plan: "scale", status: "active", seats: 1 });
      mocks.summary.billingInterval = "year";
      mocks.summary.humanMembers = 3;
      mocks.summary.seatCapacity = null;
      mocks.summary.availableActions.checkout = false;
      mocks.summary.availableActions.portal = true;
      mocks.summary.availableActions.changePlan = true;
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "scale",
        targetPlan: "business",
        interval: "year",
        seats: 4,
        subscriptionVersion: 11,
        currency: "usd",
        prorationAmount: -28800,
        nextInvoiceAmount: 115200,
        invoiceNow: false,
        quotedAt: "2030-01-15T00:00:00Z",
        autopilotRunsLimitAfter: 12000,
      });

      renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      const compare = await screen.findByRole("dialog", { name: "Compare plans" });
      await user.click(within(compare).getByRole("button", { name: "Switch to Business" }));

      const confirm = await screen.findByRole("dialog", { name: "Switch to Business" });
      expect(mocks.previewPlanChange).toHaveBeenCalledWith({ plan: "business" });
      expect(
        within(confirm).getByText(/All Business features stay active, and billing switches back to per-seat pricing/),
      ).toBeInTheDocument();
      expect(await within(confirm).findByText(byTextContent("4 seats"))).toBeInTheDocument();
    });

    it("counts live non-guest invitations when comparing plans off Scale and flips recommendation across the price boundary", async () => {
      const user = userEvent.setup();
      // Business yearly ($24/seat/mo) ties synthetic Scale ($120/mo) at 5 seats
      // and exceeds it at 6 seats ($144/mo > $120/mo).
      mocks.prices = { ...mocks.prices!, scale: scalePrices };
      Object.assign(mocks.entitlements, { plan: "scale", status: "active", seats: 1 });
      mocks.summary.billingInterval = "year";
      mocks.summary.humanMembers = 5;
      mocks.summary.seatCapacity = null;
      mocks.summary.availableActions.checkout = false;
      mocks.summary.availableActions.portal = true;
      mocks.summary.availableActions.changePlan = true;

      const makeInvite = (role: "member" | "admin" | "guest", expiresInMs: number, id: string) => ({
        id,
        workspace_id: "workspace-1",
        inviter_id: "user-1",
        invitee_email: `${id}@example.com`,
        invitee_user_id: null,
        role,
        status: "pending" as const,
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-01T00:00:00Z",
        expires_at: new Date(Date.now() + expiresInMs).toISOString(),
      });

      // Guest and expired invitations do not consume seats: 5 target seats -> Business ties Scale ($120/mo).
      mocks.invitations = [
        makeInvite("guest", 60_000, "guest-1"),
        makeInvite("member", -60_000, "expired-1"),
      ];
      const { unmount } = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      let compare = await screen.findByRole("dialog", { name: "Compare plans" });
      expect(compare.querySelector("[data-slot='billing-plan-card-business']")).toHaveAttribute(
        "data-recommended",
        "true",
      );
      expect(compare.querySelector("[data-slot='plan-total-business']")).toHaveTextContent(
        "5 members · $120.00 / mo total",
      );
      expect(compare.querySelector("[data-slot='compare-pending-invitations']")).toBeNull();
      unmount();

      // Adding 1 live member invitation pushes target seats from 5 to 6 ($144/mo > $120/mo):
      // Business is no longer recommended, pending invitations are listed separately,
      // and the switch dialog quotes 6 seats with the pending-invitation note.
      mocks.invitations = [
        makeInvite("member", 60_000, "member-1"),
        makeInvite("guest", 60_000, "guest-1"),
        makeInvite("member", -60_000, "expired-1"),
      ];
      mocks.previewPlanChange.mockResolvedValue({
        currentPlan: "scale",
        targetPlan: "business",
        interval: "year",
        seats: 6,
        subscriptionVersion: 13,
        currency: "usd",
        prorationAmount: 14400,
        nextInvoiceAmount: 172800,
        invoiceNow: true,
        quotedAt: "2030-01-15T00:00:00Z",
        autopilotRunsLimitAfter: 18000,
      });

      const view = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Compare plans" }));
      compare = await screen.findByRole("dialog", { name: "Compare plans" });

      expect(compare.querySelector("[data-slot='billing-plan-card-business']")).not.toHaveAttribute(
        "data-recommended",
      );
      expect(compare.querySelector("[data-slot='plan-total-business']")).toHaveTextContent(
        "5 members + 1 pending · $144.00 / mo total",
      );
      expect(compare.querySelector("[data-slot='plan-total-pro']")).toHaveTextContent(
        "5 members + 1 pending · $72.00 / mo total",
      );
      expect(compare.querySelector("[data-slot='compare-pending-invitations']")).toHaveTextContent(
        "Pending invitations take a paid seat too (1 now).",
      );

      await user.click(within(compare).getByRole("button", { name: "Switch to Business" }));
      const confirm = await screen.findByRole("dialog", { name: "Switch to Business" });
      expect(await within(confirm).findByText(byTextContent("6 seats"))).toBeInTheDocument();
      expect(within(confirm).getByText("Charged today")).toBeInTheDocument();
      expect(
        within(confirm).getByText("Pending invitations take a paid seat too (1 now)."),
      ).toBeInTheDocument();
      view.unmount();

      // Non-admins on Scale (cannot check out or change plan) must not query admin-only invitations.
      mocks.summary.availableActions.changePlan = false;
      mocks.useQuery.mockClear();
      renderWithI18n(<BillingTab />);
      const invitationCalls = mocks.useQuery.mock.calls
        .map(([opts]) => opts as { queryKey?: readonly unknown[]; enabled?: boolean })
        .filter((opts) => opts.queryKey?.[0] === "workspaces" && opts.queryKey?.[2] === "invitations");
      expect(invitationCalls.length).toBeGreaterThan(0);
      expect(invitationCalls.every((opts) => opts.enabled === false)).toBe(true);
    });
  });
});
