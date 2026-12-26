// @vitest-environment jsdom

/**
 * Cold-load membership-resolution regression tests (MUL-11555).
 *
 * Uses the REAL `useCurrentMember` hook and a REAL TanStack QueryClient with a
 * deferred `listMembers` promise so we verify the exact cold-load race where
 * hydrated comments, avatars, profile cards, and doc mention chips render
 * before the workspace member list arrives:
 *   1. Pending `listMembers` -> zero links, zero clicks navigating, zero
 *      restricted API calls (`listDocs`, `listRuntimes`, `getAgentRunCounts`).
 *   2. Resolving as `guest` -> remains fail-closed.
 *   3. Resolving as `member` -> links and restricted queries activate.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import type { MemberRole, MemberWithUser } from "@multica/core/types";
import enAgents from "../locales/en/agents.json";
import enCommon from "../locales/en/common.json";
import enDocs from "../locales/en/docs.json";
import enMembers from "../locales/en/members.json";
import enSquads from "../locales/en/squads.json";
import { NavigationProvider } from "../navigation/context";
import type { NavigationAdapter } from "../navigation/types";

const WS_ID = "ws-cold-load";
const VIEWER_ID = "user-viewer";
const AUTHOR_ID = "user-author";
const AGENT_ID = "agent-1";
const SQUAD_ID = "squad-1";
const DOC_ID = "doc-1";

const TEST_RESOURCES = {
  en: {
    common: enCommon,
    agents: enAgents,
    docs: enDocs,
    members: enMembers,
    squads: enSquads,
  },
};

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => WS_ID,
}));

vi.mock("@multica/core", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core")>()),
  useWorkspaceId: () => WS_ID,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: (s: { user: { id: string; email: string; name: string }; isAuthenticated: boolean }) => unknown) => {
      const state = {
        user: { id: VIEWER_ID, email: "viewer@example.com", name: "Viewer" },
        isAuthenticated: true,
      };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({
        user: { id: VIEWER_ID, email: "viewer@example.com", name: "Viewer" },
        isAuthenticated: true,
      }),
    },
  ),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: WS_ID, name: "Acme", slug: "acme" }),
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

import { ActorAvatar } from "./actor-avatar";
import { AgentProfileCard } from "../agents/components/agent-profile-card";
import { MemberProfileCard } from "../members/member-profile-card";
import { SquadProfileCard } from "../squads/components/squad-profile-card";
import { DocMentionCard } from "../docs/components/doc-mention-card";

function makeDeferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues/MUL-11555",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => `https://app.example${p}`,
    ...overrides,
  };
}

function makeMembers(viewerRole: MemberRole): MemberWithUser[] {
  return [
    {
      id: "mem-viewer",
      workspace_id: WS_ID,
      user_id: VIEWER_ID,
      name: "Viewer",
      email: "viewer@example.com",
      avatar_url: null,
      role: viewerRole,
      created_at: "2026-01-01T00:00:00Z",
    },
    {
      id: "mem-author",
      workspace_id: WS_ID,
      user_id: AUTHOR_ID,
      name: "Ada Lovelace",
      email: "ada@example.com",
      avatar_url: null,
      role: "admin",
      created_at: "2026-01-01T00:00:00Z",
    },
  ];
}

function createHarness() {
  const deferredMembers = makeDeferred<MemberWithUser[]>();
  const mockApi = {
    getBaseUrl: () => "http://127.0.0.1:8080",
    listMembers: vi.fn(() => deferredMembers.promise),
    listAgents: vi.fn().mockResolvedValue([
      {
        id: AGENT_ID,
        workspace_id: WS_ID,
        runtime_id: "rt-1",
        name: "Lambda",
        description: "Full-stack engineer",
        instructions: "",
        avatar_url: null,
        runtime_mode: "cloud",
        runtime_config: {},
        custom_args: [],
        visibility: "workspace",
        permission_mode: "public_to",
        invocation_targets: [],
        status: "idle",
        max_concurrent_tasks: 1,
        model: "claude-opus-4-8",
        thinking_level: "high",
        owner_id: AUTHOR_ID,
        skills: [],
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
        archived_at: null,
        archived_by: null,
      },
    ]),
    listSquads: vi.fn().mockResolvedValue([
      {
        id: SQUAD_ID,
        workspace_id: WS_ID,
        name: "Core Squad",
        description: "Platform team",
        avatar_url: null,
        leader_id: AGENT_ID,
        archived_at: null,
        member_count: 2,
        member_preview: [
          { member_type: "agent", member_id: AGENT_ID },
          { member_type: "member", member_id: AUTHOR_ID },
        ],
      },
    ]),
    listRuntimes: vi.fn().mockResolvedValue([]),
    getAgentTaskSnapshot: vi.fn().mockResolvedValue([]),
    getWorkspaceAgentRunCounts: vi.fn().mockResolvedValue([]),
    listDocTree: vi.fn().mockResolvedValue({
      folders: [],
      docs: [{ id: DOC_ID, title: "Live Architecture Doc" }],
    }),
    listPlugins: vi.fn().mockResolvedValue([]),
  };
  setApiInstance(mockApi as never);

  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  const push = vi.fn();
  const adapter = makeAdapter({ push });

  const renderTree = (ui: React.ReactNode) =>
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <NavigationProvider value={adapter}>{ui}</NavigationProvider>
        </QueryClientProvider>
      </I18nProvider>,
    );

  return { deferredMembers, mockApi, push, renderTree };
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe("cold-load membership gating (real useCurrentMember)", () => {
  it("keeps comment avatar and doc chip fail-closed while members load, and keeps them closed when guest resolves", async () => {
    const { deferredMembers, mockApi, push, renderTree } = createHarness();

    const { container } = renderTree(
      <div>
        <ActorAvatar
          actorType="member"
          actorId={AUTHOR_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
        <DocMentionCard docId={DOC_ID} fallbackLabel="Architecture Spec" />
      </div>,
    );

    // Cold render before listMembers resolves: zero links, zero restricted calls.
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(mockApi.listDocTree).not.toHaveBeenCalled();

    const avatar = container.querySelector<HTMLElement>('[data-slot="avatar"]')!;
    fireEvent.click(avatar);
    fireEvent.click(screen.getByText("Architecture Spec"));
    expect(push).not.toHaveBeenCalled();

    // Resolve member list as guest: still zero links, zero restricted calls.
    await act(async () => {
      deferredMembers.resolve(makeMembers("guest"));
      await Promise.resolve();
    });

    await waitFor(() => expect(mockApi.listMembers).toHaveBeenCalledTimes(1));
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(mockApi.listDocTree).not.toHaveBeenCalled();

    fireEvent.click(avatar);
    fireEvent.click(screen.getByText("Architecture Spec"));
    expect(push).not.toHaveBeenCalled();
  });

  it("activates avatar and doc chip links and doc-tree query once member role resolves", async () => {
    const { deferredMembers, mockApi, push, renderTree } = createHarness();

    renderTree(
      <div>
        <ActorAvatar
          actorType="member"
          actorId={AUTHOR_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
        <DocMentionCard docId={DOC_ID} fallbackLabel="Architecture Spec" />
      </div>,
    );

    // Fail-closed before resolution.
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(mockApi.listDocTree).not.toHaveBeenCalled();

    await act(async () => {
      deferredMembers.resolve(makeMembers("member"));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(screen.getByRole("link", { name: "Live Architecture Doc" })).toHaveAttribute(
        "href",
        `/acme/docs/${DOC_ID}`,
      );
    });
    expect(mockApi.listDocTree).toHaveBeenCalledTimes(1);

    const links = screen.getAllByRole("link");
    expect(links).toHaveLength(2);
    fireEvent.click(links[0]!);
    expect(push).toHaveBeenCalledWith(`/acme/members/${AUTHOR_ID}`);
  });

  it("holds profile-card links and restricted queries while members load, staying closed for guests and opening for members", async () => {
    const guestHarness = createHarness();
    guestHarness.renderTree(
      <div>
        <AgentProfileCard agentId={AGENT_ID} />
        <MemberProfileCard userId={AUTHOR_ID} />
        <SquadProfileCard squadId={SQUAD_ID} />
      </div>,
    );

    // Wait for agents/squads to resolve while listMembers is still pending.
    await waitFor(() => expect(screen.getByText("Core Squad")).toBeInTheDocument());
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(guestHarness.mockApi.getWorkspaceAgentRunCounts).not.toHaveBeenCalled();

    await act(async () => {
      guestHarness.deferredMembers.resolve(makeMembers("guest"));
      await Promise.resolve();
    });

    await waitFor(() => expect(screen.getByText("ada@example.com")).toBeInTheDocument());
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(guestHarness.mockApi.getWorkspaceAgentRunCounts).not.toHaveBeenCalled();

    cleanup();

    const memberHarness = createHarness();
    memberHarness.renderTree(
      <div>
        <AgentProfileCard agentId={AGENT_ID} />
        <MemberProfileCard userId={AUTHOR_ID} />
        <SquadProfileCard squadId={SQUAD_ID} />
      </div>,
    );

    await waitFor(() => expect(screen.getByText("Core Squad")).toBeInTheDocument());
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Settings" })).not.toBeInTheDocument();
    expect(memberHarness.mockApi.getWorkspaceAgentRunCounts).not.toHaveBeenCalled();

    await act(async () => {
      memberHarness.deferredMembers.resolve(makeMembers("member"));
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(memberHarness.mockApi.getWorkspaceAgentRunCounts).toHaveBeenCalledTimes(1);
      expect(screen.getByRole("button", { name: "Settings" })).toHaveAttribute(
        "href",
        `/acme/agents/${AGENT_ID}?view=general`,
      );
    });
    expect(screen.getAllByRole("link").length).toBeGreaterThanOrEqual(4);
  });
});
