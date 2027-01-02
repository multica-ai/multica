// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, cleanup } from "@testing-library/react";
import type { RuntimeConfigHint } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enAgents from "../../locales/en/agents.json";

const TEST_RESOURCES = { en: { common: enCommon, agents: enAgents } };

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/test/agents/${id}`,
  }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: () => "http://127.0.0.1:8080",
  },
}));

// AppLink is just a plain anchor here — the "Detail →" link target is not
// under test.
vi.mock("../../navigation", () => ({
  AppLink: ({
    href,
    children,
    ...rest
  }: {
    href: string;
    children: React.ReactNode;
    [k: string]: unknown;
  }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

const mockAgents = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockMembers = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockRuntimes = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockViewer = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" | null }));
const seenQueryOptions = vi.hoisted(() => ({ runtimesEnabled: undefined as boolean | undefined }));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: mockViewer.role, userId: "viewer-1", member: null, isLoading: mockViewer.role === null }),
}));

// Distinguish the three list queries the card spreads into useQuery by their
// query-key shape:
//   ["workspaces", wsId, "agents"]   — agent list
//   ["workspaces", wsId, "members"]  — member list
//   ["runtimes",   wsId, "list"]     — runtime list
vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  return {
    ...actual,
    useQuery: (opts: { queryKey: readonly unknown[]; enabled?: boolean }) => {
      const key = opts.queryKey;
      if (key[0] === "workspaces" && key[2] === "agents") {
        return { data: mockAgents.current, isLoading: false };
      }
      if (key[0] === "workspaces" && key[2] === "members") {
        return { data: mockMembers.current, isLoading: false };
      }
      if (key[0] === "runtimes") {
        seenQueryOptions.runtimesEnabled = opts.enabled;
        return { data: mockRuntimes.current, isLoading: false };
      }
      return { data: undefined, isLoading: false };
    },
  };
});

vi.mock("@multica/core/agents", async () => {
  const actual =
    await vi.importActual<typeof import("@multica/core/agents")>(
      "@multica/core/agents",
    );
  return {
    ...actual,
    useAgentPresenceDetail: () => ({
      availability: "online",
      workload: "idle",
      runningCount: 0,
      queuedCount: 0,
      capacity: 1,
    }),
  };
});

import { AgentProfileCard } from "./agent-profile-card";

function makeAgent(overrides: Record<string, unknown> = {}) {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    runtime_id: "rt-1",
    name: "Lambda",
    description: "A coding agent.",
    instructions: "",
    avatar_url: null,
    // cloud so RuntimeRow reads "online" without a runtime fixture — the
    // Model row is what these tests exercise.
    runtime_mode: "cloud" as const,
    runtime_config: {},
    custom_args: [],
    visibility: "workspace" as const,
    permission_mode: "public_to" as const,
    invocation_targets: [],
    status: "idle" as const,
    max_concurrent_tasks: 1,
    model: "claude-opus-4-8",
    thinking_level: "high",
    owner_id: null,
    skills: [],
    created_at: "2026-04-01T00:00:00Z",
    updated_at: "2026-04-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

function renderCard() {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <AgentProfileCard agentId="agent-1" />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  cleanup();
  mockViewer.role = "member";
  seenQueryOptions.runtimesEnabled = undefined;
  mockMembers.current = [];
  mockRuntimes.current = [];
  mockAgents.current = [makeAgent()];
});

describe("AgentProfileCard — Runtime row", () => {
  it.each([
    ["online", "svg.icon-wifi"],
    ["unstable", "svg.icon-wifi-high"],
    ["offline", "svg.icon-wifi-off"],
  ] as const)(
    "uses projected %s availability when the private runtime row is hidden",
    (runtimeAvailability, iconSelector) => {
      mockAgents.current = [
        makeAgent({
          runtime_mode: "local",
          runtime_availability: runtimeAvailability,
        }),
      ];

      const { container } = renderCard();

      expect(container.querySelector(iconSelector)).toBeInTheDocument();
    },
  );
});

describe("AgentProfileCard — Model row", () => {
  it("shows the pinned model id and the effort badge", () => {
    mockAgents.current = [makeAgent({ model: "claude-opus-4-8", thinking_level: "high" })];
    renderCard();

    expect(screen.getByText("claude-opus-4-8")).toBeInTheDocument();
    expect(screen.getByText("high")).toBeInTheDocument();
    expect(screen.queryByText(enAgents.profile_card.model_unset)).toBeNull();
  });

  // Regression (Emacs code review): an agent with no pinned model but a
  // persisted thinking_level runs WITH that effort at run time. The badge
  // must render even though the model cell reads "Runtime default" — gating
  // it on `hasModel` hid legitimate runtime config.
  it("shows the effort badge even when the model is unset (Runtime default)", () => {
    mockAgents.current = [makeAgent({ model: "", thinking_level: "high" })];
    renderCard();

    expect(screen.getByText(enAgents.profile_card.model_unset)).toBeInTheDocument();
    expect(screen.getByText("high")).toBeInTheDocument();
  });

  it("renders no effort badge when thinking_level is empty", () => {
    mockAgents.current = [makeAgent({ model: "", thinking_level: "" })];
    renderCard();

    expect(screen.getByText(enAgents.profile_card.model_unset)).toBeInTheDocument();
    // No effort token anywhere on the card.
    expect(screen.queryByText("high")).toBeNull();
    expect(screen.queryByText("medium")).toBeNull();
  });

  it("renders hydrated sourceTaskRuntime for cross-issue comments without leaking template thinking_level", () => {
    mockAgents.current = [
      makeAgent({
        share_runtime: false,
        runtime_mode: "local",
        runtime_id: "",
        model: "template-model",
        thinking_level: "high",
        owner_id: "user-creator",
      }),
    ];
    mockMembers.current = [
      { user_id: "user-runner", name: "Runner" },
      { user_id: "user-creator", name: "Creator" },
    ];
    mockRuntimes.current = [];

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentProfileCard
          agentId="agent-1"
          sourceTaskRuntime={{
            runtime_id: "rt-private-1",
            runtime_name: "Runner Mac",
            runtime_provider: "codex",
            runtime_mode: "local",
            runtime_owner_id: "user-runner",
            runtime_status: "online",
            effective_model: "gpt-5.4",
            effective_thinking_level: "",
          }}
        />
      </I18nProvider>,
    );

    expect(screen.getByText("Runner Mac")).toBeInTheDocument();
    expect(screen.getByText("gpt-5.4")).toBeInTheDocument();
    expect(screen.getByText("Runner")).toBeInTheDocument();
    expect(screen.queryByText(enAgents.profile_card.unknown_runtime)).toBeNull();
    expect(screen.queryByText("high")).toBeNull();
  });

  it("honors empty viewer model and thinking_level on smart agents instead of falling back to template defaults", () => {
    mockAgents.current = [
      makeAgent({
        share_runtime: false,
        runtime_mode: "local",
        runtime_id: "",
        model: "template-model",
        thinking_level: "high",
        runtime_config_summary: {
          recommended: {
            runtime_id: "",
            cli: "codex",
            model: "template-model",
            thinking_level: "high",
          },
          current: {
            strategy: "custom",
            source: "user_override",
            runtime_id: "rt-viewer",
            model: "",
            thinking_level: "",
          },
        },
      }),
    ];
    mockRuntimes.current = [
      {
        id: "rt-viewer",
        workspace_id: "ws-1",
        daemon_id: null,
        name: "Viewer Mac",
        custom_name: null,
        runtime_mode: "local",
        provider: "codex",
        launch_header: "codex",
        status: "online",
        device_info: "",
        metadata: {},
        owner_id: "viewer-1",
        visibility: "private",
        profile_id: null,
        last_seen_at: null,
        created_at: "2026-04-01T00:00:00Z",
        updated_at: "2026-04-01T00:00:00Z",
      },
    ];

    renderCard();

    expect(screen.getByText(enAgents.profile_card.model_unset)).toBeInTheDocument();
    expect(screen.queryByText("template-model")).toBeNull();
    expect(screen.queryByText("high")).toBeNull();
  });

  it("handles missing or non-string runtime_name in sourceTaskRuntime hint without throwing and keeps the run model", () => {
    mockAgents.current = [
      makeAgent({
        share_runtime: false,
        runtime_mode: "local",
        runtime_id: "",
        model: "template-model",
        thinking_level: "high",
      }),
    ];
    mockRuntimes.current = [];

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentProfileCard
          agentId="agent-1"
          sourceTaskRuntime={{
            runtime_id: "deleted-runtime-uuid",
            effective_model: "run-model",
            runtime_config_hint: {
              kind: "agent",
              should_show: false,
              model_label: "",
              source: "saved",
            } as unknown as RuntimeConfigHint,
          }}
        />
      </I18nProvider>,
    );

    expect(screen.getByText(enAgents.profile_card.unknown_runtime)).toBeInTheDocument();
    expect(screen.getByText("run-model")).toBeInTheDocument();
    expect(screen.queryByText(enAgents.profile_card.model_unset)).toBeNull();
    expect(screen.queryByText("template-model")).toBeNull();
    expect(screen.queryByText("high")).toBeNull();
    cleanup();

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentProfileCard
          agentId="agent-1"
          sourceTaskRuntime={{
            runtime_id: "deleted-runtime-uuid",
            effective_model: "run-model",
            runtime_config_hint: {
              kind: "agent",
              should_show: false,
              runtime_name: 123,
              model_label: "hint-model",
              source: "saved",
            } as unknown as RuntimeConfigHint,
          }}
        />
      </I18nProvider>,
    );

    expect(screen.getByText(enAgents.profile_card.unknown_runtime)).toBeInTheDocument();
    expect(screen.getByText("hint-model")).toBeInTheDocument();
    expect(screen.queryByText(enAgents.profile_card.model_unset)).toBeNull();
    expect(screen.queryByText("high")).toBeNull();
  });

  it("shows known effective_model when runtime and hint are both absent", () => {
    mockAgents.current = [
      makeAgent({
        share_runtime: false,
        runtime_mode: "local",
        runtime_id: "",
        model: "template-model",
        thinking_level: "high",
      }),
    ];
    mockRuntimes.current = [];

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentProfileCard
          agentId="agent-1"
          sourceTaskRuntime={{
            effective_model: "run-model",
          }}
        />
      </I18nProvider>,
    );

    expect(screen.getByText(enAgents.profile_card.unknown_runtime)).toBeInTheDocument();
    expect(screen.getByText("run-model")).toBeInTheDocument();
    expect(screen.queryByText(enAgents.profile_card.model_unset)).toBeNull();
    expect(screen.queryByText("template-model")).toBeNull();
    expect(screen.queryByText("high")).toBeNull();
  });
});

describe("AgentProfileCard — Settings", () => {
  it("links to the agent's settings", () => {
    renderCard();
    expect(screen.getByRole("button", { name: "Settings" })).toHaveAttribute(
      "href",
      "/test/agents/agent-1?view=general",
    );
  });

  it("offers no settings link for an archived agent", () => {
    mockAgents.current = [makeAgent({ archived_at: "2026-06-01T00:00:00Z" })];
    renderCard();
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
  });

  it("hides agent detail and settings links and skips runtime queries for guests", () => {
    mockViewer.role = "guest";
    renderCard();

    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(seenQueryOptions.runtimesEnabled).toBe(false);
  });

  it("stays fail-closed while viewer role is unresolved and enables links once member role resolves", () => {
    mockViewer.role = null;
    const { rerender } = renderCard();

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(seenQueryOptions.runtimesEnabled).toBe(false);

    mockViewer.role = "member";
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <AgentProfileCard agentId="agent-1" />
      </I18nProvider>,
    );

    expect(screen.getByRole("button", { name: "Settings" })).toHaveAttribute(
      "href",
      "/test/agents/agent-1?view=general",
    );
    expect(seenQueryOptions.runtimesEnabled).toBe(true);
  });
});
