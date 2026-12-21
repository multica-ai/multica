// @vitest-environment jsdom

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { AgentRuntime, RuntimeRateLimits } from "@multica/core/types";
import type { SupportedLocale } from "@multica/core/i18n";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enRuntimes from "../../locales/en/runtimes.json";
import zhHansCommon from "../../locales/zh-Hans/common.json";
import zhHansRuntimes from "../../locales/zh-Hans/runtimes.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";

const TEST_RESOURCES = {
  en: { common: enCommon, runtimes: enRuntimes },
  "zh-Hans": { common: zhHansCommon, runtimes: zhHansRuntimes },
};

const mocks = vi.hoisted(() => ({
  listRuntimes: vi.fn(),
  listRuntimeRateLimits: vi.fn(),
  push: vi.fn(),
  userId: "user-me" as string | null,
  role: "member" as "owner" | "admin" | "member" | "guest" | null,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listRuntimes: mocks.listRuntimes,
    listRuntimeRateLimits: mocks.listRuntimeRateLimits,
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

import { RuntimeQuotaStatus } from "./bottom-bar-quota";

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

function makeSnapshot(usedPercent: number, status: "" | "allowed" | "warning" | "rejected" = "allowed"): RuntimeRateLimits {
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
  };
}

function Wrapper({ children, locale = "en" }: { children: ReactNode; locale?: SupportedLocale }) {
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
      <I18nProvider locale={locale} resources={TEST_RESOURCES}>
        <NavigationProvider value={nav}>{children}</NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  mocks.listRuntimes.mockReset();
  mocks.listRuntimeRateLimits.mockReset();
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
    expect(container).toBeEmptyDOMElement();
  });

  it("stays quiet ('Quota') when own online runtimes are healthy even if a shared runtime is critical", async () => {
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
    const trigger = await screen.findByRole("button", { name: "Runtime remaining quota" });
    expect(trigger).toHaveTextContent("Quota");

    // Open popover: default tab is "My online" with only my online runtime.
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

  it("surfaces a gentle low-quota warning only when viewer's own online runtime is tight", async () => {
    const myCodex = makeRuntime({ id: "rt-codex", name: "Codex (MacBook)", provider: "codex" });
    mocks.listRuntimes.mockResolvedValue([myCodex]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-codex": makeSnapshot(84, "warning"),
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const trigger = await screen.findByRole("button", { name: "Runtime remaining quota" });
    expect(trigger).toHaveTextContent("Codex 16% left");
  });

  it("stays quiet at 30% remaining even with a warning status, and never labels unknown % as limited", async () => {
    const myClaude = makeRuntime({ id: "rt-claude", name: "Claude Code (MacBook)", provider: "claude" });
    mocks.listRuntimes.mockResolvedValue([myClaude]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-claude": makeSnapshot(70, "warning"),
      },
    });

    const { unmount } = render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const trigger = await screen.findByRole("button", { name: "Runtime remaining quota" });
    expect(trigger).toHaveTextContent("Quota");
    expect(trigger).not.toHaveTextContent("30%");
    unmount();

    // Provider warning without a reported percentage must NOT show "limited".
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-claude": {
          plan_type: "pro",
          status: "warning",
          windows: [
            {
              kind: "session",
              window_minutes: 300,
              resets_at: new Date(NOW + 2 * 60 * 60_000).toISOString(),
              status: "warning",
            },
          ],
          observed_at: new Date(NOW - 60_000).toISOString(),
        },
      },
    });
    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const triggerUnknown = await screen.findByRole("button", { name: "Runtime remaining quota" });
    expect(triggerUnknown).toHaveTextContent("Quota");
    expect(triggerUnknown).not.toHaveTextContent(/limited/i);
  });

  it("shows limited in the bottom bar when the provider rejected requests without a percentage", async () => {
    const myClaude = makeRuntime({ id: "rt-claude", name: "Claude Code (MacBook)", provider: "claude" });
    mocks.listRuntimes.mockResolvedValue([myClaude]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-claude": {
          plan_type: "pro",
          status: "rejected",
          windows: [
            {
              kind: "session",
              window_minutes: 300,
              resets_at: new Date(NOW + 2 * 60 * 60_000).toISOString(),
              status: "rejected",
            },
          ],
          observed_at: new Date(NOW - 60_000).toISOString(),
        },
      },
    });

    render(<RuntimeQuotaStatus wsId="ws-1" />, { wrapper: Wrapper });
    const trigger = await screen.findByRole("button", { name: "Runtime remaining quota" });
    expect(trigger).toHaveTextContent("Claude limit");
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
    const trigger = await screen.findByRole("button", { name: "Runtime remaining quota" });
    fireEvent.click(trigger);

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

  it("groups Antigravity pools Gemini-first with localized non-truncating window labels", async () => {
    const agy = makeRuntime({
      id: "rt-agy",
      name: "Antigravity (MacBook)",
      provider: "antigravity",
    });
    mocks.listRuntimes.mockResolvedValue([agy]);
    mocks.listRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        "rt-agy": {
          plan_type: "",
          status: "",
          windows: [
            {
              kind: "session",
              label: "Claude and GPT models · Five Hour Limit Remaining",
              used_percent: 0,
              window_minutes: 300,
              status: "allowed",
            },
            {
              kind: "session",
              label: "Gemini Models · Five Hour Limit Remaining",
              used_percent: 10,
              window_minutes: 300,
              resets_at: new Date(NOW + 2 * 60 * 60_000).toISOString(),
              status: "allowed",
            },
            {
              kind: "weekly",
              label: "Claude and GPT models · Weekly Limit Remaining",
              used_percent: 0,
              window_minutes: 10080,
              status: "allowed",
            },
            {
              kind: "weekly",
              label: "Gemini Models · Weekly Limit Remaining",
              used_percent: 41,
              window_minutes: 10080,
              resets_at: new Date(NOW + 72 * 60 * 60_000).toISOString(),
              status: "allowed",
            },
          ],
          observed_at: new Date(NOW - 60_000).toISOString(),
        },
      },
    });

    render(
      <Wrapper locale="zh-Hans">
        <RuntimeQuotaStatus wsId="ws-1" />
      </Wrapper>,
    );
    const trigger = await screen.findByRole("button", { name: "运行时剩余用量" });
    fireEvent.click(trigger);

    const meters = await screen.findAllByRole("meter");
    expect(meters.map((m) => m.getAttribute("aria-label"))).toEqual([
      "5 小时额度 · Gemini Models",
      "每周额度 · Gemini Models",
      "5 小时额度 · Claude and GPT models",
      "每周额度 · Claude and GPT models",
    ]);
    expect(screen.getAllByText("Gemini Models")).toHaveLength(1);
    expect(screen.getAllByText("Claude and GPT models")).toHaveLength(1);
    expect(screen.getAllByText("5 小时额度")).toHaveLength(2);
    expect(screen.getAllByText("每周额度")).toHaveLength(2);
    expect(screen.getByText("Gemini Models")).not.toHaveClass("truncate");
    expect(screen.getByText("Claude and GPT models")).not.toHaveClass("truncate");
    for (const el of [...screen.getAllByText("5 小时额度"), ...screen.getAllByText("每周额度")]) {
      expect(el).not.toHaveClass("truncate");
    }
    expect(screen.queryByText(/Five Hour Limit Remaining|Weekly Limit Remaining/)).not.toBeInTheDocument();
  });
});
