import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { runtimeProfileListOptions } from "@multica/core/runtimes";
import { agentsApiOptions } from "@multica/core/runtimes/agents-api";
import { qoderOptions, type QoderConnection } from "@multica/core/runtimes/qoder";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type { Agent, AgentRuntime } from "@multica/core/types";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import enCommon from "../../locales/en/common.json";
import enLayout from "../../locales/en/layout.json";
import enRuntimes from "../../locales/en/runtimes.json";
import { RuntimesPage } from "./runtimes-page";

const TEST_RESOURCES = {
  en: { common: enCommon, layout: enLayout, runtimes: enRuntimes },
};
const WS = "ws-test";

const { useWSEventMock } = vi.hoisted(() => ({ useWSEventMock: vi.fn() }));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (state: unknown) => unknown) =>
    select({ isLoading: false, user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    runtimeDetail: (id: string) => `/runtimes/${id}`,
    runtimeSettings: (machineId: string, id: string) =>
      `/runtimes/${machineId}/runtime/${id}`,
  }),
  useRequiredWorkspaceSlug: () => "workspace-test",
}));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: useWSEventMock }));
vi.mock("@multica/core/onboarding", () => ({
  memberNeedsMikaSetup: () => false,
  useBootstrapMika: () => ({ isPending: false, mutateAsync: vi.fn() }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...props }: { href: string; children: ReactNode }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  rowLinkInteractiveProps: {},
  useNavigation: () => ({ push: vi.fn() }),
  useIntentNavigate: () => vi.fn(),
  useRowLink: () => () => ({
    onClick: vi.fn(),
    onAuxClick: vi.fn(),
    onMouseEnter: vi.fn(),
  }),
}));

const NOW = Date.now();

function makeRuntime(overrides: Partial<AgentRuntime> = {}): AgentRuntime {
  return {
    id: "rt-claude",
    workspace_id: WS,
    daemon_id: "daemon-1",
    name: "Claude (dev-machine.local)",
    runtime_mode: "local",
    provider: "claude",
    launch_header: "",
    status: "online",
    device_info: "dev-machine.local · claude 1.0.0",
    metadata: {},
    owner_id: "user-1",
    visibility: "private",
    last_seen_at: new Date(NOW - 5_000).toISOString(),
    created_at: new Date(NOW - 60_000).toISOString(),
    updated_at: new Date(NOW - 60_000).toISOString(),
    ...overrides,
  };
}

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: WS,
    runtime_id: "rt-claude",
    name: "Agent",
    description: "",
    avatar_url: null,
    runtime_mode: "local",
    runtime_config: {},
    custom_args: [],
    visibility: "private",
    permission_mode: "private",
    invocation_targets: [],
    status: "idle",
    max_concurrent_tasks: 1,
    model: "",
    owner_id: "user-1",
    skills: [],
    created_at: new Date(NOW - 60_000).toISOString(),
    updated_at: new Date(NOW - 60_000).toISOString(),
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

function qoder(overrides: Partial<QoderConnection> = {}): QoderConnection {
  return {
    configured: false,
    available: true,
    name: "",
    baseUrl: "",
    environmentId: "",
    hasToken: false,
    repositories: [],
    enabled: false,
    status: "",
    lastError: "",
    maxConcurrency: 3,
    runTimeoutMinutes: 60,
    activeRuns: 0,
    queuedRuns: 0,
    ...overrides,
  };
}

