// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Agent, AgentRuntime, RuntimeLocalSkillSummary } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../../locales/en/common.json";
import enAgents from "../../../locales/en/agents.json";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents } };

const mockListSkills = vi.hoisted(() => vi.fn());
const mockGetSkill = vi.hoisted(() => vi.fn());
const mockSetAgentSkillEnabled = vi.hoisted(() => vi.fn());
const mockSetAgentRuntimeSkillEnabled = vi.hoisted(() => vi.fn());
const mockRemoveAgentSkill = vi.hoisted(() => vi.fn());
const mockRuntimeCapabilities = vi.hoisted(() => vi.fn());

// ApiError mirrors the production export. The tab branches on
// `instanceof ApiError` for the 403 permission notice, so the class identity
// must match the one the mocked query rejects with.
const { ApiError } = vi.hoisted(() => {
  class ApiError extends Error {
    status: number;
    statusText: string;
    constructor(message: string, status: number, statusText: string) {
      super(message);
      this.status = status;
      this.statusText = statusText;
    }
  }
  return { ApiError };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listSkills: (...args: unknown[]) => mockListSkills(...args),
    getSkill: (...args: unknown[]) => mockGetSkill(...args),
    setAgentSkills: vi.fn(),
    setAgentSkillEnabled: (...args: unknown[]) => mockSetAgentSkillEnabled(...args),
    setAgentRuntimeSkillEnabled: (...args: unknown[]) =>
      mockSetAgentRuntimeSkillEnabled(...args),
    removeAgentSkill: (...args: unknown[]) => mockRemoveAgentSkill(...args),
  },
  ApiError,
}));

vi.mock("@multica/core/runtimes", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/runtimes")>(
      "@multica/core/runtimes",
    );
  return {
    ...actual,
    runtimeCapabilitiesOptions: (runtimeId: string | null) => ({
      queryKey: ["runtime-capabilities", runtimeId],
      queryFn: () => mockRuntimeCapabilities(runtimeId),
      enabled: Boolean(runtimeId),
      retry: false,
    }),
  };
});

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
  },
}));

import { SkillsTab } from "./skills-tab";

const agent: Agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "runtime-1",
  name: "Agent",
  description: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-04-16T00:00:00Z",
  updated_at: "2026-04-16T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const onlineRuntime: AgentRuntime = {
  id: "runtime-1",
  workspace_id: "ws-1",
  daemon_id: "daemon-1",
  name: "Codex (Mac)",
  runtime_mode: "local",
  provider: "codex",
  launch_header: "",
  status: "online",
  device_info: "Mac",
  metadata: {},
  owner_id: "user-1",
  visibility: "private",
  last_seen_at: null,
  created_at: "2026-07-11T00:00:00Z",
  updated_at: "2026-07-11T00:00:00Z",
};

function renderSkillsTab(
  agentOverrides: Partial<Agent> = {},
  runtime: AgentRuntime | null = null,
  currentUserId: string | null = "user-1",
  canEdit = true,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });

  const view = render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <SkillsTab
          agent={{ ...agent, ...agentOverrides }}
          runtime={runtime}
          currentUserId={currentUserId}
          canEdit={canEdit}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return { ...view, queryClient };
}

