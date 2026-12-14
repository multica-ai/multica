// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { Agent, AgentRuntime, AppsOverview } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import {
  LarkAgentRuntimeStatus,
  LarkAppFailureBanner,
  MachineLarkCLIRow,
} from "./lark-cli-readiness";

vi.mock("@multica/core/api", () => ({
  api: {
    listAgents: vi.fn(),
    listRuntimes: vi.fn(),
    ensureRuntimeCLITool: vi.fn(),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    runtimeDetail: (id: string) => `/acme/runtimes/${id}`,
  }),
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ userId: "me", role: "member" }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "me" } };
  return { useAuthStore: (selector: (s: typeof state) => unknown) => selector(state) };
});

const nav: NavigationAdapter = {
  pathname: "/acme/apps/feishu",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  getShareableUrl: (p: string) => p,
};

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>{ui}</NavigationProvider>
    </QueryClientProvider>,
  );
}

function makeRuntime(overrides: Partial<AgentRuntime> = {}): AgentRuntime {
  return {
    id: "rt-1",
    workspace_id: "ws-1",
    daemon_id: "daemon-1",
    name: "Claude (prod-sh-01)",
    runtime_mode: "local",
    provider: "claude",
    launch_header: "",
    status: "online",
    device_info: "prod-sh-01",
    metadata: {},
    owner_id: "me",
    visibility: "private",
    last_seen_at: "2026-12-14T09:00:00Z",
    created_at: "2026-12-14T09:00:00Z",
    updated_at: "2026-12-14T09:00:00Z",
    ...overrides,
  };
}

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "ag-1",
    workspace_id: "ws-1",
    name: "Emacs",
    runtime_id: "rt-1",
    owner_id: "me",
    archived_at: null,
    ...overrides,
  } as Agent;
}

const baseOverview: AppsOverview = {
  catalog_mode: "all",
  can_manage: false,
  personal: [
    { id: "c-1", toolkit_slug: "feishu", status: "active", connected_at: "", last_used_at: null },
  ],
  team: [],
  agent_apps: [
    { agent_id: "ag-1", toolkit_slug: "feishu", account_scope: "personal", level: "write" },
  ],
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.ensureRuntimeCLITool).mockResolvedValue({ status: "requested" });
});

afterEach(cleanup);

describe("LarkAgentRuntimeStatus", () => {
  it("stays silent when runtime lark-cli is ready", () => {
    const rt = makeRuntime({ metadata: { cli_tools: { "lark-cli": { status: "ready", version: "v1.0.101" } } } });
    const { container } = wrap(<LarkAgentRuntimeStatus runtime={rt} canRetry />);
    expect(container.textContent).toBe("");
  });

  it("shows quiet inline progress while warming up", () => {
    const rt = makeRuntime({
      metadata: { cli_tools: { "lark-cli": { status: "downloading", step: "npmmirror" } } },
    });
    wrap(<LarkAgentRuntimeStatus runtime={rt} canRetry />);
    expect(screen.getByText(/Downloading lark-cli \(npmmirror\)/i)).toBeTruthy();
  });

  it("shows offline queued state when machine is offline", () => {
    const rt = makeRuntime({
      status: "offline",
      metadata: { cli_tools: { "lark-cli": { status: "not_installed" } } },
    });
    wrap(<LarkAgentRuntimeStatus runtime={rt} canRetry />);
    expect(screen.getByText(/Offline/i)).toBeTruthy();
  });

  it("triggers ensureRuntimeCLITool on retry click when failed", async () => {
    const user = userEvent.setup();
    const rt = makeRuntime({
      metadata: { cli_tools: { "lark-cli": { status: "failed", error: "timeout" } } },
    });
    wrap(<LarkAgentRuntimeStatus runtime={rt} canRetry />);
    await user.click(screen.getByRole("button", { name: /retry/i }));
    expect(api.ensureRuntimeCLITool).toHaveBeenCalledWith("rt-1", "lark-cli");
  });
});

describe("LarkAppFailureBanner", () => {
  it("renders nothing while runtimes are warming up or ready", async () => {
    vi.mocked(api.listAgents).mockResolvedValue([makeAgent()]);
    vi.mocked(api.listRuntimes).mockResolvedValue([
      makeRuntime({ metadata: { cli_tools: { "lark-cli": { status: "downloading", step: "github" } } } }),
    ]);
    wrap(<LarkAppFailureBanner overview={baseOverview} />);
    await waitFor(() => expect(api.listRuntimes).toHaveBeenCalled());
    expect(screen.queryByTestId("lark-cli-failure-banner")).toBeNull();
  });

  it("surfaces failure details and retries failed runtimes", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAgents).mockResolvedValue([makeAgent()]);
    vi.mocked(api.listRuntimes).mockResolvedValue([
      makeRuntime({
        metadata: { cli_tools: { "lark-cli": { status: "failed", error: "network timeout" } } },
      }),
    ]);
    wrap(<LarkAppFailureBanner overview={baseOverview} />);
    expect(await screen.findByTestId("lark-cli-failure-banner")).toBeTruthy();
    expect(screen.getByText("network timeout")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: /retry all/i }));
    expect(api.ensureRuntimeCLITool).toHaveBeenCalledWith("rt-1", "lark-cli");
  });
});

describe("MachineLarkCLIRow", () => {
  it("renders nothing when not_installed and renders retry + manual command when failed", async () => {
    const user = userEvent.setup();
    const { container } = wrap(
      <MachineLarkCLIRow
        runtimeId="rt-1"
        machineName="prod-sh-01"
        isOnline
        tool={{ status: "not_installed" }}
      />,
    );
    expect(container.textContent).toBe("");

    wrap(
      <MachineLarkCLIRow
        runtimeId="rt-1"
        machineName="prod-sh-01"
        isOnline
        tool={{ status: "failed", error: "connection refused" }}
      />,
    );
    expect(screen.getByTestId("machine-lark-cli-row")).toBeTruthy();
    expect(screen.getByText(/ensure-lark-cli/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: /retry auto-install/i }));
    expect(api.ensureRuntimeCLITool).toHaveBeenCalledWith("rt-1", "lark-cli");
  });
});
