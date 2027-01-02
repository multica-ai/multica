// @vitest-environment jsdom

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { EMPTY_AGENT_DRAFT } from "@multica/core/agents";
import type {
  AgentDetail,
  MemberWithUser,
  RuntimeDevice,
  RuntimeModelListRequest,
  UserRuntimePreference,
} from "@multica/core/types";
import type { NavigationAdapter } from "../../navigation";
import {
  applyRuntimePreferencePatch,
  buildRuntimePreferenceDraftPatch,
  resolvePreferredCreateRuntime,
} from "./runtime-preference-seed";

const { WS, USER_ID } = vi.hoisted(() => ({
  WS: "ws-1",
  USER_ID: "user-1",
}));

const apiMocks = vi.hoisted(() => ({
  getUserRuntimePreference: vi.fn(),
  listRuntimes: vi.fn(),
  listMembers: vi.fn(),
  listSkills: vi.fn(),
  listAgents: vi.fn(),
  getAgent: vi.fn(),
  getQoderConnection: vi.fn(),
  listAgentBuilderSessions: vi.fn(),
  getWorkspaceFeatures: vi.fn(),
  suggestAgentAvatar: vi.fn(),
  initiateListModels: vi.fn(),
  getListModelsResult: vi.fn(),
  createAgent: vi.fn(),
  addSquadMember: vi.fn(),
  createAgentBuilderSession: vi.fn(),
  saveAgentBuilderDraft: vi.fn(),
}));

const navState = vi.hoisted(() => ({
  pathname: "/acme/agents/new/manual",
  searchParams: new URLSearchParams("runtime=rt-codex"),
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  hash: "",
  getShareableUrl: (path: string) => path,
}));

vi.mock("@multica/core/api", () => {
  class ApiError extends Error {
    status: number;
    body: unknown;
    constructor(
      message: string,
      status = 500,
      _statusText?: string,
      body?: unknown,
    ) {
      super(message);
      this.status = status;
      this.body = body;
    }
  }
  return {
    api: apiMocks,
    ApiError,
  };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => WS,
}));

vi.mock("@multica/core/paths", () => ({
  paths: {
    workspace: (slug: string) => ({
      agents: () => `/${slug}/agents`,
      newAgent: () => `/${slug}/agents/new`,
      newAgentManual: () => `/${slug}/agents/new/manual`,
      newAgentDone: (id: string) => `/${slug}/agents/new/done/${id}`,
      newAgentAiSession: (id: string) => `/${slug}/agents/new/ai/${id}`,
      runtimes: () => `/${slug}/runtimes`,
      runtimeDetail: (loc: string) => `/${slug}/runtimes/${loc}`,
      squadDetail: (id: string) => `/${slug}/squads/${id}`,
      agentDetail: (id: string) => `/${slug}/agents/${id}`,
      settings: () => `/${slug}/settings`,
    }),
  },
  useWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    agents: () => "/acme/agents",
    newAgent: () => "/acme/agents/new",
    newAgentManual: () => "/acme/agents/new/manual",
    newAgentDone: (id: string) => `/acme/agents/new/done/${id}`,
    newAgentAiSession: (id: string) => `/acme/agents/new/ai/${id}`,
    runtimes: () => "/acme/runtimes",
    runtimeDetail: (loc: string) => `/acme/runtimes/${loc}`,
    squadDetail: (id: string) => `/acme/squads/${id}`,
    agentDetail: (id: string) => `/acme/agents/${id}`,
    settings: () => "/acme/settings",
  }),
}));

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: USER_ID, name: "Alice" } };
  return {
    useAuthStore: Object.assign(
      (selector?: (s: typeof state) => unknown) =>
        selector ? selector(state) : state,
      { getState: () => state },
    ),
  };
});

vi.mock("@multica/core/realtime", () => ({
  useWSEvent: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() },
}));

vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => null,
}));
vi.mock("../components/skill-multi-select", () => ({
  SkillMultiSelect: () => <div data-testid="skill-multi-select" />,
}));

