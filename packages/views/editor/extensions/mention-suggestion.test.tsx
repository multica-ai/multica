import { runtimeKeys } from "@multica/core/runtimes/queries";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createRef, type ReactNode } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { issueKeys, PAGINATED_CATEGORIES } from "@multica/core/issues/queries";
import { useRecentIssuesStore } from "@multica/core/issues/stores";
import { useRecentVisitsStore } from "@multica/core/command-bar";
import { projectKeys } from "@multica/core/projects/queries";
import { docKeys } from "@multica/core/docs";
import { statusCategoryOfKey } from "@multica/core/issues";
import { I18nProvider } from "@multica/core/i18n/react";
import type { IssueStatusCategory, ListIssuesCache } from "@multica/core/types";
import { QueryClient } from "@tanstack/react-query";
import enCommon from "../../locales/en/common.json";
import enAuth from "../../locales/en/auth.json";
import enSettings from "../../locales/en/settings.json";
import enEditor from "../../locales/en/editor.json";
import enIssues from "../../locales/en/issues.json";
import zhCommon from "../../locales/zh-Hans/common.json";
import zhAuth from "../../locales/zh-Hans/auth.json";
import zhSettings from "../../locales/zh-Hans/settings.json";
import zhEditor from "../../locales/zh-Hans/editor.json";
import zhIssues from "../../locales/zh-Hans/issues.json";

const TEST_RESOURCES = {
  en: {
    common: enCommon,
    auth: enAuth,
    settings: enSettings,
    editor: enEditor,
    issues: enIssues,
  },
  "zh-Hans": {
    common: zhCommon,
    auth: zhAuth,
    settings: zhSettings,
    editor: zhEditor,
    issues: zhIssues,
  },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

function ZhI18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="zh-Hans" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

// Mock the workspace id singleton — items() reads it imperatively.
vi.mock("@multica/core/platform", () => ({
  getCurrentWsId: () => "ws-1",
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    iconOf: () => null,
    colorOf: (status: string) =>
      status === "awaiting_response" ? "#f97316" : null,
  }),
}));

// Mock the API so we control search responses + observe calls.
const searchIssuesMock = vi.fn();
const searchProjectsMock = vi.fn();
const listTasksByIssueMock = vi.fn();
const localSearchReadyMock = vi.fn(() => false);
vi.mock("@multica/core/api", () => ({
  api: {
    get searchIssues() {
      return searchIssuesMock;
    },
    get searchProjects() {
      return searchProjectsMock;
    },
    get listTasksByIssue() {
      return listTasksByIssueMock;
    },
    listRuntimes: vi.fn().mockResolvedValue([]),
    listAgents: vi.fn().mockResolvedValue([]),
    listMembers: vi.fn().mockResolvedValue([]),
    listSquads: vi.fn().mockResolvedValue([]),
  },
}));
vi.mock("@multica/core/search-index", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/search-index")>();
  return {
    ...actual,
    isLocalSearchReady: () => localSearchReadyMock(),
  };
});

// Mock the auth store: items() reads `useAuthStore.getState()` imperatively
// to identify the current user when filtering personal agents.
const authState = { user: { id: "u1" } as { id: string } | null };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: { getState: () => authState },
}));

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "ws-1", name: "Workspace" }),
}));

vi.mock("@multica/core/agents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/agents")>()),
  useAgentPresenceDetail: () => "loading" as const,
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`actor-${actorId}`} />
  ),
}));

import {
  createMentionSuggestion,
  IssueMentionList,
  matchDocMentions,
  MentionList,
  type MentionListRef,
  type MentionItem,
} from "./mention-suggestion";
import { recordMentionUsage } from "./mention-recency";

function fakeQc(data: {
  members?: Array<{ user_id: string; name: string; role?: string }>;
  agents?: Array<{
    id: string;
    name: string;
    archived_at: string | null;
    runtime_id?: string;
    runtime_bound?: boolean;
    visibility?: "workspace" | "private";
    owner_id?: string | null;
    permission_mode?: "private" | "public_to";
    invocation_targets?: Array<{
      target_type: "workspace" | "member" | "team";
      target_id: string | null;
    }>;
  }>;
  squads?: Array<{
    id: string;
    name: string;
    archived_at: string | null;
    leader_id: string;
  }>;
  issues?: Array<{ id: string; identifier: string; title: string; status: string }>;
  projects?: Array<{ id: string; title: string; status: string; archived_at: string | null }>;
  docs?: Array<{ id: string; title: string; updatedAt: string }>;
}): QueryClient {
  const map = new Map<string, unknown>();
  map.set(JSON.stringify(workspaceKeys.members("ws-1")), data.members ?? []);
  // MUL-3963: the mention filter runs through canAssignAgentToIssue, which
  // reads permission_mode + invocation_targets (not the legacy `visibility`).
  // Fixtures still express intent via `visibility`, so derive the permission
  // fields from it here (public_to + workspace target for "workspace";
  // private + no targets otherwise) unless a fixture sets them explicitly.
  const agentsWithPermissions = (data.agents ?? []).map((a) => ({
    ...a,
    runtime_id: a.runtime_id ?? "runtime-1",
    runtime_bound: a.runtime_bound ?? true,
    permission_mode:
      a.permission_mode ?? (a.visibility === "private" ? "private" : "public_to"),
    invocation_targets:
      a.invocation_targets ??
      (a.visibility === "private"
        ? []
        : [{ target_type: "workspace" as const, target_id: null }]),
  }));
  map.set(JSON.stringify(workspaceKeys.agents("ws-1")), agentsWithPermissions);
  map.set(JSON.stringify(workspaceKeys.squads("ws-1")), data.squads ?? []);
  const byStatus: ListIssuesCache["byStatus"] = {};
  for (const status of PAGINATED_CATEGORIES) {
    const bucket = (data.issues ?? []).filter(
      (i) => statusCategoryOfKey(i.status) === status,
    );
    byStatus[status as IssueStatusCategory] = { issues: bucket as never, total: bucket.length };
  }
  map.set(
    JSON.stringify(issueKeys.list("ws-1")),
    { byStatus } satisfies ListIssuesCache,
  );
  map.set(JSON.stringify(projectKeys.list("ws-1")), {
    projects: data.projects ?? [],
    total: data.projects?.length ?? 0,
  });
  map.set(JSON.stringify(docKeys.tree("ws-1")), { folders: [], docs: data.docs ?? [] });
  return {
    prefetchQuery: vi.fn(),
    getQueryData: (key: readonly unknown[]) => map.get(JSON.stringify(key)),
    getQueriesData: <T,>(filter: { queryKey: readonly unknown[] }) => {
      const prefix = filter.queryKey as unknown[];
      const results: [readonly unknown[], T][] = [];
      for (const [k, v] of map) {
        const parsed = JSON.parse(k) as unknown[];
        if (parsed.length >= prefix.length && prefix.every((seg, i) => JSON.stringify(seg) === JSON.stringify(parsed[i]))) {
          results.push([parsed, v as T]);
        }
      }
      return results;
    },
  } as unknown as QueryClient;
}

describe("runtime-aware mention items", () => {
  it("keeps a foreign task runtime selectable and uses its model instead of the viewer’s", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [
      { user_id: "u1", name: "Viewer", role: "member" },
      { user_id: "u2", name: "Runtime owner", role: "member" },
    ]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [{
      id: "agent", name: "Reviewer", share_runtime: false, runtime_id: "", cli: "codex",
      permission_mode: "public_to", invocation_targets: [{ target_type: "workspace" }],
      runtime_config_summary: { current: { runtime_id: "mine", model: "viewer-model" } },
    }]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [{
      id: "mine", name: "Codex (Laptop)", provider: "codex", owner_id: "u1", status: "online",
    }]);
    qc.setQueryData(issueKeys.tasks("issue"), [{
      id: "task", agent_id: "agent", runtime_id: "foreign", runtime_owner_id: "u2",
      runtime_provider: "codex", effective_model: "task-model", created_at: "2026-01-01T00:00:00Z",
    }]);

    const config = createMentionSuggestion(qc, { runtimeMentionIssueId: "issue" });
    const rows = (config.items!(itemArgs("reviewer")) as MentionItem[]).filter((item) => item.id === "agent");
    expect(rows).toMatchObject([
      { agentRuntimeGroup: "issue", runtimeId: "foreign", ownerLabel: "Runtime owner", runtimeModelLabel: "task-model", disabledReason: undefined },
      { agentRuntimeGroup: "requester", runtimeId: "mine", runtimeModelLabel: "viewer-model", disabledReason: undefined },
    ]);
  });

  it("shows one current-task row per user for smart agents and prioritizes execution_member_user_id", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [
      { user_id: "u1", name: "Alice Chen", role: "member" },
      { user_id: "u2", name: "Bob Rivera", role: "member" },
      { user_id: "u3", name: "Carol Wu", role: "member" },
    ]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [{
      id: "agent-smart",
      name: "Reviewer",
      share_runtime: false,
      runtime_id: "",
      cli: "codex",
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace" }],
      runtime_config_summary: { current: { runtime_id: "rt-alice", model: "gpt-5.4" } },
    }]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      { id: "rt-alice", name: "Codex (Alice)", provider: "codex", owner_id: "u1", status: "online" },
    ]);
    qc.setQueryData(issueKeys.tasks("issue-multi"), [
      {
        id: "task-bob-foreign",
        agent_id: "agent-smart",
        runtime_id: "rt-bob",
        runtime_owner_id: "u2",
        runtime_provider: "claude",
        effective_model: "claude-sonnet-4-6",
        originator_user_id: "u3",
        dispatched_at: "2026-02-02T00:00:00Z",
        created_at: "2026-02-02T00:00:00Z",
      },
      {
        id: "task-carol-exec",
        agent_id: "agent-smart",
        runtime_id: "rt-alice",
        runtime_owner_id: "u1",
        execution_member_user_id: "u3",
        runtime_provider: "codex",
        effective_model: "gpt-5.4",
        originator_user_id: "u2",
        dispatched_at: "2026-02-01T00:00:00Z",
        created_at: "2026-02-01T00:00:00Z",
      },
    ]);

    const config = createMentionSuggestion(qc, { runtimeMentionIssueId: "issue-multi" });
    const built = (config.items!(itemArgs("reviewer")) as MentionItem[]).filter(
      (item) => item.id === "agent-smart",
    );
    const issueRows = built.filter((item) => item.agentRuntimeGroup === "issue");
    expect(issueRows).toHaveLength(2);
    expect(issueRows).toMatchObject([
      {
        runtimeId: "rt-bob",
        runtimeOwnerUserId: "u2",
        ownerLabel: "Bob Rivera",
        sourceTaskId: "task-bob-foreign",
        runtimeOriginatorMode: "sticky",
      },
      {
        runtimeId: "rt-alice",
        runtimeOwnerUserId: "u3",
        ownerLabel: "Carol Wu",
        sourceTaskId: "task-carol-exec",
        runtimeOriginatorMode: "sticky",
      },
    ]);

    render(<I18nWrapper><MentionList items={built} query="reviewer" command={vi.fn()} /></I18nWrapper>);
    expect(screen.getAllByRole("option", { name: /Reviewer/ })).toHaveLength(2);
    expect(screen.getByText(/Bob Rivera/)).toBeInTheDocument();
    expect(screen.getByText(/Carol Wu/)).toBeInTheDocument();
  });

  it("collapses fixed-runtime agent tasks triggered by different users into a single current-task row", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [
      { user_id: "u1", name: "Alice Chen", role: "member" },
      { user_id: "u2", name: "Bob Rivera", role: "member" },
    ]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [{
      id: "agent-fixed",
      name: "Deploy Bot",
      share_runtime: true,
      runtime_id: "rt-shared",
      cli: "codex",
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace" }],
    }]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      { id: "rt-shared", name: "Codex (Shared)", provider: "codex", owner_id: "u1", status: "online" },
    ]);
    qc.setQueryData(issueKeys.tasks("issue-fixed"), [
      {
        id: "task-1",
        agent_id: "agent-fixed",
        runtime_id: "rt-shared",
        originator_user_id: "u1",
        created_at: "2026-02-01T00:00:00Z",
      },
      {
        id: "task-2",
        agent_id: "agent-fixed",
        runtime_id: "rt-shared",
        originator_user_id: "u2",
        created_at: "2026-02-02T00:00:00Z",
      },
    ]);

    const config = createMentionSuggestion(qc, { runtimeMentionIssueId: "issue-fixed" });
    const rows = (config.items!(itemArgs("deploy")) as MentionItem[]).filter(
      (item) => item.id === "agent-fixed",
    );
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({
      agentRuntimeGroup: "issue",
      sourceTaskId: "task-2",
    });
    expect(rows[0]?.runtimeOwnerUserId).toBeUndefined();
  });

  it("uses issue.runtime_owner_user_id as default owner and routes undispatched non-default self rows via requester", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [
      { user_id: "u1", name: "Alice Chen", role: "member" },
      { user_id: "u2", name: "Bob Rivera", role: "member" },
    ]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [{
      id: "agent-smart",
      name: "Reviewer",
      share_runtime: false,
      runtime_id: "",
      cli: "codex",
      permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace" }],
      runtime_config_summary: { current: { runtime_id: "rt-alice", model: "gpt-5.4" } },
    }]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      { id: "rt-alice", name: "Codex (Alice)", provider: "codex", owner_id: "u1", status: "online" },
    ]);
    qc.setQueryData(issueKeys.detail("ws-1", "issue-owner"), {
      id: "issue-owner",
      creator_type: "member",
      creator_id: "u1",
      runtime_owner_user_id: "u2",
    });
    qc.setQueryData(issueKeys.tasks("issue-owner"), [
      {
        id: "task-bob-default",
        agent_id: "agent-smart",
        runtime_id: "rt-bob",
        runtime_owner_id: "u2",
        runtime_provider: "claude",
        dispatched_at: "2026-02-01T00:00:00Z",
        created_at: "2026-02-01T00:00:00Z",
      },
      {
        id: "task-alice-queued",
        agent_id: "agent-smart",
        runtime_id: "rt-alice",
        runtime_owner_id: "u1",
        runtime_provider: "codex",
        dispatched_at: null,
        created_at: "2026-02-01T00:00:00Z",
      },
    ]);

    const config = createMentionSuggestion(qc, { runtimeMentionIssueId: "issue-owner" });
    const rows = (config.items!(itemArgs("reviewer")) as MentionItem[]).filter(
      (item) => item.id === "agent-smart" && item.agentRuntimeGroup === "issue",
    );
    expect(rows).toMatchObject([
      {
        runtimeOwnerUserId: "u2",
        sourceTaskId: "task-bob-default",
        runtimeOriginatorMode: "sticky",
      },
      {
        runtimeOwnerUserId: "u1",
        sourceTaskId: undefined,
        runtimeOriginatorMode: "requester",
      },
    ]);
  });

  it("keeps foreign runtime rows distinct from My runtimes while collapsing matching runtime IDs", () => {
    const items: MentionItem[] = [
      {
        id: "agent-1",
        label: "Reviewer",
        type: "agent",
        group: "issue_runtime",
        agentRuntimeGroup: "issue",
        runtimeId: "rt-foreign",
        runtimeOwnerUserId: "u2",
        ownerLabel: "Bob Rivera",
      },
      {
        id: "agent-1",
        label: "Reviewer",
        type: "agent",
        group: "requester_runtime",
        agentRuntimeGroup: "requester",
        runtimeId: "rt-mine",
        runtimeOwnerUserId: "u1",
        ownerLabel: "Alice Chen",
      },
      {
        id: "agent-1",
        label: "Reviewer",
        type: "agent",
        group: "requester_runtime",
        agentRuntimeGroup: "requester",
        runtimeId: "rt-foreign",
        runtimeOwnerUserId: "u2",
        ownerLabel: "Bob Rivera",
      },
    ];
    render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);
    expect(screen.getAllByRole("option", { name: /Reviewer/ })).toHaveLength(2);
    expect(screen.getByText("Bob Rivera")).toBeInTheDocument();
    expect(screen.getByText("Alice Chen")).toBeInTheDocument();
  });
});

