// @vitest-environment jsdom

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Toaster } from "sonner";
import type { AgentRuntime, RuntimeRateLimits } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import enCommon from "../../locales/en/common.json";
import enRuntimes from "../../locales/en/runtimes.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

const TEST_RESOURCES = { en: { common: enCommon, runtimes: enRuntimes } };

const mocks = vi.hoisted(() => ({
  listRuntimes: vi.fn(),
  listRuntimeRateLimits: vi.fn(),
  getIssueViewPreference: vi.fn(),
  putIssueViewPreference: vi.fn(),
  push: vi.fn(),
  userId: "user-me" as string | null,
  role: "member" as "owner" | "admin" | "member" | "guest" | null,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listRuntimes: mocks.listRuntimes,
    listRuntimeRateLimits: mocks.listRuntimeRateLimits,
    getIssueViewPreference: mocks.getIssueViewPreference,
    putIssueViewPreference: mocks.putIssueViewPreference,
  },
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: mocks.userId,
    role: mocks.role,
    member: mocks.role ? { user_id: mocks.userId, role: mocks.role } : null,
    isLoading: mocks.role === null,
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    runtimes: () => "/acme/runtimes",
    runtimeDetail: (id: string) => `/acme/runtimes/${id}`,
    runtimeSettings: (machineId: string, runtimeId: string) =>
      `/acme/runtimes/${encodeURIComponent(machineId)}/runtime/${encodeURIComponent(runtimeId)}`,
  }),
}));

vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));

import {
  RuntimeQuotaStatus,
  applyRuntimeQuotaVisibility,
  partitionRuntimeQuotas,
} from "./runtime-quota-popover";

const NOW = Date.parse("2026-12-18T02:00:00Z");

function makeRuntime(overrides: Partial<AgentRuntime>): AgentRuntime {
  return {
    id: "rt-1",
    workspace_id: "ws-1",
    daemon_id: "d-1",
    name: "Claude Code (MacBook Pro)",
    runtime_mode: "local",
    provider: "claude",
    launch_header: "",
    status: "online",
    device_info: "MacBook Pro · macOS",
    metadata: {},
    owner_id: "user-me",
    visibility: "private",
    last_seen_at: new Date(NOW - 30_000).toISOString(),
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-18T01:59:30Z",
    ...overrides,
  };
}

function makeSnapshot(
  usedPercent: number,
  status: "" | "allowed" | "warning" | "rejected" = "allowed",
  extra: Partial<RuntimeRateLimits> = {},
): RuntimeRateLimits {
  return {
    plan_type: "pro",
    status,
    windows: [
      {
        kind: "session",
        used_percent: usedPercent,
        window_minutes: 300,
        resets_at: new Date(NOW + 2 * 60 * 60_000).toISOString(),
        status,
      },
    ],
    observed_at: new Date(NOW - 60_000).toISOString(),
    ...extra,
  };
}

function Wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const nav: NavigationAdapter = {
    push: mocks.push,
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => p,
  };
  return (
    <QueryClientProvider client={client}>
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <NavigationProvider value={nav}>
            {children}
            <Toaster />
          </NavigationProvider>
        </I18nProvider>
      </TooltipProvider>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  mocks.listRuntimes.mockReset();
  mocks.listRuntimeRateLimits.mockReset();
  let storedPref = {
    scope_type: "runtime_quota",
    scope_id: "user-me",
    prefs: { hidden: [], order: [], hidden_runtime_ids: [] as string[] },
    updated_at: "2026-12-18T01:00:00Z",
  };
  mocks.getIssueViewPreference.mockReset().mockImplementation(async () => storedPref);
  mocks.putIssueViewPreference.mockReset().mockImplementation(async (data: { prefs: Record<string, unknown> }) => {
    storedPref = {
      scope_type: "runtime_quota",
      scope_id: "user-me",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [], ...data.prefs },
      updated_at: "2026-12-18T02:00:00Z",
    };
    return storedPref;
  });
  mocks.push.mockReset();
  mocks.userId = "user-me";
  mocks.role = "member";
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("RuntimeQuotaStatus", () => {
  it("renders nothing when no runtime has rate-limit data", async () => {
    mocks.listRuntimes.mockResolvedValue([makeRuntime({ id: "rt-1" })]);
    mocks.listRuntimeRateLimits.mockResolvedValue({ rate_limits: {} });

    const { container } = render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    await vi.waitFor(() => expect(mocks.listRuntimeRateLimits).toHaveBeenCalled());
    expect(container.querySelector('[data-slot="runtime-quota-trigger"]')).toBeNull();
    expect(screen.queryByRole("button", { name: "Runtime quota" })).not.toBeInTheDocument();
  });

  it("stays a quiet monochrome icon button with zero proactive alert text even when a bucket hits its limit", async () => {
    const myAntigravity = makeRuntime({
      id: "rt-agy",
      name: "Antigravity (dev-box)",
      provider: "antigravity",
    });
    const myCodex = makeRuntime({
      id: "rt-codex",
      name: "Codex (dev-box)",
      provider: "codex",
    });

    mocks.listRuntimes.mockResolvedValue([myAntigravity, myCodex]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-agy": {
          plan_type: "",
          status: "rejected",
          observed_at: new Date(NOW - 60_000).toISOString(),
          windows: [
            {
              kind: "session",
              label: "Gemini Models · Five Hour",
              used_percent: 3,
              window_minutes: 300,
              resets_at: new Date(NOW + 135 * 60_000).toISOString(),
              status: "allowed",
            },
            {
              kind: "other",
              label: "Claude and GPT models",
              used_percent: 100,
              window_minutes: 10080,
              resets_at: new Date(NOW + 4 * 24 * 60 * 60_000).toISOString(),
              status: "rejected",
            },
            {
              kind: "weekly",
              label: "Gemini Models · Weekly Limit",
              used_percent: 71,
              window_minutes: 10080,
              resets_at: new Date(NOW + 28 * 60 * 60_000).toISOString(),
              status: "warning",
            },
          ],
        },
        "rt-codex": makeSnapshot(26, "allowed", {
          credits: { has_credits: false, unlimited: false, balance: "" },
        }),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const trigger = await screen.findByRole("button", { name: "Runtime quota" });
    // Strictly icon-only monochrome trigger: no provider name, no percentage, no alert dot.
    expect(trigger.textContent).toBe("");
    expect(trigger.querySelector(".bg-destructive, .bg-warning")).toBeNull();

    // Open popover: single-group header (no lone 1-tab switcher).
    fireEvent.click(trigger);
    expect(await screen.findByText("Runtime quota")).toBeInTheDocument();
    expect(screen.getByText("2 online")).toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();

    // Multi-pool windows are grouped cleanly by pool with normalized labels.
    const meters = screen.getAllByRole("meter");
    expect(meters.map((m) => m.getAttribute("aria-label"))).toEqual([
      "Gemini · 5h",
      "Gemini · Week",
      "Claude / GPT",
      "5-hour session",
    ]);

    // On-pace 29% remaining stays calm (no false warning tone).
    expect(screen.getByText("29% left")).not.toHaveClass("text-warning");

    // Exhausted row shows Limit reached without redundant "Resumes after the reset".
    expect(screen.getByText("Limit reached")).toHaveClass("text-destructive");
    expect(screen.queryByText(/Resumes after/)).not.toBeInTheDocument();

    // Empty Codex credits ("None") are hidden.
    expect(screen.queryByText("Credits")).not.toBeInTheDocument();
    expect(screen.queryByText("None")).not.toBeInTheDocument();

    // Footer shows quiet consolidated sync timestamp.
    expect(screen.getByText("Synced 1m ago")).toBeInTheDocument();
  });

  it("shows My online / Others tabs only when offline or shared runtimes exist", async () => {
    const myOnline = makeRuntime({ id: "rt-mine-on", name: "Claude Code (MacBook)", provider: "claude" });
    const myOffline = makeRuntime({
      id: "rt-mine-off",
      name: "Claude Code (BuildBox)",
      provider: "claude",
      status: "offline",
      last_seen_at: new Date(NOW - 2 * 60 * 60_000).toISOString(),
    });
    const shared = makeRuntime({
      id: "rt-shared",
      name: "Codex (Alex)",
      provider: "codex",
      owner_id: "user-alex",
      visibility: "public",
    });

    mocks.listRuntimes.mockResolvedValue([myOnline, myOffline, shared]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-mine-on": makeSnapshot(28),
        "rt-mine-off": makeSnapshot(85, "warning"),
        "rt-shared": makeSnapshot(96, "rejected"),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const trigger = await screen.findByRole("button", { name: "Runtime quota" });
    fireEvent.click(trigger);

    expect(await screen.findByRole("tab", { name: /My online/i })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("72% left")).toBeInTheDocument();
    expect(screen.queryByText("My offline runtimes")).not.toBeInTheDocument();

    // Switch to "Others": shows offline & shared groups.
    fireEvent.click(screen.getByRole("tab", { name: /Others/i }));
    expect(screen.getByText("My offline runtimes")).toBeInTheDocument();
    expect(screen.getByText("Shared with workspace")).toBeInTheDocument();

    // Clicking a runtime opens its runtime settings/detail route directly.
    fireEvent.click(screen.getByText("Codex"));
    expect(mocks.push).toHaveBeenCalledWith("/acme/runtimes/local%3Ad-1/runtime/rt-shared");
  });

  it("shows a concise pace warning inside the popover only when genuinely ahead of pace", async () => {
    const myClaude = makeRuntime({ id: "rt-claude", name: "Claude Code (MacBook)", provider: "claude" });
    mocks.listRuntimes.mockResolvedValue([myClaude]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        // 86% used with 3h 40m left out of 5h (27% elapsed, 59% ahead of pace).
        "rt-claude": {
          plan_type: "max",
          status: "warning",
          observed_at: new Date(NOW - 60_000).toISOString(),
          windows: [
            {
              kind: "session",
              used_percent: 86,
              window_minutes: 300,
              resets_at: new Date(NOW + 220 * 60_000).toISOString(),
              status: "warning",
            },
          ],
        },
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));
    expect(await screen.findByText("14% left")).toHaveClass("text-warning");
    expect(screen.getByText(/Ahead of pace · runs out in ~/i)).toBeInTheDocument();
  });

  it("reuses machine-list naming when a machine rename stamps the same custom_name on sibling runtimes", async () => {
    const claude = makeRuntime({
      id: "rt-claude",
      daemon_id: "d-studio",
      name: "Claude Code (Mac-Studio)",
      custom_name: "Studio",
      provider: "claude",
    });
    const codex = makeRuntime({
      id: "rt-codex",
      daemon_id: "d-studio",
      name: "Codex (Mac-Studio)",
      custom_name: "Studio",
      provider: "codex",
    });
    mocks.listRuntimes.mockResolvedValue([claude, codex]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-claude": makeSnapshot(25),
        "rt-codex": makeSnapshot(40),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));

    expect(await screen.findByText("Claude Code")).toBeInTheDocument();
    expect(screen.getByText("Codex")).toBeInTheDocument();
    expect(screen.getAllByText("· Studio")).toHaveLength(2);
  });

  it("does not query runtimes or rate limits for guests or while membership is unresolved", () => {
    mocks.role = "guest";
    const { unmount } = render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    expect(mocks.listRuntimes).not.toHaveBeenCalled();
    expect(mocks.listRuntimeRateLimits).not.toHaveBeenCalled();
    unmount();

    mocks.role = null;
    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    expect(mocks.listRuntimes).not.toHaveBeenCalled();
    expect(mocks.listRuntimeRateLimits).not.toHaveBeenCalled();
  });

  it("hides and restores a runtime with sibling button, touch visibility, aria-live announcement, and focus handoff", async () => {
    const winAgy = makeRuntime({
      id: "rt-ag-win",
      daemon_id: "d-win",
      name: "Antigravity (Win)",
      provider: "antigravity",
    });
    const macAgy = makeRuntime({
      id: "rt-ag-mac",
      daemon_id: "d-mac",
      name: "Antigravity (Mac)",
      provider: "antigravity",
    });
    mocks.listRuntimes.mockResolvedValue([winAgy, macAgy]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-ag-win": makeSnapshot(20),
        "rt-ag-mac": makeSnapshot(25),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));

    const hideButtons = await screen.findAllByRole("button", {
      name: "Hide this runtime's quota",
    });
    expect(hideButtons).toHaveLength(2);
    // Keep hide button visible on touch devices without hover capability.
    expect(hideButtons[0]).toHaveClass("[@media(hover:none)]:opacity-100");
    // Ensure hide button is a sibling of the navigation button, never nested.
    expect(hideButtons[0]!.closest("button")).toBe(hideButtons[0]);
    expect(hideButtons[0]!.parentElement?.querySelectorAll("button")).toHaveLength(2);

    fireEvent.click(hideButtons[0]!);

    const toggle = await screen.findByRole("button", { name: "1 hidden" });
    expect(screen.getByText("1 online")).toBeInTheDocument();
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).not.toHaveAttribute("aria-controls");
    expect(toggle.querySelector("svg")).not.toHaveClass("rotate-90");
    expect(toggle).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent(/Hidden "Antigravity/);
    expect(mocks.putIssueViewPreference).toHaveBeenCalledWith(
      expect.objectContaining({
        scope_type: "runtime_quota",
        prefs: { hidden_runtime_ids: [hideButtons[0]!.dataset.runtimeId] },
        changed_keys: ["hidden_runtime_ids"],
      }),
      undefined,
    );

    // Expand hidden section and restore the single hidden runtime.
    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    const controlledId = toggle.getAttribute("aria-controls");
    expect(controlledId).toBeTruthy();
    expect(document.getElementById(controlledId!)).toBeInTheDocument();
    expect(toggle.querySelector("svg")).toHaveClass("rotate-90");
    const restoreBtn = await screen.findByRole("button", { name: "Show" });
    fireEvent.click(restoreBtn);

    await waitFor(() => expect(screen.getByText("2 online")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /hidden/i })).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(/Restored "Antigravity/);
  });

  it("auto-switches tabs when hiding the last visible online entry, hides empty group headers, and allows hiding shared runtimes", async () => {
    const myOnline = makeRuntime({
      id: "rt-mine-on",
      daemon_id: "d-1",
      name: "Claude Code (Mac)",
      provider: "claude",
    });
    const shared = makeRuntime({
      id: "rt-shared",
      daemon_id: "d-2",
      name: "Codex (Alex)",
      provider: "codex",
      owner_id: "user-alex",
      visibility: "public",
    });
    mocks.listRuntimes.mockResolvedValue([myOnline, shared]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-mine-on": makeSnapshot(30),
        "rt-shared": makeSnapshot(50),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));
    expect(await screen.findByRole("tab", { name: /My online/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Hide this runtime's quota" }));

    // Automatically falls back to the single-header view showing only Shared.
    await waitFor(() => expect(screen.queryByRole("tab")).not.toBeInTheDocument());
    expect(screen.queryByText("My offline runtimes")).not.toBeInTheDocument();
    expect(screen.getByText("Shared with workspace")).toBeInTheDocument();
    expect(screen.queryByText(/online/i)).not.toBeInTheDocument();

    // Non-owner can hide the shared runtime too, reaching the anti-deadlock empty state.
    fireEvent.click(screen.getByRole("button", { name: "Hide this runtime's quota" }));
    expect(await screen.findByText("All runtimes hidden")).toBeInTheDocument();
    expect(
      screen.getByText("Quota checks and task scheduling are unaffected"),
    ).toBeInTheDocument();
    // Trigger remains mounted to prevent lockout.
    expect(screen.getByRole("button", { name: "Runtime quota" })).toBeInTheDocument();

    const restoreAllBtn = screen.getByRole("button", { name: "Show all" });
    expect(restoreAllBtn).toHaveFocus();
    fireEvent.click(restoreAllBtn);

    await waitFor(() =>
      expect(screen.getByRole("tab", { name: /My online/i })).toBeInTheDocument(),
    );
    expect(screen.getByRole("tab", { name: /Others/i })).toBeInTheDocument();
  });

  it("ignores stale or inaccessible runtime IDs when counting hidden entries", async () => {
    const rt = makeRuntime({ id: "rt-live", name: "Claude Code (Mac)", provider: "claude" });
    mocks.listRuntimes.mockResolvedValue([rt]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: { "rt-live": makeSnapshot(20) },
    });
    mocks.getIssueViewPreference.mockResolvedValue({
      scope_type: "runtime_quota",
      scope_id: "user-me",
      prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-deleted", "rt-no-access"] },
      updated_at: "2026-12-18T01:00:00Z",
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));

    expect(await screen.findByText("1 online")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /hidden/i })).not.toBeInTheDocument();

    const partitioned = partitionRuntimeQuotas(
      [rt],
      { "rt-live": makeSnapshot(20) },
      "user-me",
      NOW,
    );
    const filtered = applyRuntimeQuotaVisibility(
      partitioned,
      new Set(["rt-deleted", "rt-no-access"]),
    );
    expect(filtered.hiddenEntries).toHaveLength(0);
    expect(filtered.visibleCount).toBe(1);
    expect(filtered.totalBeforeHide).toBe(1);
  });

  it("rolls back UI and shows dedicated save-failed toast when hiding fails", async () => {
    const rt = makeRuntime({ id: "rt-live", name: "Claude Code (Mac)", provider: "claude" });
    mocks.listRuntimes.mockResolvedValue([rt]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: { "rt-live": makeSnapshot(20) },
    });
    mocks.putIssueViewPreference.mockRejectedValueOnce(new Error("network"));

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));
    const popover = await screen.findByRole("dialog");
    await within(popover).findByText("80% left");

    fireEvent.click(within(popover).getByRole("button", { name: "Hide this runtime's quota" }));

    expect(await screen.findByText("Couldn't save. Please try again.")).toBeInTheDocument();
    await waitFor(() => expect(within(popover).getByText("80% left")).toBeInTheDocument());
    expect(within(popover).queryByText("All runtimes hidden")).not.toBeInTheDocument();
  });

  it("switches to the restored entry's tab and focuses its hide button on cross-tab restore", async () => {
    const myOnline = makeRuntime({
      id: "rt-mine-on",
      daemon_id: "d-1",
      name: "Claude Code (Mac)",
      provider: "claude",
    });
    const shared = makeRuntime({
      id: "rt-shared",
      daemon_id: "d-2",
      name: "Codex (Alex)",
      provider: "codex",
      owner_id: "user-alex",
      visibility: "public",
    });
    let storedPref = {
      scope_type: "runtime_quota",
      scope_id: "user-me",
      prefs: { hidden: [], order: [], hidden_runtime_ids: ["rt-shared"] },
      updated_at: "2026-12-18T01:00:00Z",
    };
    mocks.getIssueViewPreference.mockImplementation(async () => storedPref);
    mocks.putIssueViewPreference.mockImplementation(async (data: { prefs: Record<string, unknown> }) => {
      storedPref = {
        scope_type: "runtime_quota",
        scope_id: "user-me",
        prefs: { hidden: [], order: [], hidden_runtime_ids: [], ...data.prefs },
        updated_at: "2026-12-18T02:00:00Z",
      };
      return storedPref;
    });
    mocks.listRuntimes.mockResolvedValue([myOnline, shared]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-mine-on": makeSnapshot(30),
        "rt-shared": makeSnapshot(50),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));
    const popover = await screen.findByRole("dialog");

    // Expand the hidden footer row while still on the My online view.
    const toggle = await within(popover).findByRole("button", { name: "1 hidden" });
    fireEvent.click(toggle);
    fireEvent.click(await within(popover).findByRole("button", { name: "Show" }));

    await waitFor(() =>
      expect(within(popover).getByRole("tab", { name: /Others/i })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    await waitFor(() => {
      const restoredHideBtn = popover.querySelector<HTMLElement>(
        '[data-action="hide-runtime-quota"][data-runtime-id="rt-shared"]',
      );
      expect(restoredHideBtn).toBeInTheDocument();
      expect(restoredHideBtn).toHaveFocus();
    });
  });

  it("restores focus to the card's hide button when a failed hide rolls back and unmounts the hidden toggle", async () => {
    const first = makeRuntime({
      id: "rt-1",
      daemon_id: "d-1",
      name: "Claude Code (Mac)",
      provider: "claude",
    });
    const second = makeRuntime({
      id: "rt-2",
      daemon_id: "d-2",
      name: "Codex (Mac)",
      provider: "codex",
    });
    let rejectPut!: (err: Error) => void;
    mocks.putIssueViewPreference.mockImplementationOnce(
      () =>
        new Promise((_resolve, reject) => {
          rejectPut = reject;
        }),
    );
    mocks.listRuntimes.mockResolvedValue([first, second]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-1": makeSnapshot(20),
        "rt-2": makeSnapshot(30),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    fireEvent.click(await screen.findByRole("button", { name: "Runtime quota" }));
    const popover = await screen.findByRole("dialog");

    const targetHideBtn = await waitFor(() => {
      const btn = popover.querySelector<HTMLElement>(
        '[data-action="hide-runtime-quota"][data-runtime-id="rt-1"]',
      );
      expect(btn).toBeInTheDocument();
      return btn!;
    });
    fireEvent.click(targetHideBtn);

    const toggle = await within(popover).findByRole("button", { name: "1 hidden" });
    expect(toggle).toHaveFocus();

    rejectPut(new Error("network"));

    expect(await screen.findByText("Couldn't save. Please try again.")).toBeInTheDocument();
    await waitFor(() =>
      expect(within(popover).queryByRole("button", { name: "1 hidden" })).not.toBeInTheDocument(),
    );
    await waitFor(() => {
      const restoredBtn = popover.querySelector<HTMLElement>(
        '[data-action="hide-runtime-quota"][data-runtime-id="rt-1"]',
      );
      expect(document.activeElement).not.toBe(document.body);
      expect(restoredBtn).toHaveFocus();
    });
  });
});