const CODEX_RUNTIME: RuntimeDevice = {
  id: "rt-codex",
  workspace_id: WS,
  daemon_id: "daemon-1",
  name: "Codex Local",
  runtime_mode: "local",
  provider: "codex",
  launch_header: "codex",
  status: "online",
  owner_id: USER_ID,
  visibility: "public",
  device_info: "MacBook Pro",
  metadata: {},
  last_seen_at: "2026-12-16T00:00:00Z",
  created_at: "2026-12-16T00:00:00Z",
  updated_at: "2026-12-16T00:00:00Z",
};

const CLAUDE_RUNTIME: RuntimeDevice = {
  ...CODEX_RUNTIME,
  id: "rt-claude",
  name: "Claude Local",
  provider: "claude",
  launch_header: "claude",
};

const QODER_RUNTIME: RuntimeDevice = {
  ...CODEX_RUNTIME,
  id: "rt-qoder",
  name: "Qoder Cloud",
  runtime_mode: "cloud",
  provider: "qoder_cloud",
};

const BASE_PREF: UserRuntimePreference = {
  runtime_id: "rt-codex",
  model: "",
  thinking_level: "",
  service_tier: "",
  max_concurrent_tasks: 0,
  prioritize_over_recommended: false,
  persisted: false,
  editable: true,
  resolution_status: "ready",
};

const MEMBER: MemberWithUser = {
  id: "mem-1",
  workspace_id: WS,
  user_id: USER_ID,
  role: "owner",
  created_at: "2026-12-16T00:00:00Z",
  name: "Alice",
  email: "alice@example.com",
  avatar_url: null,
};

const CODEX_MODELS: RuntimeModelListRequest = {
  id: "req-1",
  runtime_id: "rt-codex",
  status: "completed",
  supported: true,
  models: [
    {
      id: "gpt-5.4",
      label: "GPT 5.4",
      default: true,
      thinking: {
        supported_levels: [
          { value: "medium", label: "Medium" },
          { value: "high", label: "High" },
        ],
        default_level: "medium",
      },
      service_tiers: [
        { id: "priority", name: "Fast", description: "1.5x speed" },
      ],
    },
  ],
  unavailable_models: [],
  created_at: "2026-12-16T00:00:00Z",
  updated_at: "2026-12-16T00:00:00Z",
};

describe("runtime-preference-seed pure helpers", () => {
  it("resolves null when preference is unpersisted or unavailable", () => {
    expect(
      resolvePreferredCreateRuntime(BASE_PREF, [CODEX_RUNTIME], USER_ID),
    ).toBeNull();
    expect(
      resolvePreferredCreateRuntime(
        { ...BASE_PREF, persisted: true, runtime_id: "rt-missing" },
        [CODEX_RUNTIME],
        USER_ID,
      ),
    ).toBeNull();
    expect(
      resolvePreferredCreateRuntime(
        { ...BASE_PREF, persisted: true },
        [{ ...CODEX_RUNTIME, status: "offline" }],
        USER_ID,
      ),
    ).toBeNull();
    expect(
      resolvePreferredCreateRuntime(
        { ...BASE_PREF, persisted: true },
        [{ ...CODEX_RUNTIME, visibility: "private", owner_id: "other-user" }],
        USER_ID,
      ),
    ).toBeNull();
    expect(
      resolvePreferredCreateRuntime(
        { ...BASE_PREF, persisted: true, runtime_id: "rt-qoder" },
        [QODER_RUNTIME],
        USER_ID,
      ),
    ).toBeNull();
  });

  it("builds full bundle for persisted online local runtime and falls back cleanly", () => {
    const patch = buildRuntimePreferenceDraftPatch({
      pref: {
        ...BASE_PREF,
        persisted: true,
        runtime_id: "rt-codex",
        model: "gpt-5.4",
        thinking_level: "high",
        service_tier: "priority",
        max_concurrent_tasks: 8,
      },
      runtimeId: "rt-codex",
      runtimes: [CODEX_RUNTIME, CLAUDE_RUNTIME],
      currentUserId: USER_ID,
    });
    expect(patch).toEqual({
      model: "gpt-5.4",
      thinkingLevel: "high",
      serviceTier: "priority",
      maxConcurrentTasks: 8,
    });

    // Model unavailable skips stale model/thinking/speed while keeping concurrency.
    expect(
      buildRuntimePreferenceDraftPatch({
        pref: {
          ...BASE_PREF,
          persisted: true,
          runtime_id: "rt-codex",
          model: "stale-model",
          thinking_level: "high",
          service_tier: "priority",
          max_concurrent_tasks: 9,
          resolution_status: "model_unavailable",
        },
        runtimeId: "rt-codex",
        runtimes: [CODEX_RUNTIME],
        currentUserId: USER_ID,
      }),
    ).toEqual({ maxConcurrentTasks: 9 });

    // Choosing a different runtime in Step 1 skips runtime-bound fields but keeps concurrency.
    expect(
      buildRuntimePreferenceDraftPatch({
        pref: {
          ...BASE_PREF,
          persisted: true,
          runtime_id: "rt-codex",
          model: "gpt-5.4",
          thinking_level: "high",
          service_tier: "priority",
          max_concurrent_tasks: 9,
        },
        runtimeId: "rt-claude",
        runtimes: [CODEX_RUNTIME, CLAUDE_RUNTIME],
        currentUserId: USER_ID,
      }),
    ).toEqual({ maxConcurrentTasks: 9 });

    // Zero concurrency leaves maxConcurrentTasks omitted.
    expect(
      buildRuntimePreferenceDraftPatch({
        pref: {
          ...BASE_PREF,
          persisted: true,
          runtime_id: "rt-codex",
          max_concurrent_tasks: 0,
        },
        runtimeId: "rt-codex",
        runtimes: [CODEX_RUNTIME],
        currentUserId: USER_ID,
      }),
    ).toBeNull();
  });

  it("applyRuntimePreferencePatch respects user-touched fields", () => {
    const next = applyRuntimePreferencePatch(
      { ...EMPTY_AGENT_DRAFT, runtimeId: "rt-codex", model: "custom-model" },
      {
        model: "gpt-5.4",
        thinkingLevel: "high",
        serviceTier: "priority",
        maxConcurrentTasks: 8,
      },
      new Set(["model"]),
    );
    expect(next).toMatchObject({
      model: "custom-model",
      thinkingLevel: "",
      serviceTier: "",
      maxConcurrentTasks: 8,
    });
  });
});