function itemArgs(query: string) {
  return {
    query,
    editor: {} as never,
    signal: new AbortController().signal,
  };
}

const PICKER_INTERACTION_KEYS: KeyboardEventInit[] = [
  { key: "Enter" },
  { key: "Enter", shiftKey: true },
  { key: "Enter", metaKey: true },
  { key: "Enter", ctrlKey: true },
  { key: "Enter", altKey: true },
  { key: "Tab" },
  { key: "ArrowUp" },
  { key: "ArrowDown" },
  { key: "n", ctrlKey: true },
  { key: "j", ctrlKey: true },
  { key: "p", ctrlKey: true },
  { key: "k", ctrlKey: true },
];

function pressPickerInteractionKeys(ref: MentionListRef | null): boolean[] {
  if (!ref) return [];
  return PICKER_INTERACTION_KEYS.map((init) =>
    ref.onKeyDown({ event: new KeyboardEvent("keydown", init) }),
  );
}

describe("createMentionSuggestion", () => {
  beforeEach(() => {
    searchIssuesMock.mockReset();
    searchProjectsMock.mockReset();
    localSearchReadyMock.mockReset();
    localSearchReadyMock.mockReturnValue(false);
    searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });
    Element.prototype.scrollIntoView = vi.fn();
  });

  it("keeps the mention query active across spaces for multi-word search", () => {
    const qc = fakeQc({
      issues: [
        {
          id: "i-login",
          identifier: "MUL-1",
          title: "Login redirect bug",
          status: "todo",
        },
      ],
    });
    const config = createMentionSuggestion(qc);

    expect(config.allowSpaces).toBe(true);
    expect(config.items!(itemArgs("login redirect"))).toEqual([
      expect.objectContaining({ id: "i-login", type: "issue" }),
    ]);
  });

  it("returns members and agents synchronously without waiting for the server search", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [
        {
          id: "a1",
          name: "Aegis",
          archived_at: null,
          visibility: "workspace",
          owner_id: null,
        },
      ],
    });
    // A pending fetch — would block the result if items() awaited it.
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("a"));

    // Must be synchronous: a plain array, not a Promise.
    expect(Array.isArray(result)).toBe(true);
    const items = result as MentionItem[];
    expect(items.some((i) => i.type === "member" && i.label === "Alice")).toBe(true);
    expect(items.some((i) => i.type === "agent" && i.label === "Aegis")).toBe(true);
  });

  it("keeps an unbound agent discoverable but marks it as unselectable", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [
        {
          id: "a1",
          name: "Aegis",
          archived_at: null,
          runtime_id: "",
          runtime_bound: false,
          visibility: "workspace",
          owner_id: null,
        },
      ],
    });

    const config = createMentionSuggestion(qc);
    const items = config.items!(itemArgs("a")) as MentionItem[];

    expect(items).toContainEqual(
      expect.objectContaining({
        type: "agent",
        id: "a1",
        disabledReason: "agent_runtime_required",
      }),
    );
  });

  it("keeps picker keys inert when every mention row is disabled", () => {
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();
    render(
      <I18nWrapper>
        <MentionList
          ref={ref}
          items={[
            {
              id: "a1",
              label: "Aegis",
              type: "agent",
              disabledReason: "agent_runtime_required",
            },
          ]}
          query=""
          command={command}
        />
      </I18nWrapper>,
    );

    const row = screen.getByRole("option", {
      name: "Aegis: This target has no runtime — bind one to run it",
    });
    expect(row).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(row);

    expect(pressPickerInteractionKeys(ref.current)).toEqual(
      PICKER_INTERACTION_KEYS.map(() => true),
    );
    expect(command).not.toHaveBeenCalled();
  });

  it("loads server issue matches into the popup when the list cache misses", async () => {
    searchIssuesMock.mockResolvedValue({
      issues: [
        {
          id: "i-1007",
          identifier: "MUL-1007",
          title: "多 Agent 协作探索",
          status: "done",
        },
      ],
      total: 1,
    });

    render(<I18nWrapper><MentionList items={[]} query="协作" command={vi.fn()} /></I18nWrapper>);

    expect(screen.getByText("Searching...")).toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByText("MUL-1007")).toBeInTheDocument();
    });
    const row = screen.getByRole("option", { name: /MUL-1007/ });
    expect(row.textContent).toContain("多 Agent 协作探索");
    expect(row.querySelector("mark")?.textContent).toBe("协作");
    expect(searchIssuesMock).toHaveBeenCalledWith(
      expect.objectContaining({
        q: "协作",
        limit: 20,
        include_closed: true,
      }),
    );
  });

  it("loads server issue and project matches in the chat context picker", async () => {
    searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
    searchProjectsMock.mockResolvedValue({
      projects: [
        {
          id: "p-roadmap",
          title: "Roadmap",
          description: "Q3 planning",
          icon: null,
          status: "active",
        },
      ],
      total: 1,
    });

    render(
      <I18nWrapper>
        <MentionList items={[]} query="road" command={vi.fn()} contextSearch />
      </I18nWrapper>,
    );

    await waitFor(() => {
      expect(screen.getByRole("option", { name: /Roadmap/ })).toBeInTheDocument();
    });
    expect(searchIssuesMock).toHaveBeenCalledWith(expect.objectContaining({ q: "road", limit: 8 }));
    expect(searchProjectsMock).toHaveBeenCalledWith(expect.objectContaining({ q: "road", limit: 8 }));
  });

  it("merges server project and issue matches cleanly in a flat single-line list outside chat (Option A)", async () => {
    searchIssuesMock.mockResolvedValue({
      issues: [{ id: "i-1", identifier: "MUL-1", title: "Road test", status: "todo" }],
      total: 1,
    });
    searchProjectsMock.mockResolvedValue({
      projects: [{ id: "p-roadmap", title: "Roadmap", description: null, icon: null, status: "planned" }],
      total: 1,
    });

    render(<I18nWrapper><MentionList items={[]} query="road" command={vi.fn()} /></I18nWrapper>);

    await waitFor(() => {
      expect(screen.getByRole("option", { name: /Roadmap/ })).toBeInTheDocument();
    });
    // Option A removes top category tabs and section headers in standard mode.
    expect(document.querySelectorAll('[role="tab"]')).toHaveLength(0);
    expect(document.querySelectorAll('[data-slot="mention-group-heading"]')).toHaveLength(0);
    const labels = Array.from(document.querySelectorAll('[data-slot="mention-label"]')).map(
      (el) => el.textContent,
    );
    expect(labels).toEqual(["Roadmap", "MUL-1"]);
    expect(searchIssuesMock).toHaveBeenCalledWith(expect.objectContaining({ q: "road", limit: 20 }));
    expect(searchProjectsMock).toHaveBeenCalledWith(
      expect.objectContaining({ q: "road", limit: 8, include_archived: true }),
    );
  });

  it("keeps project rows visible when issue matches alone would fill the list", async () => {
    searchProjectsMock.mockResolvedValue({
      projects: [{ id: "p-roadmap", title: "Roadmap", description: null, icon: null, status: "planned" }],
      total: 1,
    });
    searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
    const items: MentionItem[] = Array.from({ length: 25 }, (_, n) => ({
      id: `i-${n}`,
      label: `MUL-${n}`,
      type: "issue" as const,
      description: `road ${n}`,
      status: "todo" as const,
    }));

    render(<I18nWrapper><MentionList items={items} query="road" command={vi.fn()} /></I18nWrapper>);

    await waitFor(() => {
      expect(screen.getByRole("option", { name: /Roadmap/ })).toBeInTheDocument();
    });
    expect(document.querySelectorAll("button")).toHaveLength(20);
  });

  it("keeps the selected issue when a late project result takes a reserved slot", async () => {
    let resolveProjects!: (value: unknown) => void;
    searchProjectsMock.mockReturnValue(new Promise((resolve) => { resolveProjects = resolve; }));
    searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
    const items: MentionItem[] = Array.from({ length: 20 }, (_, n) => ({
      id: `i-${n}`,
      label: `MUL-${n}`,
      type: "issue" as const,
      description: `road ${n}`,
      status: "todo" as const,
    }));
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="road" command={command} />
      </I18nWrapper>,
    );
    act(() => {
      ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowUp" }) });
    });
    await waitFor(() => expect(searchProjectsMock).toHaveBeenCalled());
    await act(async () => {
      resolveProjects({
        projects: [{ id: "p-roadmap", title: "Roadmap", description: null, icon: null, status: "planned" }],
        total: 1,
      });
    });
    await waitFor(() => {
      expect(screen.getByRole("option", { name: /Roadmap/ })).toBeInTheDocument();
    });
    act(() => {
      ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
    });

    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "i-19" }));
  });

  it("keeps server issue matches when the project search fails", async () => {
    searchIssuesMock.mockResolvedValue({
      issues: [{ id: "i-7", identifier: "MUL-7", title: "Road test", status: "todo" }],
      total: 1,
    });
    searchProjectsMock.mockRejectedValue(new Error("503"));

    render(<I18nWrapper><MentionList items={[]} query="road" command={vi.fn()} /></I18nWrapper>);

    await waitFor(() => {
      expect(screen.getByText("MUL-7")).toBeInTheDocument();
    });
    expect(screen.queryByText("No results")).not.toBeInTheDocument();
  });

  it("leaves guests out of the member list where they cannot follow the mention", () => {
    const qc = fakeQc({
      members: [
        { user_id: "u1", name: "Alice", role: "member" },
        { user_id: "u2", name: "Alan", role: "guest" },
      ],
    });
    const members = (config: ReturnType<typeof createMentionSuggestion>) =>
      (config.items!(itemArgs("al")) as MentionItem[]).filter((i) => i.type === "member").map((i) => i.id).sort();

    expect(members(createMentionSuggestion(qc))).toEqual(["u1", "u2"]);
    expect(members(createMentionSuggestion(qc, { hideGuests: true }))).toEqual(["u1"]);
  });

  it("leaves squads out where a squad cannot be asked", () => {
    const qc = fakeQc({
      squads: [{ id: "s1", name: "Design squad", leader_id: "a1", archived_at: null }],
    });
    const squads = (config: ReturnType<typeof createMentionSuggestion>) =>
      (config.items!(itemArgs("design")) as MentionItem[]).filter((i) => i.type === "squad").map((i) => i.id);

    expect(squads(createMentionSuggestion(qc))).toEqual(["s1"]);
    expect(squads(createMentionSuggestion(qc, { hideSquads: true }))).toEqual([]);
  });

  it("matches cached live projects synchronously and leaves archived ones to the server", () => {
    const qc = fakeQc({
      projects: [
        { id: "p-live", title: "Roadmap", status: "planned", archived_at: null },
        { id: "p-old", title: "Roadmap 2024", status: "completed", archived_at: "2025-01-01T00:00:00Z" },
        { id: "p-other", title: "Hiring", status: "planned", archived_at: null },
      ],
    });

    const items = createMentionSuggestion(qc).items!(itemArgs("road")) as MentionItem[];

    expect(items.filter((i) => i.type === "project").map((i) => i.id)).toEqual(["p-live"]);
  });

  it("offers docs by title or pinyin, and recent docs before anything is typed", () => {
    const qc = fakeQc({
      docs: [
        { id: "d-runbook", title: "Release runbook", updatedAt: "2026-11-01T00:00:00Z" },
        { id: "d-arch", title: "架构说明", updatedAt: "2026-11-03T00:00:00Z" },
        { id: "d-blank", title: "", updatedAt: "2026-11-04T00:00:00Z" },
      ],
    });
    const docs = (query: string) =>
      (createMentionSuggestion(qc).items!(itemArgs(query)) as MentionItem[])
        .filter((i) => i.type === "doc")
        .map((i) => i.id);

    expect(docs("runbook")).toEqual(["d-runbook"]);
    expect(docs("jg")).toEqual(["d-arch"]);
    expect(docs("")).toEqual(["d-arch", "d-runbook"]);
  });

  it("loads the doc tree on the first mention when it is not cached", () => {
    const qc = fakeQc({});
    const getQueryData = qc.getQueryData.bind(qc);
    qc.getQueryData = ((key: readonly unknown[]) =>
      JSON.stringify(key) === JSON.stringify(docKeys.tree("ws-1"))
        ? undefined
        : getQueryData(key)) as QueryClient["getQueryData"];

    createMentionSuggestion(qc).items!(itemArgs(""));

    expect(qc.prefetchQuery).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: docKeys.tree("ws-1") }),
    );
  });

  it("renders docs as single-line rows with a muted type label and match highlight", () => {
    render(
      <I18nWrapper>
        <MentionList
          items={[{ id: "d-runbook", label: "Release runbook", type: "doc" }]}
          query="run"
          command={vi.fn()}
        />
      </I18nWrapper>,
    );
    expect(document.querySelectorAll('[data-slot="mention-group-heading"]')).toHaveLength(0);
    const row = screen.getByRole("option", { name: /Release runbook/ });
    expect(row.textContent).toContain("Doc");
    expect(row.querySelector("mark")?.textContent).toBe("run");
  });

  it("renders projects with stripped mention markdown in the description subtitle", () => {
    render(
      <I18nWrapper>
        <MentionList
          items={[
            {
              id: "p-geo",
              label: "AI Search",
              type: "project",
              description: "Key docs: [Baseline report](mention://doc/d-1)",
            },
          ]}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );
    const row = screen.getByRole("option", { name: /AI Search/ });
    expect(row.textContent).toContain("Baseline report");
    expect(screen.queryByText(/mention:\/\//)).not.toBeInTheDocument();
  });

  it("does not call searchIssues for an empty query", () => {
    render(<I18nWrapper><MentionList items={[]} query="" command={vi.fn()} /></I18nWrapper>);

    expect(searchIssuesMock).not.toHaveBeenCalled();
    expect(searchProjectsMock).not.toHaveBeenCalled();
  });

  it("lets picker keys reach the editor while search has no result rows", async () => {
    searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
    const ref = createRef<MentionListRef>();

    render(<I18nWrapper><MentionList ref={ref} items={[]} query="协作" command={vi.fn()} /></I18nWrapper>);

    expect(screen.getByText("Searching...")).toBeInTheDocument();
    expect(pressPickerInteractionKeys(ref.current)).toEqual(
      PICKER_INTERACTION_KEYS.map(() => false),
    );

    await waitFor(() => {
      expect(screen.getByText("No results")).toBeInTheDocument();
    });
    expect(pressPickerInteractionKeys(ref.current)).toEqual(
      PICKER_INTERACTION_KEYS.map(() => false),
    );
  });

  // MUL-3685: plain Tab accepts the highlighted row exactly like Enter.
  it("accepts the highlighted row on plain Tab, like Enter", () => {
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();
    const items: MentionItem[] = [
      { id: "i-1", label: "MUL-1", type: "issue" },
      { id: "i-2", label: "MUL-2", type: "issue" },
    ];

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="" command={command} />
      </I18nWrapper>,
    );

    const handled = ref.current?.onKeyDown({
      event: new KeyboardEvent("keydown", { key: "Tab" }),
    });

    expect(handled).toBe(true);
    expect(command).toHaveBeenCalledTimes(1);
    expect(command.mock.calls[0]?.[0]?.label).toBe("MUL-1");
  });

  // Shift+Tab and any modifier+Tab stay focus navigation — they must NOT
  // accept, so the picker never traps reverse Tab traversal or OS switching.
  it("does not accept on Shift+Tab or modifier+Tab", () => {
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();
    const items: MentionItem[] = [{ id: "i-1", label: "MUL-1", type: "issue" }];

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="" command={command} />
      </I18nWrapper>,
    );

    const press = (init: KeyboardEventInit) =>
      ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", init) });

    expect(press({ key: "Tab", shiftKey: true })).toBe(false);
    expect(press({ key: "Tab", metaKey: true })).toBe(false);
    expect(press({ key: "Tab", ctrlKey: true })).toBe(false);
    expect(press({ key: "Tab", altKey: true })).toBe(false);
    expect(command).not.toHaveBeenCalled();
  });

  // MUL-3607: groupItems() re-buckets the list (current → recent → search →
  // users → issues), so an item that sits LATER in the data array can render
  // NEAR THE TOP. Selection must follow the rendered order — otherwise the
  // highlighted row and the committed item drift apart and you mention the
  // neighbour of who you picked. (Issue rows are used because they render
  // without workspace/avatar context; the bug is type-agnostic.)
  it("commits the highlighted row, not its neighbour, when groups reorder the list", () => {
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();

    // Data order is [MUL-2 (issues bucket), MUL-1 (search bucket)], but
    // groupItems hoists the search row, so the RENDERED order is [MUL-1, MUL-2].
    const items: MentionItem[] = [
      { id: "i-plain", label: "MUL-2", type: "issue" },
      { id: "i-search", label: "MUL-1", type: "issue", group: "search" },
    ];

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="" command={command} contextSearch />
      </I18nWrapper>,
    );

    const highlightedLabel = () => {
      const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>("button"));
      return buttons.find((b) => b.dataset.selected === "true")?.textContent ?? "";
    };
    const press = (key: string) =>
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key }) });
      });

    // First rendered row is the hoisted search result. Enter commits it, not
    // the issue that sits first in the data array.
    expect(highlightedLabel()).toBe("MUL-1");
    press("Enter");
    expect(command).toHaveBeenCalledTimes(1);
    expect(command.mock.calls[0]?.[0]?.label).toBe("MUL-1");

    command.mockClear();

    // Arrow down one row, then Enter — still commits exactly the highlighted row.
    press("ArrowDown");
    expect(highlightedLabel()).toBe("MUL-2");
    press("Enter");
    expect(command).toHaveBeenCalledTimes(1);
    expect(command.mock.calls[0]?.[0]?.label).toBe("MUL-2");
  });

  // MUL-5495: the command bar (cmdk) navigates on Ctrl+N/J and Ctrl+P/K as well
  // as the arrows. The mention picker used to accept arrows only, so the same
  // muscle memory silently did nothing here.
  it("navigates with Ctrl+N/J and Ctrl+P/K, like the command bar", () => {
    const command = vi.fn<(item: MentionItem) => void>();
    const ref = createRef<MentionListRef>();
    const items: MentionItem[] = [
      { id: "i-1", label: "MUL-1", type: "issue" },
      { id: "i-2", label: "MUL-2", type: "issue" },
      { id: "i-3", label: "MUL-3", type: "issue" },
    ];

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="" command={command} />
      </I18nWrapper>,
    );

    const highlightedLabel = () => {
      const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>("button"));
      return buttons.find((b) => b.dataset.selected === "true")?.textContent ?? "";
    };
    let handled: boolean | undefined;
    const press = (init: KeyboardEventInit) =>
      act(() => {
        handled = ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", init) });
      });

    expect(highlightedLabel()).toBe("MUL-1");

    press({ key: "n", ctrlKey: true });
    expect(handled).toBe(true);
    expect(highlightedLabel()).toBe("MUL-2");

    press({ key: "j", ctrlKey: true });
    expect(highlightedLabel()).toBe("MUL-3");

    press({ key: "p", ctrlKey: true });
    expect(highlightedLabel()).toBe("MUL-2");

    press({ key: "k", ctrlKey: true });
    expect(highlightedLabel()).toBe("MUL-1");

    // The highlight the aliases moved is the row Enter commits.
    press({ key: "n", ctrlKey: true });
    press({ key: "Enter" });
    expect(command).toHaveBeenCalledTimes(1);
    expect(command.mock.calls[0]?.[0]?.label).toBe("MUL-2");
  });

  // Without Ctrl these letters are ordinary query characters; swallowing them
  // would make "@nick" unsearchable.
  it("leaves bare n/j/p/k to the query instead of moving the highlight", () => {
    const ref = createRef<MentionListRef>();
    const items: MentionItem[] = [
      { id: "i-1", label: "MUL-1", type: "issue" },
      { id: "i-2", label: "MUL-2", type: "issue" },
    ];

    render(
      <I18nWrapper>
        <MentionList ref={ref} items={items} query="" command={vi.fn()} />
      </I18nWrapper>,
    );

    const highlightedLabel = () => {
      const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>("button"));
      return buttons.find((b) => b.dataset.selected === "true")?.textContent ?? "";
    };

    for (const key of ["n", "j", "p", "k"]) {
      let handled: boolean | undefined;
      act(() => {
        handled = ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key }) });
      });
      expect(handled).toBe(false);
    }
    expect(highlightedLabel()).toBe("MUL-1");
  });

  it("hides personal agents owned by someone else from a regular member", () => {
    const qc = fakeQc({
      members: [
        { user_id: "u1", name: "Alice", role: "member" },
        { user_id: "u2", name: "Bob", role: "member" },
      ],
      agents: [
        // Bob's personal agent — Alice (current user) should not see it.
        {
          id: "a-personal-bob",
          name: "Atlas",
          archived_at: null,
          visibility: "private",
          owner_id: "u2",
        },
        // Alice's own personal agent — should be visible.
        {
          id: "a-personal-alice",
          name: "Athena",
          archived_at: null,
          visibility: "private",
          owner_id: "u1",
        },
        // Workspace agent — visible to everyone.
        {
          id: "a-shared",
          name: "Aether",
          archived_at: null,
          visibility: "workspace",
          owner_id: "u2",
        },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("a"));
    const items = result as MentionItem[];

    expect(items.some((i) => i.type === "agent" && i.label === "Athena")).toBe(true);
    expect(items.some((i) => i.type === "agent" && i.label === "Aether")).toBe(true);
    expect(items.some((i) => i.type === "agent" && i.label === "Atlas")).toBe(false);
  });

  it("hides another owner's personal agent from a workspace admin (MUL-3963)", () => {
    // Role lives in the member fixture, not in authState — promoting Alice
    // to admin here exercises the gate. MUL-3963 removed the admin bypass:
    // a private agent is invocable only by its owner, so the @mention list
    // must NOT surface Bob's personal agent to admin Alice.
    const qc = fakeQc({
      members: [
        { user_id: "u1", name: "Alice", role: "admin" },
        { user_id: "u2", name: "Bob", role: "member" },
      ],
      agents: [
        {
          id: "a-personal-bob",
          name: "Atlas",
          archived_at: null,
          visibility: "private",
          owner_id: "u2",
        },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("a"));
    const items = result as MentionItem[];

    expect(items.some((i) => i.type === "agent" && i.label === "Atlas")).toBe(false);
  });

  it("includes cached issues in the synchronous response", () => {
    const qc = fakeQc({
      issues: [
        { id: "i1", identifier: "MUL-1", title: "Login bug", status: "todo" },
        { id: "i2", identifier: "MUL-2", title: "Other", status: "done" },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("bug"));

    const items = result as MentionItem[];
    expect(items.some((i) => i.type === "issue" && i.id === "i1")).toBe(true);
  });

  it("paints issue suggestions with their custom status color", () => {
    render(
      <I18nWrapper>
        <MentionList
          items={[
            {
              id: "issue-6956",
              label: "MUL-6956",
              type: "issue",
              status: "awaiting_response",
              statusCategory: "started",
            },
          ]}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );

    const statusIcon = screen
      .getByText("MUL-6956")
      .closest("button")
      ?.querySelector("svg");
    expect(statusIcon?.style.color).toBe("var(--palette-orange, #f97316)");
  });

  it("does not inject current/recent chat context into the normal @ results", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      issues: [{ id: "i1", identifier: "MUL-1", title: "Login bug", status: "todo" }],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("")) as MentionItem[];

    expect(result.some((item) => item.group === "current" || item.group === "recent")).toBe(false);
    expect(result.map((item) => `${item.type}:${item.id}`)).toContain("member:u1");
    expect(result.map((item) => `${item.type}:${item.id}`)).toContain("issue:i1");
  });


  it("shows only current/recent chat context before the user types a query", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [{ id: "a1", name: "Aegis", archived_at: null, visibility: "workspace", owner_id: null }],
      issues: [{ id: "i-cache", identifier: "MUL-9", title: "Cached", status: "todo" }],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc, {
      mode: "context",
      getContextItems: () => [
        { id: "i1", label: "MUL-1", type: "issue", description: "Alpha issue", status: "todo", group: "current" },
        { id: "p1", label: "Roadmap", type: "project", description: "Q3", group: "recent" },
      ],
    });
    const result = config.items!(itemArgs("")) as MentionItem[];

    expect(result.map((item) => `${item.type}:${item.id}`)).toEqual(["issue:i1", "project:p1"]);
    expect(result.some((item) => item.type === "member" || item.type === "agent")).toBe(false);
  });

  it("prepends current/recent chat context without removing normal mention targets after the user types", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [{ id: "a1", name: "Aegis", archived_at: null, visibility: "workspace", owner_id: null }],
      issues: [{ id: "i-cache", identifier: "MUL-9", title: "Cached", status: "todo" }],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc, {
      mode: "context",
      getContextItems: () => [
        { id: "i1", label: "MUL-1", type: "issue", description: "Alpha issue", status: "todo", group: "current" },
        { id: "p1", label: "Roadmap", type: "project", description: "Q3", group: "recent" },
      ],
    });
    const result = config.items!(itemArgs("a")) as MentionItem[];

    expect(result.map((item) => `${item.type}:${item.id}`).slice(0, 2)).toEqual(["issue:i1", "project:p1"]);
    expect(result.some((item) => item.type === "member" && item.label === "Alice")).toBe(true);
    expect(result.some((item) => item.type === "agent" && item.label === "Aegis")).toBe(true);
  });

  it("renders current and recent sections for injected object mentions", () => {
    render(
      <I18nWrapper>
        <MentionList
          items={[
            { id: "i1", label: "MUL-1", type: "issue", description: "Login bug", group: "current" },
            { id: "p1", label: "Roadmap", type: "project", description: "Q3", group: "recent" },
          ]}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );

    expect(screen.getByText("Current page")).toBeInTheDocument();
    expect(screen.getByText("Recently viewed")).toBeInTheDocument();
    expect(screen.getByText("MUL-1")).toBeInTheDocument();
    expect(screen.getByText("Roadmap")).toBeInTheDocument();
  });

  it("localizes agent and squad badges", () => {
    render(
      <ZhI18nWrapper>
        <MentionList
          items={[
            { id: "a1", label: "Aegis", type: "agent" },
            { id: "s1", label: "Core team", type: "squad" },
          ]}
          query=""
          command={vi.fn()}
        />
      </ZhI18nWrapper>,
    );

    expect(screen.getByRole("option", { name: "Aegis, 智能体" })).toBeInTheDocument();
    expect(screen.getByText("小队")).toBeInTheDocument();
    expect(screen.queryByText("Agent")).not.toBeInTheDocument();
    expect(screen.queryByText("Squad")).not.toBeInTheDocument();
  });

  it("includes squads with a runnable leader in the mention list", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [
        {
          id: "leader-1",
          name: "Leader",
          archived_at: null,
          visibility: "workspace",
          owner_id: null,
        },
      ],
      squads: [
        {
          id: "s1",
          name: "Jiayuan's Coding Team",
          archived_at: null,
          leader_id: "leader-1",
        },
        {
          id: "s2",
          name: "独立团",
          archived_at: null,
          leader_id: "leader-1",
        },
        {
          id: "s3",
          name: "Archived Squad",
          archived_at: "2026-01-01T00:00:00Z",
          leader_id: "leader-1",
        },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs(""));

    const items = result as MentionItem[];
    expect(items.filter((i) => i.type === "squad")).toHaveLength(2);
    expect(items.some((i) => i.type === "squad" && i.label === "Jiayuan's Coding Team")).toBe(true);
    expect(items.some((i) => i.type === "squad" && i.label === "独立团")).toBe(true);
    expect(items.some((i) => i.type === "squad" && i.label === "Archived Squad")).toBe(false);
  });

  it("keeps a squad with an unbound leader discoverable but unselectable", () => {
    const qc = fakeQc({
      agents: [
        {
          id: "leader-1",
          name: "Leader",
          archived_at: null,
          runtime_id: "",
          runtime_bound: false,
          visibility: "workspace",
          owner_id: null,
        },
      ],
      squads: [
        {
          id: "s1",
          name: "Unrunnable Squad",
          archived_at: null,
          leader_id: "leader-1",
        },
      ],
    });

    const config = createMentionSuggestion(qc);
    const items = config.items!(itemArgs("")) as MentionItem[];

    expect(items).toContainEqual(
      expect.objectContaining({
        type: "squad",
        id: "s1",
        disabledReason: "agent_runtime_required",
      }),
    );
  });

  it("keeps squads discoverable while the agents cache is not ready", () => {
    const qc = fakeQc({
      squads: [
        {
          id: "s1",
          name: "Cold Cache Squad",
          archived_at: null,
          leader_id: "leader-not-cached",
        },
      ],
    });

    const config = createMentionSuggestion(qc);
    const items = config.items!(itemArgs("")) as MentionItem[];
    const squad = items.find((item) => item.type === "squad" && item.id === "s1");

    expect(squad).toBeDefined();
    expect(squad?.disabledReason).toBeUndefined();
  });

  it("keeps a squad with an archived leader discoverable", () => {
    const qc = fakeQc({
      agents: [
        {
          id: "leader-1",
          name: "Archived Leader",
          archived_at: "2026-01-01T00:00:00Z",
          visibility: "workspace",
          owner_id: null,
        },
      ],
      squads: [
        {
          id: "s1",
          name: "Archived Leader Squad",
          archived_at: null,
          leader_id: "leader-1",
        },
      ],
    });

    const config = createMentionSuggestion(qc);
    const items = config.items!(itemArgs("")) as MentionItem[];
    const squad = items.find((item) => item.type === "squad" && item.id === "s1");

    expect(squad).toBeDefined();
    expect(squad?.disabledReason).toBeUndefined();
  });

  it("returns no squads when the squads cache is empty (not yet fetched)", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      // squads not provided — simulates cache miss
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs(""));

    const items = result as MentionItem[];
    expect(items.filter((i) => i.type === "squad")).toHaveLength(0);
  });

  it("matches Chinese names by full pinyin", () => {
    const qc = fakeQc({
      members: [
        { user_id: "u1", name: "Alice", role: "member" },
        { user_id: "u2", name: "李云龙", role: "member" },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("liyunlong"));

    const items = result as MentionItem[];
    expect(items.some((i) => i.type === "member" && i.label === "李云龙")).toBe(true);
    expect(items.some((i) => i.type === "member" && i.label === "Alice")).toBe(false);
  });

  it("matches Chinese names by pinyin initials", () => {
    const qc = fakeQc({
      members: [
        { user_id: "u1", name: "Alice", role: "member" },
        { user_id: "u2", name: "李云龙", role: "member" },
        { user_id: "u3", name: "张大彪", role: "member" },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("lyl"));

    const items = result as MentionItem[];
    expect(items.some((i) => i.type === "member" && i.label === "李云龙")).toBe(true);
    expect(items.some((i) => i.type === "member" && i.label === "张大彪")).toBe(false);
  });

  it("matches Chinese agent names by pinyin", () => {
    const qc = fakeQc({
      members: [{ user_id: "u1", name: "Alice", role: "member" }],
      agents: [
        { id: "a1", name: "魏和尚", archived_at: null, visibility: "workspace", owner_id: null },
      ],
    });
    searchIssuesMock.mockReturnValue(new Promise(() => {}));

    const config = createMentionSuggestion(qc);
    const result = config.items!(itemArgs("whs"));

    const items = result as MentionItem[];
    expect(items.some((i) => i.type === "agent" && i.label === "魏和尚")).toBe(true);
  });
});

// MUL-5824: the search API already demotes cancelled issues, but the picker
// merges its local cache AHEAD of the server results and only then truncates to
// MAX_ITEMS — so a cached cancelled row could both outrank and crowd out live
// work the backend had deliberately ranked above it.
describe("MentionList cancelled demotion", () => {
  beforeEach(() => {
    searchIssuesMock.mockReset();
    searchProjectsMock.mockReset();
    searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
    searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });
  });

  // Rendered top-to-bottom order of the issue rows. textContent runs the
  // identifier straight into the title, so match the identifier off the front.
  const issueLabels = () =>
    Array.from(document.querySelectorAll<HTMLButtonElement>("button"))
      .map((b) =>
        (b.querySelector('[data-slot="mention-label"]')?.textContent ?? "").match(/^MUL-\d+/)?.[0],
      )
      .filter((label): label is string => !!label);

  it("sorts cancelled issues below live ones regardless of input order", () => {
    const items: MentionItem[] = [
      { id: "i-1", label: "MUL-1", type: "issue", status: "cancelled", statusCategory: "closed" },
      { id: "i-2", label: "MUL-2", type: "issue", status: "in_progress" },
      { id: "i-3", label: "MUL-3", type: "issue", status: "cancelled", statusCategory: "closed" },
      { id: "i-4", label: "MUL-4", type: "issue", status: "backlog" },
    ];

    render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

    // Live rows keep their relative order; cancelled rows keep theirs too.
    expect(issueLabels()).toEqual(["MUL-2", "MUL-4", "MUL-1", "MUL-3"]);
  });

  it("gives up the slot, not just the position, when the list overflows", () => {
    // 20 cancelled rows ahead of one live row: with only 20 slots the live row
    // is invisible unless the demotion runs BEFORE the truncation.
    const items: MentionItem[] = [
      ...Array.from({ length: 20 }, (_, n) => ({
        id: `i-c${n}`,
        label: `MUL-${100 + n}`,
        type: "issue" as const,
        status: "cancelled" as const,
        statusCategory: "closed" as const,
      })),
      { id: "i-live", label: "MUL-9", type: "issue", status: "todo" },
    ];

    render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

    const labels = issueLabels();
    expect(labels).toHaveLength(20);
    expect(labels[0]).toBe("MUL-9");
    // One cancelled row was dropped to make room, not the live one.
    expect(labels).not.toContain("MUL-119");
  });

  it("keeps a cancelled issue you are currently viewing in its Current section", () => {
    // "Current" is explicit context, not a relevance hit — demoting it past the
    // truncation would make the issue on screen vanish from its own picker.
    const items: MentionItem[] = [
      { id: "i-cur", label: "MUL-7", type: "issue", status: "cancelled", statusCategory: "closed", group: "current" },
      { id: "i-live", label: "MUL-8", type: "issue", status: "in_progress" },
    ];

    render(
      <I18nWrapper>
        <MentionList items={items} query="" command={vi.fn()} contextSearch />
      </I18nWrapper>,
    );

    expect(screen.getByText("Current page")).toBeInTheDocument();
    expect(issueLabels()).toEqual(["MUL-7", "MUL-8"]);
  });

  it("does not reorder server results, which the API already ranked", async () => {
    searchIssuesMock.mockResolvedValue({
      issues: [
        { id: "i-a", identifier: "MUL-11", title: "Live match", status: "todo" },
        { id: "i-b", identifier: "MUL-12", title: "Cancelled match", status: "cancelled" },
      ],
      total: 2,
    });

    render(<I18nWrapper><MentionList items={[]} query="match" command={vi.fn()} /></I18nWrapper>);

    await waitFor(() => {
      expect(screen.getByText("MUL-11")).toBeInTheDocument();
    });
    expect(issueLabels()).toEqual(["MUL-11", "MUL-12"]);
  });

  it("demotes a cached cancelled row below a server-ranked live one", async () => {
    searchIssuesMock.mockResolvedValue({
      issues: [{ id: "i-live", identifier: "MUL-21", title: "Live match", status: "in_progress" }],
      total: 1,
    });

    // The cached row is merged first; without the demotion it would render on
    // top of the server's higher-ranked live match.
    const items: MentionItem[] = [
      { id: "i-cached", label: "MUL-20", type: "issue", status: "cancelled", statusCategory: "closed", description: "Cancelled match" },
    ];

    render(<I18nWrapper><MentionList items={items} query="match" command={vi.fn()} /></I18nWrapper>);

    await waitFor(() => {
      expect(screen.getByText("MUL-21")).toBeInTheDocument();
    });
    expect(issueLabels()).toEqual(["MUL-21", "MUL-20"]);
  });

  // Cross-type half of MUL-5824. Context mentions aggregate two independently
  // ranked responses — issues then projects, both tagged `search` — so per-type
  // ranking alone left a cancelled project above a live issue, and cancelled
  // search rows were exempted from the client partition entirely.
  describe("mixed issue/project results", () => {
    const rowLabels = () =>
      Array.from(document.querySelectorAll<HTMLButtonElement>("button"))
        .map((b) => b.querySelector('[data-slot="mention-label"]')?.textContent ?? "")
        .filter((label) => label !== "");

    const headings = () =>
      Array.from(
        document.querySelectorAll<HTMLElement>('[data-slot="mention-group-heading"]'),
      ).map((el) => el.textContent ?? "");

    it("keeps a cancelled project below a live issue in the search results", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-live", identifier: "MUL-31", title: "Live issue", status: "todo" },
        ],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({
        projects: [
          { id: "p-dead", title: "Dead project", description: null, icon: null, status: "cancelled" },
        ],
        total: 1,
      });

      render(
        <I18nWrapper>
          <MentionList items={[]} query="thing" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(screen.getByText("Dead project")).toBeInTheDocument();
      });
      expect(rowLabels()).toEqual(["MUL-31", "Dead project"]);
      expect(headings()).toEqual(["Search results", "Cancelled"]);
    });

    it("demotes cancelled search results of both types below every live row", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-dead", identifier: "MUL-41", title: "Dead issue", status: "cancelled" },
          { id: "i-live", identifier: "MUL-42", title: "Live issue", status: "in_review" },
        ],
        total: 2,
      });
      searchProjectsMock.mockResolvedValue({
        projects: [
          { id: "p-dead", title: "Dead project", description: null, icon: null, status: "cancelled" },
          { id: "p-live", title: "Live project", description: null, icon: null, status: "planned" },
        ],
        total: 2,
      });

      render(
        <I18nWrapper>
          <MentionList items={[]} query="thing" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(screen.getByText("Live project")).toBeInTheDocument();
      });
      // Live rows keep their server order; both cancelled types land last.
      expect(rowLabels()).toEqual([
        "MUL-42",
        "Live project",
        "MUL-41",
        "Dead project",
      ]);
    });

    it("keeps a cancelled project you are currently viewing in its Current section", async () => {
      searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const items: MentionItem[] = [
        {
          id: "p-cur",
          label: "Current project",
          type: "project",
          projectStatus: "cancelled",
          group: "current",
        },
        { id: "i-live", label: "MUL-51", type: "issue", status: "todo" },
      ];

      render(
        <I18nWrapper>
          <MentionList items={items} query="" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      expect(rowLabels()).toEqual(["Current project", "MUL-51"]);
      expect(headings()[0]).toBe("Current page");
      expect(headings()).not.toContain("Cancelled");
    });

    it("gives up slots to live rows across both types when the list overflows", async () => {
      // 20 cancelled projects ahead of one live issue: with only 20 slots the
      // live row is invisible unless the cross-type demotion runs BEFORE the
      // truncation.
      searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const items: MentionItem[] = [
        ...Array.from({ length: 20 }, (_, n) => ({
          id: `p-c${n}`,
          label: `Dead project ${n}`,
          type: "project" as const,
          projectStatus: "cancelled" as const,
        })),
        { id: "i-live", label: "MUL-61", type: "issue", status: "todo" },
      ];

      render(
        <I18nWrapper>
          <MentionList items={items} query="" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      const labels = rowLabels();
      expect(labels).toHaveLength(20);
      expect(labels[0]).toBe("MUL-61");
      // One cancelled project was dropped to make room, not the live issue.
      expect(labels).not.toContain("Dead project 19");
    });
  });

  // A direct hit — exact identifier, bare number, or full title — is the record
  // the user typed out in full. The backend ranks it first and exempts it from
  // the cancelled demotion; the picker has to agree, and exemption alone is not
  // enough: slice(0, MAX_ITEMS) runs on the merged list, so a direct hit sitting
  // behind a full window of cached candidates would still be cut.
  describe("direct hits", () => {
    const rowLabels = () =>
      Array.from(document.querySelectorAll<HTMLButtonElement>("button"))
        .map((b) => b.querySelector('[data-slot="mention-label"]')?.textContent ?? "")
        .filter((label) => label !== "");

    const headings = () =>
      Array.from(
        document.querySelectorAll<HTMLElement>('[data-slot="mention-group-heading"]'),
      ).map((el) => el.textContent ?? "");

    it("keeps a cancelled issue matched by exact identifier at the top of the flat list", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-hit", identifier: "MUL-77", title: "Abandoned plan", status: "cancelled" },
          { id: "i-other", identifier: "MUL-78", title: "MUL-77 follow-up", status: "todo" },
        ],
        total: 2,
      });

      render(<I18nWrapper><MentionList items={[]} query="MUL-77" command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-77");
      });
      // The target the user spelled out stays on top; no demotion, no section.
      expect(rowLabels()).toEqual(["MUL-77", "MUL-78"]);
      expect(headings()).not.toContain("Cancelled");
    });

    it("treats a bare number as targeting the issue with that number", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-live", identifier: "MUL-800", title: "Mentions 77 in passing", status: "todo" },
          { id: "i-hit", identifier: "MUL-77", title: "Abandoned plan", status: "cancelled" },
        ],
        total: 2,
      });

      render(<I18nWrapper><MentionList items={[]} query="77" command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-77");
      });
      expect(rowLabels()).toEqual(["MUL-77", "MUL-800"]);
    });

    it("keeps a cancelled project matched by its full title with the live rows", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [{ id: "i-live", identifier: "MUL-81", title: "Search revamp notes", status: "todo" }],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({
        projects: [
          { id: "p-hit", title: "Search revamp", description: null, icon: null, status: "cancelled" },
        ],
        total: 1,
      });

      render(
        <I18nWrapper>
          <MentionList items={[]} query="Search revamp" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("Search revamp");
      });
      expect(rowLabels()).toEqual(["Search revamp", "MUL-81"]);
      expect(headings()).not.toContain("Cancelled");
    });

    it.each([
      ["MUL-99", "MUL-99"],
      ["V2-99", "v2-99"],
      ["V2-99", "99"],
    ])("keeps cancelled %s visible behind a full window when searching %s", async (identifier, query) => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-hit", identifier, title: "Abandoned plan", status: "cancelled" },
        ],
        total: 1,
      });

      const items: MentionItem[] = Array.from({ length: 20 }, (_, n) => ({
        id: `i-live${n}`,
        label: `MUL-${200 + n}`,
        type: "issue" as const,
        status: "todo" as const,
      }));

      render(<I18nWrapper><MentionList items={items} query={query} command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(rowLabels()).toContain(identifier);
      });

      const labels = rowLabels();
      expect(labels).toHaveLength(20);
      expect(labels[0]).toBe(identifier);
      expect(labels).not.toContain("MUL-219");
    });

    it("still demotes a cancelled row that merely contains the query", async () => {
      // Guard against over-exempting: a partial match is not a direct hit.
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-dead", identifier: "MUL-91", title: "Abandoned plan", status: "cancelled" },
          { id: "i-live", identifier: "MUL-92", title: "Active plan", status: "todo" },
        ],
        total: 2,
      });

      render(<I18nWrapper><MentionList items={[]} query="plan" command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(screen.getByText("MUL-92")).toBeInTheDocument();
      });
      expect(rowLabels()).toEqual(["MUL-92", "MUL-91"]);
      const cancelledBtn = screen.getByText("MUL-91").closest("button")!;
      expect(cancelledBtn.className).toContain("opacity-55");
      expect(cancelledBtn.querySelector(".line-through")).not.toBeNull();
    });
  });

  describe("doc prioritization and dynamic ranking (MUL-11002)", () => {
    const headings = () =>
      Array.from(document.querySelectorAll<HTMLElement>('[data-slot="mention-group-heading"]')).map(
        (el) => el.textContent ?? "",
      );

    const rowLabels = () =>
      Array.from(document.querySelectorAll<HTMLButtonElement>("button"))
        .map((b) => b.querySelector('[data-slot="mention-label"]')?.textContent ?? "")
        .filter((label) => label !== "");

    beforeEach(() => {
      useRecentIssuesStore.setState({ byWorkspace: {} });
      useRecentVisitsStore.setState({ byWorkspace: {} });
    });

    it("focuses empty @ on collaborators with a quiet object-search hint (Option A)", () => {
      const items: MentionItem[] = [
        { id: "i-1", label: "MUL-1", description: "Bug", type: "issue", status: "todo" },
        { id: "p-1", label: "Roadmap", type: "project" },
        { id: "d-1", label: "Release Runbook", type: "doc" },
        { id: "u-1", label: "Alice", type: "member" },
      ];

      render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

      expect(headings()).toEqual([]);
      expect(rowLabels()).toEqual(["Alice"]);
      expect(document.querySelector('[data-slot="mention-search-hint"]')?.textContent).toBe(
        "Type to search issues, projects, or docs",
      );
    });

    it("ranks Docs ahead of Projects and Issues on tied query scores in flat search", () => {
      const items: MentionItem[] = [
        { id: "i-1", label: "MUL-1", description: "Fix alpha bug", type: "issue", status: "todo" },
        { id: "p-1", label: "Team alpha plan", type: "project" },
        { id: "d-1", label: "Guide alpha spec", type: "doc" },
      ];

      render(<I18nWrapper><MentionList items={items} query="alpha" command={vi.fn()} /></I18nWrapper>);

      expect(headings()).toEqual([]);
      expect(rowLabels()).toEqual(["Guide alpha spec", "Team alpha plan", "MUL-1"]);
    });

    it("hoists Issues above Docs when the query directly targets an issue identifier", () => {
      const items: MentionItem[] = [
        { id: "d-1", label: "Notes for MUL-42 rollout", type: "doc" },
        { id: "i-42", label: "MUL-42", description: "Search ranking", type: "issue", status: "in_progress" },
      ];

      render(<I18nWrapper><MentionList items={items} query="MUL-42" command={vi.fn()} /></I18nWrapper>);

      expect(headings()).toEqual([]);
      expect(rowLabels()).toEqual(["MUL-42", "Notes for MUL-42 rollout"]);
    });

    it("lifts matched Docs into Search results ahead of non-direct server issues in chat context mode", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [{ id: "i-1", identifier: "MUL-10", title: "Fix arch bug", status: "todo" }],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const items: MentionItem[] = [
        { id: "d-arch", label: "Architecture overview", type: "doc" },
      ];

      render(
        <I18nWrapper>
          <MentionList items={items} query="arch" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-10");
      });
      expect(headings()).toEqual(["Search results"]);
      expect(rowLabels()).toEqual(["Architecture overview", "MUL-10"]);
    });

    it("places ranked searchIssues results ahead of unranked cached list issues", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-fresh", identifier: "MUL-99", title: "Recent search fix", status: "in_progress" },
        ],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const cachedItems: MentionItem[] = [
        { id: "i-stale", label: "MUL-1", description: "Old cached search backlog", type: "issue", status: "backlog" },
      ];

      render(<I18nWrapper><MentionList items={cachedItems} query="search" command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-99");
      });
      expect(rowLabels()).toEqual(["MUL-99", "MUL-1"]);
    });

    it("ranks docs by match quality, recent visit bonus, mention recency, and updatedAt", () => {
      const docs = [
        { id: "d-sub-old", title: "My release checklist", updatedAt: "2026-10-01T00:00:00Z", visibility: "workspace" as const },
        { id: "d-sub-visited", title: "Team release notes", updatedAt: "2026-10-02T00:00:00Z", visibility: "workspace" as const },
        { id: "d-prefix", title: "Release guide", updatedAt: "2026-09-01T00:00:00Z", visibility: "workspace" as const },
        { id: "d-exact", title: "Release", updatedAt: "2026-08-01T00:00:00Z", visibility: "workspace" as const },
      ];

      const matched = matchDocMentions(docs, "release", {
        recentDocIds: new Set(["d-sub-visited"]),
      });
      expect(matched.map((d) => d.id)).toEqual([
        "d-exact",
        "d-prefix",
        "d-sub-visited",
        "d-sub-old",
      ]);
    });

    it("lists the viewer's private docs with a lock but inserts a neutral label", () => {
      const [item] = matchDocMentions(
        [{ id: "d-1", title: "Salary review", updatedAt: "2026-10-01T00:00:00Z", visibility: "private" }],
        "salary",
      );
      expect(item).toEqual({ id: "d-1", label: "Salary review", type: "doc", privateDoc: true });

      const command = vi.fn();
      render(<I18nWrapper><MentionList items={[item!]} query="salary" command={command} /></I18nWrapper>);
      expect(screen.getByRole("img", { name: "Private doc" })).toBeInTheDocument();
      fireEvent.click(screen.getByRole("option", { name: /Salary review/ }));
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "d-1", type: "doc", label: "Private doc" }));
    });

    it("reserves 5 doc slots and pins exact doc titles above MAX_ITEMS truncation", () => {
      const items: MentionItem[] = [
        ...Array.from({ length: 20 }, (_, n) => ({
          id: `i-${n}`,
          label: `MUL-${n + 1}`,
          description: `Guide ${n}`,
          type: "issue" as const,
          status: "todo" as const,
        })),
        ...Array.from({ length: 6 }, (_, n) => ({
          id: `d-${n}`,
          label: n === 5 ? "Guide" : `Guide doc ${n}`,
          type: "doc" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="Guide" command={vi.fn()} /></I18nWrapper>);

      const labels = rowLabels();
      expect(labels[0]).toBe("Guide");
      const docCount = ["Guide", "Guide doc 0", "Guide doc 1", "Guide doc 2", "Guide doc 3"].filter(
        (label) => labels.includes(label),
      ).length;
      expect(docCount).toBe(5);
    });

    it("boosts recently visited live issues within their match tier in MentionList", async () => {
      useRecentIssuesStore.setState({
        byWorkspace: { "ws-1": [{ id: "i-2", visitedAt: Date.now() }] },
      });
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-1", identifier: "MUL-1", title: "Fix ranking bug", status: "todo", match_source: "title" },
          { id: "i-2", identifier: "MUL-2", title: "Tune ranking weights", status: "todo", match_source: "title" },
        ],
        total: 2,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      render(<I18nWrapper><MentionList items={[]} query="ranking" command={vi.fn()} /></I18nWrapper>);

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-2");
      });
      expect(rowLabels()).toEqual(["MUL-2", "MUL-1"]);
    });
  });

  describe("Option A minimalist collaborators, quotas, recency, and fast search (MUL-11155, MUL-11685)", () => {
    const headings = () =>
      Array.from(document.querySelectorAll<HTMLElement>('[data-slot="mention-group-heading"]')).map(
        (el) => el.textContent ?? "",
      );

    const rowButtons = () =>
      Array.from(document.querySelectorAll<HTMLButtonElement>("button"));

    const rowLabels = () =>
      rowButtons()
        .map((b) => b.querySelector('[data-slot="mention-label"]')?.textContent ?? "")
        .filter((label) => label !== "");

    beforeEach(() => {
      window.localStorage.clear();
    });

    it("surfaces runnable agents and squads ahead of members with a hairline divider in a large workspace", () => {
      const items: MentionItem[] = [
        { id: "all", label: "All members", type: "all" },
        ...Array.from({ length: 24 }, (_, n) => ({
          id: `m-${n}`,
          label: `Member ${String(n).padStart(2, "0")}`,
          type: "member" as const,
        })),
        {
          id: "a-offline",
          label: "Alpha Offline",
          type: "agent",
          disabledReason: "agent_runtime_required",
        },
        { id: "s-1", label: "JSquad", type: "squad" },
        { id: "a-1", label: "Lambda", type: "agent" },
        { id: "a-2", label: "Mika", type: "agent" },
        { id: "a-3", label: "Nova", type: "agent" },
        { id: "a-4", label: "Xeon", type: "agent" },
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `d-${n}`,
          label: `Doc ${n}`,
          type: "doc" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `p-${n}`,
          label: `Project ${n}`,
          type: "project" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

      // Zero section headers, zero tabs, hairline divider between AI actors and human members.
      expect(headings()).toEqual([]);
      expect(document.querySelectorAll('[role="tab"]')).toHaveLength(0);
      expect(document.querySelectorAll('[role="separator"]')).toHaveLength(1);
      // 4 runnable AI actors + 15 human members + All members = 20.
      expect(rowButtons()).toHaveLength(20);
      expect(rowLabels().slice(0, 6)).toEqual([
        "JSquad",
        "Lambda",
        "Mika",
        "Nova",
        "Member 00",
        "Member 01",
      ]);
      expect(rowLabels().at(-1)).toBe("All members");
      // Unbound agent and 5th runnable agent do not exceed the empty-query quota of 4.
      expect(screen.queryByText("Alpha Offline")).not.toBeInTheDocument();
      expect(screen.queryByText("Xeon")).not.toBeInTheDocument();
      // Docs and projects stay hidden until typing, guided by the quiet bottom hint.
      expect(screen.queryByText("Doc 0")).not.toBeInTheDocument();
      expect(screen.queryByText("Project 0")).not.toBeInTheDocument();
      expect(document.querySelector('[data-slot="mention-search-hint"]')).toBeInTheDocument();
    });

    it("caps empty-query agents so a large agent roster never crowds out members", () => {
      const items: MentionItem[] = [
        { id: "all", label: "All members", type: "all" },
        ...Array.from({ length: 12 }, (_, n) => ({
          id: `a-${n}`,
          label: `Agent ${String(n).padStart(2, "0")}`,
          type: "agent" as const,
        })),
        ...Array.from({ length: 8 }, (_, n) => ({
          id: `m-${n}`,
          label: `Member ${n}`,
          type: "member" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

      expect(headings()).toEqual([]);
      expect(rowLabels().slice(0, 6)).toEqual([
        "Agent 00",
        "Agent 01",
        "Agent 02",
        "Agent 03",
        "Member 0",
        "Member 1",
      ]);
      expect(rowLabels().at(-1)).toBe("All members");
      expect(screen.queryByText("Agent 04")).not.toBeInTheDocument();
    });

    it("sorts runnable agents before unbound agents and keeps unbound ones discoverable below quota", () => {
      const items: MentionItem[] = [
        {
          id: "a-offline",
          label: "Alpha Offline",
          type: "agent",
          disabledReason: "agent_runtime_required",
        },
        { id: "a-live", label: "Zeta Live", type: "agent" },
      ];

      render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

      expect(headings()).toEqual([]);
      expect(rowLabels()).toEqual(["Zeta Live", "Alpha Offline"]);
    });

    it("ranks recently mentioned collaborators to the top of their pools without duplicate sections", () => {
      vi.useFakeTimers();
      try {
        vi.setSystemTime(new Date("2026-12-15T01:00:00Z"));
        recordMentionUsage("ws-1", { id: "s-jsquad", type: "squad" });
        vi.setSystemTime(new Date("2026-12-15T02:00:00Z"));
        recordMentionUsage("ws-1", { id: "m-5", type: "member" });
        vi.setSystemTime(new Date("2026-12-15T03:00:00Z"));
        recordMentionUsage("ws-1", { id: "a-xeon", type: "agent" });
        vi.setSystemTime(new Date("2026-12-15T04:00:00Z"));
        recordMentionUsage("ws-1", { id: "all", type: "all" });
        vi.setSystemTime(new Date("2026-12-15T05:00:00Z"));
        recordMentionUsage("ws-1", { id: "a-offline", type: "agent" });
      } finally {
        vi.useRealTimers();
      }

      const items: MentionItem[] = [
        { id: "all", label: "All members", type: "all" },
        {
          id: "a-offline",
          label: "Offline Agent",
          type: "agent",
          disabledReason: "agent_runtime_required",
        },
        { id: "s-jsquad", label: "JSquad", type: "squad" },
        { id: "a-lambda", label: "Lambda", type: "agent" },
        { id: "a-mika", label: "Mika", type: "agent" },
        { id: "a-nova", label: "Nova", type: "agent" },
        { id: "a-ops", label: "Ops Bot", type: "agent" },
        { id: "a-xeon", label: "Xeon", type: "agent" },
        ...Array.from({ length: 12 }, (_, n) => ({
          id: `m-${n}`,
          label: n === 5 ? "Emily Zhou" : `Member ${String(n).padStart(2, "0")}`,
          type: "member" as const,
        })),
      ];

      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();
      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="" command={command} />
        </I18nWrapper>,
      );

      expect(headings()).toEqual([]);
      // Cross-type recency tops empty `@` (Xeon -> Emily Zhou -> JSquad), followed
      // by remaining AI quota (Lambda, Mika) and remaining members, with no headers.
      expect(rowLabels().slice(0, 6)).toEqual([
        "Xeon",
        "Emily Zhou",
        "JSquad",
        "Lambda",
        "Mika",
        "Member 00",
      ]);
      // Deduplicated: each actor appears once; offline agent never steals a runnable quota slot.
      expect(screen.getAllByText("Xeon")).toHaveLength(1);
      expect(screen.getAllByText("Emily Zhou")).toHaveLength(1);
      expect(screen.queryByText("Offline Agent")).not.toBeInTheDocument();

      // Enter immediately commits the #1 recent actor (Xeon).
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "a-xeon", type: "agent" }));
    });

    it("renders squad tags without per-row agent type badges or outline Badge components", () => {
      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent", cli: "codex-cli", cliProvider: "codex" },
        { id: "s-jsquad", label: "JSquad", type: "squad", squadSize: 3 },
        { id: "m-1", label: "林森", type: "member" },
      ];

      render(<ZhI18nWrapper><MentionList items={items} query="" command={vi.fn()} /></ZhI18nWrapper>);

      expect(headings()).toEqual([]);
      const xeonBtn = screen.getByRole("option", { name: /Xeon/ });
      const squadBtn = screen.getByRole("option", { name: /JSquad/ });
      const memberBtn = screen.getByRole("option", { name: /林森/ });

      expect(xeonBtn.textContent).not.toContain("智能体");
      expect(xeonBtn.textContent).toContain("Codex");
      expect(squadBtn.textContent).toContain("小队");
      expect(squadBtn.textContent).toContain("3 名成员");
      expect(memberBtn.textContent).toBe("林森");
      // No heavy Badge components rendered.
      expect(document.querySelectorAll('[data-slot="badge"]')).toHaveLength(0);
    });

    it("lifts the empty-query agent cap and ranks exact matches first in flat search", () => {
      recordMentionUsage("ws-1", { id: "a-xeon", type: "agent" });

      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon Alice Helper", type: "agent" },
        { id: "m-alice", label: "Alice", type: "member" },
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `a-extra-${n}`,
          label: `Bot Alice ${n}`,
          type: "agent" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="alice" command={vi.fn()} /></I18nWrapper>);

      // Exact match "Alice" ranks first; all 6 matching agents render because empty-query cap is lifted.
      expect(headings()).toEqual([]);
      expect(rowLabels()[0]).toBe("Alice");
      expect(rowLabels()).toContain("Bot Alice 4");
      expect(document.querySelector('[data-slot="mention-search-hint"]')).not.toBeInTheDocument();
    });

    it("protects both agents and members from starving each other during non-empty search truncation", () => {
      const items: MentionItem[] = [
        ...Array.from({ length: 20 }, (_, n) => ({
          id: `a-${n}`,
          label: `Alpha Agent ${n}`,
          type: "agent" as const,
        })),
        ...Array.from({ length: 10 }, (_, n) => ({
          id: `m-${n}`,
          label: `Alpha Member ${n}`,
          type: "member" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="alpha" command={vi.fn()} /></I18nWrapper>);

      expect(rowButtons()).toHaveLength(20);
      expect(headings()).toEqual([]);
      // At least 4 members survive even when 20 agents precede them.
      expect(rowLabels()).toContain("Alpha Member 0");
      expect(rowLabels()).toContain("Alpha Member 3");
    });

    it("orders runnable agents ahead of unbound ones in createMentionSuggestion on tied recency", () => {
      const qc = fakeQc({
        members: [{ user_id: "u1", name: "Alice", role: "member" }],
        agents: [
          {
            id: "a-offline",
            name: "Alpha Offline",
            archived_at: null,
            runtime_id: "",
            runtime_bound: false,
            visibility: "workspace",
            owner_id: null,
          },
          {
            id: "a-live",
            name: "Zeta Live",
            archived_at: null,
            runtime_id: "rt-1",
            runtime_bound: true,
            visibility: "workspace",
            owner_id: null,
          },
        ],
      });

      const items = createMentionSuggestion(qc).items!(itemArgs("")) as MentionItem[];
      const agentIds = items.filter((i) => i.type === "agent").map((i) => i.id);
      expect(agentIds).toEqual(["a-live", "a-offline"]);
    });

    it("pins exact member and agent name matches above truncation when async projects arrive", async () => {
      searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
      searchProjectsMock.mockResolvedValue({
        projects: Array.from({ length: 5 }, (_, n) => ({
          id: `p-${n}`,
          title: `Lineage ${n}`,
          description: null,
          icon: null,
          status: "planned",
        })),
        total: 5,
      });

      const items: MentionItem[] = [
        ...["Link Bot", "Lia", "Lila", "Liam", "Lina", "Lio"].map((label, n) => ({
          id: `a-${n}`,
          label,
          type: "agent" as const,
        })),
        ...["Alice", "Alicia", "Charlie", "Colin", "Li"].map((label, n) => ({
          id: `m-${n}`,
          label,
          type: "member" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `d-${n}`,
          label: `List spec ${n}`,
          type: "doc" as const,
        })),
      ];

      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();
      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="Li" command={command} />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("Lineage 0");
      });

      expect(rowButtons()).toHaveLength(20);
      expect(rowLabels()[0]).toBe("Li");

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "m-4", label: "Li" }));
    });

    it("preserves context rows and direct issue number hits under MAX_ITEMS in chat context search", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [{ id: "i-1", identifier: "MUL-1", title: "Root task", status: "todo" }],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({
        projects: Array.from({ length: 5 }, (_, n) => ({
          id: `p-${n}`,
          title: `Phase 1${n}`,
          description: null,
          icon: null,
          status: "planned",
        })),
        total: 5,
      });

      const items: MentionItem[] = [
        { id: "i-110", label: "MUL-110", description: "Current item", type: "issue", status: "in_progress", group: "current" },
        { id: "i-111", label: "MUL-111", description: "Recent item", type: "issue", status: "todo", group: "recent" },
        ...Array.from({ length: 4 }, (_, n) => ({
          id: `a-${n}`,
          label: `Agent 1${n}`,
          type: "agent" as const,
        })),
        ...Array.from({ length: 4 }, (_, n) => ({
          id: `m-${n}`,
          label: `Member 1${n}`,
          type: "member" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `d-${n}`,
          label: `Doc 1${n}`,
          type: "doc" as const,
        })),
      ];

      render(
        <I18nWrapper>
          <MentionList items={items} query="1" command={vi.fn()} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("Phase 10");
      });

      expect(rowButtons()).toHaveLength(20);
      expect(rowLabels()).toContain("MUL-110");
      expect(rowLabels()).toContain("MUL-111");
      expect(rowLabels()).toContain("MUL-1");
    });

    it("pins an exact agent name match even behind 4 earlier agents and full reservations", () => {
      const items: MentionItem[] = [
        ...["Alpha 0", "Alpha 1", "Alpha 2", "Alpha 3", "Al"].map((label, n) => ({
          id: `a-${n}`,
          label,
          type: "agent" as const,
        })),
        ...Array.from({ length: 6 }, (_, n) => ({
          id: `m-${n}`,
          label: `Alex ${n}`,
          type: "member" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `d-${n}`,
          label: `Alerts ${n}`,
          type: "doc" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `p-${n}`,
          label: `Alpha Project ${n}`,
          type: "project" as const,
        })),
      ];

      render(<I18nWrapper><MentionList items={items} query="Al" command={vi.fn()} /></I18nWrapper>);

      expect(rowButtons()).toHaveLength(20);
      expect(headings()).toEqual([]);
      expect(rowLabels()[0]).toBe("Al");
    });

    it("keeps rendered candidate order stable when navigating up and down after async search settles", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [{ id: "i-1", identifier: "MUL-1", title: "Root task", status: "todo" }],
        total: 1,
      });
      searchProjectsMock.mockResolvedValue({
        projects: Array.from({ length: 5 }, (_, n) => ({
          id: `p-${n}`,
          title: `Phase 1${n}`,
          description: null,
          icon: null,
          status: "planned",
        })),
        total: 5,
      });

      const items: MentionItem[] = [
        { id: "i-110", label: "MUL-110", description: "Current item", type: "issue", status: "in_progress", group: "current" },
        { id: "i-111", label: "MUL-111", description: "Recent item", type: "issue", status: "todo", group: "recent" },
        ...Array.from({ length: 4 }, (_, n) => ({
          id: `a-${n}`,
          label: `Agent 1${n}`,
          type: "agent" as const,
        })),
        ...Array.from({ length: 4 }, (_, n) => ({
          id: `m-${n}`,
          label: `Member 1${n}`,
          type: "member" as const,
        })),
        ...Array.from({ length: 5 }, (_, n) => ({
          id: `d-${n}`,
          label: `Doc 1${n}`,
          type: "doc" as const,
        })),
      ];

      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();
      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="1" command={command} contextSearch />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("Phase 10");
      });

      const press = (key: string) =>
        act(() => {
          ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key }) });
        });

      const initialOrder = rowLabels();
      expect(initialOrder).toHaveLength(20);
      const phase10Idx = initialOrder.indexOf("Phase 10");
      expect(phase10Idx).toBeGreaterThan(0);

      for (let step = 0; step < phase10Idx; step++) {
        press("ArrowDown");
        expect(rowLabels()).toEqual(initialOrder);
      }

      press("ArrowUp");
      expect(rowLabels()).toEqual(initialOrder);
      press("ArrowDown");
      expect(rowLabels()).toEqual(initialOrder);
      press("Enter");

      expect(command).toHaveBeenCalledTimes(1);
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "p-0", label: "Phase 10" }));
    });

    it("queries with zero debounce when local search index is ready or for exact issue identifiers (MUL-11685)", async () => {
      vi.useFakeTimers();
      try {
        searchIssuesMock.mockResolvedValue({ issues: [], total: 0 });
        searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

        // 0. Local search NOT ready + free-text query -> waits for debounce timer.
        localSearchReadyMock.mockReturnValue(false);
        const first = render(
          <I18nWrapper>
            <MentionList items={[]} query="search" command={vi.fn()} />
          </I18nWrapper>,
        );
        await act(async () => {
          await Promise.resolve();
        });
        expect(searchIssuesMock).not.toHaveBeenCalled();
        first.unmount();

        // 1. Local search ready -> 0ms delay for free-text query (no timer advance needed).
        localSearchReadyMock.mockReturnValue(true);
        const second = render(
          <I18nWrapper>
            <MentionList items={[]} query="search" command={vi.fn()} />
          </I18nWrapper>,
        );
        await act(async () => {
          await Promise.resolve();
        });
        expect(searchIssuesMock).toHaveBeenCalledWith(expect.objectContaining({ q: "search" }));
        second.unmount();

        // 2. Local search NOT ready, exact issue identifier -> still 0ms delay.
        searchIssuesMock.mockClear();
        localSearchReadyMock.mockReturnValue(false);
        render(
          <I18nWrapper>
            <MentionList items={[]} query="MUL-11685" command={vi.fn()} />
          </I18nWrapper>,
        );
        await act(async () => {
          await Promise.resolve();
        });
        expect(searchIssuesMock).toHaveBeenCalledWith(expect.objectContaining({ q: "MUL-11685" }));
      } finally {
        vi.useRealTimers();
      }
    });

    it("keeps matching remote results visible across consecutive keystrokes instead of collapsing to Searching (MUL-11685)", async () => {
      searchIssuesMock.mockResolvedValueOnce({
        issues: [
          { id: "i-11685", identifier: "MUL-11685", title: "Search performance", status: "in_progress" },
          { id: "i-10001", identifier: "MUL-10001", title: "Search layout", status: "todo" },
        ],
        total: 2,
      });
      // Keep the refined query in flight indefinitely.
      searchIssuesMock.mockImplementationOnce(() => new Promise(() => {}));
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const { rerender } = render(
        <I18nWrapper>
          <MentionList items={[]} query="search" command={vi.fn()} />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toEqual(["MUL-11685", "MUL-10001"]);
      });

      // Refining the query filters the previous remote results in place with zero flash.
      rerender(
        <I18nWrapper>
          <MentionList items={[]} query="search perf" command={vi.fn()} />
        </I18nWrapper>,
      );

      expect(screen.queryByText("Searching...")).not.toBeInTheDocument();
      expect(rowLabels()).toEqual(["MUL-11685"]);
    });

    it("prioritizes specific collaborators over @all on prefix queries while keeping explicit @all first (MUL-11685)", () => {
      const items: MentionItem[] = [
        { id: "all", label: "All members", type: "all" },
        { id: "a-atlas", label: "Atlas", type: "agent" },
        { id: "m-alice", label: "Alice", type: "member" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="a" command={command} />
        </I18nWrapper>,
      );

      // @a must select Atlas (not broadcast @all).
      expect(rowLabels()).toEqual(["Atlas", "Alice", "All members"]);
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "a-atlas", type: "agent" }));

      // Explicit @all still pins All members to the top.
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="all" command={command} />
        </I18nWrapper>,
      );
      expect(rowLabels()[0]).toBe("All members");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "all", type: "all" }));

      // Substring ("Sally") and pinyin ("艾琳") specific collaborators must ALSO beat non-explicit @al.
      command.mockClear();
      rerender(
        <I18nWrapper>
          <MentionList
            ref={ref}
            items={[
              { id: "all", label: "All members", type: "all" },
              { id: "m-sally", label: "Sally", type: "member" },
            ]}
            query="al"
            command={command}
          />
        </I18nWrapper>,
      );
      expect(rowLabels()).toEqual(["Sally", "All members"]);
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "m-sally", type: "member" }));

      command.mockClear();
      rerender(
        <I18nWrapper>
          <MentionList
            ref={ref}
            items={[
              { id: "all", label: "All members", type: "all" },
              { id: "m-ailin", label: "艾琳", type: "member" },
            ]}
            query="al"
            command={command}
          />
        </I18nWrapper>,
      );
      expect(rowLabels()).toEqual(["艾琳", "All members"]);
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "m-ailin", type: "member" }));
    });

    it("blocks Enter on a cached prefix row MUL-120 during exact MUL-12 refresh until resolved, then commits MUL-12 (MUL-11685)", async () => {
      localSearchReadyMock.mockReturnValue(true);
      let resolveMul12!: (val: { issues: unknown[]; total: number }) => void;
      searchIssuesMock
        .mockResolvedValueOnce({
          issues: [{ id: "i-120", identifier: "MUL-120", title: "Cached prefix task", status: "todo" }],
          total: 1,
        })
        .mockImplementationOnce(
          () =>
            new Promise((resolve) => {
              resolveMul12 = resolve;
            }),
        );
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const cachedPrefix: MentionItem[] = [
        { id: "i-120", label: "MUL-120", description: "Cached prefix task", type: "issue", status: "todo" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={cachedPrefix} query="MUL-1" command={command} />
        </I18nWrapper>,
      );
      await waitFor(() => {
        expect(rowLabels()).toEqual(["MUL-120"]);
      });

      // Refine to exact MUL-12 while pending: cached MUL-120 stays visible but disabled so Enter won't submit it.
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={cachedPrefix} query="MUL-12" command={command} />
        </I18nWrapper>,
      );
      const pendingBtn = document.querySelector<HTMLButtonElement>("button")!;
      expect(pendingBtn.getAttribute("aria-disabled")).toBe("true");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).not.toHaveBeenCalled();

      // Once MUL-12 arrives, it leads and Enter commits MUL-12.
      await waitFor(() => {
        expect(resolveMul12).toBeTypeOf("function");
      });
      await act(async () => {
        resolveMul12({
          issues: [{ id: "i-12", identifier: "MUL-12", title: "Exact target", status: "todo" }],
          total: 1,
        });
      });
      await waitFor(() => {
        expect(rowLabels()[0]).toBe("MUL-12");
      });
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "i-12", label: "MUL-12" }));
    });

    it("reuses object-bound pinyin across 5,000 Chinese docs on consecutive keystrokes without cache thrashing (MUL-11685)", async () => {
      const { getPinyinComputeCountForTest } = await import("@multica/core/search/pinyin");
      const docs = Array.from({ length: 5_000 }, (_, i) => ({
        id: `doc-${i}`,
        title: i === 4_999 ? `搜索性能设计文档 ${i}` : `工作区规范文档 ${i}`,
        updatedAt: "2026-12-20T00:00:00Z",
        visibility: "workspace" as const,
      }));

      const before = getPinyinComputeCountForTest();
      // First keystroke builds WeakMap pinyin entries once per doc object.
      const first = matchDocMentions(docs, "s");
      expect(first.length).toBeGreaterThan(0);
      const afterFirst = getPinyinComputeCountForTest();
      expect(afterFirst - before).toBe(5_000);

      // Consecutive keystrokes perform zero pinyin() recomputations across all 5,000 docs.
      for (const q of ["ss", "ssx", "ssxn"]) {
        const hits = matchDocMentions(docs, q);
        expect(hits.map((d) => d.id)).toEqual(["doc-4999"]);
      }
      expect(getPinyinComputeCountForTest()).toBe(afterFirst);
    });

    it("pins recently mentioned human member ahead of agents on empty @ without section headers (MUL-11685)", () => {
      localStorage.clear();
      recordMentionUsage("ws-1", { id: "m-alice", type: "member" });
      const items: MentionItem[] = [
        { id: "a-atlas", label: "Atlas", type: "agent" },
        { id: "m-alice", label: "Alice", type: "member" },
        { id: "all", label: "All members", type: "all" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="" command={command} />
        </I18nWrapper>,
      );

      expect(headings()).toEqual([]);
      expect(rowLabels()).toEqual(["Alice", "Atlas", "All members"]);
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "m-alice", type: "member" }));
    });

    it("ranks across entity types BEFORE MAX_ITEMS truncation and demotes done/cancelled behind active (MUL-11685)", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-done", identifier: "MUL-20", title: "AI legacy cleanup", status: "done" },
          { id: "i-todo", identifier: "MUL-21", title: "AI roadmap", status: "todo" },
          { id: "i-cancel", identifier: "MUL-22", title: "AI dropped spike", status: "cancelled" },
        ],
        total: 3,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const twentyOpenAiAgents: MentionItem[] = Array.from({ length: 20 }, (_, i) => ({
        id: `a-oai-${i}`,
        label: `OpenAI Worker ${i}`,
        type: "agent" as const,
      }));

      render(
        <I18nWrapper>
          <MentionList items={twentyOpenAiAgents} query="ai" command={vi.fn()} />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-21");
      });
      const labels = rowLabels();
      // Active prefix-matched issue ("AI roadmap") beats all 20 substring-matched "OpenAI" agents.
      expect(labels[0]).toBe("MUL-21");
      // With 21 active matches (1 active issue + 20 active agents), done/cancelled stay behind active.
      expect(labels).not.toContain("MUL-20");
      expect(labels).not.toContain("MUL-22");
    });

    it("ranks active issues ahead of done and cancelled on equal match tier, while pinning direct hits (MUL-11685)", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-cancel", identifier: "MUL-22", title: "AI dropped spike", status: "cancelled" },
          { id: "i-done", identifier: "MUL-20", title: "AI legacy cleanup", status: "done" },
          { id: "i-todo", identifier: "MUL-21", title: "AI roadmap", status: "todo" },
        ],
        total: 3,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const { rerender } = render(
        <I18nWrapper>
          <MentionList items={[]} query="ai" command={vi.fn()} />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toEqual(["MUL-21", "MUL-20", "MUL-22"]);
      });

      // Exact direct hit on a done issue still pins to the top.
      searchIssuesMock.mockResolvedValueOnce({
        issues: [
          { id: "i-todo", identifier: "MUL-200", title: "Active sibling", status: "todo" },
          { id: "i-done", identifier: "MUL-20", title: "AI legacy cleanup", status: "done" },
        ],
        total: 2,
      });
      rerender(
        <I18nWrapper>
          <MentionList items={[]} query="MUL-20" command={vi.fn()} />
        </I18nWrapper>,
      );
      await waitFor(() => {
        expect(rowLabels()).toEqual(["MUL-20", "MUL-200"]);
      });
    });

    it("re-ranks exact identifiers and disables invalidated stale rows during in-flight refresh (MUL-11685)", async () => {
      localSearchReadyMock.mockReturnValue(true);
      searchIssuesMock
        .mockResolvedValueOnce({
          issues: [
            { id: "i-120", identifier: "MUL-120", title: "Search batching", status: "todo" },
            { id: "i-12", identifier: "MUL-12", title: "Search cache", status: "todo" },
          ],
          total: 2,
        })
        // Refined MUL-12 query stays in flight
        .mockImplementationOnce(() => new Promise(() => {}))
        // Zero-intersection Search re query stays in flight
        .mockImplementationOnce(() => new Promise(() => {}));
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();
      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={[]} query="MUL-1" command={command} />
        </I18nWrapper>,
      );

      await waitFor(() => {
        expect(rowLabels()).toEqual(["MUL-120", "MUL-12"]);
      });

      // Narrowing to MUL-12 while pending re-ranks exact MUL-12 to row #1 and disables stale MUL-120.
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={[]} query="MUL-12" command={command} />
        </I18nWrapper>,
      );
      expect(rowLabels()).toEqual(["MUL-12", "MUL-120"]);
      const buttons = Array.from(document.querySelectorAll<HTMLButtonElement>("button"));
      expect(buttons[0]!.getAttribute("aria-disabled")).toBeNull();
      expect(buttons[1]!.getAttribute("aria-disabled")).toBe("true");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "i-12", label: "MUL-12" }));

      // Narrowing to a 0-intersection query while pending keeps prior rows visible (no "Searching..." flash)
      // and disables all invalidated rows so Enter cannot submit a wrong target.
      command.mockClear();
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={[]} query="Search re" command={command} />
        </I18nWrapper>,
      );
      expect(screen.queryByText("Searching...")).not.toBeInTheDocument();
      expect(rowLabels()).toEqual(["MUL-120", "MUL-12"]);
      for (const btn of document.querySelectorAll<HTMLButtonElement>("button")) {
        expect(btn.getAttribute("aria-disabled")).toBe("true");
      }
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).not.toHaveBeenCalled();
    });

    it("does not prefetch workspace docs for a guest user", () => {
      const qc = fakeQc({
        members: [{ user_id: "u1", name: "Guest User", role: "guest" }],
      });
      const getQueryData = qc.getQueryData.bind(qc);
      qc.getQueryData = ((key: readonly unknown[]) =>
        JSON.stringify(key) === JSON.stringify(docKeys.tree("ws-1"))
          ? undefined
          : getQueryData(key)) as QueryClient["getQueryData"];

      createMentionSuggestion(qc).items!(itemArgs(""));

      expect(qc.prefetchQuery).not.toHaveBeenCalled();
    });

    it("resets selection to the first item when typing narrows the query and never lets async results resurrect an earlier pick (MUL-11660)", async () => {
      searchIssuesMock.mockResolvedValue({
        issues: [
          { id: "i-101", identifier: "MUL-101", title: "Investigate sync retry", status: "in_progress" },
          { id: "i-202", identifier: "MUL-202", title: "Refresh onboarding copy", status: "done" },
          { id: "i-303", identifier: "MUL-303", title: "Update export layout", status: "done" },
        ],
        total: 3,
      });
      searchProjectsMock.mockResolvedValue({ projects: [], total: 0 });

      const initialItems: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "a-lambda", label: "Lambda", type: "agent" },
        { id: "m-alice", label: "Alice", type: "member" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={initialItems} query="" command={command} />
        </I18nWrapper>,
      );

      // Select Alice while the empty `@` list is open.
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) });
      });
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) });
      });
      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Alice");

      // User types "xeo": sync matches Xeon; MUL-202 returns asynchronously from server search.
      rerender(
        <I18nWrapper>
          <MentionList
            ref={ref}
            items={[{ id: "a-xeon", label: "Xeon", type: "agent" }]}
            query="xeo"
            command={command}
          />
        </I18nWrapper>,
      );

      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Xeon");

      await waitFor(() => {
        expect(rowLabels()).toContain("MUL-202");
      });
      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Xeon");

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "a-xeon", label: "Xeon" }));
    });

    it("does not resurrect a previous query selection when backspacing back to that query", () => {
      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "i-101", label: "MUL-101", description: "Xeon task", type: "issue", status: "in_progress" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="xeo" command={command} />
        </I18nWrapper>,
      );

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) });
      });
      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("MUL-101");

      // Type "n" ("xeon"), then backspace back to "xeo".
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="xeon" command={command} />
        </I18nWrapper>,
      );
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="xeo" command={command} />
        </I18nWrapper>,
      );

      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Xeon");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "a-xeon", label: "Xeon" }));
    });

    it("resets selection across trailing-space edits and backspace so a filtered-out actor never reclaims highlight", () => {
      const bothActors: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "a-xeonic", label: "Xeonic", type: "agent" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      const { rerender } = render(
        <I18nWrapper>
          <MentionList ref={ref} items={bothActors} query="xeo" command={command} />
        </I18nWrapper>,
      );

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) });
      });
      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Xeonic");

      // Typing a trailing space narrows sync actor filtering so Xeonic leaves the list.
      rerender(
        <I18nWrapper>
          <MentionList
            ref={ref}
            items={[{ id: "i-101", label: "MUL-101", description: "xeo follow-up", type: "issue", status: "todo" }]}
            query="xeo "
            command={command}
          />
        </I18nWrapper>,
      );

      // Backspacing to "xeo" brings Xeonic back, but selection MUST stay on the first item (Xeon).
      rerender(
        <I18nWrapper>
          <MentionList ref={ref} items={bothActors} query="xeo" command={command} />
        </I18nWrapper>,
      );

      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("Xeon");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "a-xeon", label: "Xeon" }));
    });

    it("ignores synthetic mouseenter and stationary mousemove, selecting on hover only after real pointer movement (MUL-11660)", () => {
      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "i-101", label: "MUL-101", description: "First issue", type: "issue", status: "in_progress" },
        { id: "i-202", label: "MUL-202", description: "Second issue", type: "issue", status: "done" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="xeo" command={command} />
        </I18nWrapper>,
      );

      const selectedText = () =>
        rowButtons().find((b) => b.dataset.selected === "true")?.textContent ?? "";
      const row202 = screen.getByText("MUL-202").closest("button")!;

      expect(selectedText()).toContain("Xeon");

      // Synthetic mouseenter (e.g. popup opens/expands under a stationary cursor) must NOT steal selection.
      fireEvent.mouseEnter(row202, { clientX: 200, clientY: 300 });
      expect(selectedText()).toContain("Xeon");

      // First stationary mousemove (e.g. Blink's fake mousemove with zero displacement) establishes baseline only.
      fireEvent.mouseMove(row202, { clientX: 200, clientY: 300 });
      expect(selectedText()).toContain("Xeon");

      // Repeated identical-coordinate mousemove (e.g. async popup growth) stays ignored.
      fireEvent.mouseMove(row202, { clientX: 200, clientY: 300 });
      expect(selectedText()).toContain("Xeon");

      // Genuine pointer movement selects the hovered row.
      fireEvent.mouseMove(row202, { clientX: 204, clientY: 300 });
      expect(selectedText()).toContain("MUL-202");

      // Keyboard navigation is not hijacked by a subsequent stationary mousemove under the cursor.
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowUp" }) });
      });
      expect(selectedText()).toContain("MUL-101");
      fireEvent.mouseMove(row202, { clientX: 204, clientY: 300 });
      expect(selectedText()).toContain("MUL-101");

      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "i-101", label: "MUL-101" }));
    });

    it("selects immediately on the first mousemove into a row when the browser reports real pointer displacement", () => {
      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "i-101", label: "MUL-101", description: "First issue", type: "issue", status: "in_progress" },
        { id: "i-202", label: "MUL-202", description: "Second issue", type: "issue", status: "done" },
      ];
      const command = vi.fn<(item: MentionItem) => void>();
      const ref = createRef<MentionListRef>();

      render(
        <I18nWrapper>
          <MentionList ref={ref} items={items} query="xeo" command={command} />
        </I18nWrapper>,
      );

      // Pointer started 1px outside the popup before open and moved 1px directly into row 3.
      const row202 = screen.getByText("MUL-202").closest("button")!;
      const moveEvent = new MouseEvent("mousemove", {
        bubbles: true,
        clientX: 200,
        clientY: 300,
      });
      Object.defineProperty(moveEvent, "movementX", { value: 1 });
      Object.defineProperty(moveEvent, "movementY", { value: 0 });
      fireEvent(row202, moveEvent);

      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("MUL-202");
      act(() => {
        ref.current?.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) });
      });
      expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "i-202", label: "MUL-202" }));
    });

    it("selects on the first mousemove inside a row when the pointer moved from outside the popup", () => {
      const items: MentionItem[] = [
        { id: "a-xeon", label: "Xeon", type: "agent" },
        { id: "i-202", label: "MUL-202", description: "Second issue", type: "issue", status: "done" },
      ];

      render(
        <I18nWrapper>
          <MentionList items={items} query="xeo" command={vi.fn()} />
        </I18nWrapper>,
      );

      // Pointer moves outside the popup first, then enters row 202.
      fireEvent.mouseMove(document, { clientX: 50, clientY: 50 });
      const row202 = screen.getByText("MUL-202").closest("button")!;
      fireEvent.mouseMove(row202, { clientX: 200, clientY: 300 });

      expect(rowButtons().find((b) => b.dataset.selected === "true")?.textContent).toContain("MUL-202");
    });
  });
});

