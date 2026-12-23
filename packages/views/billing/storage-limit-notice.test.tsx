import { fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import type { ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import { getTestResources, renderWithI18n } from "../test/i18n";
import { StorageLimitNotice, storageLimitRefusal, useStorageLimitToast } from "./storage-limit-notice";
import { readStorageUpload } from "./storage-upgrade";

const h = vi.hoisted(() => ({
  workspace: { id: "ws-1", slug: "acme", name: "Acme Labs" } as { id: string; slug: string; name: string } | null,
  role: "owner" as "owner" | "admin" | "member",
  plan: "free" as string | undefined,
  purchased: 0,
  storageLimit: 50_000_000_000,
  canAddSeats: false,
  scaleBytes: undefined as number | undefined,
  changePlan: undefined as boolean | undefined,
  prices: undefined as Record<string, unknown> | undefined,
  trialBytes: 200_000_000_000,
  projection: true,
  canStartTrial: false,
  push: vi.fn(),
  toastError: vi.fn(),
  startTrial: vi.fn(),
  usage: null as { usedBytes: number; limitBytes: number } | null,
  usageUpdatedAt: null as number | null,
  usageFetching: false,
}));

function summary() {
  return {
    storageUpgrade: h.projection ? {
      seats: 2,
      proBytes: 20_000_000_000,
      businessBytes: 200_000_000_000,
      ...(h.scaleBytes !== undefined ? { scaleBytes: h.scaleBytes } : {}),
      trialBytes: h.trialBytes,
    } : null,
    entitlement: {
      workspaceId: "ws-1",
      plan: h.plan,
      seats: 1,
      limits: { storageBytes: { mode: "limited", limit: h.storageLimit } },
    },
    seatCapacity: h.purchased ? { purchased: h.purchased } : null,
    availableActions: {
      checkout: h.plan === "free",
      changePlan: h.changePlan ?? h.plan === "pro",
      purchaseSeats: h.canAddSeats,
      startTrial: h.canStartTrial,
    },
  };
}

beforeEach(() => {
  h.purchased = 0;
  h.storageLimit = 50_000_000_000;
  h.trialBytes = 200_000_000_000;
  h.projection = true;
  h.canAddSeats = false;
  h.scaleBytes = undefined;
  h.changePlan = undefined;
  h.prices = undefined;
  h.canStartTrial = false;
  h.startTrial.mockReset();
  h.usage = null;
  h.usageUpdatedAt = null;
  h.usageFetching = false;
});

vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>("@multica/core/paths");
  return {
    ...actual,
    useCurrentWorkspace: () => h.workspace,
    useWorkspaceSlug: () => h.workspace?.slug ?? null,
  };
});
vi.mock("@multica/core/auth", () => {
  const useAuthStore = (select: (state: { user: { id: string } }) => unknown) => select({ user: { id: "u1" } });
  useAuthStore.getState = () => ({ user: { id: "u1" } });
  return { useAuthStore };
});
vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>("@tanstack/react-query");
  return {
    ...actual,
    useQuery: (options: { queryKey: readonly unknown[]; enabled?: boolean }) => {
      const key = options.queryKey;
      if (options.enabled === false) return { data: undefined };
      if (key[0] === "workspace-storage-usage") {
        return {
          data: h.usage,
          isSuccess: h.usage !== null,
          isFetching: h.usageFetching,
          dataUpdatedAt: h.usageUpdatedAt ?? Date.now(),
        };
      }
      if (key[0] === "workspaces" && key[2] === "members") {
        return { data: [{ user_id: "u1", role: h.role }] };
      }
      if (key[0] === "workspace-subscriptions" && key[2] === "summary") {
        return { data: h.plan ? summary() : undefined };
      }
      if (key[0] === "workspace-subscriptions" && key[2] === "prices") {
        return { data: h.prices };
      }
      return { data: undefined };
    },
  };
});
vi.mock("sonner", () => ({ toast: Object.assign(vi.fn(), { error: h.toastError, success: vi.fn() }) }));
vi.mock("@multica/core/billing", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/billing")>()),
  useStartWorkspaceTrial: () => ({ mutateAsync: h.startTrial, isPending: false }),
}));
vi.mock("./storage-cleanup-dialog", () => ({
  StorageCleanupDialog: ({ wsId, open, onCleaned }: { wsId: string; open: boolean; onCleaned: (bytes: number) => void }) =>
    open ? <div role="dialog" aria-label={`Free up attachment storage in ${wsId}`}>
      <button onClick={() => onCleaned(25)}>Confirm cleanup</button>
    </div> : null,
}));
vi.mock("../navigation", () => ({
  useOptionalNavigation: () => ({ pathname: "/acme/issues", push: h.push }),
}));