async function mountChooseRuntime(search = "") {
  navState.pathname = "/acme/agents/new";
  navState.searchParams = new URLSearchParams(search);
  const { I18nProvider } = await import("@multica/core/i18n/react");
  const { NavigationProvider } = await import("../../navigation");
  const { getTestResources } = await import("../../test/i18n");
  const { ChooseRuntimePage } = await import("./choose-runtime-page");
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const resources = getTestResources("en");
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={resources}>
          <NavigationProvider
            value={navState as unknown as NavigationAdapter}
          >
            {children}
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
  }
  return render(<ChooseRuntimePage />, { wrapper: Wrapper });
}

async function mountManualCreate(
  search = "runtime=rt-codex",
  seedStore?: (
    store: (typeof import("@multica/core/agents"))["useManualAgentDraftStore"],
    helpers: typeof import("@multica/core/agents"),
  ) => void,
) {
  navState.pathname = "/acme/agents/new/manual";
  navState.searchParams = new URLSearchParams(search);

  const agentsMod = await import("@multica/core/agents");
  agentsMod.useManualAgentDraftStore.getState().clearDraft();
  seedStore?.(agentsMod.useManualAgentDraftStore, agentsMod);

  const { I18nProvider } = await import("@multica/core/i18n/react");
  const { NavigationProvider } = await import("../../navigation");
  const { getTestResources } = await import("../../test/i18n");
  const { ManualCreateAgentPage } = await import("./manual-create-agent-page");
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const resources = getTestResources("en");
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={resources}>
          <NavigationProvider
            value={navState as unknown as NavigationAdapter}
          >
            {children}
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
  }
  const view = render(<ManualCreateAgentPage />, { wrapper: Wrapper });
  return { ...view, agentsMod };
}

