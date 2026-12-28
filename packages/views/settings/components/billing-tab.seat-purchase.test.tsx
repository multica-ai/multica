import {
  mocks,
  setSeatCapacity,
  resetBillingTabTestState,
} from "../../test/billing-tab-harness";
import { BillingTab } from "./billing-tab";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";

const flushSeatDebounce = () => act(() => vi.advanceTimersByTimeAsync(900));

describe("BillingTab (seat purchases)", () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    resetBillingTabTestState();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("quotes and confirms an additive seat purchase", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.previewSeats.mockImplementation(
      ({ additionalSeats }: { additionalSeats: number }) =>
        Promise.resolve({
          currentSeats: 5,
          additionalSeats,
          resultingSeats: 5 + additionalSeats,
          purchaseVersion: 9,
          currency: "usd",
          prorationAmount: 250 * additionalSeats,
          nextInvoiceAmount: 1000 * (5 + additionalSeats),
          quotedAt: "2030-01-01T00:00:00Z",
        }),
    );
    mocks.purchaseSeats.mockResolvedValue({
      requestId: "seat-request-2",
      currentSeats: 5,
      additionalSeats: 2,
      resultingSeats: 7,
      currency: "usd",
      prorationAmount: 500,
      nextInvoiceAmount: 7000,
      status: "submitted",
    });

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();

    await waitFor(() =>
      expect(mocks.previewSeats).toHaveBeenCalledWith({ additionalSeats: 1 }),
    );
    expect(screen.getByText("Estimated charge today")).toBeInTheDocument();
    expect(screen.getByText("$2.50")).toBeInTheDocument();
    expect(screen.getByText("$60.00")).toBeInTheDocument();
    expect(
      screen.getByText(
        "The renewal bills only the seats members and pending invitations hold then; seats nobody holds are not renewed.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Add 1 seat" }),
    ).toBeInTheDocument();

    const input = screen.getByRole("spinbutton", { name: "Additional seats" });
    await user.clear(input);
    await user.type(input, "2");
    await flushSeatDebounce();
    await waitFor(() =>
      expect(mocks.previewSeats).toHaveBeenLastCalledWith({
        additionalSeats: 2,
      }),
    );
    await waitFor(() => expect(screen.getByText("$5.00")).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: "Add 2 seats" }));
    expect(mocks.purchaseSeats).toHaveBeenCalledWith(
      expect.objectContaining({
        additionalSeats: 2,
        expectedCurrentSeats: 5,
        expectedPurchaseVersion: 9,
        acceptedProrationAmount: 500,
        currency: "usd",
        idempotencyKey: expect.stringContaining(
          "workspace-seat-purchase-workspace-1-",
        ),
      }),
    );
    await waitFor(() => expect(mocks.refetchSummary).toHaveBeenCalled());
  });

  it("refreshes and retries a preview after Stripe seat capacity changes", async () => {
    const user = userEvent.setup();
    let resolveSummaryRefresh!: (value: { data: typeof mocks.summary }) => void;
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.refetchSummary.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSummaryRefresh = resolve;
      }),
    );
    mocks.previewSeats
      .mockRejectedValueOnce(
        new ApiError("conflict", 409, "Conflict", {
          code: "seat_capacity_changed",
        }),
      )
      .mockResolvedValueOnce({
        currentSeats: 4,
        additionalSeats: 1,
        resultingSeats: 5,
        purchaseVersion: 10,
        currency: "usd",
        prorationAmount: 250,
        nextInvoiceAmount: 5000,
        quotedAt: "2030-01-01T00:00:00Z",
      });

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();

    await waitFor(() => expect(mocks.refetchSummary).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("status")).toHaveTextContent(
      "Updating estimate...",
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();

    await act(async () => {
      setSeatCapacity({ purchased: 4, version: 10 });
      resolveSummaryRefresh({ data: mocks.summary });
    });
    await flushSeatDebounce();

    await waitFor(
      () => expect(mocks.previewSeats).toHaveBeenCalledTimes(2),
    );
    expect(await screen.findByText("$2.50")).toBeInTheDocument();
    expect(
      screen.queryByText(
        "The estimate is temporarily unavailable. Retry in a moment.",
      ),
    ).not.toBeInTheDocument();
  });

  it("does not retry when the refreshed seat summary is unchanged", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.previewSeats.mockRejectedValueOnce(
      new ApiError("conflict", 409, "Conflict", {
        code: "seat_capacity_changed",
      }),
    );

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();

    expect(
      await screen.findByText(
        "The seat count in Stripe does not match the billing record. Contact support before retrying this purchase.",
      ),
    ).toBeInTheDocument();
    expect(mocks.previewSeats).toHaveBeenCalledTimes(1);
    expect(mocks.refetchSummary).toHaveBeenCalledTimes(1);
  });

  it("keeps a summary refresh failure distinct from a seat mismatch", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.refetchSummary.mockResolvedValueOnce({
      data: mocks.summary,
      isError: true,
    });
    mocks.previewSeats.mockRejectedValueOnce(
      new ApiError("conflict", 409, "Conflict", {
        code: "seat_capacity_changed",
      }),
    );

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();

    expect(
      await screen.findByText(
        "The estimate is temporarily unavailable. Retry in a moment.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(
        "The seat count in Stripe does not match the billing record. Contact support before retrying this purchase.",
      ),
    ).not.toBeInTheDocument();
    expect(mocks.previewSeats).toHaveBeenCalledTimes(1);
    expect(mocks.refetchSummary).toHaveBeenCalledTimes(1);
  });

  it("does not refresh again when the retried preview still conflicts", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.refetchSummary.mockImplementationOnce(async () => {
      setSeatCapacity({ purchased: 4, version: 10 });
      return { data: mocks.summary };
    });
    mocks.previewSeats.mockRejectedValue(
      new ApiError("conflict", 409, "Conflict", {
        code: "seat_capacity_changed",
      }),
    );

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await flushSeatDebounce();

    expect(
      await screen.findByText(
        "The seat count in Stripe does not match the billing record. Contact support before retrying this purchase.",
      ),
    ).toBeInTheDocument();
    expect(mocks.previewSeats).toHaveBeenCalledTimes(2);
    expect(mocks.refetchSummary).toHaveBeenCalledTimes(1);
  });

  it.each([
    [
      "seat_quote_changed",
      "The seat count or estimate changed. Review the refreshed quote before confirming again.",
    ],
    [
      "seat_purchase_in_progress",
      "Another seat purchase is being processed. Wait a moment for it to finish, or contact support if it stays stuck.",
    ],
    [
      "plan_change_in_progress",
      "A plan change is still being processed. Try again in a few minutes.",
    ],
  ])("maps purchase conflict %s to actionable copy", async (code, copy) => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.purchaseSeats.mockRejectedValue(
      new ApiError("conflict", 409, "Conflict", { code }),
    );

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await screen.findByRole("button", { name: "Add 1 seat" });
    await user.click(screen.getByRole("button", { name: "Add 1 seat" }));

    expect(await screen.findByText(copy)).toBeInTheDocument();
    expect(mocks.refetchSummary).toHaveBeenCalled();
    if (code === "seat_quote_changed") {
      await flushSeatDebounce();
      await waitFor(() => expect(mocks.previewSeats).toHaveBeenCalledTimes(2));
    } else {
      expect(mocks.previewSeats).toHaveBeenCalledTimes(1);
    }
  });

  it("keeps the in-progress explanation when a newer quote returns after the refusal", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    const quote = (version: number, additionalSeats = 1) => ({
      currentSeats: 5,
      additionalSeats,
      resultingSeats: 5 + additionalSeats,
      purchaseVersion: version,
      currency: "usd",
      prorationAmount: 0,
      nextInvoiceAmount: 6000,
      quotedAt: "2030-01-01T00:00:00Z",
    });
    let resolveLateQuote: (value: ReturnType<typeof quote>) => void = () => {};
    mocks.previewSeats
      .mockResolvedValueOnce(quote(9))
      .mockImplementationOnce(
        () => new Promise((resolve) => { resolveLateQuote = resolve; }),
      )
      .mockResolvedValue(quote(10, 2));
    let rejectPurchase: (error: unknown) => void = () => {};
    mocks.purchaseSeats.mockImplementation(
      () => new Promise((_, reject) => { rejectPurchase = reject; }),
    );

    const { rerender } = renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await user.click(await screen.findByRole("button", { name: "Add 1 seat" }));

    // The plan change that wins the race lands while the purchase is pending:
    // the summary moves to a new version and a new quote goes out.
    setSeatCapacity({ version: 10 });
    mocks.summary = { ...mocks.summary };
    rerender(<BillingTab />);
    await flushSeatDebounce();
    await waitFor(() => expect(mocks.previewSeats).toHaveBeenCalledTimes(2));

    rejectPurchase(
      new ApiError("conflict", 409, "Conflict", {
        code: "plan_change_in_progress",
      }),
    );
    const copy =
      "A plan change is still being processed. Try again in a few minutes.";
    expect(await screen.findByText(copy)).toBeInTheDocument();

    await act(async () => {
      resolveLateQuote(quote(10));
    });
    expect(screen.getByText(copy)).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Add 1 seat" }),
    ).not.toBeInTheDocument();

    // Editing the seat count asks for a fresh quote.
    await user.clear(screen.getByLabelText("Additional seats"));
    await user.type(screen.getByLabelText("Additional seats"), "2");
    await flushSeatDebounce();
    expect(
      await screen.findByRole("button", { name: "Add 2 seats" }),
    ).toBeInTheDocument();
  });

  it("keeps the seat dialog open while purchase submission is pending", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();

    const { rerender } = renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await screen.findByRole("button", { name: "Add 1 seat" });

    mocks.purchasePending = true;
    rerender(<BillingTab />);
    await user.keyboard("{Escape}");
    expect(screen.getByRole("dialog", { name: "Add seats" })).toBeInTheDocument();

    mocks.purchasePending = false;
    rerender(<BillingTab />);
    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Add seats" })).not.toBeInTheDocument(),
    );
  });

  it("reuses an unreadable purchase intent after closing and reopening", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.purchaseSeats.mockResolvedValue(null);

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await screen.findByRole("button", { name: "Add 1 seat" });
    await user.click(screen.getByRole("button", { name: "Add 1 seat" }));
    expect(
      await screen.findByText(
        "We couldn't confirm the purchase response. Retry safely — you won't be charged twice.",
      ),
    ).toBeInTheDocument();
    const firstKey = mocks.purchaseSeats.mock.calls[0]?.[0].idempotencyKey;

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await user.click(
      await screen.findByRole("button", { name: "Add 1 seat" }),
    );

    expect(mocks.purchaseSeats).toHaveBeenCalledTimes(2);
    expect(mocks.purchaseSeats.mock.calls[1]?.[0].idempotencyKey).toBe(firstKey);
    expect(mocks.previewSeats).toHaveBeenCalledTimes(1);
  });

  it("shows payment recovery copy and releases the local intent on 402", async () => {
    const user = userEvent.setup();
    Object.assign(mocks.entitlements, {
      plan: "pro",
      status: "active",
    });
    mocks.summary.hasStripeCustomer = true;
    setSeatCapacity();
    mocks.purchaseSeats.mockRejectedValue(
      new ApiError("payment failed", 402, "Payment Required", {
        code: "seat_purchase_payment_failed",
      }),
    );

    renderWithI18n(<BillingTab />);
    await user.click(screen.getByRole("button", { name: "Add seats" }));
    await flushSeatDebounce();
    await user.click(
      await screen.findByRole("button", { name: "Add 1 seat" }),
    );

    expect(
      await screen.findByText(
        "Payment could not be completed. Update the payment method in Stripe, then request a new quote.",
      ),
    ).toBeInTheDocument();
  });

  it("stops seat purchase polling after two minutes", () => {
    vi.useFakeTimers();
    Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
    setSeatCapacity({
      activePurchase: {
        requestId: "seat-request-pending",
        targetSeats: 7,
        status: "pending",
        expiresAt: "2030-01-01T00:15:00Z",
      },
    });
    try {
      renderWithI18n(<BillingTab />);
      expect(screen.getByText("Seat purchase processing")).toBeInTheDocument();

      act(() => vi.advanceTimersByTime(2 * 60_000));

      expect(
        screen.getByText("Seat confirmation is taking longer than expected"),
      ).toBeInTheDocument();
      const formattedExpiry = new Intl.DateTimeFormat("en", {
        dateStyle: "medium",
        timeStyle: "short",
      }).format(new Date("2030-01-01T00:15:00Z"));
      expect(
        screen.getByText(
          `Automatic checking has stopped. If the attempt is still pending after ${formattedExpiry}, reload this page before requesting another quote; contact support if it remains pending.`,
        ),
      ).toBeInTheDocument();
      const summaryOptions = mocks.useQuery.mock.calls
        .map(([options]) => options)
        .filter(
          (options) =>
            options.queryKey?.[options.queryKey.length - 1] === "summary",
        )
        .at(-1);
      expect(
        summaryOptions.refetchInterval({ state: { data: mocks.summary } }),
      ).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not promise an unlock time for a submitted seat purchase", () => {
    vi.useFakeTimers();
    Object.assign(mocks.entitlements, { plan: "pro", status: "active" });
    setSeatCapacity({
      activePurchase: {
        requestId: "seat-request-submitted",
        targetSeats: 7,
        status: "submitted",
        expiresAt: null,
      },
    });
    try {
      renderWithI18n(<BillingTab />);
      act(() => vi.advanceTimersByTime(2 * 60_000));

      expect(
        screen.getByText(
          "Automatic checking has stopped. The purchase may still complete; check again later or contact support before starting another purchase.",
        ),
      ).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

});