const refusal = { requestedBytes: 2, filename: "design-v3.fig", usedBytes: 1_000_000_000, limitBytes: 1_000_000_000 };

function storageError() {
  return new ApiError("full", 403, "Forbidden", {
    code: "storage_limit_reached",
    requested_bytes: 2,
    used_bytes: 1_000_000_000,
    limit_bytes: 1_000_000_000,
  });
}

describe("StorageLimitNotice", () => {
  beforeEach(() => {
    h.workspace = { id: "ws-1", slug: "acme", name: "Acme Labs" };
    h.role = "owner";
    h.plan = "free";
    h.push.mockReset();
    h.toastError.mockReset();
  });

  it.each([
    ["free", "Upgrade to Pro", "/acme/settings?tab=billing&upgrade=pro"],
    ["pro", "Upgrade to Business", "/acme/settings?tab=billing&upgrade=business"],
    ["business", "Manage billing", "/acme/settings?tab=billing"],
    ["scale", "Manage billing", "/acme/settings?tab=billing"],
  ])("offers a %s admin the next step for storage", (plan, label, href) => {
    h.plan = plan;
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

    expect(screen.getByText("design-v3.fig wasn't uploaded")).toBeTruthy();
    expect(
      screen.getByText("Attachment storage is full (1 GB / 1 GB). Existing attachments aren't affected."),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: label }));
    expect(h.push).toHaveBeenCalledWith(
      plan === "business" || plan === "scale" ? href : expect.stringContaining(href + "&storage_upload="),
    );
  });

  it("offers Upgrade to Scale from Business when seat purchase is unavailable and Scale fits", () => {
    h.plan = "business";
    h.changePlan = true;
    h.scaleBytes = 500_000_000_000;
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
    expect(h.push).toHaveBeenCalledWith(expect.stringContaining("upgrade=scale&storage_upload="));
  });

  it("offers Add seats alongside Upgrade to Scale on Business with both capacities and costs", () => {
    h.plan = "business";
    h.purchased = 2;
    h.canAddSeats = true;
    h.changePlan = true;
    h.scaleBytes = 500_000_000_000;
    h.prices = {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    };
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

    expect(
      screen.getByText(
        /Each paid seat adds 25 GB \(\$24\.00 \/ month, billed yearly\), or switch to Scale for 500 GB shared \(\$120\.00 \/ month, billed yearly\)\./,
      ),
    ).toBeTruthy();

    // Small Business team keeps Add seats alongside Upgrade to Scale.
    fireEvent.click(screen.getByRole("button", { name: "Add seats" }));
    expect(h.push).toHaveBeenLastCalledWith("/acme/settings?tab=billing&upgrade=seats");

    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
    expect(h.push).toHaveBeenLastCalledWith(expect.stringContaining("upgrade=scale&storage_upload="));
  });

  it("compares post-addition Business cost against Scale across both single-seat and multi-seat boundaries while keeping both actions", () => {
    // Business yearly ($24/seat/mo) ties synthetic Scale ($120/mo) at 5 seats
    // and exceeds it at 6 seats ($144/mo > $120/mo).
    const examplePrices = {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    };
    h.plan = "business";
    h.canAddSeats = true;
    h.changePlan = true;
    h.scaleBytes = 1_000_000_000_000;
    h.prices = examplePrices;

    // Case 1: 5 seats (500 GB = 100 GB/seat), storage full; adding 1 seat makes 6 seats ($144 > $120) -> Scale is primary.
    h.purchased = 5;
    h.storageLimit = 500_000_000_000;
    const oneExtraSeatRefusal = {
      requestedBytes: 1_000_000,
      filename: "archive.zip",
      usedBytes: 500_000_000_000,
      limitBytes: 500_000_000_000,
    };
    const first = renderWithI18n(<StorageLimitNotice refusal={oneExtraSeatRefusal} onDismiss={() => {}} />);
    const firstButtons = screen
      .getAllByRole("button")
      .map((btn) => btn.textContent?.trim())
      .filter((text) => text === "Upgrade to Scale" || text === "Add seats");
    expect(firstButtons).toEqual(["Upgrade to Scale", "Add seats"]);
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
    expect(h.push).toHaveBeenLastCalledWith(expect.stringContaining("upgrade=scale&storage_upload="));
    fireEvent.click(screen.getByRole("button", { name: "Add seats" }));
    expect(h.push).toHaveBeenLastCalledWith("/acme/settings?tab=billing&upgrade=seats");
    first.unmount();

    // Case 2a: 4 seats (400 GB = 100 GB/seat), 50 GB shortfall -> needs 1 extra seat (5 seats = $120 tie) -> Add seats stays primary.
    h.purchased = 4;
    h.storageLimit = 400_000_000_000;
    const smallShortfall = {
      requestedBytes: 50_000_000_000,
      filename: "clip.mp4",
      usedBytes: 400_000_000_000,
      limitBytes: 400_000_000_000,
    };
    const second = renderWithI18n(<StorageLimitNotice refusal={smallShortfall} onDismiss={() => {}} />);
    const secondButtons = screen
      .getAllByRole("button")
      .map((btn) => btn.textContent?.trim())
      .filter((text) => text === "Upgrade to Scale" || text === "Add seats");
    expect(secondButtons).toEqual(["Add seats", "Upgrade to Scale"]);
    second.unmount();

    // Case 2b: Same 4 seats (400 GB), 150 GB shortfall -> needs 2 extra seats (6 seats = $144 > $120) -> Scale becomes primary.
    const multiSeatShortfall = {
      requestedBytes: 150_000_000_000,
      filename: "dataset.tar",
      usedBytes: 400_000_000_000,
      limitBytes: 400_000_000_000,
    };
    renderWithI18n(<StorageLimitNotice refusal={multiSeatShortfall} onDismiss={() => {}} />);
    const thirdButtons = screen
      .getAllByRole("button")
      .map((btn) => btn.textContent?.trim())
      .filter((text) => text === "Upgrade to Scale" || text === "Add seats");
    expect(thirdButtons).toEqual(["Upgrade to Scale", "Add seats"]);
  });

  it("compares two seats, including the new bytes, and only offers a plan that fits", () => {
    h.canStartTrial = true;
    const large = { ...refusal, usedBytes: 24_000_000_000, requestedBytes: 15_000_000 };
    renderWithI18n(<StorageLimitNotice refusal={large} onDismiss={vi.fn()} />);
    expect(screen.getByText("4.015 GB short")).toBeTruthy();
    expect(screen.getByText("200 GB")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Try Business free for 14 days" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Upgrade to Pro" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Business" }));
    expect(h.push).toHaveBeenCalledWith(expect.stringContaining("upgrade=business&storage_upload="));
    expect(h.push.mock.calls[0]![0]).not.toContain(large.filename);
  });

  it("keeps Pro when the upload exactly fills its capacity", () => {
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, usedBytes: 20e9 - 2 }} onDismiss={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Upgrade to Pro" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Upgrade to Business" })).toBeNull();
  });

  it("does not offer a trial when only the paid reservation fits", () => {
    h.canStartTrial = true;
    h.trialBytes = 100_000_000_000;
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, usedBytes: h.trialBytes }} onDismiss={vi.fn()} />);
    expect(screen.queryByRole("button", { name: /Try .*free/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Upgrade to Business" })).toBeTruthy();
  });

  it.each([
    ["unknown usage", { usedBytes: null }],
    ["missing size", { requestedBytes: undefined }],
    ["both too small", { usedBytes: 200_000_000_000 }],
    ["old cloud", {}],
  ] as const)("keeps plan selection manual for %s", (scenario, overrides) => {
    h.projection = scenario !== "old cloud";
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, ...overrides }} onDismiss={vi.fn()} />);
    expect(screen.getByRole("button", { name: "View plans" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Upgrade to/ })).toBeNull();
    expect(screen.getByRole("button", { name: "Free up space" })).toBeTruthy();
  });

  it.each([98, 99])("checks actual usage after cleanup before offering an explicit retry (%i)", (usedBytes) => {
    const file = new File(["xx"], "design-v3.fig");
    const onRetry = vi.fn();
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, file }} onRetry={onRetry} onDismiss={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Free up space" }));
    h.usage = { usedBytes, limitBytes: 100 };
    fireEvent.click(screen.getByRole("button", { name: "Confirm cleanup" }));
    expect(onRetry).not.toHaveBeenCalled();
    const retry = screen.queryByRole("button", { name: "Upload again" });
    if (usedBytes === 99) {
      expect(retry).toBeNull();
    } else {
      expect(screen.getByText(/Freed 25 B. 2 B available/)).toBeTruthy();
      fireEvent.click(retry!);
      expect(onRetry).toHaveBeenCalledWith(file);
    }
  });

  it("uses purchased seats for the Business storage increment and links to a quote", () => {
    h.role = "admin";
    h.plan = "business";
    h.purchased = 2;
    h.canAddSeats = true;
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, usedBytes: null }} onDismiss={() => {}} />);
    expect(screen.getByText(/Each paid seat adds 25 GB.*extra storage ends at renewal/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Add seats" }));
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&upgrade=seats");
  });

  it("only offers a Pro admin the Business upgrade, even when seats could be added", () => {
    h.plan = "pro";
    h.purchased = 2;
    h.canAddSeats = true;
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);
    expect(screen.getByText(/Existing attachments aren't affected/)).toBeTruthy();
    expect(screen.queryByText(/add seats/i)).toBeNull();
    expect(screen.queryByText(/each paid seat adds/i)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Business" }));
    expect(h.push).toHaveBeenCalledWith(expect.stringContaining("/acme/settings?tab=billing&upgrade=business&storage_upload="));
  });

  it("keeps the billing fallback when a Business subscription cannot add seats", () => {
    h.plan = "business";
    h.purchased = 2;
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);
    expect(screen.queryByText(/Each paid seat/)).toBeNull();
    expect(screen.getByRole("button", { name: "Manage billing" })).toBeTruthy();
  });

  it("lets an admin free space in place, without leaving the composer (MUL-11338)", () => {
    h.role = "admin";
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Free up space" }));
    expect(screen.getByRole("dialog", { name: "Free up attachment storage in ws-1" })).toBeTruthy();
    expect(h.push).not.toHaveBeenCalled();
  });

  it("tells a member to ask an admin, with no upgrade button", () => {
    h.role = "member";
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

    expect(
      screen.getByText(
        "Attachment storage is full. Ask an admin for more storage.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Upgrade|Manage billing|View plans|Free up space/ })).toBeNull();
  });

  describe("when the workspace may still start its Business trial", () => {
    const file = new File(["xx"], "design-v3.fig");

    beforeEach(() => {
      h.canStartTrial = true;
    });

    it("offers the trial first, with Pro and cleanup beside it", () => {
      renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

      expect(screen.getByText(/Existing attachments aren't affected\. Try Business free for 14 days for more storage, with no card\./)).toBeTruthy();
      expect(screen.getByRole("button", { name: "Free up space" })).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Upgrade to Pro" }));
      expect(h.push).toHaveBeenCalledWith(expect.stringContaining("/acme/settings?tab=billing&upgrade=pro&storage_upload="));
      expect(h.startTrial).not.toHaveBeenCalled();
    });

    it("joins the trial sentence without a space after full-width punctuation", () => {
      renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />, { locale: "zh-Hans" });

      expect(screen.getByText(/不受影响。免费试用 Business 14 天/)).toBeTruthy();
    });

    it("starts the trial in place and uploads the refused file again on request", async () => {
      h.startTrial.mockResolvedValue({});
      const onDismiss = vi.fn();
      const onRetry = vi.fn();
      renderWithI18n(
        <StorageLimitNotice refusal={{ ...refusal, file }} onDismiss={onDismiss} onRetry={onRetry} />,
      );

      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      await screen.findByText("Your Business trial has started");
      expect(h.startTrial).toHaveBeenCalledWith("storage_limit");
      expect(h.push).not.toHaveBeenCalled();
      expect(screen.getByText("design-v3.fig isn't uploaded yet. You can upload it again now.")).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Upload again" }));
      expect(onDismiss).toHaveBeenCalledTimes(1);
      expect(onRetry).toHaveBeenCalledWith(file);
      expect(onDismiss.mock.invocationCallOrder[0]).toBeLessThan(onRetry.mock.invocationCallOrder[0]!);
    });

    it("asks for the file again when the composer cannot retry it", async () => {
      h.startTrial.mockResolvedValue({});
      renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, file }} onDismiss={() => {}} />);

      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      await screen.findByText("Add the file again to upload it.");
      expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();
    });

    it.each([
      ["one byte short", { usedBytes: 999_999_999, limitBytes: 1_000_000_000 }],
      ["unknown", null],
    ] as const)("keeps the refusal after a trial conflict when storage is %s", async (_, usage) => {
      h.startTrial.mockImplementation(async () => {
        h.canStartTrial = false;
        h.usage = usage;
        throw new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" });
      });
      renderWithI18n(
        <StorageLimitNotice refusal={{ ...refusal, file }} onDismiss={vi.fn()} onRetry={vi.fn()} />,
      );
      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      await screen.findByRole("button", { name: "Upgrade to Pro" });
      expect(screen.queryByText("Your Business trial has started")).toBeNull();
      expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();
      expect(screen.queryByRole("button", { name: "Try free for 14 days" })).toBeNull();
    });

    it("does not repeat a refused offer while the subscription summary is stale", async () => {
      h.startTrial.mockRejectedValue(new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" }));
      renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={vi.fn()} />);
      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));

      const plans = await screen.findByRole("button", { name: "View plans" });
      expect(screen.queryByRole("button", { name: "Try free for 14 days" })).toBeNull();
      fireEvent.click(plans);
      expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&from=storage_limit");
    });

    it("allows a retry without claiming trial success when another plan now fits the file", async () => {
      h.startTrial.mockImplementation(async () => {
        h.plan = "pro";
        h.canStartTrial = false;
        h.usage = { usedBytes: 1_000_000_000, limitBytes: 1_000_000_002 };
        throw new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" });
      });
      const retry = vi.fn();
      renderWithI18n(
        <StorageLimitNotice refusal={{ ...refusal, file }} onDismiss={vi.fn()} onRetry={retry} />,
      );
      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      const button = await screen.findByRole("button", { name: "Upload again" });
      expect(screen.queryByText("Your Business trial has started")).toBeNull();
      expect(screen.queryByText(/storage is full/i)).toBeNull();
      expect(screen.getByText("You have enough storage for this file")).toBeTruthy();
      expect(retry).not.toHaveBeenCalled();
      fireEvent.click(button);
      expect(retry).toHaveBeenCalledWith(file);
    });

    it("ignores pre-conflict usage and keeps the confirmed retry during later refreshes", async () => {
      h.startTrial.mockRejectedValue(new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" }));
      h.usage = { usedBytes: 0, limitBytes: 100 };
      h.usageUpdatedAt = Date.now() - 60_000;
      h.usageFetching = true;
      const props = { refusal: { ...refusal, file }, onDismiss: vi.fn(), onRetry: vi.fn() };
      const { rerender } = renderWithI18n(<StorageLimitNotice {...props} />);
      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      await screen.findByRole("button", { name: "View plans" });
      expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();

      h.usageUpdatedAt = Date.now();
      h.usageFetching = false;
      rerender(<StorageLimitNotice {...props} />);
      const retry = screen.getByRole("button", { name: "Upload again" });

      h.usageFetching = true;
      rerender(<StorageLimitNotice {...props} />);
      expect(screen.getByRole("button", { name: "Upload again" })).toBe(retry);
      expect(screen.queryByText(/storage is full/i)).toBeNull();

      h.usage = { usedBytes: 100, limitBytes: 100 };
      h.usageUpdatedAt = Date.now();
      h.usageFetching = false;
      rerender(<StorageLimitNotice {...props} />);
      expect(screen.queryByRole("button", { name: "Upload again" })).toBeNull();
      expect(screen.getByText(/storage is full/i)).toBeTruthy();
    });

    it("keeps the refusal when the trial does not start", async () => {
      h.startTrial.mockRejectedValue(new Error("network"));
      renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={() => {}} />);

      fireEvent.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      await waitFor(() => expect(h.toastError).toHaveBeenCalledWith("Couldn't start the trial. Try again."));
      expect(screen.queryByText("Your Business trial has started")).toBeNull();
      expect(screen.getByText("design-v3.fig wasn't uploaded")).toBeTruthy();
    });
  });

  it("names a refused sub-issue copy instead of a file", () => {
    renderWithI18n(<StorageLimitNotice refusal={{ ...refusal, kind: "copy" }} onDismiss={() => {}} />);
    expect(screen.getByText("The sub-issue wasn't created: its source attachments couldn't be copied")).toBeTruthy();
  });

  it("dismisses", () => {
    const onDismiss = vi.fn();
    renderWithI18n(<StorageLimitNotice refusal={refusal} onDismiss={onDismiss} />);
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });
});