describe("ChooseRuntimePage & ManualCreateAgentPage runtime preference integration", () => {
  beforeEach(() => {
    vi.clearAllMocks();

    apiMocks.getUserRuntimePreference.mockResolvedValue(BASE_PREF);
    apiMocks.listRuntimes.mockResolvedValue([CODEX_RUNTIME, CLAUDE_RUNTIME]);
    apiMocks.listMembers.mockResolvedValue([MEMBER]);
    apiMocks.listSkills.mockResolvedValue([]);
    apiMocks.listAgents.mockResolvedValue([]);
    apiMocks.getAgent.mockResolvedValue(null);
    apiMocks.getQoderConnection.mockResolvedValue({
      available: false,
      configured: false,
      enabled: false,
      status: "stopped",
    });
    apiMocks.listAgentBuilderSessions.mockResolvedValue([]);
    apiMocks.getWorkspaceFeatures.mockResolvedValue({
      features: { agent_invocation_members: "available" },
    });
    apiMocks.suggestAgentAvatar.mockResolvedValue("/api/agent-avatars/v1/1.png");
    apiMocks.initiateListModels.mockResolvedValue(CODEX_MODELS);
    apiMocks.getListModelsResult.mockResolvedValue(CODEX_MODELS);
    apiMocks.createAgent.mockResolvedValue({
      id: "agent-new",
      name: "Created",
      runtime_id: "rt-codex",
      skills: [],
      custom_args: [],
      invocation_targets: [],
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("Step 1 preselects persisted local runtime", async () => {
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
    });

    await mountChooseRuntime();

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => {
      expect(nextBtn).toBeEnabled();
      expect(
        screen.getByRole("button", { name: /Codex Local/ }),
      ).toHaveAttribute("aria-pressed", "true");
    });
    fireEvent.click(nextBtn);
    expect(navState.push).toHaveBeenCalledWith(
      "/acme/agents/new/manual?runtime=rt-codex",
    );
  });

  it("Step 1 honors explicit ?runtime= param over persisted preference", async () => {
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
    });

    await mountChooseRuntime("runtime=rt-claude");

    const nextBtn = screen.getByRole("button", { name: "Next" });
    await waitFor(() => {
      expect(nextBtn).toBeEnabled();
      expect(
        screen.getByRole("button", { name: /Claude Local/ }),
      ).toHaveAttribute("aria-pressed", "true");
    });
    fireEvent.click(nextBtn);
    expect(navState.push).toHaveBeenCalledWith(
      "/acme/agents/new/manual?runtime=rt-claude",
    );
  });

  it("Step 1 leaves selection unset when persisted runtime is offline", async () => {
    apiMocks.listRuntimes.mockResolvedValue([
      { ...CODEX_RUNTIME, status: "offline" },
      CLAUDE_RUNTIME,
    ]);
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
    });

    await mountChooseRuntime();

    const nextBtn = screen.getByRole("button", { name: "Next" });
    const machineRow = await screen.findByRole("button", { expanded: false });
    await waitFor(() => {
      expect(apiMocks.getUserRuntimePreference).toHaveBeenCalledTimes(1);
    });
    await act(async () => {});
    expect(nextBtn).toBeDisabled();

    // Expand the machine group to verify neither runtime was preselected.
    fireEvent.click(machineRow);
    expect(
      screen.getByRole("button", { name: /Claude Local/ }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      screen.getByRole("button", { name: /Codex Local/ }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(nextBtn).toBeDisabled();
  });

  it("Step 2 prefills model, thinking, speed, concurrency for Smart & Fixed and allows editing without dirtying local draft store", async () => {
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
      model: "gpt-5.4",
      thinking_level: "high",
      service_tier: "priority",
      max_concurrent_tasks: 7,
    });

    const { agentsMod } = await mountManualCreate("runtime=rt-codex");

    await waitFor(() => {
      expect(screen.getByText("gpt-5.4")).toBeInTheDocument();
      expect(
        (
          screen.getByRole("spinbutton", {
            name: "Concurrency",
          }) as HTMLInputElement
        ).value,
      ).toBe("7");
    });

    // Untouched auto-prefill must not persist an orphan draft entry.
    await act(async () => {});
    expect(
      agentsMod.useManualAgentDraftStore.getState().draft.byOwner,
    ).toEqual({});

    // Edit concurrency and name, then submit in Smart runtime mode.
    const nameInput = screen.getByRole("textbox", { name: "Name" });
    fireEvent.change(nameInput, { target: { value: "Pref Agent" } });
    const concInput = screen.getByRole("spinbutton", {
      name: "Concurrency",
    });
    fireEvent.change(concInput, { target: { value: "9" } });
    fireEvent.blur(concInput);

    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));

    await waitFor(() => {
      expect(apiMocks.createAgent).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "Pref Agent",
          runtime_id: "",
          cli: "codex",
          share_runtime: false,
          model: "gpt-5.4",
          thinking_level: "high",
          service_tier: "priority",
          max_concurrent_tasks: 9,
        }),
      );
    });

    // Switch to Fixed runtime in a fresh session and confirm all fields stay populated.
    cleanup();
    const { agentsMod: fixedAgentsMod } = await mountManualCreate(
      "runtime=rt-codex",
    );
    await waitFor(() => {
      expect(screen.getByText("gpt-5.4")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("radio", { name: /fixed runtime/i }));
    const fixedConc = await screen.findByRole("spinbutton", {
      name: "Concurrency",
    });
    expect((fixedConc as HTMLInputElement).value).toBe("7");
    expect(
      fixedAgentsMod.useManualAgentDraftStore.getState().draft.byOwner,
    ).toEqual({});

    fireEvent.change(screen.getByRole("textbox", { name: "Name" }), {
      target: { value: "Fixed Pref Agent" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create agent" }));

    await waitFor(() => {
      expect(apiMocks.createAgent).toHaveBeenLastCalledWith(
        expect.objectContaining({
          name: "Fixed Pref Agent",
          runtime_id: "rt-codex",
          share_runtime: true,
          model: "gpt-5.4",
          thinking_level: "high",
          service_tier: "priority",
          max_concurrent_tasks: 7,
        }),
      );
      expect(apiMocks.createAgent.mock.calls.at(-1)?.[0]).not.toHaveProperty(
        "cli",
      );
    });
  });

  it("does not overwrite a restored unfinished manual draft with preference values", async () => {
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
      model: "gpt-5.4",
      thinking_level: "high",
      service_tier: "priority",
      max_concurrent_tasks: 9,
    });

    await mountManualCreate("runtime=rt-codex", (store, { toStoredAgentDraft }) => {
      store.getState().setDraft({
        byOwner: {
          blank: {
            runtimeId: "rt-codex",
            draft: toStoredAgentDraft(
              {
                ...EMPTY_AGENT_DRAFT,
                name: "Unfinished Agent",
                model: "gpt-5.4",
                maxConcurrentTasks: 3,
              },
              null,
            ),
          },
        },
      });
    });

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue(
        "Unfinished Agent",
      );
      expect(
        (
          screen.getByRole("spinbutton", {
            name: "Concurrency",
          }) as HTMLInputElement
        ).value,
      ).toBe("3");
    });
  });

  it("does not apply workspace runtime preference on duplicate flow", async () => {
    const sourceAgent = {
      id: "agent-src",
      workspace_id: WS,
      runtime_id: "rt-codex",
      name: "Source Agent",
      description: "",
      instructions: "",
      avatar_url: null,
      runtime_mode: "local",
      runtime_config: {},
      custom_args: [],
      visibility: "private",
      permission_mode: "private",
      invocation_targets: [],
      status: "idle",
      max_concurrent_tasks: 2,
      model: "gpt-5.4",
      thinking_level: "medium",
      owner_id: USER_ID,
      skills: [],
      share_runtime: true,
      created_at: "2026-12-16T00:00:00Z",
      updated_at: "2026-12-16T00:00:00Z",
      archived_at: null,
      archived_by: null,
    } as unknown as AgentDetail;

    apiMocks.listAgents.mockResolvedValue([sourceAgent]);
    apiMocks.getAgent.mockResolvedValue(sourceAgent);
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      persisted: true,
      runtime_id: "rt-codex",
      model: "gpt-5.4",
      thinking_level: "high",
      max_concurrent_tasks: 11,
    });

    await mountManualCreate("duplicate=agent-src");

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue(
        "Source Agent (Copy)",
      );
      expect(
        (
          screen.getByRole("spinbutton", {
            name: "Concurrency",
          }) as HTMLInputElement
        ).value,
      ).toBe("2");
    });
    expect(apiMocks.getUserRuntimePreference).not.toHaveBeenCalled();
  });
});
