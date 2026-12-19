import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { runtimeProfileListOptions } from "@multica/core/runtimes";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type { AgentRuntime, RuntimeProfile } from "@multica/core/types";
import {
  agentListOptions,
  memberListOptions,
} from "@multica/core/workspace/queries";
import enCommon from "../../locales/en/common.json";
import enLayout from "../../locales/en/layout.json";
import enRuntimes from "../../locales/en/runtimes.json";
import { RuntimeDetailPage } from "./runtime-detail-page";

const TEST_RESOURCES = {
  en: { common: enCommon, layout: enLayout, runtimes: enRuntimes },
};
const WS = "ws-test";

const { apiMock, navigationMock, useWSEventMock } = vi.hoisted(() => ({
  apiMock: { deleteRuntime: vi.fn(), runtimeRestart: vi.fn().mockResolvedValue(null) },
  navigationMock: { push: vi.fn(), replace: vi.fn() },
  useWSEventMock: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (state: unknown) => unknown) =>
    select({ isLoading: false, user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    runtimes: () => "/runtimes",
    runtimeSettings: (machineId: string, runtimeId: string) =>
      `/runtimes/${machineId}/runtime/${runtimeId}`,
  }),
}));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: useWSEventMock }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("../../navigation", () => ({
  useNavigation: () => navigationMock,
  AppLink: ({ href, children, ...props }: { href: string; children: ReactNode }) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("./provider-logo", () => ({ ProviderLogo: () => null }));
vi.mock("./qoder-detail-page", () => ({
  isQoderLocator: () => false,
  QoderDetailPage: () => null,
}));
vi.mock("./runtime-list", () => ({
  buildWorkloadIndex: () => new Map(),
  RuntimeList: ({ runtimes }: { runtimes: AgentRuntime[] }) => (
    <ul aria-label="machine runtimes">
      {runtimes.map((runtime) => (
        <li key={runtime.id}>{runtime.name}</li>
      ))}
    </ul>
  ),
}));
vi.mock("./update-section", () => ({
  UpdateSection: ({ currentVersion }: { currentVersion: string | null }) => (
    <span>CLI version {currentVersion}</span>
  ),
}));
vi.mock("./rename-machine-dialog", () => ({
  RenameMachineDialog: ({ open }: { open: boolean }) =>
    open ? <div role="dialog">Rename machine dialog</div> : null,
}));
vi.mock("./runtime-profiles-dialog", () => ({
  RuntimeProfilesDialog: ({ daemonId }: { daemonId?: string }) => (
    <div role="dialog" data-daemon-id={daemonId}>Custom runtime dialog</div>
  ),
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
    metadata: { cli_version: "0.3.17" },
    owner_id: "user-1",
    visibility: "private",
    last_seen_at: new Date(NOW - 5_000).toISOString(),
    created_at: new Date(NOW - 60_000).toISOString(),
    updated_at: new Date(NOW - 60_000).toISOString(),
    ...overrides,
  };
}

function makeProfile(overrides: Partial<RuntimeProfile> = {}): RuntimeProfile {
  return {
    id: "profile-1",
    workspace_id: WS,
    display_name: "My Agent",
    protocol_family: "claude",
    command_name: "my-agent",
    description: null,
    fixed_args: [],
    visibility: "workspace",
    created_by: "user-1",
    enabled: true,
    created_at: new Date(NOW - 60_000).toISOString(),
    updated_at: new Date(NOW - 60_000).toISOString(),
    ...overrides,
  };
}

function renderPage({
  runtimeId = "rt-claude",
  runtimes = [makeRuntime()],
  role = "owner",
  profiles = [],
}: {
  runtimeId?: string;
  /** `null` leaves the runtime list unseeded, so the page renders loading. */
  runtimes?: AgentRuntime[] | null;
  role?: "owner" | "admin" | "member";
  profiles?: RuntimeProfile[];
} = {}) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  if (runtimes) qc.setQueryData(runtimeListOptions(WS).queryKey, runtimes);
  qc.setQueryData(runtimeProfileListOptions(WS).queryKey, profiles);
  qc.setQueryData(agentListOptions(WS).queryKey, []);
  qc.setQueryData(agentTaskSnapshotOptions(WS).queryKey, []);
  qc.setQueryData(memberListOptions(WS).queryKey, [
    {
      id: "member-1",
      workspace_id: WS,
      user_id: "user-1",
      role,
      created_at: new Date(NOW).toISOString(),
      name: "Jiayuan",
      email: "jiayuan@example.com",
      avatar_url: null,
    },
  ]);
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <RuntimeDetailPage
          runtimeId={runtimeId}
          localDaemonId="daemon-1"
          localMachineName="Studio Mac"
          hasLocalMachine
          localMachineActions={<button type="button">Start</button>}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("RuntimeDetailPage", () => {
  beforeEach(() => {
    apiMock.deleteRuntime.mockReset();
    navigationMock.replace.mockReset();
  });

  it("opens first runtime setup for the local daemon on an empty machine", () => {
    renderPage({ runtimeId: "local:placeholder", runtimes: [] });
    fireEvent.click(screen.getByRole("button", { name: /Add custom runtime/ }));
    expect(screen.getByRole("dialog")).toHaveAttribute("data-daemon-id", "daemon-1");
  });

  it("keeps first runtime setup restricted to admins and owners", () => {
    renderPage({ runtimeId: "local:daemon-1", runtimes: [], role: "member" });
    expect(screen.queryByRole("button", { name: /Add custom runtime/ })).toBeNull();
  });

  it("binds creation to the selected machine when viewing another computer", () => {
    renderPage({
      runtimeId: "rt-remote",
      runtimes: [
        makeRuntime(),
        makeRuntime({
          id: "rt-remote",
          daemon_id: "daemon-remote",
          name: "Codex (Remote Mac)",
          device_info: "Remote Mac",
        }),
      ],
    });
    fireEvent.click(screen.getByRole("button", { name: /Add custom runtime/ }));
    expect(screen.getByRole("dialog")).toHaveAttribute(
      "data-daemon-id", "daemon-remote",
    );
  });

  // Realtime sync refreshes the runtime list on daemon:register through the
  // coalesced refresh; a page listener would refetch it again at once, even
  // while the page is hidden.
  it("leaves daemon:register to realtime sync", () => {
    renderPage();
    expect(useWSEventMock).not.toHaveBeenCalledWith("daemon:register", expect.anything());
  });

  it("keeps the breadcrumb header in place while the machine loads", () => {
    const { container } = renderPage({ runtimes: null });

    const header = screen.getByRole("banner");
    expect(within(header).getByRole("link", { name: "Runtimes" })).toHaveAttribute(
      "href",
      "/runtimes",
    );
    expect(screen.getAllByRole("banner")).toHaveLength(1);
    expect(container.querySelector('[data-slot="skeleton"]')).not.toBeNull();
  });

  it("lays the machine out as identity, Daemon and Runtimes sections with a properties panel", () => {
    renderPage();

    const header = screen.getByRole("banner");
    expect(screen.getAllByRole("banner")).toHaveLength(1);
    expect(header).toHaveTextContent("Studio Mac");
    expect(within(header).queryByRole("button", { name: "Start" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "Studio Mac" })).toBeInTheDocument();
    expect(screen.getByText("This machine")).toBeInTheDocument();

    const daemon = screen.getByRole("heading", { level: 2, name: "Daemon" }).closest("section")!;
    expect(within(daemon).getByRole("button", { name: "Start" })).toBeInTheDocument();
    expect(within(daemon).getByText("CLI version 0.3.17")).toBeInTheDocument();

    const runtimes = screen.getByRole("heading", { level: 2, name: "Runtimes" }).closest("section")!;
    expect(within(runtimes).getByText("1")).toBeInTheDocument();
    expect(within(runtimes).getByRole("list", { name: "machine runtimes" })).toHaveTextContent(
      "Claude (dev-machine.local)",
    );
    expect(within(runtimes).getByRole("button", { name: /Add custom runtime/ })).toBeInTheDocument();

    expect(screen.getByRole("button", { name: "Properties" })).toBeInTheDocument();
    expect(screen.getByText("Status")).toBeInTheDocument();
    expect(screen.getByText("Owner")).toBeInTheDocument();
    expect(screen.getByText("Jiayuan")).toBeInTheDocument();
    expect(screen.getByText("Daemon ID")).toBeInTheDocument();
  });

  it("moves Rename machine into the ⋯ menu", async () => {
    renderPage();

    expect(screen.queryByRole("button", { name: "Rename machine" })).not.toBeInTheDocument();
    fireEvent.click(
      within(screen.getByRole("banner")).getByRole("button", { name: "More actions" }),
    );
    fireEvent.click(await screen.findByRole("menuitem", { name: "Rename machine" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Rename machine dialog");
  });

  it("shows not-found in the body under the same breadcrumb", () => {
    renderPage({ runtimeId: "missing" });

    expect(
      within(screen.getByRole("banner")).getByRole("link", { name: "Runtimes" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Machine not found" })).toBeInTheDocument();
    expect(screen.getByText("All runtimes").closest("a")).toHaveAttribute(
      "href",
      "/runtimes",
    );
  });

  describe("Delete runtime in the ⋯ menu", () => {
    async function openHeaderMenu() {
      fireEvent.click(
        within(screen.getByRole("banner")).getByRole("button", { name: "More actions" }),
      );
      await screen.findByRole("menuitem", { name: "Rename machine" });
    }

    it("offers Delete runtime when the machine has one runtime the viewer can delete", async () => {
      renderPage();

      await openHeaderMenu();
      expect(screen.getByRole("menuitem", { name: "Delete runtime" })).toBeInTheDocument();
    });

    it("leaves it out when the machine has more than one runtime", async () => {
      renderPage({
        runtimes: [
          makeRuntime(),
          makeRuntime({ id: "rt-codex", name: "Codex (dev-machine.local)", provider: "codex" }),
        ],
      });

      await openHeaderMenu();
      expect(screen.queryByRole("menuitem", { name: "Delete runtime" })).not.toBeInTheDocument();
    });

    it("leaves it out when a member views someone else's runtime", () => {
      renderPage({
        role: "member",
        runtimes: [
          makeRuntime({ daemon_id: "daemon-remote", owner_id: "user-2", visibility: "public" }),
        ],
      });

      expect(
        within(screen.getByRole("banner")).queryByRole("button", { name: "More actions" }),
      ).not.toBeInTheDocument();
    });

    it("leaves it out for a runtime started from a custom profile", async () => {
      renderPage({
        runtimes: [makeRuntime({ profile_id: "profile-1" })],
        profiles: [makeProfile()],
      });

      await openHeaderMenu();
      expect(screen.queryByRole("menuitem", { name: "Delete runtime" })).not.toBeInTheDocument();
    });

    it("confirms with the runtime delete dialog and leaves the page once the server deletes it", async () => {
      let resolveDelete!: () => void;
      apiMock.deleteRuntime.mockReturnValue(
        new Promise<void>((resolve) => {
          resolveDelete = resolve;
        }),
      );
      renderPage();

      await openHeaderMenu();
      fireEvent.click(screen.getByRole("menuitem", { name: "Delete runtime" }));
      const dialog = await screen.findByRole("alertdialog");
      expect(within(dialog).getByRole("heading", { name: "Delete this runtime?" })).toBeInTheDocument();

      fireEvent.click(within(dialog).getByRole("button", { name: "Delete runtime" }));
      await waitFor(() => expect(apiMock.deleteRuntime).toHaveBeenCalledWith("rt-claude"));
      expect(navigationMock.replace).not.toHaveBeenCalled();

      resolveDelete();
      await waitFor(() => expect(navigationMock.replace).toHaveBeenCalledWith("/runtimes"));
    });
  });
});