describe("SkillsTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListSkills.mockResolvedValue([]);
    mockSetAgentSkillEnabled.mockResolvedValue(undefined);
    mockSetAgentRuntimeSkillEnabled.mockResolvedValue(undefined);
    mockRemoveAgentSkill.mockResolvedValue(undefined);
    mockRuntimeCapabilities.mockResolvedValue({
      skills: [],
      supported: true,
      mcpServers: [],
      mcpSupported: true,
    });
  });

  it("separates workspace assignments from inherited runtime skills", async () => {
    renderSkillsTab();

    expect(
      await screen.findByText("Assigned to agent"),
    ).toBeInTheDocument();
    expect(screen.getByText("Inherited from runtime")).toBeInTheDocument();
    expect(screen.getByText(/Assign a local runtime/i)).toBeInTheDocument();
  });

  it("lists a restricted skill by name without opening it, and keeps it toggleable and removable", async () => {
    renderSkillsTab({
      skills: [
        { id: "skill-1", name: "Review changes", enabled: true },
        { id: "skill-2", name: "Pricing playbook", enabled: true, restricted: true },
      ],
    });

    const row = await screen.findByTestId("restricted-skill-row");
    expect(row).toHaveTextContent("Pricing playbook");
    expect(row).toHaveTextContent("This agent still uses it, but you don't have access.");
    expect(row.closest("button")).toBeNull();
    expect(screen.getByRole("switch", { name: /Pricing playbook/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Pricing playbook/ })).toBeInTheDocument();
    expect(screen.getByText("Review changes")).toBeInTheDocument();
  });

  // An agent's skill entries are id and name; the description is the skill's.
  it("describes an assigned skill from the workspace skills", async () => {
    mockListSkills.mockResolvedValue([
      { id: "skill-1", name: "Review changes", description: "Review a patch" },
      { id: "skill-9", name: "Unassigned", description: "Not on this agent" },
    ]);
    renderSkillsTab({
      skills: [
        { id: "skill-1", name: "Review changes", enabled: true },
        { id: "skill-3", name: "Undescribed", enabled: true },
      ],
    });

    expect(await screen.findByText("Review a patch")).toBeInTheDocument();
    expect(screen.getByText("No description")).toBeInTheDocument();
    expect(screen.queryByText("Not on this agent")).not.toBeInTheDocument();
  });

  it("does not call a skill undescribed before the workspace skills have loaded", async () => {
    mockListSkills.mockImplementation(() => new Promise(() => {}));
    renderSkillsTab({
      skills: [{ id: "skill-1", name: "Review changes", enabled: true }],
    });

    expect(await screen.findByText("Review changes")).toBeInTheDocument();
    expect(screen.queryByText("No description")).not.toBeInTheDocument();
  });

  it("closes an open skill once a refetch says the viewer lost access", async () => {
    const user = userEvent.setup();
    mockGetSkill.mockResolvedValue({
      id: "skill-1",
      name: "Review changes",
      description: "Review a patch",
      content: "SECRET BODY",
      files: [{ id: "file-1", path: "notes.md" }],
    });
    const { queryClient } = renderSkillsTab({
      skills: [{ id: "skill-1", name: "Review changes", enabled: true }],
    });

    await user.click(screen.getByText("Review changes"));
    expect(await screen.findByText("SECRET BODY")).toBeInTheDocument();

    mockGetSkill.mockRejectedValue(new ApiError("forbidden", 403, "Forbidden"));
    await act(() => queryClient.invalidateQueries());

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByText("SECRET BODY")).toBeNull();
    expect(screen.queryByText("notes.md")).toBeNull();
  });

  it("opens a skill on the first click after access comes back", async () => {
    const user = userEvent.setup();
    const body = {
      id: "skill-1",
      name: "Review changes",
      description: "Review a patch",
      content: "SECRET BODY",
      files: [],
    };
    mockGetSkill.mockResolvedValue(body);
    const { queryClient } = renderSkillsTab({
      skills: [{ id: "skill-1", name: "Review changes", enabled: true }],
    });

    await user.click(screen.getByText("Review changes"));
    expect(await screen.findByText("SECRET BODY")).toBeInTheDocument();
    mockGetSkill.mockRejectedValue(new ApiError("forbidden", 403, "Forbidden"));
    await act(() => queryClient.invalidateQueries());
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // Access restored: the cached 403 must not close the reopened dialog
    // before its fresh request lands.
    mockGetSkill.mockResolvedValue(body);
    await user.click(screen.getByText("Review changes"));
    expect(await screen.findByText("SECRET BODY")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("keeps an open skill readable when a background refresh fails for another reason", async () => {
    const user = userEvent.setup();
    mockGetSkill.mockResolvedValue({
      id: "skill-1",
      name: "Review changes",
      description: "Review a patch",
      content: "SECRET BODY",
      files: [],
    });
    const { queryClient } = renderSkillsTab({
      skills: [{ id: "skill-1", name: "Review changes", enabled: true }],
    });

    await user.click(screen.getByText("Review changes"));
    expect(await screen.findByText("SECRET BODY")).toBeInTheDocument();

    mockGetSkill.mockRejectedValue(new ApiError("slow down", 429, "Too Many Requests"));
    await act(() => queryClient.invalidateQueries());
    await waitFor(() => expect(mockGetSkill).toHaveBeenCalledTimes(2));

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByText("SECRET BODY")).toBeInTheDocument();
  });

  it("disables an assigned skill without removing it", async () => {
    const user = userEvent.setup();
    renderSkillsTab({
      skills: [
        {
          id: "skill-1",
          name: "Review changes",
          enabled: true,
        },
      ],
    });

    await user.click(screen.getByRole("switch", { name: /Toggle Review changes/i }));

    expect(mockSetAgentSkillEnabled).toHaveBeenCalledWith(
      "agent-1",
      "skill-1",
      false,
    );
    expect(mockRemoveAgentSkill).not.toHaveBeenCalled();
  });

  it("shows inherited skills discovered from the assigned runtime", async () => {
    mockRuntimeCapabilities.mockResolvedValue({
      skills: [
        {
          key: "local-review",
          name: "Local review",
          description: "Host-level review workflow",
          source_path: "~/.codex/skills/local-review",
          provider: "codex",
          root: "provider",
          file_count: 2,
        },
      ],
      supported: true,
      mcpServers: [],
      mcpSupported: true,
    });

    renderSkillsTab({}, onlineRuntime);

    expect(await screen.findByText("Local review")).toBeInTheDocument();
    expect(screen.getByText("Host-level review workflow")).toBeInTheDocument();
  });

  it("turns a controllable inherited skill off for this agent", async () => {
    const user = userEvent.setup();
    mockRuntimeCapabilities.mockResolvedValue({
      skills: [
        {
          key: "local-review",
          name: "Local review",
          source_path: "~/.codex/skills/local-review",
          provider: "codex",
          root: "provider",
          can_disable: true,
          file_count: 1,
        },
      ],
      supported: true,
      mcpServers: [],
      mcpSupported: true,
    });

    renderSkillsTab({}, onlineRuntime);
    await user.click(
      await screen.findByRole("switch", {
        name: /Toggle inherited Local review/i,
      }),
    );

    expect(mockSetAgentRuntimeSkillEnabled).toHaveBeenCalledWith("agent-1", {
      runtime_id: "runtime-1",
      root: "provider",
      key: "local-review",
      name: "Local review",
      plugin: undefined,
      enabled: false,
    });
  });

  it("renders a persisted inherited-skill override as off", async () => {
    mockRuntimeCapabilities.mockResolvedValue({
      skills: [
        {
          key: "local-review",
          name: "Local review",
          source_path: "~/.codex/skills/local-review",
          provider: "codex",
          root: "provider",
          can_disable: true,
          file_count: 1,
        },
      ],
      supported: true,
      mcpServers: [],
      mcpSupported: true,
    });

    renderSkillsTab(
      {
        disabled_runtime_skills: [
          {
            runtime_id: "runtime-1",
            provider: "codex",
            root: "provider",
            key: "local-review",
          },
        ],
      },
      onlineRuntime,
    );

    expect(
      await screen.findByRole("switch", {
        name: /Toggle inherited Local review/i,
      }),
    ).not.toBeChecked();
  });

  describe("inherited skill navigation", () => {
    function skill(
      key: string,
      name: string,
      description: string,
      plugin?: string,
    ): RuntimeLocalSkillSummary {
      return {
        key,
        name,
        description,
        plugin,
        provider: "codex",
        root: plugin ? "plugin" : "provider",
        source_path: name,
        file_count: 1,
        can_disable: true,
      };
    }

    const skills = [
      skill("release", "Zulu", "Release checklist", "none"),
      skill("map", "Atlas", "Team atlas", "Toolbox"),
      skill("draft", "Draft", "Standalone draft"),
      skill("map", "Atlas", "Release atlas", "none"),
    ];

    beforeEach(() => {
      mockRuntimeCapabilities.mockResolvedValue({ supported: true, skills });
    });

    async function select(
      user: ReturnType<typeof userEvent.setup>,
      label: string,
      option: string,
    ) {
      await user.click(screen.getByRole("combobox", { name: label }));
      await user.click(await screen.findByRole("option", { name: option }));
    }

    it("combines search, plugin and switch state for a read-only viewer", async () => {
      const user = userEvent.setup();
      renderSkillsTab(
        {
          skills: [{ id: "assigned", name: "Workspace guide", description: "Shared guide" }],
          disabled_runtime_skills: [
            {
              runtime_id: onlineRuntime.id,
              provider: "codex",
              root: "plugin",
              key: "map",
              plugin: "none",
            },
          ],
        },
        onlineRuntime,
        "user-1",
        false,
      );

      const search = await screen.findByRole("searchbox");
      await user.type(search, "  tOoLbOx  ");
      expect(screen.getByRole("status")).toHaveTextContent("1 of 4");
      expect(screen.getByText("Team atlas")).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Clear search" }));
      expect(search).toHaveFocus();
      await user.type(search, "  aTLaS  ");
      expect(screen.getByRole("status")).toHaveTextContent("2 of 4");
      await select(user, "State", "Off");
      await waitFor(() => expect(screen.getByText("Release atlas")).toBeVisible());
      expect(screen.queryByText("Team atlas")).not.toBeInTheDocument();
      await select(user, "Plugin", "none");
      expect(screen.getByRole("status")).toHaveTextContent("1 of 4");
      await select(user, "State", "On");
      await waitFor(() => expect(screen.getByText("No matching skills")).toBeVisible());
      expect(screen.getByRole("status")).toHaveTextContent("0 of 4");
      expect(screen.getByText("Workspace guide")).toBeVisible();

      await user.click(screen.getByRole("button", { name: "Reset" }));
      expect(search).toHaveValue("");
      expect(screen.getByRole("status")).toHaveTextContent("4 of 4");
      await select(user, "Plugin", "No plugin");
      expect(screen.getByRole("status")).toHaveTextContent("1 of 4");
      await waitFor(() => expect(screen.getByText("Standalone draft")).toBeVisible());
      expect(screen.queryByRole("switch")).not.toBeInTheDocument();
      expect(mockSetAgentRuntimeSkillEnabled).not.toHaveBeenCalled();
      expect(mockRuntimeCapabilities).toHaveBeenCalledTimes(1);
    });

    it("preserves discovery order and sorts equal names stably", async () => {
      const user = userEvent.setup();
      renderSkillsTab({}, onlineRuntime);
      await screen.findByRole("list");
      const descriptions = () =>
        screen
          .getAllByText((text) => skills.some((row) => row.description === text))
          .map((item) => item.textContent);
      const discoveryOrder = [
        "Release checklist",
        "Team atlas",
        "Standalone draft",
        "Release atlas",
      ];
      expect(descriptions()).toEqual(discoveryOrder);
      await select(user, "Sort", "Name");
      expect(descriptions()).toEqual([
        "Team atlas",
        "Release atlas",
        "Standalone draft",
        "Release checklist",
      ]);
      await select(user, "Sort", "Plugin, then name");
      expect(descriptions()).toEqual([
        "Standalone draft",
        "Release atlas",
        "Release checklist",
        "Team atlas",
      ]);
      await select(user, "Sort", "Runtime order");
      expect(descriptions()).toEqual(discoveryOrder);
    });

    it("opens and toggles the selected plugin's copy of a same-name skill", async () => {
      const user = userEvent.setup();
      renderSkillsTab({}, onlineRuntime);
      const search = await screen.findByRole("searchbox");
      await select(user, "Plugin", "Toolbox");
      await user.type(search, "absent");
      await user.click(screen.getByRole("button", { name: "Clear search" }));
      expect(screen.getByRole("status")).toHaveTextContent("1 of 4");
      await user.click(screen.getByRole("button", { name: /Atlas.*Team atlas/ }));
      const dialog = await screen.findByRole("dialog", { name: "Atlas" });
      expect(within(dialog).getByText("Toolbox")).toBeInTheDocument();
      await user.keyboard("{Escape}");
      await user.click(await screen.findByRole("switch", { name: "Toggle inherited Atlas" }));
      expect(mockSetAgentRuntimeSkillEnabled).toHaveBeenCalledWith("agent-1", {
        runtime_id: "runtime-1",
        root: "plugin",
        key: "map",
        name: "Atlas",
        plugin: "Toolbox",
        enabled: false,
      });
    });

    it("falls back to all plugins when rediscovery removes the selected plugin", async () => {
      const user = userEvent.setup();
      renderSkillsTab({}, onlineRuntime);
      await screen.findByRole("searchbox");
      await select(user, "Plugin", "Toolbox");
      expect(screen.getByRole("status")).toHaveTextContent("1 of 4");
      mockRuntimeCapabilities.mockResolvedValue({ supported: true, skills: [skills[2]] });
      await user.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(screen.getByText("Standalone draft")).toBeVisible());
      expect(screen.getByRole("combobox", { name: "Plugin" })).toHaveTextContent("All plugins");
    });
  });

  it("shows a permission notice when capability discovery is forbidden", async () => {
    mockRuntimeCapabilities.mockRejectedValue(
      new ApiError("insufficient permissions", 403, "Forbidden"),
    );

    renderSkillsTab({}, onlineRuntime);

    expect(
      await screen.findByText(
        "You don't have permission to view this runtime's skills.",
      ),
    ).toBeInTheDocument();
  });

  it("does not discover skills for another member's private runtime", async () => {
    renderSkillsTab({}, { ...onlineRuntime, owner_id: "user-2" }, "admin-1");

    expect(
      await screen.findByText(
        "You don't have permission to view this runtime's skills.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
    expect(mockRuntimeCapabilities).not.toHaveBeenCalled();
  });

  it("shows a retry notice when capability discovery fails", async () => {
    mockRuntimeCapabilities.mockRejectedValue(
      new Error("daemon did not respond within 3 minutes"),
    );

    renderSkillsTab({}, onlineRuntime);

    expect(
      await screen.findByText("Couldn't discover runtime skills. Try again."),
    ).toBeInTheDocument();
  });
});
