// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  type V1AgentEntryKey,
  type V1WorkspaceSidebarPrefs,
} from "@multica/core/navigation";
import { DropdownMenu, DropdownMenuContent } from "@multica/ui/components/ui/dropdown-menu";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "../locales";
import {
  V1AgentSidebarMenuItem,
  V1AgentSidebarStarCell,
} from "./v1-agent-sidebar-toggle";

const state = vi.hoisted(() => ({
  wsId: "ws-1",
  userId: "u-1" as string | null,
  isGuest: false,
  v1Enabled: true,
  agentsSection: true,
  prefs: null as V1WorkspaceSidebarPrefs | null,
  addAgent: vi.fn(),
  removeAgent: vi.fn(),
  sessions: [] as Array<{
    id: string;
    agent_id: string;
    status: string;
    is_project_main: boolean;
    last_message: { created_at: string } | null;
  }>,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => state.wsId,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: state.userId ? { id: state.userId } : null }),
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => state.isGuest,
}));

vi.mock("./app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: state.v1Enabled }),
}));

vi.mock("@multica/core/chat/queries", () => ({
  chatKeys: {
    sessions: (wsId: string) => ["chat", wsId, "sessions"],
  },
  chatSessionsOptions: () => ({
    queryKey: ["chat", state.wsId, "sessions"],
    queryFn: async () => state.sessions,
  }),
}));

vi.mock("@multica/core/navigation", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/navigation")>(
    "@multica/core/navigation",
  );
  return {
    ...actual,
    get V1_SIDEBAR_AGENTS_ENABLED() {
      return state.agentsSection;
    },
    useV1SidebarPrefs: () => ({
      ...(state.prefs ?? actual.DEFAULT_V1_SIDEBAR_PREFS),
      loaded: true,
    }),
    useV1SidebarActions: () => ({
      addAgent: (key: V1AgentEntryKey, visibleKeys?: readonly V1AgentEntryKey[]) =>
        state.addAgent(key, visibleKeys),
      removeAgent: (key: V1AgentEntryKey, removedAt?: number) =>
        state.removeAgent(key, removedAt),
    }),
  };
});

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        {ui}
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("V1AgentSidebarStarCell & V1AgentSidebarMenuItem", () => {
  beforeEach(() => {
    state.wsId = "ws-1";
    state.userId = "u-1";
    state.isGuest = false;
    state.v1Enabled = true;
    state.agentsSection = true;
    state.prefs = { ...DEFAULT_V1_SIDEBAR_PREFS };
    state.addAgent.mockReset();
    state.removeAgent.mockReset();
    state.sessions = [];
  });

  it("toggles an agent in and out of the sidebar via the directory star button and passes visible keys to append cleanly", () => {
    const ownedAgent = { id: "ag-mine", name: "Mine", owner_id: "u-1", created_at: "2026-02-10T00:00:00Z", archived_at: null };
    const colleagueAgent = { id: "ag-other", name: "Older", owner_id: "u-2", created_at: "2026-01-01T00:00:00Z", archived_at: null };
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws-1", "agents"], [ownedAgent, colleagueAgent]);
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <V1AgentSidebarStarCell
            wsId="ws-1"
            entry={{ kind: "agent", agent: colleagueAgent }}
            lastChatAt={0}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

    const addBtn = screen.getByRole("button", { name: "Add to sidebar" });
    expect(addBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(addBtn);
    expect(state.addAgent).toHaveBeenCalledWith("agent:ag-other", ["agent:ag-mine"]);

    // Once in sidebar via chat with a future server timestamp, removing passes >= lastChatAt
    const futureChatAt = Date.now() + 60_000;
    rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <V1AgentSidebarStarCell
            wsId="ws-1"
            entry={{ kind: "agent", agent: colleagueAgent }}
            lastChatAt={futureChatAt}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

    const removeBtn = screen.getByRole("button", { name: "Remove from sidebar" });
    expect(removeBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(removeBtn);
    expect(state.removeAgent).toHaveBeenCalledWith("agent:ag-other", futureChatAt);
  });

  it("toggles a squad in and out of the sidebar via the directory star button", () => {
    const colleagueSquad = { id: "sq-other", creator_id: "u-2", archived_at: null };
    const { unmount } = renderWithProviders(
      <V1AgentSidebarStarCell
        wsId="ws-1"
        entry={{ kind: "squad", squad: colleagueSquad }}
      />,
    );

    const addBtn = screen.getByRole("button", { name: "Add to sidebar" });
    expect(addBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(addBtn);
    expect(state.addAgent).toHaveBeenCalledWith("squad:sq-other", []);
    unmount();

    state.prefs = { ...DEFAULT_V1_SIDEBAR_PREFS, addedAgentKeys: ["squad:sq-other"] };
    renderWithProviders(
      <V1AgentSidebarStarCell
        wsId="ws-1"
        entry={{ kind: "squad", squad: colleagueSquad }}
      />,
    );
    const removeBtn = screen.getByRole("button", { name: "Remove from sidebar" });
    expect(removeBtn).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(removeBtn);
    expect(state.removeAgent).toHaveBeenCalledWith("squad:sq-other", expect.any(Number));
  });

  it("renders the menu item only in V1 for non-guest live entries and toggles membership cleanly", () => {
    const agent = { id: "ag-1", owner_id: "u-1", archived_at: null };
    const { unmount } = renderWithProviders(
      <DropdownMenu open>
        <DropdownMenuContent>
          <V1AgentSidebarMenuItem entry={{ kind: "agent", agent }} lastChatAt={0} />
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const removeItem = screen.getByRole("menuitem", { name: "Remove from sidebar" });
    fireEvent.click(removeItem);
    expect(state.removeAgent).toHaveBeenCalledWith("agent:ag-1", expect.any(Number));
    unmount();

    // Hidden when V1 is disabled
    state.v1Enabled = false;
    const classic = renderWithProviders(
      <DropdownMenu open>
        <DropdownMenuContent>
          <V1AgentSidebarMenuItem entry={{ kind: "agent", agent }} lastChatAt={0} />
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    expect(screen.queryByRole("menuitem", { name: /sidebar/i })).toBeNull();
    classic.unmount();

    // Hidden for guests and archived entries
    state.v1Enabled = true;
    state.isGuest = true;
    const guestRender = renderWithProviders(
      <DropdownMenu open>
        <DropdownMenuContent>
          <V1AgentSidebarMenuItem entry={{ kind: "agent", agent }} lastChatAt={0} />
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    expect(screen.queryByRole("menuitem", { name: /sidebar/i })).toBeNull();
    guestRender.unmount();

    state.isGuest = false;
    renderWithProviders(
      <DropdownMenu open>
        <DropdownMenuContent>
          <V1AgentSidebarMenuItem
            entry={{ kind: "agent", agent: { ...agent, archived_at: "2026-06-01T00:00:00Z" } }}
            lastChatAt={0}
          />
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    expect(screen.queryByRole("menuitem", { name: /sidebar/i })).toBeNull();
  });

  it("offers no menu item while the sidebar has no agents section", () => {
    state.agentsSection = false;
    renderWithProviders(
      <DropdownMenu open>
        <DropdownMenuContent>
          <V1AgentSidebarMenuItem
            entry={{ kind: "agent", agent: { id: "ag-1", owner_id: "u-1", archived_at: null } }}
          />
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    expect(screen.queryByRole("menuitem")).toBeNull();
  });
});
