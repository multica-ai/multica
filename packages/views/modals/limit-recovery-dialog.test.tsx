import { useState } from "react";
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { useModalStore } from "@multica/core/modals";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import enCommon from "../locales/en/common.json";
import enModals from "../locales/en/modals.json";

interface AvailableActions {
  checkout: boolean;
  portal: boolean;
  purchaseSeats: boolean;
  changePlan?: boolean;
  purchaseAutopilotRuns?: boolean;
}

interface SummaryFixture {
  availableActions: AvailableActions;
  entitlement?: { plan: string };
  autopilotAddon?: { purchasedRuns: number } | null;
  trial?: { state: string } | null;
}

const mockPush = vi.hoisted(() => vi.fn());
const mockCreatePortal = vi.hoisted(() => vi.fn());
const mockOpenExternal = vi.hoisted(() => vi.fn());
const mockSummaryQuery = vi.hoisted(() => vi.fn());
const featureState = vi.hoisted(() => ({ billingEnabled: true }));
const workspaceState = vi.hoisted(() => ({ id: "ws-test" }));
const summaryState = vi.hoisted(() => ({
  value: null as null | SummaryFixture,
  error: null as Error | null,
  pending: null as Promise<SummaryFixture | null> | null,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => workspaceState.id,
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    settings: () => `/${workspaceState.id}/settings`,
  }),
}));

vi.mock("@multica/core/config", () => ({
  useFeatureEnabled: () => featureState.billingEnabled,
}));

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: mockPush }),
}));

vi.mock("../platform", () => ({
  openExternal: mockOpenExternal,
}));

vi.mock("@multica/core/billing", () => ({
  workspaceSubscriptionSummaryOptions: (wsId: string) => ({
    queryKey: ["workspace-subscriptions", wsId, "summary"],
    queryFn: mockSummaryQuery,
  }),
  useCreateWorkspaceSubscriptionPortal: () => ({
    mutateAsync: mockCreatePortal,
  }),
}));

vi.mock("../billing/autopilot-addon-dialog", () => ({
  AutopilotAddonDialog: ({ open }: { open: boolean }) =>
    open ? <div role="dialog" aria-label="Buy more autopilot runs" /> : null,
}));

import { LimitRecoveryDialog } from "./limit-recovery-dialog";
import { useLimitRecoveryPrompt } from "./use-limit-recovery-prompt";

const TEST_RESOURCES = {
  en: { common: enCommon, modals: enModals },
};

const actions = (
  overrides: Partial<AvailableActions> = {},
): AvailableActions => ({
  checkout: false,
  portal: false,
  purchaseSeats: false,
  ...overrides,
});

function PromptHarness() {
  const showPrompt = useLimitRecoveryPrompt("autopilot_quota");
  return (
    <>
      <button type="button" onClick={showPrompt}>
        Show recovery
      </button>
      <LimitRecoveryDialog />
    </>
  );
}

function LayeredPromptHarness() {
  const [underlyingOpen, setUnderlyingOpen] = useState(true);
  const showPrompt = useLimitRecoveryPrompt("autopilot_quota");

  return (
    <>
      <Dialog open={underlyingOpen} onOpenChange={setUnderlyingOpen}>
        <DialogContent showCloseButton={false}>
          <DialogTitle>Underlying dialog</DialogTitle>
          <DialogDescription>It stays open below recovery.</DialogDescription>
          <button type="button" onClick={showPrompt}>
            Show recovery
          </button>
        </DialogContent>
      </Dialog>
      <LimitRecoveryDialog />
    </>
  );
}

function promptTree(client: QueryClient, layered = false) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={client}>
        {layered ? <LayeredPromptHarness /> : <PromptHarness />}
      </QueryClientProvider>
    </I18nProvider>
  );
}

function renderPrompt({ layered = false }: { layered?: boolean } = {}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: 1 } },
  });
  const view = render(promptTree(client, layered));
  return { client, ...view };
}

async function openPrompt() {
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Show recovery" }));
  return user;
}

function queryRecoveryDialog() {
  return screen.queryByRole("dialog", {
    name: "This workspace has reached its autopilot run limit",
  });
}