describe("storageLimitRefusal", () => {
  it("is null for any other upload failure", () => {
    expect(storageLimitRefusal(new ApiError("too big", 413, "Too Large", {}), "a.png")).toBeNull();
    expect(storageLimitRefusal(storageError(), "a.png")).toEqual({
      filename: "a.png",
      requestedBytes: 2,
      usedBytes: 1_000_000_000,
      limitBytes: 1_000_000_000,
    });
  });

  it("keeps the refused file for a retry", () => {
    const file = new File(["x"], "a.png");
    expect(storageLimitRefusal(storageError(), "a.png", file)?.file).toBe(file);
  });
});

describe("useStorageLimitToast", () => {
  beforeEach(() => {
    h.toastError.mockReset();
    h.role = "owner";
    h.plan = "free";
    h.workspace = { id: "ws-1", slug: "acme", name: "Acme Labs" };
  });

  function seededClient() {
    const client = new QueryClient();
    client.setQueryData(["workspaces", "list"], [h.workspace]);
    client.setQueryData(["workspaces", "ws-1", "members"], [{ user_id: "u1", role: h.role }]);
    client.setQueryData(["workspace-subscriptions", "ws-1", "summary"], summary());
    return client;
  }

  function wrap(client: QueryClient = new QueryClient()) {
    function Wrapper({ children }: { children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>
          <I18nProvider locale="en" resources={getTestResources("en")}>
            {children}
          </I18nProvider>
        </QueryClientProvider>
      );
    }
    return Wrapper;
  }

  it("toasts a storage refusal with the admin's action and leaves other failures to the caller", async () => {
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(seededClient()) });
    expect(result.current(new Error("network"), "a.png")).toBe(false);

    expect(result.current(storageError(), "a.png")).toBe(true);
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith(
      "a.png wasn't uploaded",
      expect.objectContaining({
        description: "Attachment storage is full (1 GB / 1 GB). Existing attachments aren't affected.",
        action: expect.objectContaining({ label: "Upgrade to Pro" }),
        cancel: expect.objectContaining({ label: "Free up space" }),
      }),
    );
    // The second button opens the storage cleanup on the billing page.
    const options = h.toastError.mock.calls[0]![1] as { cancel: { onClick: () => void } };
    options.cancel.onClick();
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&cleanup=storage");
  });

  it("offers the same Business storage guidance outside the editor", async () => {
    h.plan = "business";
    h.purchased = 2;
    h.canAddSeats = true;
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(seededClient()) });
    result.current(storageError(), "a.png");
    await waitFor(() => expect(h.toastError).toHaveBeenCalledWith(
      "a.png wasn't uploaded",
      expect.objectContaining({
        description: expect.stringContaining("Each paid seat adds 25 GB"),
        action: expect.objectContaining({ label: "Add seats" }),
      }),
    ));
  });

  it("prefers Upgrade to Scale in the toast when adding required Business seats exceeds Scale", async () => {
    h.plan = "business";
    h.purchased = 5;
    h.storageLimit = 500_000_000_000;
    h.canAddSeats = true;
    h.changePlan = true;
    h.scaleBytes = 1_000_000_000_000;
    const client = seededClient();
    client.setQueryData(["workspace-subscriptions", "ws-1", "prices"], {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    });
    const fullError = new ApiError("full", 403, "Forbidden", {
      code: "storage_limit_reached",
      requested_bytes: 1_000_000,
      used_bytes: 500_000_000_000,
      limit_bytes: 500_000_000_000,
    });
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(client) });
    result.current(fullError, "archive.zip");
    await waitFor(() =>
      expect(h.toastError).toHaveBeenCalledWith(
        "archive.zip wasn't uploaded",
        expect.objectContaining({
          action: expect.objectContaining({ label: "Upgrade to Scale" }),
        }),
      ),
    );
    const options = h.toastError.mock.calls[0]![1] as { action: { onClick: () => void } };
    options.action.onClick();
    expect(h.push).toHaveBeenCalledWith(expect.stringContaining("upgrade=scale&storage_upload="));
  });

  it("defers storage upload token creation until click so concurrent toasts preserve each file for Free -> Pro and Business -> Scale", async () => {
    const extractToken = (href: string) => new URL(href, "https://app.test").searchParams.get("storage_upload") ?? "";

    // Free -> Pro: two concurrent refusals create two toasts; clicking each recovers its own file.
    const freeClient = seededClient();
    const { result: freeToast, unmount } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(freeClient) });
    freeToast.current(storageError(), "first.png");
    freeToast.current(storageError(), "second.png");
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(2));

    const firstFree = h.toastError.mock.calls[0]![1] as { action: { onClick: () => void } };
    const secondFree = h.toastError.mock.calls[1]![1] as { action: { onClick: () => void } };

    firstFree.action.onClick();
    const firstFreeHref = h.push.mock.lastCall![0] as string;
    expect(readStorageUpload(extractToken(firstFreeHref), "ws-1", "pro")?.filename).toBe("first.png");

    secondFree.action.onClick();
    const secondFreeHref = h.push.mock.lastCall![0] as string;
    expect(readStorageUpload(extractToken(secondFreeHref), "ws-1", "pro")?.filename).toBe("second.png");
    unmount();

    // Business -> Scale (Scale preferred): two concurrent refusals both preserve their own upload on click.
    h.toastError.mockReset();
    h.push.mockReset();
    h.plan = "business";
    h.purchased = 5;
    h.storageLimit = 500_000_000_000;
    h.canAddSeats = true;
    h.changePlan = true;
    h.scaleBytes = 1_000_000_000_000;
    const businessClient = seededClient();
    businessClient.setQueryData(["workspace-subscriptions", "ws-1", "prices"], {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    });
    const fullError = (bytes: number) =>
      new ApiError("full", 403, "Forbidden", {
        code: "storage_limit_reached",
        requested_bytes: bytes,
        used_bytes: 500_000_000_000,
        limit_bytes: 500_000_000_000,
      });

    const { result: businessToast } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(businessClient) });
    businessToast.current(fullError(1_000_000), "first.zip");
    businessToast.current(fullError(2_000_000), "second.zip");
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(2));

    const firstBiz = h.toastError.mock.calls[0]![1] as { action: { onClick: () => void } };
    const secondBiz = h.toastError.mock.calls[1]![1] as { action: { onClick: () => void } };

    firstBiz.action.onClick();
    const firstBizHref = h.push.mock.lastCall![0] as string;
    expect(readStorageUpload(extractToken(firstBizHref), "ws-1", "scale")).toMatchObject({
      filename: "first.zip",
      bytes: 1_000_000,
    });

    secondBiz.action.onClick();
    const secondBizHref = h.push.mock.lastCall![0] as string;
    expect(readStorageUpload(extractToken(secondBizHref), "ws-1", "scale")).toMatchObject({
      filename: "second.zip",
      bytes: 2_000_000,
    });
  });

  it("sends a Free admin who may start the trial to Billing, where the trial card comes first", async () => {
    h.canStartTrial = true;
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(seededClient()) });
    result.current(storageError(), "a.png");
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    const options = h.toastError.mock.calls[0]![1] as { description: string; action: { label: string; onClick: () => void } };
    expect(options.description).toContain("Try Business free for 14 days for more storage");
    expect(options.action.label).toBe("Try free for 14 days");
    options.action.onClick();
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&from=storage_limit");
  });

  it("gives a member the ask-an-admin copy without an action", async () => {
    h.role = "member";
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap(seededClient()) });
    result.current(storageError(), "a.png");
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith(
      "a.png wasn't uploaded",
      expect.objectContaining({
        description:
          "Attachment storage is full. Ask an admin for more storage.",
        action: undefined,
        cancel: undefined,
      }),
    );
  });

  it("reports a refusal outside a workspace with the member copy", async () => {
    h.workspace = null;
    const { result } = renderHook(() => useStorageLimitToast(), { wrapper: wrap() });
    expect(result.current(storageError(), "a.png")).toBe(true);
    await waitFor(() => expect(h.toastError).toHaveBeenCalledTimes(1));
    expect(h.toastError).toHaveBeenCalledWith("a.png wasn't uploaded", expect.objectContaining({ action: undefined }));
  });
});