describe("unified dynamic-height mention picker and issue runtime groups", () => {
  it("uses dynamic-height shell with 420px width, no segment tab bar, and no shortcut footer", () => {
    const items: MentionItem[] = [
      { id: "a-1", label: "Code Reviewer", type: "agent", cli: "codex-cli", cliProvider: "codex" },
      { id: "m-1", label: "Alice Chen", type: "member" },
      { id: "all", label: "All members", type: "all" },
    ];
    render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);

    const menu = document.querySelector('[data-mc="editor-menu"]')!;
    expect(menu).toHaveAttribute("role", "listbox");
    expect(menu.className).toContain("max-h-[min(420px,var(--suggestion-available-height,420px))]");
    expect(menu.className).toContain("w-[420px]");
    expect(menu.className).toContain("max-w-[calc(100vw-16px)]");
    expect(menu.className).toContain("in-data-[sheet=true]:w-full");
    expect(menu.className).toContain("in-data-[sheet=true]:max-w-none");
    expect(document.querySelectorAll('[role="tab"]')).toHaveLength(0);
    expect(screen.queryByText(/Tab Type/i)).not.toBeInTheDocument();
    expect(document.querySelector('[data-slot="mention-search-hint"]')?.textContent).toBe(
      "Type to search issues, projects, or docs",
    );
  });

  it("keeps distinct runtimes across Current task and My runtimes, hides objects on empty @, and preserves sourceTaskId", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [
      { user_id: "u1", name: "Alice Chen", role: "owner" },
      { user_id: "u2", name: "Bob Rivera", role: "member" },
    ]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [
      {
        id: "agent-smart",
        name: "Code Reviewer",
        share_runtime: false,
        runtime_id: "",
        cli: "codex",
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
        runtime_config_summary: { current: { runtime_id: "rt-alice", model: "gpt-5.4" } },
      },
      {
        id: "agent-fixed",
        name: "Deploy Helper",
        share_runtime: true,
        runtime_id: "rt-alice",
        cli: "codex",
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
      },
      {
        id: "agent-archived",
        name: "Legacy Bot",
        archived_at: "2026-01-01T00:00:00Z",
        share_runtime: false,
        runtime_id: "",
        cli: "claude",
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
      },
    ]);
    qc.setQueryData(workspaceKeys.squads("ws-1"), [
      { id: "sq-1", name: "Core Team", leader_id: "agent-fixed", archived_at: null, member_count: 2 },
    ]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      { id: "rt-alice", name: "Codex (Alice-Laptop)", provider: "codex", owner_id: "u1", status: "online" },
    ]);
    qc.setQueryData(issueKeys.tasks("issue-1"), [
      {
        id: "task-foreign",
        agent_id: "agent-smart",
        runtime_id: "rt-bob",
        runtime_owner_id: "u2",
        runtime_provider: "claude",
        effective_model: "claude-sonnet-4-6",
        originator_user_id: "u2",
        created_at: "2026-02-01T00:00:00Z",
      },
      {
        id: "task-archived",
        agent_id: "agent-archived",
        runtime_id: "rt-bob",
        runtime_owner_id: "u2",
        runtime_provider: "claude",
        created_at: "2026-01-15T00:00:00Z",
      },
    ]);
    qc.setQueryData(docKeys.tree("ws-1"), {
      folders: [],
      docs: [{ id: "d-1", title: "Release runbook", folderId: null, updatedAt: "2026-02-01T00:00:00Z" }],
    });

    const config = createMentionSuggestion(qc, { runtimeMentionIssueId: "issue-1" });
    const built = config.items!(itemArgs("")) as MentionItem[];
    const smartRows = built.filter((item) => item.id === "agent-smart");
    expect(smartRows).toHaveLength(2);
    expect(smartRows[0]).toMatchObject({
      agentRuntimeGroup: "issue",
      runtimeId: "rt-bob",
      sourceTaskId: "task-foreign",
      ownerLabel: "Bob Rivera",
      runtimeModelLabel: "claude-sonnet-4-6",
      disabledReason: undefined,
    });
    expect(smartRows[1]).toMatchObject({
      agentRuntimeGroup: "requester",
      runtimeId: "rt-alice",
      sourceTaskId: undefined,
      ownerLabel: "Alice Chen",
      runtimeModelLabel: "gpt-5.4",
      disabledReason: undefined,
    });

    render(<I18nWrapper><MentionList items={built} query="" command={vi.fn()} /></I18nWrapper>);
    expect(screen.getByText("Current task")).toBeInTheDocument();
    expect(screen.getByText("My runtimes")).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Legacy Bot/ })).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("option", { name: /Deploy Helper/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Core Team/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Alice Chen/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Bob Rivera/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /All members/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Release runbook/ })).not.toBeInTheDocument();
    expect(document.querySelector('[data-slot="mention-search-hint"]')).toBeInTheDocument();
  });

  it("deduplicates same (agent_id, runtime_id) across Current task and My runtimes", () => {
    const sharedRuntime = {
      id: "rt-shared",
      name: "Codex (Laptop)",
      provider: "codex",
      owner_id: "u1",
      status: "online",
    } as const;
    const items: MentionItem[] = [
      {
        id: "agent-1",
        label: "Code Reviewer",
        type: "agent",
        group: "issue_runtime",
        agentRuntimeGroup: "issue",
        runtimeId: "rt-shared",
        runtime: sharedRuntime as never,
      },
      {
        id: "agent-1",
        label: "Code Reviewer",
        type: "agent",
        group: "requester_runtime",
        agentRuntimeGroup: "requester",
        runtimeId: "rt-shared",
        runtime: sharedRuntime as never,
      },
    ];
    render(<I18nWrapper><MentionList items={items} query="" command={vi.fn()} /></I18nWrapper>);
    expect(screen.getAllByRole("option", { name: /Code Reviewer/ })).toHaveLength(1);
    expect(screen.getByText("Current task")).toBeInTheDocument();
    expect(screen.queryByText("My runtimes")).not.toBeInTheDocument();
  });

  it("accepts highlighted option on Enter and plain Tab, but ignores Shift+Tab", () => {
    const command = vi.fn();
    const ref = createRef<MentionListRef>();
    const items: MentionItem[] = [
      { id: "a-1", label: "Alpha", type: "agent" },
      { id: "a-2", label: "Beta", type: "agent" },
    ];
    render(<I18nWrapper><MentionList ref={ref} items={items} query="" command={command} /></I18nWrapper>);

    expect(ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Tab", shiftKey: true }) })).toBe(false);
    expect(command).not.toHaveBeenCalled();

    expect(ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Tab" }) })).toBe(true);
    expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "a-1" }));

    act(() => {
      expect(ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "ArrowDown" }) })).toBe(true);
    });
    act(() => {
      expect(ref.current!.onKeyDown({ event: new KeyboardEvent("keydown", { key: "Enter" }) })).toBe(true);
    });
    expect(command).toHaveBeenLastCalledWith(expect.objectContaining({ id: "a-2" }));
  });

  it("supports CLI brand filtering and disables squads whose leader lacks a runtime", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [{ user_id: "u1", name: "Alice", role: "owner" }]);
    qc.setQueryData(workspaceKeys.agents("ws-1"), [
      {
        id: "agent-codex",
        name: "Patch Bot",
        share_runtime: true,
        runtime_id: "rt-1",
        cli: "codex",
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
      },
      {
        id: "agent-unbound",
        name: "Idle Bot",
        share_runtime: true,
        runtime_id: "",
        runtime_bound: false,
        permission_mode: "public_to",
        invocation_targets: [{ target_type: "workspace" }],
      },
    ]);
    qc.setQueryData(workspaceKeys.squads("ws-1"), [
      { id: "sq-unbound", name: "Unbound Team", leader_id: "agent-unbound", archived_at: null, member_count: 1 },
    ]);
    qc.setQueryData(runtimeKeys.list("ws-1"), [
      { id: "rt-1", name: "Codex (Desk)", provider: "codex", owner_id: "u1", status: "online" },
    ]);

    const config = createMentionSuggestion(qc);
    const codexItems = config.items!(itemArgs("codex")) as MentionItem[];
    expect(codexItems.map((item) => item.id)).toContain("agent-codex");

    const allItems = config.items!(itemArgs("")) as MentionItem[];
    const unboundSquad = allItems.find((item) => item.id === "sq-unbound");
    expect(unboundSquad?.disabledReason).toBe("agent_runtime_required");
  });

  it("keeps chat context empty @ strictly to current/recent items without leaking cached docs", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.members("ws-1"), [{ user_id: "u1", name: "Alice", role: "member" }]);
    qc.setQueryData(docKeys.tree("ws-1"), {
      folders: [],
      docs: [{ id: "d-1", title: "Release runbook", folderId: null, updatedAt: "2026-02-01T00:00:00Z" }],
    });
    const config = createMentionSuggestion(qc, {
      mode: "context",
      getContextItems: () => [{ id: "i-current", label: "DEM-1", description: "Current page", type: "issue", group: "current" }],
    });
    const emptyItems = config.items!(itemArgs("")) as MentionItem[];
    expect(emptyItems.map((item) => item.id)).toEqual(["i-current"]);

    const searchItems = config.items!(itemArgs("run")) as MentionItem[];
    expect(searchItems.map((item) => item.id)).toContain("d-1");
  });

  it("shows loading skeleton and retry action when issue tasks fail to load", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    listTasksByIssueMock.mockRejectedValueOnce(new Error("boom")).mockResolvedValueOnce([]);
    render(
      <I18nWrapper>
        <IssueMentionList
          client={qc}
          issueId="issue-retry"
          buildItems={() => []}
          items={[]}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
  });

  it("attaches AgentRuntimeHoverCard tooltip on runtime-grouped agent rows with runtimeId", async () => {
    render(
      <I18nWrapper>
        <MentionList
          items={[
            {
              id: "agent-1",
              label: "Code Reviewer",
              type: "agent",
              group: "issue_runtime",
              agentRuntimeGroup: "issue",
              runtimeId: "rt-bob",
              ownerLabel: "Bob Rivera",
              runtimeModelLabel: "claude-sonnet-4-6",
              cli: "claude-code",
              cliProvider: "claude",
              runtimeHost: "Bob-Desktop",
            },
          ]}
          query=""
          command={vi.fn()}
        />
      </I18nWrapper>,
    );

    const row = screen.getByRole("option", { name: /Code Reviewer/ });
    expect(row).toHaveAttribute("data-slot", "tooltip-trigger");
    fireEvent.pointerEnter(row);
    fireEvent.focus(row);
    await waitFor(() => {
      expect(screen.getByText("Bob-Desktop")).toBeInTheDocument();
      expect(screen.getByText("claude-sonnet-4-6")).toBeInTheDocument();
    });
  });
});