describe("LimitRecoveryDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    featureState.billingEnabled = true;
    workspaceState.id = "ws-test";
    summaryState.value = null;
    summaryState.error = null;
    summaryState.pending = null;
    useModalStore.setState({
      modal: null,
      data: null,
      limitRecoveryWorkspaceId: null,
      limitRecoveryReason: "autopilot_quota",
    });
    mockSummaryQuery.mockImplementation(async () => {
      if (summaryState.pending) return summaryState.pending;
      if (summaryState.error) throw summaryState.error;
      return summaryState.value;
    });
    mockCreatePortal.mockResolvedValue({
      url: "https://billing.example/portal",
    });
  });

  afterEach(() => {
    cleanup();
    useModalStore.setState({
      modal: null,
      data: null,
      limitRecoveryWorkspaceId: null,
      limitRecoveryReason: "autopilot_quota",
    });
  });

  it("opens immediately as a centered recovery dialog with one close action", async () => {
    summaryState.pending = new Promise<{
      availableActions: AvailableActions;
    } | null>(() => undefined);
    renderPrompt();

    await openPrompt();

    expect(queryRecoveryDialog()).toBeInTheDocument();
    expect(
      screen.getByText(
        "Checking the billing actions available for this workspace...",
      ),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Close" })).toHaveLength(1);
  });

  it("opens and dismisses through the modal store", async () => {
    summaryState.value = { availableActions: actions({ checkout: true }) };
    renderPrompt();

    act(() => {
      useModalStore
        .getState()
        .showLimitRecovery("ws-test", "autopilot_quota");
    });

    expect(
      await screen.findByRole("dialog", {
        name: "This workspace has reached its autopilot run limit",
      }),
    ).toBeInTheDocument();
    expect(
      await screen.findByText(
        "Upgrade to Pro to raise the monthly limit and restore autopilot runs, or wait for the allowance to reset.",
      ),
    ).toBeInTheDocument();

    act(() => useModalStore.getState().dismissLimitRecovery());
    await waitFor(() => {
      expect(
        screen.queryByRole("dialog", {
          name: "This workspace has reached its autopilot run limit",
        }),
      ).not.toBeInTheDocument();
    });
  });

  it("closes only recovery when Escape is pressed above another dialog", async () => {
    summaryState.value = { availableActions: actions({ checkout: true }) };
    renderPrompt({ layered: true });
    const user = await openPrompt();

    await waitFor(() =>
      expect(queryRecoveryDialog()).toContainElement(document.activeElement as HTMLElement | null),
    );
    await user.keyboard("{Escape}");

    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());
    expect(
      screen.getByRole("dialog", { name: "Underlying dialog" }),
    ).toBeInTheDocument();
  });

  it("closes only recovery when its backdrop is pressed", async () => {
    summaryState.value = { availableActions: actions({ checkout: true }) };
    renderPrompt({ layered: true });
    const user = await openPrompt();
    const overlays = document.querySelectorAll<HTMLElement>(
      '[data-slot="dialog-overlay"]',
    );

    expect(overlays).toHaveLength(2);
    await user.click(overlays[overlays.length - 1]!);

    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());
    expect(
      screen.getByRole("dialog", { name: "Underlying dialog" }),
    ).toBeInTheDocument();
  });

  it("stays dismissed when the Cloud response arrives later", async () => {
    let resolveSummary!: (
      value: { availableActions: AvailableActions } | null,
    ) => void;
    summaryState.pending = new Promise((resolve) => {
      resolveSummary = resolve;
    });
    renderPrompt();
    const user = await openPrompt();

    await user.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());

    await act(async () => {
      resolveSummary({ availableActions: actions({ checkout: true }) });
      await summaryState.pending;
    });

    expect(queryRecoveryDialog()).not.toBeInTheDocument();
  });

  it("dismisses recovery instead of carrying it into another workspace", async () => {
    summaryState.value = { availableActions: actions({ checkout: true }) };
    const { client, rerender } = renderPrompt();
    await openPrompt();

    workspaceState.id = "ws-other";
    rerender(promptTree(client));

    await waitFor(() => {
      expect(
        useModalStore.getState().limitRecoveryWorkspaceId,
      ).toBeNull();
    });
    expect(queryRecoveryDialog()).not.toBeInTheDocument();
  });

  it("offers Upgrade to Pro only when Cloud authorizes checkout", async () => {
    summaryState.value = { availableActions: actions({ checkout: true }) };
    renderPrompt();
    const user = await openPrompt();

    await user.click(
      await screen.findByRole("button", { name: "Upgrade to Pro" }),
    );

    expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=billing");
    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());
  });

  it("tells a trial manager that subscribing resumes runs, not to upgrade to Pro", async () => {
    summaryState.value = {
      availableActions: actions({ checkout: true }),
      trial: { state: "active" },
    };
    renderPrompt();
    const user = await openPrompt();

    expect(
      await screen.findByText(
        "Subscribing restarts this month's allowance, so autopilot runs resume right away. Or wait for the allowance to reset.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Upgrade to Pro" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Upgrade to Business" }));
    expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=billing");
  });

  it("asks a trial member's admin to subscribe", async () => {
    summaryState.value = { availableActions: actions(), trial: { state: "active" } };
    renderPrompt();
    await openPrompt();

    expect(
      await screen.findByText(
        "Ask a workspace owner or admin to subscribe — that restarts this month's allowance. Or wait for the allowance to reset.",
      ),
    ).toBeInTheDocument();
  });

  it("opens Billing Portal for a past-due manager authorized for portal", async () => {
    summaryState.value = { availableActions: actions({ portal: true }) };
    renderPrompt();
    const user = await openPrompt();

    await user.click(
      await screen.findByRole("button", { name: "Open Billing Portal" }),
    );

    await waitFor(() => expect(mockCreatePortal).toHaveBeenCalledTimes(1));
    expect(mockCreatePortal.mock.calls[0]?.[0]).toMatch(
      /^limit-recovery-portal-ws-test-/,
    );
    await waitFor(() => {
      expect(mockOpenExternal).toHaveBeenCalledWith(
        "https://billing.example/portal",
        { webTarget: "same-tab" },
      );
    });
    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());
  });

  it("keeps a Billing recovery action when Portal cannot be opened", async () => {
    summaryState.value = { availableActions: actions({ portal: true }) };
    mockCreatePortal.mockRejectedValue(new Error("portal unavailable"));
    renderPrompt();
    const user = await openPrompt();

    await user.click(
      await screen.findByRole("button", { name: "Open Billing Portal" }),
    );

    expect(
      await screen.findByRole("button", { name: "View Billing" }),
    ).toBeInTheDocument();
    expect(queryRecoveryDialog()).toBeInTheDocument();
  });

  it("asks for an administrator only when Cloud authorizes no management action", async () => {
    summaryState.value = { availableActions: actions() };
    renderPrompt();
    await openPrompt();

    expect(
      await screen.findByText(
        "Ask a workspace owner or admin to upgrade the plan, or wait for the allowance to reset.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", {
        name: /Upgrade|Billing Portal|View Billing/,
      }),
    ).not.toBeInTheDocument();
  });

  it("keeps another Cloud-authorized management action reachable in Billing", async () => {
    summaryState.value = {
      availableActions: actions({ purchaseSeats: true }),
    };
    renderPrompt();
    await openPrompt();

    expect(
      await screen.findByRole("button", { name: "View Billing" }),
    ).toBeInTheDocument();
  });

  it("uses one background attempt and keeps Billing as the recovery path", async () => {
    summaryState.error = new Error("cloud unavailable");
    renderPrompt();
    await openPrompt();

    expect(
      await screen.findByRole("button", { name: "View Billing" }),
    ).toBeInTheDocument();
    expect(mockSummaryQuery).toHaveBeenCalledTimes(1);
  });

  it("does not expose a dead Billing link when the Billing surface is disabled", async () => {
    featureState.billingEnabled = false;
    renderPrompt();
    await openPrompt();

    expect(
      screen.getByText(
        "Wait for the current allowance to reset, or contact your workspace administrator.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "View Billing" }),
    ).not.toBeInTheDocument();
    expect(mockSummaryQuery).not.toHaveBeenCalled();
  });

  it("offers Pro managers more runs first and Business as the alternative", async () => {
    summaryState.value = {
      availableActions: actions({
        portal: true,
        purchaseSeats: true,
        changePlan: true,
        purchaseAutopilotRuns: true,
      }),
      entitlement: { plan: "pro" },
      autopilotAddon: { purchasedRuns: 0 },
    };
    renderPrompt();
    const user = await openPrompt();

    expect(
      await screen.findByText(
        "Buy more runs to restore autopilot runs this month, or wait for the allowance to reset.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Open Billing Portal" }),
    ).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Upgrade to Business" }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Buy more runs" }));
    await waitFor(() => expect(queryRecoveryDialog()).not.toBeInTheDocument());
    expect(
      screen.getByRole("dialog", { name: "Buy more autopilot runs" }),
    ).toBeInTheDocument();
  });

  it("offers Business managers more runs without another upgrade", async () => {
    summaryState.value = {
      availableActions: actions({
        portal: true,
        changePlan: true,
        purchaseAutopilotRuns: true,
      }),
      entitlement: { plan: "business" },
      autopilotAddon: { purchasedRuns: 1000 },
    };
    renderPrompt();
    await openPrompt();

    expect(
      await screen.findByRole("button", { name: "Buy more runs" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Upgrade to Business" }),
    ).not.toBeInTheDocument();
  });

  it.each([
    [
      "pro",
      "Ask a workspace owner or admin to buy more runs or upgrade the plan, or wait for the allowance to reset.",
    ],
    [
      "business",
      "Ask a workspace owner or admin to buy more runs, or wait for the allowance to reset.",
    ],
  ])("tells a %s member what to ask an admin for, without a payment action", async (plan, text) => {
    summaryState.value = {
      availableActions: actions(),
      entitlement: { plan },
      autopilotAddon: { purchasedRuns: 0 },
    };
    renderPrompt();
    await openPrompt();

    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Buy|Upgrade|Billing/ }),
    ).not.toBeInTheDocument();
  });
});
