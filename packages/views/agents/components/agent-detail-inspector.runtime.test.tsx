// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import type {
  Agent,
  AgentRuntime,
  RuntimeModelListRequest,
} from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import zhHans from "../../locales/zh-Hans/agents.json";

const picker = vi.hoisted(() => ({
  props: null as null | { runtimes: AgentRuntime[]; canEdit?: boolean },
}));
const mockInitiateListModels = vi.hoisted(() => vi.fn());
const mockGetListModelsResult = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    initiateListModels: (...args: unknown[]) => mockInitiateListModels(...args),
    getListModelsResult: (...args: unknown[]) => mockGetListModelsResult(...args),
  },
}));
vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => <div data-testid="avatar-upload" />,
}));
vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: (props: { runtimes: AgentRuntime[]; canEdit?: boolean }) => {
    picker.props = props;
    return <div data-testid="runtime-picker" />;
  },
}));

import { AgentDetailInspector } from "./agent-detail-inspector";

function makeRuntime(id: string, provider: string, overrides: Partial<AgentRuntime> = {}): AgentRuntime {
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
    ...overrides,
  };
}

describe("AgentDetailInspector managed runtime settings", () => {
  const claude = makeRuntime("rt-claude", "claude");
  const qoder = makeRuntime("rt-qoder", "qoder_cloud");

  const contextDB = makeRuntime("rt-contextdb", "agents_api", { runtime_mode: "cloud" });

  function renderManagedInspector(bound: AgentRuntime, locale: "en" | "zh-Hans" = "en") {
    const agent = {
      id: "agent-1",
      workspace_id: "workspace-1",
      name: "Lambda",
      description: "",
      runtime_id: bound.id,
      model: "",
      max_concurrent_tasks: 6,
    } as Agent;
    renderWithI18n(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <AgentDetailInspector
          agent={agent}
          runtime={bound}
          runtimes={[claude, qoder, contextDB]}
          members={[]}
          currentUserId="user-1"
          canEdit
          onUpdate={vi.fn(async () => {})}
        />
      </QueryClientProvider>,
      { locale },
    );
  }

  beforeEach(() => {
    picker.props = null;
    mockInitiateListModels.mockReset();
    mockGetListModelsResult.mockReset();
  });
  afterEach(cleanup);

  it("locks the runtime and drops model overrides for a Qoder agent", () => {
    renderManagedInspector(qoder);
    expect(picker.props?.canEdit).toBe(false);
    expect(screen.queryByText("Model")).toBeNull();
    expect(
      screen.getByText("Model, tools and skills are set on the agent in Qoder Cloud Agents."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Concurrency")).toHaveValue(6);
    expect(mockInitiateListModels).not.toHaveBeenCalled();
  });

  it.each([
    { bound: contextDB, locale: "en", note: "Configure the model and remote tools on the bound agent in ContextDB Agents API. Bind workspace skills in Multica for self-hosted workers." },
    { bound: contextDB, locale: "zh-Hans", note: zhHans.inspector.agents_api_execution_note },
    { bound: qoder, locale: "zh-Hans", note: zhHans.inspector.qoder_execution_note },
  ] as const)("shows the execution note for $bound.provider in $locale", ({ bound, locale, note }) => {
    renderManagedInspector(bound, locale);
    expect(screen.getByText(note)).toBeInTheDocument();
    expect(screen.queryByText(bound === contextDB ? /Qoder Cloud Agents/ : /ContextDB Agents API/)).toBeNull();
  });

  it("does not offer managed runtimes to other agents", () => {
    renderManagedInspector(claude);
    expect(picker.props?.canEdit).toBe(true);
    expect(picker.props?.runtimes.map((r) => r.id)).toEqual(["rt-claude"]);
    expect(screen.getByText("Model")).toBeInTheDocument();
  });
});

describe("AgentDetailInspector runtime access", () => {
  const agent = {
    id: "agent-1",
    workspace_id: "workspace-1",
    name: "Lambda",
    description: "Test agent",
    runtime_id: "runtime-1",
  } as Agent;

  const privateRuntime = makeRuntime("runtime-1", "codex", {
    daemon_id: "daemon-1",
    name: "Private runtime",
    device_info: "Mac",
    owner_id: "user-2",
    visibility: "private",
  });

  const completedModelsRequest = {
    id: "request-1",
    runtime_id: privateRuntime.id,
    status: "completed",
    models: [],
    supported: true,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } satisfies RuntimeModelListRequest;

  let queryClient: QueryClient;

  function renderAccessInspector(currentUserId: string) {
    renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <AgentDetailInspector
          agent={agent}
          runtime={privateRuntime}
          runtimes={[privateRuntime]}
          members={[]}
          currentUserId={currentUserId}
          canEdit
          onUpdate={vi.fn(async () => {})}
        />
      </QueryClientProvider>,
    );
  }

  beforeEach(() => {
    vi.clearAllMocks();
    picker.props = null;
    mockInitiateListModels.mockResolvedValue(completedModelsRequest);
    mockGetListModelsResult.mockResolvedValue(completedModelsRequest);
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  });

  afterEach(() => {
    cleanup();
    queryClient.clear();
  });

  it("does not discover models for another member's private runtime", async () => {
    renderAccessInspector("admin-1");

    await act(async () => {
      await Promise.resolve();
    });

    expect(mockInitiateListModels).not.toHaveBeenCalled();
  });

  it("still discovers models for the private runtime owner", async () => {
    renderAccessInspector(privateRuntime.owner_id!);

    await waitFor(() => {
      expect(mockInitiateListModels).toHaveBeenCalledWith(privateRuntime.id, undefined, undefined);
    });
  });
});
