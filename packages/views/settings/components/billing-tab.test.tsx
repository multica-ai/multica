import {
  mocks,
  navigationState,
  byTextContent,
  resetBillingTabTestState,
  visibleText,
} from "../../test/billing-tab-harness";
import { storageUpgradeHref } from "../../billing/storage-upgrade";
import { BillingTab, formatStripeMinorAmount } from "./billing-tab";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { configStore } from "@multica/core/config";
import { bindUpgradeInviteCheckout, readUpgradeInvite, saveUpgradeInvite } from "@multica/core/billing";
import { renderWithI18n } from "../../test/i18n";
import type { Invitation } from "@multica/core/types";

describe("BillingTab", () => {
  beforeEach(() => {
    resetBillingTabTestState();
  });

  describe("storage-driven checkout", () => {
    beforeEach(() => {
      navigationState.search = storageUpgradeHref("tab=billing&upgrade=business", {
        workspaceId: "workspace-1", filename: "draft.png", bytes: 15_000_000, plan: "business", changePlan: false,
      });
      mocks.summary.humanMembers = 2;
      mocks.summary.storageUpgrade = { seats: 2, proBytes: 20e9, businessBytes: 200e9, trialBytes: null };
      mocks.refetchStorage.mockResolvedValue({ data: { usedBytes: 24e9 } });
    });

    it("uses the refreshed checkout capacity, then rechecks it before sending", async () => {
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      await within(confirm).findByText("176 GB available");
      expect(confirm).toHaveTextContent("draft.png (15 MB)");
      expect(confirm).toHaveTextContent("2 seats");
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledWith(expect.objectContaining({
        plan: "business", expectedStorageBytes: 200e9,
      })));
    });

    it("requires another confirmation when the seat count changes but the file still fits", async () => {
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      await within(confirm).findByText("176 GB available");
      mocks.summary.storageUpgrade = { seats: 3, proBytes: 30e9, businessBytes: 300e9, trialBytes: null };
      const pay = within(confirm).getByRole("button", { name: "Continue to Stripe" });
      await user.click(pay);
      await within(confirm).findByText("276 GB available");
      expect(confirm).toHaveTextContent("3 seats");
      expect(confirm).toHaveTextContent("Pending invitations take a paid seat too (1 now)");
      expect(confirm).toHaveTextContent("The seat count or estimate changed");
      expect(mocks.checkout).not.toHaveBeenCalled();
      await user.click(pay);
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledWith(expect.objectContaining({
        expectedStorageBytes: 300e9,
      })));
    });

    it("discards a pending recheck when checkout is cancelled", async () => {
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      await within(confirm).findByText("176 GB available");
      const pending = Promise.withResolvers<{ data: { usedBytes: number } }>();
      mocks.refetchStorage.mockReturnValueOnce(pending.promise);
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await user.click(within(confirm).getByRole("button", { name: "Cancel" }));
      await act(async () => pending.resolve({ data: { usedBytes: 24e9 } }));
      expect(mocks.checkout).not.toHaveBeenCalled();
    });

    it("does not submit if usage grew after opening", async () => {
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      await within(confirm).findByText("176 GB available");
      mocks.refetchStorage.mockResolvedValue({ data: { usedBytes: 200e9 } });
      await user.click(within(confirm).getByRole("button", { name: "Continue to Stripe" }));
      await within(confirm).findByText(/Still 15 MB short/);
      expect(mocks.checkout).not.toHaveBeenCalled();
      expect(within(confirm).getByRole("button", { name: "Continue to Stripe" })).toBeDisabled();
    });

    it("blocks a failed refresh even with cached usage", async () => {
      mocks.refetchStorage.mockResolvedValue({ isError: true, data: { usedBytes: 100 } });
      renderWithI18n(<BillingTab />);
      const confirm = await screen.findByRole("alertdialog");
      await within(confirm).findByText(/verify storage/);
      expect(within(confirm).getByRole("button", { name: "Continue to Stripe" })).toBeDisabled();
    });

    it("ignores stale storage links in another workspace", () => {
      mocks.workspaceId = "workspace-2";
      renderWithI18n(<BillingTab />);
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });
  });

  it("renders nothing and issues no query when the feature flag is absent", () => {
    configStore.getState().setFeatureFlags({});
    // Nothing that rides on the subscription read either: no trial offer, no
    // discount.
    mocks.summary.availableActions.startTrial = true;
    mocks.prices = {
      ...mocks.prices!,
      launchDiscount: {
        interval: "year",
        percentOff: 20,
        duration: "once",
        durationInMonths: null,
        endsAt: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
      },
    };

    const { container } = renderWithI18n(<BillingTab />);

    expect(container).toBeEmptyDOMElement();
    expect(mocks.useQuery).not.toHaveBeenCalled();
  });

  it("shows the plan's analytics history range only when Cloud reports it", () => {
    const { unmount } = renderWithI18n(<BillingTab />);
    expect(screen.queryByText(/Analytics history/)).toBeNull();
    unmount();

    mocks.entitlements.limits = {
      ...mocks.entitlements.limits,
      dashboardHistoryDays: { mode: "limited", limit: 30 },
    };
    renderWithI18n(<BillingTab />);
    expect(screen.getByText("Analytics history: 30 days")).toBeInTheDocument();
  });

  it("shows server prices on Yearly first and keeps the selected interval in sync", async () => {
    const user = userEvent.setup();
    renderWithI18n(<BillingTab />);

    expect(screen.getByRole("heading", { name: "Billing" })).toBeInTheDocument();
    expect(screen.getByText(byTextContent("5 / 7"))).toBeInTheDocument();
    expect(screen.getByText("3 completed · 2 in progress")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Yearly" })).toHaveAttribute("aria-pressed", "true");
    expect(
      screen.getByText(byTextContent("$12.00 per human seat / month, billed yearly")),
    ).toBeInTheDocument();
    expect(
      screen.getByText(byTextContent("$24.00 per human seat / month, billed yearly")),
    ).toBeInTheDocument();
    expect(mocks.useQuery).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["workspace-subscriptions", "workspace-1", "prices"],
      }),
    );

    await user.click(screen.getByRole("button", { name: "Monthly" }));

    expect(
      screen.getByText(byTextContent("$15.00 per human seat / month")),
    ).toBeInTheDocument();
    expect(
      screen.getByText(byTextContent("$30.00 per human seat / month")),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Retry" }),
    ).not.toBeInTheDocument();
  });

  it("hides the inactive status badge on Free while preserving paid and warning status badges", () => {
    const { unmount } = renderWithI18n(<BillingTab />);
    expect(screen.queryByText("Inactive")).not.toBeInTheDocument();
    unmount();

    Object.assign(mocks.entitlements, { plan: "free", status: "canceled" });
    const { unmount: unmountCanceled } = renderWithI18n(<BillingTab />);
    expect(screen.getByText("Cancelled")).toBeInTheDocument();
    unmountCanceled();

    Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
    renderWithI18n(<BillingTab />);
    expect(screen.getByText("Active")).toBeInTheDocument();
  });

  it("lists every quota each paid plan raises", () => {
    renderWithI18n(<BillingTab />);

    for (const feature of [
      "Up to 50 free guests",
      "500 app calls per member each month",
      "1,500 app calls per member each month",
      "100 GB of attachment storage per member",
      "365 days of analytics history",
    ]) {
      expect(screen.getByText(feature)).toBeInTheDocument();
    }
  });

  it("opens on the launch discount and shows it on the yearly plans only while it lasts", async () => {
    const user = userEvent.setup();
    const endsAt = new Date(Date.now() + 45 * 24 * 60 * 60 * 1000);
    mocks.prices = {
      ...mocks.prices!,
      launchDiscount: {
        interval: "year",
        percentOff: 20,
        duration: "once",
        durationInMonths: null,
        endsAt: endsAt.toISOString(),
      },
    };
    const note = `20% off the first year when you subscribe before ${new Intl.DateTimeFormat("en", {
      dateStyle: "long",
    }).format(endsAt)}`;
    const { unmount } = renderWithI18n(<BillingTab />);

    const yearly = screen.getByRole("button", { name: /Yearly/ });
    expect(yearly).toHaveTextContent("20% off");
    expect(screen.getAllByText(note)).toHaveLength(2);
    expect(
      screen.getByText(byTextContent("$9.60$12.00 per human seat / month, billed yearly")),
    ).toBeInTheDocument();
    expect(
      screen.getByText(byTextContent("$19.20$24.00 per human seat / month, billed yearly")),
    ).toBeInTheDocument();

    // Monthly plans are not discounted; the toggle keeps pointing at Yearly.
    await user.click(screen.getByRole("button", { name: "Monthly" }));
    expect(yearly).toHaveTextContent("20% off");
    expect(
      screen.getByText(byTextContent("$15.00 per human seat / month")),
    ).toBeInTheDocument();
    expect(
      screen.getByText(byTextContent("$30.00 per human seat / month")),
    ).toBeInTheDocument();
    unmount();

    // A cached price list that outlives the window shows nothing.
    mocks.prices = {
      ...mocks.prices,
      launchDiscount: { ...mocks.prices.launchDiscount!, endsAt: new Date(Date.now() - 1000).toISOString() },
    };
    renderWithI18n(<BillingTab />);
    expect(screen.getByRole("button", { name: "Yearly" })).not.toHaveTextContent("off");
  });

  it("offers a workspace that predates trials to start one", async () => {
    const user = userEvent.setup();
    mocks.summary.availableActions.startTrial = true;
    mocks.startTrial.mockResolvedValue({});
    renderWithI18n(<BillingTab />);

    expect(screen.getByText("Try Business free")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start Business trial" }));
    expect(mocks.startTrial).toHaveBeenCalledTimes(1);
  });

  it("formats Stripe minor units for decimal, zero-decimal, and special currencies", () => {
    expect(formatStripeMinorAmount(1234, "usd", "en-US")).toBe("$12.34");
    expect(formatStripeMinorAmount(1234, "jpy", "en-US")).toBe("¥1,234");
    expect(
      formatStripeMinorAmount(1234, "bhd", "en-US")?.replace(/\s/g, " "),
    ).toBe("BHD 1.234");
    expect(
      formatStripeMinorAmount(500, "ugx", "en-US")?.replace(/\s/g, " "),
    ).toBe("UGX 5");
    expect(
      formatStripeMinorAmount(1234, "huf", "en-US")?.replace(/\s/g, " "),
    ).toBe("HUF 12.34");
  });

  it("shows a local price skeleton without blocking Checkout while prices load", () => {
    mocks.prices = null;
    mocks.pricesLoading = true;

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByRole("status", { name: "Loading subscription prices" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Upgrade to Pro" }),
    ).toBeEnabled();
  });

  it("announces a price-only retry without blocking Checkout", () => {
    mocks.prices = null;
    mocks.pricesFetching = true;

    renderWithI18n(<BillingTab />);

    expect(screen.getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(
      screen.getByRole("status", { name: "Loading subscription prices" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Upgrade to Pro" }),
    ).toBeEnabled();
  });

  it.each([
    ["query error", true],
    ["malformed response", false],
  ])(
    "falls back safely after a prices %s without blocking Checkout",
    async (_case, isError) => {
      const user = userEvent.setup();
      mocks.prices = null;
      mocks.pricesError = isError;

      renderWithI18n(<BillingTab />);

      expect(
        screen.getByText(
          /Stripe shows the final per-seat price/,
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(/\$0/)).not.toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Retry" }));
      expect(mocks.refetchPrices).toHaveBeenCalledOnce();

      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      await user.click(
        screen.getByRole("button", { name: "Continue to Stripe" }),
      );

      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledOnce());
    },
  );

  it("uses workspace-scoped price query keys after a workspace switch", () => {
    const { rerender } = renderWithI18n(<BillingTab />);

    mocks.workspaceId = "workspace-2";
    rerender(<BillingTab />);

    expect(mocks.useQuery).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["workspace-subscriptions", "workspace-2", "prices"],
      }),
    );
    expect(mocks.useQuery).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["workspace-subscriptions", "workspace-2", "summary"],
      }),
    );
    expect(mocks.useQuery).toHaveBeenCalledWith(
      expect.objectContaining({
        queryKey: ["autopilots", "workspace-2", "usage"],
      }),
    );
  });

  it("shows the unit price without a zero estimated total when seats are unavailable", () => {
    mocks.entitlements.seats = 0;
    mocks.summary.humanMembers = 0;

    renderWithI18n(<BillingTab />);

    expect(
      screen.getByText(byTextContent("$12.00 per human seat / month, billed yearly")),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Estimated monthly total/)).not.toBeInTheDocument();
    expect(screen.queryByText(/\$0/)).not.toBeInTheDocument();
  });

  it("counts pending member invitations in the seats Checkout will charge", async () => {
    const user = userEvent.setup();
    const invitation = (role: Invitation["role"], expiresInMs: number, id: string): Invitation => ({
      id,
      workspace_id: "workspace-1",
      inviter_id: "user-1",
      invitee_email: `${id}@example.com`,
      invitee_user_id: null,
      role,
      status: "pending",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
      expires_at: new Date(Date.now() + expiresInMs).toISOString(),
    });
    mocks.invitations = [
      invitation("member", 60_000, "a"),
      invitation("admin", 60_000, "b"),
      invitation("guest", 60_000, "c"),
      invitation("member", -60_000, "d"),
    ];
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));

    const dialog = screen.getByRole("alertdialog");
    expect(dialog).toHaveTextContent("Seats: 5.");
    expect(dialog).toHaveTextContent("Pending invitations take a paid seat too (2 now).");
    expect(dialog).not.toHaveTextContent("Current human members");
  });

  it("creates Checkout with a client idempotency key and opens Stripe externally", async () => {
    const user = userEvent.setup();
    renderWithI18n(<BillingTab />);

    await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
    await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

    await waitFor(() => {
      expect(mocks.checkout).toHaveBeenCalledTimes(1);
    });
    const request = mocks.checkout.mock.calls[0]?.[0] as {
      plan: string;
      interval: string;
      idempotencyKey: string;
    };
    expect(request.plan).toBe("pro");
    expect(request.interval).toBe("year");
    expect(request.idempotencyKey).toMatch(/^workspace-checkout-workspace-1-/);
    expect(Object.keys(request).sort()).toEqual([
      "idempotencyKey",
      "interval",
      "plan",
    ]);
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://checkout.stripe.com/test-session",
      { webTarget: "same-tab" },
    );
  });

  describe("member limit", () => {
    const upgraded = () => {
      Object.assign(mocks.entitlements, { plan: "pro", status: "active", version: 1 });
      mocks.summary.availableActions.checkout = false;
      mocks.summaryDataUpdatedAt = Date.now() + 1;
      mocks.summaryFetchedAfterMount = true;
    };
    const boundHeldInvite = (email: string, requestId: string) => {
      const token = saveUpgradeInvite("acme", { email, role: "member" });
      bindUpgradeInviteCheckout("acme", token, { requestId, baseVersion: 0 });
      return token;
    };
    const membersResume = (token: string) =>
      `/acme/settings?tab=members&invite=resume&held_invite=${token}`;

    it("opens the Pro checkout confirmation when Members asks for an upgrade", async () => {
      navigationState.search = "tab=billing&upgrade=pro";
      renderWithI18n(<BillingTab />);

      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Plan: Pro");
      expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
    });

    it("buys a seat for the held invitation and binds it to that checkout", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      expect(await screen.findByRole("alertdialog")).toHaveTextContent(
        "One more paid seat is included for the invitation to sarah@acme.dev",
      );
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));
      expect(mocks.checkout.mock.calls[0]?.[0]).toMatchObject({ plan: "pro", additionalSeats: 1 });
      expect(readUpgradeInvite("acme", token)?.checkout).toMatchObject({ requestId: "request-1", baseVersion: 0 });
    });

    // Desktop: Stripe opens in the system browser, the person closes it and
    // upgrades again from the same page. That checkout is a plain one.
    it("makes the next checkout from the same page a plain one once the held one started", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      await screen.findByRole("alertdialog");
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));

      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      expect(screen.getByRole("alertdialog")).not.toHaveTextContent("One more paid seat");
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(2));

      const [held, plain] = mocks.checkout.mock.calls.map(([request]) => request);
      expect(plain).not.toHaveProperty("additionalSeats");
      expect(plain.idempotencyKey).not.toBe(held.idempotencyKey);
    });

    it("drops a cancelled held invitation, so a later upgrade buys no seat for it", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      await screen.findByRole("alertdialog");
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      expect(readUpgradeInvite("acme", token)).toBeNull();

      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));
      expect(mocks.checkout.mock.calls[0]?.[0]).not.toHaveProperty("additionalSeats");
    });

    it("leaves other tabs' held invitations alone when an upgrade starts without one", async () => {
      const token = boundHeldInvite("sarah@acme.dev", "req-tab-a");
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));

      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));
      expect(mocks.checkout.mock.calls[0]?.[0]).not.toHaveProperty("additionalSeats");
      expect(readUpgradeInvite("acme", token)?.checkout?.requestId).toBe("req-tab-a");
    });

    it("waits for the paid plan: an incomplete payment still reads as Free", () => {
      const token = boundHeldInvite("sarah@acme.dev", "req-held");
      navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
      Object.assign(mocks.entitlements, { plan: "free", status: "incomplete", version: 1 });
      mocks.summary.availableActions.checkout = false;
      renderWithI18n(<BillingTab />);

      expect(navigationState.push).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: "Send invitation" })).not.toBeInTheDocument();
      expect(readUpgradeInvite("acme", token)).not.toBeNull();
    });

    // Desktop pays in the system browser and never sees the return; another
    // admin may also have upgraded from elsewhere. Neither proves this
    // invitation's checkout was paid.
    it("asks before sending when no return ties the paid plan to the held checkout", async () => {
      const token = boundHeldInvite("sarah@acme.dev", "req-unverified");
      upgraded();
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      expect(navigationState.push).not.toHaveBeenCalled();
      expect(screen.getByText("The workspace is on Pro now")).toBeInTheDocument();
      expect(
        screen.getByText("You held back an invitation for sarah@acme.dev as a member until the upgrade. Send it now?"),
      ).toBeInTheDocument();

      await user.click(screen.getByRole("button", { name: "Send invitation" }));
      expect(navigationState.push).toHaveBeenCalledWith(membersResume(token));
    });

    // Desktop: held checkout A, then plain checkout B, then A is paid in the
    // system browser. Nothing proves which was paid, so A stays on offer.
    it("keeps offering a held invitation a later plain checkout might have hidden", async () => {
      const token = boundHeldInvite("sarah@acme.dev", "req-a");
      const user = userEvent.setup();
      const view = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));
      view.unmount();

      upgraded();
      renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Send invitation" }));
      expect(navigationState.push).toHaveBeenCalledWith(membersResume(token));
    });

    it("starts only plain checkouts from this page after a held checkout failed", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      mocks.checkout.mockRejectedValueOnce(new Error("timeout creating the Stripe session"));
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      await screen.findByRole("alertdialog");
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(1));

      await user.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      expect(screen.getByRole("alertdialog")).not.toHaveTextContent("One more paid seat");
      await user.click(screen.getByRole("button", { name: "Continue to Stripe" }));
      await waitFor(() => expect(mocks.checkout).toHaveBeenCalledTimes(2));
      expect(mocks.checkout.mock.calls[1]?.[0]).not.toHaveProperty("additionalSeats");
    });

    it("keeps the upgrade intent and its invitation while the summary cannot be read", () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "admin" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      mocks.summaryError = true;
      renderWithI18n(<BillingTab />);

      expect(navigationState.replace).not.toHaveBeenCalled();
      expect(readUpgradeInvite("acme", token)).toMatchObject({ email: "sarah@acme.dev", role: "admin" });
    });

    it("waits to open the checkout until a failed refresh of a cached summary recovers", async () => {
      const token = saveUpgradeInvite("acme", { email: "sarah@acme.dev", role: "member" });
      navigationState.search = `tab=billing&upgrade=pro&held_invite=${token}`;
      mocks.summaryError = true;
      mocks.summaryErrorKeepsData = true;
      const { rerender } = renderWithI18n(<BillingTab />);

      expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
      expect(navigationState.replace).not.toHaveBeenCalled();
      expect(readUpgradeInvite("acme", token)).toMatchObject({ email: "sarah@acme.dev" });

      mocks.summaryError = false;
      rerender(<BillingTab />);

      const confirm = await screen.findByRole("alertdialog");
      expect(confirm).toHaveTextContent("Plan: Pro");
      expect(confirm).toHaveTextContent("Billing interval: Yearly.");
      expect(confirm).toHaveTextContent("invitation to sarah@acme.dev");
      expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
    });

    // Two tabs held A and B, B is newer; A's checkout is the one paid. Both
    // are offered, so the seat just bought can go to A.
    it("offers every paid-for held invitation so the person picks which to send", async () => {
      const a = boundHeldInvite("sarah@acme.dev", "req-a");
      boundHeldInvite("omar@acme.dev", "req-b");
      navigationState.search = "tab=billing&result=success&session_id=cs_test_1";
      upgraded();
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      expect(screen.getByText(/invitation for omar@acme\.dev/)).toBeInTheDocument();
      const sarah = screen.getByText(/invitation for sarah@acme\.dev/).closest("li")!;
      await user.click(within(sarah).getByRole("button", { name: "Send invitation" }));
      expect(navigationState.push).toHaveBeenCalledWith(membersResume(a));
    });

    it("discards a held invitation the person no longer wants", async () => {
      const token = boundHeldInvite("sarah@acme.dev", "req-unverified");
      upgraded();
      const user = userEvent.setup();
      renderWithI18n(<BillingTab />);

      await user.click(screen.getByRole("button", { name: "Discard" }));

      expect(readUpgradeInvite("acme", token)).toBeNull();
      expect(navigationState.push).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: "Send invitation" })).not.toBeInTheDocument();
    });

    const heldCheckoutPollInterval = () => {
      const summaryOptions = mocks.useQuery.mock.calls
        .map(([options]) => options)
        .findLast((options) => options.queryKey?.[options.queryKey.length - 1] === "summary");
      return summaryOptions.refetchInterval({ state: { data: mocks.summary } });
    };

    it("stops polling a held checkout after two minutes and offers the invitation after a focus refresh", () => {
      vi.useFakeTimers();
      try {
        const token = boundHeldInvite("sarah@acme.dev", "req-desktop");
        const view = renderWithI18n(<BillingTab />);
        expect(heldCheckoutPollInterval()).toBe(5_000);
        expect(screen.queryByRole("button", { name: "Send invitation" })).not.toBeInTheDocument();

        act(() => vi.advanceTimersByTime(120_000));
        expect(heldCheckoutPollInterval()).toBe(false);
        expect(readUpgradeInvite("acme", token)).not.toBeNull();

        act(() => window.dispatchEvent(new Event("focus")));
        expect(mocks.refetchSummary).toHaveBeenCalledWith({ cancelRefetch: false });
        upgraded();
        view.rerender(<BillingTab />);
        expect(screen.getByRole("button", { name: "Send invitation" })).toBeInTheDocument();
        expect(navigationState.push).not.toHaveBeenCalled();
      } finally {
        vi.useRealTimers();
      }
    });

    it("does not restart fast polling when Billing opens with an older held checkout", () => {
      vi.useFakeTimers();
      try {
        const token = boundHeldInvite("sarah@acme.dev", "req-old");
        vi.advanceTimersByTime(25 * 60 * 60_000);
        renderWithI18n(<BillingTab />);

        expect(heldCheckoutPollInterval()).toBe(false);
        expect(mocks.refetchSummary).toHaveBeenCalledOnce();
        expect(readUpgradeInvite("acme", token)).not.toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });

    it("shows attachment storage against the plan's limit (MUL-9489)", () => {
      mocks.storageUsage = { action: "observe", usedBytes: 23_400_000_000, limitBytes: 120_000_000_000, reached: null };
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Attachment storage")).toBeInTheDocument();
      expect(screen.getByText("Attachments in issues, comments, and chat.")).toBeInTheDocument();
      expect(screen.getByText("23.4 GB / 120 GB")).toBeInTheDocument();
    });

    it("offers owners and admins, and nobody else, a way to free storage (MUL-11338)", async () => {
      const user = userEvent.setup();
      mocks.storageUsage = { action: "enforce", usedBytes: 1_000_000_000, limitBytes: 1_000_000_000, reached: true };
      const { unmount } = renderWithI18n(<BillingTab />);
      await user.click(screen.getByRole("button", { name: "Free up space" }));
      expect(screen.getByRole("dialog", { name: "Free up attachment storage" })).toBeInTheDocument();
      unmount();

      mocks.memberRole = "member";
      renderWithI18n(<BillingTab />);
      expect(screen.getByText("Attachment storage")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Free up space" })).not.toBeInTheDocument();
    });

    it("opens the storage cleanup a full-storage toast links to, for admins only (MUL-11338)", () => {
      mocks.storageUsage = { action: "enforce", usedBytes: 1_000_000_000, limitBytes: 1_000_000_000, reached: true };
      navigationState.search = "tab=billing&cleanup=storage";
      const { unmount } = renderWithI18n(<BillingTab />);
      expect(screen.getByRole("dialog", { name: "Free up attachment storage" })).toBeInTheDocument();
      expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
      unmount();

      navigationState.replace.mockClear();
      mocks.memberRole = "member";
      renderWithI18n(<BillingTab />);
      expect(screen.queryByRole("dialog", { name: "Free up attachment storage" })).not.toBeInTheDocument();
      expect(navigationState.replace).toHaveBeenCalledWith("/acme/settings?tab=billing");
    });

    it("reports enforced full storage as reached, and hides storage without a limit", () => {
      mocks.storageUsage = { action: "enforce", usedBytes: 1_000_000_000, limitBytes: 1_000_000_000, reached: true };
      const { unmount } = renderWithI18n(<BillingTab />);
      expect(screen.getByText("1 GB / 1 GB")).toBeInTheDocument();
      expect(screen.getAllByText("Limit reached").length).toBeGreaterThan(0);
      unmount();

      mocks.storageUsage = { action: "off", usedBytes: null, limitBytes: null, reached: null };
      renderWithI18n(<BillingTab />);
      expect(screen.queryByText("Attachment storage")).not.toBeInTheDocument();
    });

    it("shows storage usage it could not read as unavailable, with a retry", async () => {
      const user = userEvent.setup();
      mocks.refetchStorage.mockReset();
      mocks.storageUsage = { action: "observe", usedBytes: null, limitBytes: 1_000_000_000, reached: null };
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Attachment storage")).toBeInTheDocument();
      expect(screen.getByText("1 GB")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Retry attachment storage usage" }));
      expect(mocks.refetchStorage).toHaveBeenCalledOnce();
    });

    // After Pro moves to Business (or seats are added) the summary carries
    // the new limit at once, while the usage read can still hold the old one.
    it("shows the plan's new storage limit as soon as the subscription changes", () => {
      mocks.storageUsage = { action: "observe", usedBytes: 12_000_000_000, limitBytes: 30_000_000_000, reached: null };
      mocks.entitlements.limits = { ...mocks.entitlements.limits, storageBytes: { mode: "limited", limit: 30_000_000_000 } };
      const { rerender } = renderWithI18n(<BillingTab />);
      expect(screen.getByText("12 GB / 30 GB")).toBeInTheDocument();
      mocks.invalidateQueries.mockClear();

      mocks.entitlements.limits = { ...mocks.entitlements.limits, storageBytes: { mode: "limited", limit: 300_000_000_000 } };
      mocks.entitlements.version = 1;
      rerender(<BillingTab />);

      expect(screen.getByText("12 GB / 300 GB")).toBeInTheDocument();
      expect(mocks.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["workspace-storage-usage", expect.any(String)] });
    });

    it("shows the new autopilot limit and re-reads every plan-backed query when the plan switches (MUL-12016)", () => {
      const { rerender } = renderWithI18n(<BillingTab />);
      const grid = () => document.querySelector('[data-slot="billing-usage-grid"]')!;
      expect(visibleText(grid())).toContain("5 / 7");
      mocks.invalidateQueries.mockClear();

      // The usage read still answers with the old plan's limit.
      mocks.entitlements.limits = { ...mocks.entitlements.limits, autopilotRuns: { mode: "limited", limit: 50 } };
      mocks.entitlements.version = 1;
      rerender(<BillingTab />);

      expect(visibleText(grid())).toContain("5 / 50");
      for (const queryKey of [
        ["workspace-features", "workspace-1"],
        ["autopilots", "workspace-1", "usage"],
        ["workspace-app-call-usage", "workspace-1"],
        ["workspace-storage-usage", "workspace-1"],
      ]) {
        expect(mocks.invalidateQueries).toHaveBeenCalledWith({ queryKey });
      }
    });

    it("shows this month's app calls against the plan's limit, expanding per-person breakdown on demand (MUL-10047)", async () => {
      const user = userEvent.setup();
      const names = ["Ada", "Ben", "Cy", "Di", "Ed", "Flo"];
      mocks.members = names.map((name) => ({ user_id: `user-${name}`, name }));
      mocks.appCallUsage = {
        action: "observe",
        used: 230,
        limit: 1500,
        reached: null,
        resetAt: "2030-02-01T00:00:00Z",
        members: [
          ...names.map((name, i) => ({ userId: `user-${name}`, calls: 60 - i * 10 })),
          { userId: null, calls: 20 },
        ],
      };
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("App calls")).toBeInTheDocument();
      expect(screen.getByText(byTextContent("230 / 1,500"))).toBeInTheDocument();
      expect(screen.queryByRole("list", { name: "App calls by person" })).not.toBeInTheDocument();

      const toggle = screen.getByRole("button", { name: "By member (7)" });
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      await user.click(toggle);
      expect(toggle).toHaveAttribute("aria-expanded", "true");

      const byPerson = screen.getByRole("list", { name: "App calls by person" });
      expect(within(byPerson).getAllByRole("listitem")).toHaveLength(7);
      for (const name of names) expect(within(byPerson).getByText(name)).toBeInTheDocument();
      expect(within(byPerson).getByText("Automated runs")).toBeInTheDocument();
    });

    it("reports enforced app calls as reached, and hides them without a limit", () => {
      mocks.appCallUsage = { action: "enforce", used: 100, limit: 100, reached: true, resetAt: null, members: [] };
      const { unmount } = renderWithI18n(<BillingTab />);
      expect(screen.getByText(byTextContent("100 / 100"))).toBeInTheDocument();
      expect(screen.getAllByText("Limit reached").length).toBeGreaterThan(0);
      unmount();

      mocks.appCallUsage = { action: "off", used: null, limit: null, reached: null, resetAt: null, members: [] };
      renderWithI18n(<BillingTab />);
      expect(screen.queryByText("App calls")).not.toBeInTheDocument();
    });

    it("shows members and pending invitations against the plan's limit", () => {
      mocks.memberLimit = { action: "observe", limit: 5, members: 4, pendingInvitations: 2 };
      renderWithI18n(<BillingTab />);

      expect(screen.getByText("Members")).toBeInTheDocument();
      expect(screen.getByText(byTextContent("6 / 5"))).toBeInTheDocument();
      expect(screen.getByText("Pending invitations: 2")).toBeInTheDocument();
    });
  });
});
