// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { within } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent, MemberWithUser, Squad, SquadMember, SquadPlanningResponse } from "@multica/core/types";
import { SquadPlanningSection } from "./planning-section";
import enSquads from "../../locales/en/squads.json";
import enCommon from "../../locales/en/common.json";

const TEST_RESOURCES = {
  en: { squads: enSquads, common: enCommon },
};

const mocks = vi.hoisted(() => ({
  planning: null as SquadPlanningResponse | null,
  agents: [] as Agent[],
  members: [] as MemberWithUser[],
  roster: [] as SquadMember[],
  updateIssue: vi.fn(),
  invalidate: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (opts: { queryKey?: unknown[] }) => {
    const key = JSON.stringify(opts.queryKey ?? []);
    if (key.includes('"planning"')) return { data: mocks.planning };
    if (key.includes("agents")) return { data: mocks.agents };
    if (key.includes('"members"') && !key.includes("sq-1")) return { data: mocks.members };
    if (key.includes("sq-1") && key.includes('"members"')) return { data: mocks.roster };
    return { data: [] };
  },
  useMutation: (opts: {
    mutationFn: (input: unknown) => Promise<unknown>;
    onSuccess?: (data: unknown, input: unknown) => void;
  }) => ({
    // Run the real mutationFn (and its onSuccess) so assertions land on the
    // API client call and the post-success invalidation.
    mutate: (input: unknown) => {
      // Chain onSuccess so the component's post-success invalidation runs,
      // matching the real mutation lifecycle.
      void Promise.resolve(opts.mutationFn(input))
        .then((data) => opts.onSuccess?.(data, input))
        .catch(() => {});
    },
    isPending: false,
  }),
  useQueryClient: () => ({ invalidateQueries: mocks.invalidate }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    updateIssue: (...args: unknown[]) => Promise.resolve(mocks.updateIssue(...args)),
  },
}));

vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
  memberListOptions: () => ({ queryKey: ["members"] }),
  squadPlanningOptions: (wsId: string, squadId: string) => ({
    queryKey: ["workspaces", wsId, "squads", squadId, "planning"],
  }),
  workspaceKeys: {
    squads: (id: string) => ["squads", id],
    squadPlanning: (wsId: string, squadId: string) => [
      "workspaces", wsId, "squads", squadId, "planning",
    ],
  },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: () => "unstarted",
    colorOf: () => null,
    iconOf: () => null,
    statuses: [],
    activeStatuses: [],
  }),
}));

vi.mock("@multica/ui/components/ui/popover", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/ui/components/ui/popover")>()),
  PopoverContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

vi.mock("../../layout/object-page", () => ({
  ObjectSection: ({ children, title }: { children: ReactNode; title: ReactNode }) => (
    <section>
      <h3>{title}</h3>
      {children}
    </section>
  ),
  ObjectSectionCard: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));

vi.mock("../../issues/components/status-icon", () => ({
  StatusIcon: () => null,
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ children, href }: { children: ReactNode; href: string }) => (
    <a href={href}>{children}</a>
  ),
}));

const wsId = "ws-1";
const leaderUserId = "user-lead";
const squad: Squad = {
  id: "sq-1",
  workspace_id: wsId,
  name: "Planning Squad",
  description: "",
  instructions: "",
  avatar_url: null,
  leader_id: leaderUserId,
  leader_type: "member",
  creator_id: leaderUserId,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  archived_at: null,
  archived_by: null,
  handoff_mode: "leader",
};

const roster: SquadMember[] = [
  { id: "sm-1", squad_id: "sq-1", member_type: "member", member_id: leaderUserId, role: "leader", created_at: "2026-01-01T00:00:00Z" },
  { id: "sm-2", squad_id: "sq-1", member_type: "agent", member_id: "agent-kappa", role: "", created_at: "2026-01-01T00:00:00Z" },
  { id: "sm-3", squad_id: "sq-1", member_type: "member", member_id: "user-jordan", role: "", created_at: "2026-01-01T00:00:00Z" },
];

function planningFixture(): SquadPlanningResponse {
  return {
    squad_id: "sq-1",
    leader_type: "member",
    leader_id: leaderUserId,
    awaiting_count: 1,
    issues: [
      {
        id: "parent-1",
        number: 101,
        identifier: "SQUA-101",
        title: "Ship v2 of the billing page",
        status: "todo",
        assignee_type: null,
        assignee_id: null,
        stage: null,
        due_date: null,
        awaiting_dispatch: true,
        blocked_by: [],
        children: [
          {
            id: "child-1",
            number: 103,
            identifier: "SQUA-103",
            title: "Write the tests",
            status: "todo",
            assignee_type: null,
            assignee_id: null,
            stage: null,
            due_date: null,
            awaiting_dispatch: true,
            blocked_by: [],
            children: [],
          },
        ],
      },
    ],
  };
}

function renderSection() {
  render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <SquadPlanningSection squad={squad} members={roster} getEntityName={(type, id) => `${type}:${id}`} />
    </I18nProvider>,
  );
}

describe("SquadPlanningSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.planning = planningFixture();
    mocks.agents = [{ id: "agent-kappa", name: "Kappa" } as Agent];
    mocks.members = [{ user_id: leaderUserId, name: "Alex Chen" } as MemberWithUser, { user_id: "user-jordan", name: "Jordan Lee" } as MemberWithUser];
  });

  it("renders the pending queue, the tree, and the workload chips", () => {
    renderSection();
    expect(screen.getByText("Awaiting dispatch")).toBeInTheDocument();
    expect(screen.getByText("Ship v2 of the billing page")).toBeInTheDocument();
    expect(screen.getByText("1 sub-tasks unassigned")).toBeInTheDocument();
    expect(screen.getByText("Write the tests")).toBeInTheDocument();
    expect(screen.getByText("Workload")).toBeInTheDocument();
    expect(screen.getByText("No open assignments.")).toBeInTheDocument();
  });

  it("dispatches an unassigned row to a member via the row picker", async () => {
    const user = userEvent.setup();
    renderSection();

    // Scope to the parent row: its picker is the one that dispatches the
    // parent issue itself.
    const parentTitle = screen.getByText("Ship v2 of the billing page");
    const parentRow = parentTitle.closest("div");
    if (!parentRow) throw new Error("parent row not found");
    await user.click(within(parentRow as HTMLElement).getByText("Unassigned"));

    // Both picker contents render inline (PopoverContent mocked); the open
    // parent picker renders before the child's, so its Jordan item is the
    // FIRST match.
    const jordanItems = await screen.findAllByText("Jordan Lee");
    const jordan = jordanItems[0];
    if (!jordan) throw new Error("Jordan picker item not found");
    await user.click(jordan);
    await new Promise((r) => setTimeout(r, 50));

    await waitFor(() => {
      expect(mocks.updateIssue).toHaveBeenCalledWith("parent-1", {
        assignee_type: "member",
        assignee_id: "user-jordan",
      });
      expect(mocks.invalidate).toHaveBeenCalled();
    });
  });

  it("shows the empty state when the squad has no open work", () => {
    mocks.planning = { ...planningFixture(), issues: [], awaiting_count: 0 };
    renderSection();
    expect(screen.getByText("No open squad work.")).toBeInTheDocument();
  });
});
