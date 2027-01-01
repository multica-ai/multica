// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { AgentActivity } from "@multica/core/agents";
import { configStore } from "@multica/core/config";
import {
  COMPOSIO_MCP_APPS_FLAG,
  QODER_AGENT_ENVIRONMENT_FLAG,
} from "@multica/core/feature-flags";
import type { Agent, AgentRuntime, MemberWithUser } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { signInForTest } from "../../test/session";

const pickers = vi.hoisted(() => ({
  runtime: null as null | {
    runtimes: AgentRuntime[];
    canEdit?: boolean;
    onChange: (id: string) => void;
  },
  model: null as null | { canEdit?: boolean; onChange: (model: string) => void },
}));
const activityRef = vi.hoisted(() => ({
  current: new Map<string, unknown>(),
}));
const mockInitiateListModels = vi.hoisted(() => vi.fn());
const appsApi = vi.hoisted(() => ({
  listAgentApps: vi.fn(),
  getAppsOverview: vi.fn(),
  listAppCatalog: vi.fn(),
  getQoderConnection: vi.fn(),
  listQoderWorkspaceEnvironments: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    initiateListModels: (...args: unknown[]) => mockInitiateListModels(...args),
    getListModelsResult: vi.fn(),
    ...appsApi,
  },
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));
vi.mock("@multica/core/agents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/agents")>()),
  useWorkspaceActivityMap: () => ({ byAgent: activityRef.current, loading: false }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="avatar" />,
}));
vi.mock("./agent-presence-indicator", () => ({
  AgentPresenceIndicator: () => <span>presence</span>,
}));
vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: (props: NonNullable<typeof pickers.runtime>) => {
    pickers.runtime = props;
    return <div data-testid="runtime-picker" />;
  },
}));
vi.mock("./inspector/model-picker", () => ({
  ModelPicker: (props: NonNullable<typeof pickers.model>) => {
    pickers.model = props;
    return <div data-testid="model-picker" />;
  },
}));

import { AgentPropertiesPanel } from "./agent-properties-panel";