function renderPage({
  runtimes = [makeRuntime()],
  agents = [],
  connection = qoder(),
  desktop = false,
}: {
  /** `null` leaves the runtime list unseeded, so the page renders loading. */
  runtimes?: AgentRuntime[] | null;
  agents?: Agent[];
  connection?: QoderConnection;
  desktop?: boolean;
} = {}) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  if (runtimes) qc.setQueryData(runtimeListOptions(WS).queryKey, runtimes);
  qc.setQueryData(runtimeProfileListOptions(WS).queryKey, []);
  qc.setQueryData(agentListOptions(WS).queryKey, agents);
  qc.setQueryData(memberListOptions(WS).queryKey, []);
  qc.setQueryData(agentTaskSnapshotOptions(WS).queryKey, []);
  qc.setQueryData(chatSessionsOptions(WS).queryKey, []);
  qc.setQueryData(qoderOptions(WS).queryKey, connection);
  qc.setQueryData(agentsApiOptions(WS).queryKey, {
    ...qoder(),
    passTokenViaEnvironment: false,
  });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <RuntimesPage
          {...(desktop
            ? {
                localDaemonId: "daemon-1",
                localMachineName: "Jiayuan's MacBook",
                hasLocalMachine: true,
              }
            : {})}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("RuntimesPage", () => {
  it("links each runtime's settings from the machine row menu", async () => {
    renderPage({
      runtimes: [
        makeRuntime(),
        makeRuntime({ id: "rt-codex", name: "Codex (dev-machine.local)", provider: "codex" }),
      ],
    });
    // Only the machine row has a menu; the unconnected Qoder row keeps its Connect button.
    const triggers = screen.getAllByRole("button", { name: "Row actions" });
    expect(triggers).toHaveLength(1);
    await userEvent.setup().click(triggers[0]!);
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("Runtime settings")).toBeInTheDocument();
    const settings = within(menu)
      .getAllByRole("menuitem")
      .filter((item) => item.hasAttribute("href"));
    expect(settings.map((item) => [item.textContent, item.getAttribute("href")])).toEqual([
      ["Claude", "/runtimes/local:daemon-1/runtime/rt-claude"],
      ["Codex", "/runtimes/local:daemon-1/runtime/rt-codex"],
    ]);
  });

  // Realtime sync refreshes the runtime list on daemon:register through the
  // coalesced refresh; a page listener would refetch it again at once, even
  // while the page is hidden.
  it("leaves daemon:register to realtime sync", () => {
    renderPage();
    expect(useWSEventMock).not.toHaveBeenCalledWith("daemon:register", expect.anything());
  });

  it("leaves right-click alone on rows without a menu", () => {
    renderPage();
    const qoderRow = screen.getByRole("row", { name: /Qoder Cloud Agents/ });
    // fireEvent returns false when a handler called preventDefault().
    expect(fireEvent.contextMenu(within(qoderRow).getByText("Qoder Cloud Agents"))).toBe(true);
    expect(qoderRow).not.toHaveAttribute("data-menu-open");
  });

  it("lists machines and cloud services in one table", () => {
    renderPage();

    expect(screen.getByText("Machines")).toBeInTheDocument();
    expect(screen.getByText("Cloud services")).toBeInTheDocument();
    expect(screen.getByText("dev-machine.local")).toBeInTheDocument();
    for (const name of [/Qoder Cloud Agents/, /ContextDB Agents API/]) {
      const row = within(screen.getByRole("row", { name }));
      expect(row.getByText("Not connected")).toBeInTheDocument();
      expect(row.getByRole("button", { name: "Connect" })).toBeInTheDocument();
    }
    expect(screen.getByText("Cursor Cloud Agents")).toBeInTheDocument();
    expect(screen.getByText("Claude Managed Agents")).toBeInTheDocument();
  });

  it("keeps the header and column headers up while the list loads", () => {
    const { container } = renderPage({ runtimes: null });

    const header = screen.getByRole("banner");
    expect(
      within(header).getByRole("heading", { name: "All runtimes", level: 1 }),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("columnheader").length).toBeGreaterThan(0);
    expect(container.querySelector('[data-slot="skeleton"]')).not.toBeNull();
    expect(screen.queryByText("Machines")).not.toBeInTheDocument();
  });

  it("keeps the top bar to one row of icon tools with a single icon add action", () => {
    renderPage();

    const header = screen.getByRole("banner");
    expect(screen.getAllByRole("banner")).toHaveLength(1);
    expect(within(header).queryByText("Learn more →")).not.toBeInTheDocument();
    expect(within(header).queryByText("2")).not.toBeInTheDocument();
    const add = within(header).getByRole("button", { name: "Add runtime" });
    expect(add).not.toHaveTextContent("Add runtime");
    expect(screen.queryByRole("button", { name: /^Offline/ })).not.toBeInTheDocument();
  });

  it("lists every add option behind the + icon", async () => {
    const user = userEvent.setup();
    renderPage({ connection: qoder({ configured: true, enabled: true, status: "online" }) });

    await user.click(screen.getByRole("button", { name: "Add runtime" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("Machines")).toBeInTheDocument();
    expect(within(menu).getByText("This computer")).toBeInTheDocument();
    expect(within(menu).getByText("Other machine or server")).toBeInTheDocument();
    expect(within(menu).getByText("Cloud services")).toBeInTheDocument();
    expect(within(menu).getByText("Qoder Cloud Agents")).toBeInTheDocument();
    expect(within(menu).getByText("Cursor Cloud Agents")).toBeInTheDocument();
    expect(within(menu).getByText("Claude Managed Agents")).toBeInTheDocument();
  });

  it("counts machines and cloud services per status in the scope menu", async () => {
    const user = userEvent.setup();
    renderPage({
      runtimes: [
        makeRuntime(),
        makeRuntime({
          id: "rt-codex",
          daemon_id: "daemon-2",
          name: "Codex (build-server)",
          provider: "codex",
          device_info: "build-server · codex 0.5.0",
          status: "offline",
          last_seen_at: new Date(NOW - 3 * 60 * 60_000).toISOString(),
        }),
      ],
      connection: qoder({ configured: true, enabled: true, status: "online" }),
    });

    await user.click(screen.getByRole("button", { name: /All runtimes/ }));
    expect(
      await screen.findByRole("menuitemradio", { name: /All runtimes/ }),
    ).toHaveTextContent("3");
    expect(screen.getByRole("menuitemradio", { name: /Online/ })).toHaveTextContent("2");
    expect(screen.getByRole("menuitemradio", { name: /Offline/ })).toHaveTextContent("1");
  });

  it("introduces runtimes on web when no machine is connected", async () => {
    const user = userEvent.setup();
    renderPage({ runtimes: [] });

    const intro = screen.getByRole("region", {
      name: "Give your agents a computer to work on",
    });
    expect(within(intro).getByRole("link", { name: /Download desktop/ })).toHaveAttribute(
      "href",
      "/download",
    );
    expect(screen.queryByText("Machines")).not.toBeInTheDocument();
    expect(within(intro).getAllByRole("button", { name: /^Go to slide/ })).toHaveLength(2);

    await user.click(within(intro).getByRole("button", { name: "Add runtime" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("Other machine or server")).toBeInTheDocument();
    expect(within(menu).getByText("Qoder Cloud Agents")).toBeInTheDocument();
  });

  it("keeps the list when only a cloud service is connected", () => {
    renderPage({
      runtimes: [],
      connection: qoder({ configured: true, enabled: true, status: "online" }),
    });

    expect(screen.getByText("Machines")).toBeInTheDocument();
    expect(
      screen.queryByRole("region", { name: "Give your agents a computer to work on" }),
    ).not.toBeInTheDocument();
  });

  it("pins this device on desktop and marks it connected in the add menu", async () => {
    const user = userEvent.setup();
    renderPage({ desktop: true });

    expect(screen.getByText("This machine")).toBeInTheDocument();
    expect(screen.queryByText("Run on this computer")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add runtime" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("Connected · Jiayuan's MacBook")).toBeInTheDocument();
    expect(within(menu).getByText("Other machine or server")).toBeInTheDocument();
    expect(within(menu).getByText("Qoder Cloud Agents")).toBeInTheDocument();
    expect(within(menu).getByText("By Qoder")).toBeInTheDocument();
  });

  it("filters rows by status", async () => {
    const user = userEvent.setup();
    renderPage({
      runtimes: [
        makeRuntime(),
        makeRuntime({
          id: "rt-codex",
          daemon_id: "daemon-2",
          name: "Codex (build-server)",
          provider: "codex",
          device_info: "build-server · codex 0.5.0",
          status: "offline",
          last_seen_at: new Date(NOW - 3 * 60 * 60_000).toISOString(),
        }),
      ],
      connection: qoder({ configured: true, enabled: true, status: "online" }),
    });

    await user.click(screen.getByRole("button", { name: /All runtimes/ }));
    await user.click(await screen.findByRole("menuitemradio", { name: /Offline/ }));
    expect(
      within(screen.getByRole("banner")).getByRole("heading", { name: "Offline" }),
    ).toBeInTheDocument();
    expect(screen.getByText("build-server")).toBeInTheDocument();
    expect(screen.queryByText("dev-machine.local")).not.toBeInTheDocument();
    expect(screen.queryByText("Qoder Cloud Agents")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Offline/ }));
    await user.click(await screen.findByRole("menuitemradio", { name: /All runtimes/ }));
    expect(screen.getByText("dev-machine.local")).toBeInTheDocument();
    expect(screen.getByText("build-server")).toBeInTheDocument();
  });

  it("never lists the Qoder runtime as a machine", async () => {
    const user = userEvent.setup();
    const qoderRuntime = makeRuntime({
      id: "rt-qoder",
      daemon_id: "qoder-managed-ws-test",
      name: "Qoder Cloud Agents",
      provider: "qoder_cloud",
      runtime_mode: "cloud",
      device_info: "",
    });
    for (const connection of [
      qoder({ configured: true, enabled: true, status: "online" }),
      qoder({ available: false }),
    ]) {
      const { unmount } = renderPage({
        runtimes: [makeRuntime(), qoderRuntime],
        connection,
      });
      expect(screen.getByText("dev-machine.local")).toBeInTheDocument();
      expect(screen.queryAllByText("Qoder Cloud Agents")).toHaveLength(
        1,
      );
      await user.click(screen.getByRole("button", { name: /All runtimes/ }));
      expect(
        await screen.findByRole("menuitemradio", { name: /All runtimes/ }),
      ).toHaveTextContent(connection.configured ? "2" : "1");
      unmount();
    }
  });

  it("leaves archived agents out of the agent counts", () => {
    const qoderRuntime = makeRuntime({
      id: "rt-qoder",
      daemon_id: "qoder-managed-ws-test",
      name: "Qoder Cloud Agents",
      provider: "qoder_cloud",
      runtime_mode: "cloud",
      device_info: "",
    });
    const archived = { archived_at: new Date(NOW).toISOString(), archived_by: "user-1" };
    renderPage({
      runtimes: [makeRuntime(), qoderRuntime],
      agents: [
        makeAgent({ id: "a-active" }),
        makeAgent({ id: "a-archived", ...archived }),
        makeAgent({ id: "q-active", runtime_id: "rt-qoder" }),
        makeAgent({ id: "q-archived", runtime_id: "rt-qoder", ...archived }),
      ],
      connection: qoder({ configured: true, enabled: true, status: "online" }),
    });

    const machineRow = screen.getByRole("row", { name: /dev-machine\.local/ });
    expect(within(machineRow).getAllByRole("gridcell")[2]).toHaveTextContent(/^1$/);
    const qoderRow = screen.getByRole("row", { name: /Qoder Cloud Agents/ });
    expect(within(qoderRow).getAllByRole("gridcell")[2]).toHaveTextContent(/^1$/);
  });

  it("collapses and expands Machines and Cloud services groups independently", async () => {
    renderPage();

    const machinesToggle = screen.getByRole("button", { name: /Machines/ });
    const cloudToggle = screen.getByRole("button", { name: /Cloud services/ });
    expect(machinesToggle).toHaveAttribute("aria-expanded", "true");
    expect(cloudToggle).toHaveAttribute("aria-expanded", "true");

    fireEvent.click(machinesToggle);
    expect(machinesToggle).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByText("dev-machine.local")).not.toBeInTheDocument());
    expect(screen.getByText("Qoder Cloud Agents")).toBeInTheDocument();

    fireEvent.click(cloudToggle);
    expect(cloudToggle).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByText("Qoder Cloud Agents")).not.toBeInTheDocument());

    fireEvent.click(machinesToggle);
    fireEvent.click(cloudToggle);
    expect(machinesToggle).toHaveAttribute("aria-expanded", "true");
    expect(cloudToggle).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByText("dev-machine.local")).toBeInTheDocument();
    expect(await screen.findByText("Qoder Cloud Agents")).toBeInTheDocument();
  });
});