function runtime(id: string, provider: string): AgentRuntime {
  return {
    id,
    workspace_id: "workspace-1",
    daemon_id: null,
    name: id,
    runtime_mode: provider === "qoder_cloud" ? "cloud" : "local",
    provider,
    launch_header: "",
    status: "online",
    device_info: "",
    metadata: {},
    owner_id: "user-1",
    visibility: "public",
    last_seen_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const claude = runtime("rt-claude", "claude");
const qoder = runtime("rt-qoder", "qoder_cloud");

const owner = { user_id: "user-2", name: "Ada" } as MemberWithUser;

function agentOn(bound: AgentRuntime, over: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "workspace-1",
    name: "Lambda",
    description: "",
    runtime_id: bound.id,
    runtime_config: {},
    model: "",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
    created_at: "2026-05-28T00:00:00Z",
    ...over,
  } as Agent;
}

function renderPanel(
  bound: AgentRuntime,
  {
    agent = agentOn(bound),
    canEdit = true,
  }: { agent?: Agent; canEdit?: boolean } = {},
) {
  const onUpdate = vi.fn(async () => {});
  const onEditAccess = vi.fn();
  const onOpenSettings = vi.fn();
  renderWithI18n(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <AgentPropertiesPanel
        agent={agent}
        runtime={bound}
        runtimes={[claude, qoder]}
        presence={null}
        owner={owner}
        members={[owner]}
        currentUserId="user-1"
        canEdit={canEdit}
        onUpdate={onUpdate}
        onEditAccess={onEditAccess}
        onOpenSettings={onOpenSettings}
      />
    </QueryClientProvider>,
  );
  return { onUpdate, onEditAccess, onOpenSettings };
}

function activityToday(total: number, completed: number, failed: number): AgentActivity {
  const buckets = Array.from({ length: 30 }, () => ({
    total: 0,
    failed: 0,
    completed: 0,
    cancelled: 0,
  }));
  buckets[29] = { total, failed, completed, cancelled: total - completed - failed };
  return { buckets, daysSinceCreated: 30 };
}

beforeEach(() => {
  signInForTest();
  pickers.runtime = null;
  pickers.model = null;
  activityRef.current = new Map();
  mockInitiateListModels.mockReset();
  configStore.getState().setFeatureFlags({ [COMPOSIO_MCP_APPS_FLAG]: false });
  appsApi.getQoderConnection.mockResolvedValue({
    environmentId: "env_default",
  });
  appsApi.listQoderWorkspaceEnvironments.mockResolvedValue([
    { id: "env_default", name: "Web", archivedAt: null, type: "cloud" },
    { id: "env_override", name: "Build", archivedAt: null, type: "cloud" },
  ]);
});
afterEach(cleanup);

describe("AgentPropertiesPanel", () => {
  it("lists the agent's properties", () => {
    renderPanel(claude);

    for (const label of [
      "Properties",
      "Status",
      "Owner",
      "Runtime",
      "CLI",
      "Model",
      "Access",
      "Runs (7d)",
      "Created",
    ]) {
      expect(screen.getByText(label)).toBeInTheDocument();
    }
    expect(screen.getByText("Ada")).toBeInTheDocument();
    expect(screen.getByText("Claude")).toBeInTheDocument();
  });

  it("changes the runtime and clears the runtime-native model settings with it", () => {
    const { onUpdate } = renderPanel(claude);

    expect(pickers.runtime?.canEdit).toBe(true);
    pickers.runtime?.onChange("rt-other");
    expect(onUpdate).toHaveBeenCalledWith("agent-1", {
      runtime_id: "rt-other",
      model: "",
      thinking_level: "",
      service_tier: "",
    });
  });

  it("changes the model in place", () => {
    const { onUpdate } = renderPanel(claude);

    expect(pickers.model?.canEdit).toBe(true);
    pickers.model?.onChange("sonnet");
    expect(onUpdate).toHaveBeenCalledWith(
      "agent-1",
      expect.objectContaining({ model: "sonnet" }),
    );
  });

  it("keeps runtime and model read-only for someone who cannot edit", () => {
    renderPanel(claude, { canEdit: false });

    expect(pickers.runtime?.canEdit).toBe(false);
    expect(pickers.model?.canEdit).toBe(false);
  });

  it("does not offer the Qoder runtime to other agents", () => {
    renderPanel(claude);

    expect(pickers.runtime?.runtimes.map((r) => r.id)).toEqual(["rt-claude"]);
  });

  it("locks the runtime and shows the Qoder agent instead of a model on Qoder", () => {
    renderPanel(qoder, {
      agent: agentOn(qoder, { runtime_config: { qoder_agent_id: "qa-42" } }),
    });

    expect(pickers.runtime?.canEdit).toBe(false);
    expect(pickers.model).toBeNull();
    expect(screen.queryByText("Model")).not.toBeInTheDocument();
    expect(screen.getByText("Remote agent")).toBeInTheDocument();
    expect(screen.getByText("qa-42")).toBeInTheDocument();
    expect(mockInitiateListModels).not.toHaveBeenCalled();
  });

  it("shows the effective Qoder environment and its source", async () => {
    configStore.getState().setFeatureFlags({
      [COMPOSIO_MCP_APPS_FLAG]: false,
      [QODER_AGENT_ENVIRONMENT_FLAG]: true,
    });
    renderPanel(qoder, {
      agent: agentOn(qoder, {
        runtime_config: {
          qoder_agent_id: "qa-42",
          qoder_environment_id: "env_override",
        },
      }),
    });
    await waitFor(() =>
      expect(screen.getByText("Build")).toBeInTheDocument(),
    );
    expect(screen.getByText(/Agent override/)).toBeInTheDocument();
  });

  it("shows the connection default Qoder environment when the agent has no override", async () => {
    configStore.getState().setFeatureFlags({
      [COMPOSIO_MCP_APPS_FLAG]: false,
      [QODER_AGENT_ENVIRONMENT_FLAG]: true,
    });
    renderPanel(qoder, {
      agent: agentOn(qoder, { runtime_config: { qoder_agent_id: "qa-42" } }),
    });
    await waitFor(() =>
      expect(screen.getByText("Web")).toBeInTheDocument(),
    );
    expect(screen.getByText(/Connection default/)).toBeInTheDocument();
  });

  it("opens the access form from the Access value", () => {
    const { onEditAccess } = renderPanel(claude, {
      agent: agentOn(claude, { permission_mode: "private", invocation_targets: [] }),
    });

    fireEvent.click(screen.getByRole("button", { name: /^Access: .+\. Change access$/ }));
    expect(onEditAccess).toHaveBeenCalledTimes(1);
  });

  it("opens the full settings from All settings", () => {
    const { onOpenSettings } = renderPanel(claude);

    fireEvent.click(screen.getByRole("button", { name: "All settings" }));
    expect(onOpenSettings).toHaveBeenCalledTimes(1);
  });

  it("counts the last 7 days of runs with their success rate", () => {
    activityRef.current = new Map([["agent-1", activityToday(4, 3, 1)]]);
    renderPanel(claude);

    expect(screen.getByText("4")).toBeInTheDocument();
    expect(screen.getByText("75% success")).toBeInTheDocument();
  });

  it("names cancelled runs, which the success rate leaves out", () => {
    activityRef.current = new Map([["agent-1", activityToday(293, 34, 0)]]);
    renderPanel(claude);

    expect(screen.getByText("293")).toBeInTheDocument();
    expect(screen.getByText("100% success")).toBeInTheDocument();
    expect(screen.getByText("259 cancelled")).toBeInTheDocument();
  });

  it("shows no success rate before the agent has run", () => {
    renderPanel(claude);

    expect(screen.getByText("0")).toBeInTheDocument();
    expect(screen.queryByText(/% success/)).not.toBeInTheDocument();
  });
});

describe("AgentPropertiesPanel Apps line", () => {
  const account = (slug: string, status = "active") => ({
    id: `c-${slug}`,
    toolkit_slug: slug,
    status,
    connected_at: "",
    last_used_at: null,
  });

  function withApps(scopes: Record<string, "team" | "personal">, personal: ReturnType<typeof account>[]) {
    configStore.getState().setFeatureFlags({ [COMPOSIO_MCP_APPS_FLAG]: true });
    appsApi.listAgentApps.mockResolvedValue({
      apps: Object.entries(scopes).map(([toolkit_slug, account_scope]) => ({
        agent_id: "agent-1",
        toolkit_slug,
        account_scope,
        level: "write",
      })),
    });
    appsApi.getAppsOverview.mockResolvedValue({
      catalog_mode: "all",
      can_manage: false,
      team: [],
      personal,
      agent_apps: [],
    });
    appsApi.listAppCatalog.mockResolvedValue({ catalog_mode: "all", apps: [] });
  }

  it("is absent while Connected Apps is off", () => {
    renderPanel(claude);

    expect(screen.queryByText("Apps")).not.toBeInTheDocument();
    expect(appsApi.listAgentApps).not.toHaveBeenCalled();
  });

  it("leads with the apps that still need the viewer's account", async () => {
    withApps(
      { gmail: "personal", googlecalendar: "personal", notion: "personal", posthog: "team" },
      [account("gmail"), account("notion", "expired")],
    );
    renderPanel(claude);

    expect(
      await screen.findByRole("button", { name: "Apps: 2 need your account. Show apps" }),
    ).toHaveClass("text-warning");
  });

  it("counts the apps when the viewer has every account they need", async () => {
    withApps({ gmail: "personal", posthog: "team" }, [account("gmail")]);
    renderPanel(claude);

    expect(await screen.findByText("2 apps")).toBeInTheDocument();
  });

  it("reads None without apps and scrolls to the Apps section", async () => {
    withApps({}, []);
    const section = document.createElement("div");
    section.id = "agent-apps-agent-1";
    section.tabIndex = -1;
    section.scrollIntoView = vi.fn();
    document.body.append(section);
    renderPanel(claude);

    fireEvent.click(await screen.findByRole("button", { name: "Apps: None. Show apps" }));
    expect(section.scrollIntoView).toHaveBeenCalled();
    expect(section).toHaveFocus();
    section.remove();
  });

  it("is not offered on a Qoder runtime", () => {
    withApps({ gmail: "personal" }, []);
    renderPanel(qoder);

    expect(screen.queryByText("Apps")).not.toBeInTheDocument();
  });
});
