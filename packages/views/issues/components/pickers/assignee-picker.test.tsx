import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../../../locales/en/issues.json";
import {
  useAssigneePicksStore,
  type AssigneePick,
} from "@multica/core/issues/stores/assignee-picks-store";
import { AssigneePicker, canAssignAgent } from "./assignee-picker";

const WORKSPACE_GRANT = [{ target_type: "workspace", target_id: "workspace-1" }];
const MEMBER_GRANT = [{ target_type: "member", target_id: "user-1" }];

const DEFAULT_MEMBERS = [
  { user_id: "user-1", name: "Ada Lovelace", role: "member" },
  { user_id: "user-2", name: "Grace Hopper", role: "member" },
];
const DEFAULT_AGENTS = [
  {
    id: "agent-1",
    name: "Builder",
    owner_id: "user-1",
    permission_mode: "public_to",
    invocation_targets: WORKSPACE_GRANT,
    runtime_id: "rt-1",
    archived_at: null,
    visibility: "workspace",
  },
  {
    id: "agent-2",
    name: "Retired",
    owner_id: "user-1",
    permission_mode: "public_to",
    invocation_targets: WORKSPACE_GRANT,
    runtime_id: "rt-1",
    archived_at: "2026-01-01T00:00:00Z",
    visibility: "workspace",
  },
];
const DEFAULT_SQUADS = [
  { id: "squad-1", name: "Platform", archived_at: null, leader_id: "agent-1" },
];

const fixture = vi.hoisted(() => ({
  members: [] as Array<Record<string, unknown>>,
  agents: [] as Array<Record<string, unknown>>,
  squads: [] as Array<Record<string, unknown>>,
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) => {
    if (queryKey[0] === "members") return { data: fixture.members };
    if (queryKey[0] === "agents") return { data: fixture.agents };
    if (queryKey[0] === "squads") return { data: fixture.squads };
    return { data: [] };
  },
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  return {
    useAuthStore: Object.assign(
      (selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state),
      { getState: () => state },
    ),
  };
});
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: (a: { runtime_id: string | null }) => !!a.runtime_id,
  useRecentAgents: () => ({
    recentAgents: [],
    recentIds: new Set<string>(),
    recordRecentAgent: () => {},
    isRecentAgentsError: false,
    refetchRecentAgents: async () => {},
  }),
}));
vi.mock("@multica/core/permissions", async () => ({
  canAssignAgentToIssue: (await import("@multica/core/permissions/rules")).canAssignAgentToIssue,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Ada Lovelace" }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
  agentListOptions: () => ({ queryKey: ["agents"] }),
  squadListOptions: () => ({ queryKey: ["squads"] }),
}));
vi.mock("../../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

const SCOPE = "user-1:workspace-1";

function seed(...entries: [AssigneePick, number][]) {
  const queue = entries.flatMap(([pick, n]) => Array.from({ length: n }, () => pick));
  useAssigneePicksStore.setState({ byScope: { [SCOPE]: queue } });
}

const queue = () => useAssigneePicksStore.getState().byScope[SCOPE] ?? [];

type PickerProps = Partial<React.ComponentProps<typeof AssigneePicker>>;

function picker(onUpdate: () => void, props: PickerProps = {}) {
  return (
    <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>
      <AssigneePicker
        assigneeType={null}
        assigneeId={null}
        onUpdate={onUpdate}
        open
        onOpenChange={() => {}}
        {...props}
      />
    </I18nProvider>
  );
}

function renderPicker(onUpdate: () => void = () => {}, props: PickerProps = {}) {
  return render(picker(onUpdate, props));
}

function sectionRows(label: string): string[] {
  const section = screen.getByText(label).parentElement as HTMLElement;
  return Array.from(section.querySelectorAll("[data-picker-item]")).map(
    (el) => el.textContent ?? "",
  );
}

async function recentRows(): Promise<string[]> {
  const label = await screen.findByText("Recent");
  const section = label.parentElement as HTMLElement;
  return Array.from(section.querySelectorAll("[data-picker-item]")).map(
    (el) => el.textContent ?? "",
  );
}

describe("AssigneePicker unpickable actors", () => {
  const HIDDEN_MEMBERS = [{ user_id: "user-1", name: "Ada Lovelace", role: "member" }];
  const HIDDEN_AGENTS = [
    {
      id: "agent-shared",
      name: "Shared",
      owner_id: "user-2",
      permission_mode: "public_to",
      invocation_targets: WORKSPACE_GRANT,
      runtime_id: "rt-1",
      archived_at: null,
      visibility: "workspace",
    },
    {
      id: "agent-mine",
      name: "Mine",
      owner_id: "user-1",
      permission_mode: "private",
      invocation_targets: [],
      runtime_id: "rt-1",
      archived_at: null,
      visibility: "private",
    },
    {
      id: "agent-theirs",
      name: "Theirs",
      owner_id: "user-2",
      permission_mode: "private",
      invocation_targets: [],
      runtime_id: "rt-1",
      archived_at: null,
      visibility: "private",
    },
    {
      id: "agent-granted",
      name: "Granted",
      owner_id: "user-2",
      permission_mode: "public_to",
      invocation_targets: MEMBER_GRANT,
      runtime_id: "rt-1",
      archived_at: null,
      visibility: "private",
    },
    {
      id: "agent-unbound",
      name: "Unbound",
      owner_id: "user-2",
      permission_mode: "public_to",
      invocation_targets: WORKSPACE_GRANT,
      runtime_id: null,
      archived_at: null,
      visibility: "workspace",
    },
  ];
  const HIDDEN_SQUADS = [
    { id: "squad-ok", name: "Runnable Squad", archived_at: null, leader_id: "agent-shared" },
    { id: "squad-stuck", name: "Stuck Squad", archived_at: null, leader_id: "agent-unbound" },
    { id: "squad-private", name: "Private Squad", archived_at: null, leader_id: "agent-theirs" },
  ];
  const PICKS: AssigneePick[] = [
    ...Array.from({ length: 9 }, () => ({ type: "agent" as const, id: "agent-theirs" })),
    ...Array.from({ length: 8 }, () => ({ type: "squad" as const, id: "squad-stuck" })),
    { type: "agent" as const, id: "agent-shared" },
  ];

  beforeEach(() => {
    fixture.members = HIDDEN_MEMBERS;
    fixture.agents = HIDDEN_AGENTS;
    fixture.squads = HIDDEN_SQUADS;
  });

  afterEach(() => {
    HIDDEN_MEMBERS[0]!.role = "member";
  });

  it("hides agents and squads the user cannot assign, including from Recent", async () => {
    useAssigneePicksStore.setState({ byScope: { [SCOPE]: PICKS } });
    renderPicker();

    await screen.findByText("Agents");
    expect(sectionRows("Agents")).toEqual(["Shared", "Mine", "Granted"]);
    expect(sectionRows("Squads")).toEqual(["Runnable Squad"]);
    expect(sectionRows("Recent")).toEqual(["Shared"]);
    expect(screen.queryByText("Theirs")).toBeNull();
    expect(screen.queryByText("Unbound")).toBeNull();
    expect(screen.queryByText("Stuck Squad")).toBeNull();
    expect(screen.queryByText("Private Squad")).toBeNull();
  });

  it("offers a guest no agent or squad, not even one it owns or was granted (MUL-9877)", async () => {
    HIDDEN_MEMBERS[0]!.role = "guest";
    useAssigneePicksStore.setState({ byScope: { [SCOPE]: PICKS } });
    renderPicker();

    await screen.findByText("Ada Lovelace");
    for (const name of ["Shared", "Mine", "Granted", "Runnable Squad"]) {
      expect(screen.queryByText(name)).toBeNull();
    }
    for (const agent of HIDDEN_AGENTS) {
      expect(canAssignAgent(agent as never, "user-1", "guest")).toBe(false);
    }
    expect(canAssignAgent(HIDDEN_AGENTS[1] as never, "user-1", "member")).toBe(true);
  });
});

describe("AssigneePicker Recent group", () => {
  beforeEach(() => {
    fixture.members = DEFAULT_MEMBERS;
    fixture.agents = DEFAULT_AGENTS;
    fixture.squads = DEFAULT_SQUADS;
    useAssigneePicksStore.setState({ byScope: {} });
  });

  it("is hidden without local picks", async () => {
    renderPicker();
    await screen.findByText("Members");
    expect(screen.queryByText("Recent")).toBeNull();
  });

  it("shows the top 3 by count, highest first, between Unassigned and Members", async () => {
    seed(
      [{ type: "member", id: "user-1" }, 2],
      [{ type: "squad", id: "squad-1" }, 9],
      [{ type: "member", id: "user-2" }, 1],
      [{ type: "agent", id: "agent-1" }, 5],
    );
    renderPicker();

    expect(await recentRows()).toEqual(["Platform", "Builder", "Ada Lovelace"]);
    const follows = (a: Node, b: Node) =>
      Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    const unassignedRow = screen.getAllByText("Unassigned").at(-1)!;
    const recentLabel = screen.getByText("Recent");
    expect(follows(unassignedRow, recentLabel)).toBe(true);
    expect(follows(recentLabel, screen.getByText("Members"))).toBe(true);
    expect(screen.getAllByText("Platform")).toHaveLength(2);
  });

  it("skips archived and removed actors, letting the next one move up", async () => {
    seed(
      [{ type: "agent", id: "agent-2" }, 10],
      [{ type: "member", id: "user-gone" }, 8],
      [{ type: "squad", id: "squad-gone" }, 7],
      [{ type: "member", id: "user-2" }, 3],
    );
    renderPicker();

    expect(await recentRows()).toEqual(["Grace Hopper"]);
  });

  it("orders each group by its own counts, default order on ties", async () => {
    seed([{ type: "member", id: "user-2" }, 2]);
    renderPicker();

    await screen.findByText("Members");
    expect(sectionRows("Members")).toEqual(["Grace Hopper", "Ada Lovelace"]);
  });

  it("ignores another account's or workspace's picks", async () => {
    useAssigneePicksStore.setState({
      byScope: {
        "user-2:workspace-1": [{ type: "member", id: "user-2" }],
        "user-1:workspace-2": [{ type: "member", id: "user-2" }],
      },
    });
    renderPicker();

    await screen.findByText("Members");
    expect(screen.queryByText("Recent")).toBeNull();
    expect(sectionRows("Members")).toEqual(["Ada Lovelace", "Grace Hopper"]);
  });

  it("assigns from a Recent row", async () => {
    seed([{ type: "agent", id: "agent-1" }, 4]);
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    renderPicker(onUpdate);

    const section = (await screen.findByText("Recent")).parentElement as HTMLElement;
    await user.click(within(section).getByText("Builder"));

    expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "agent", assignee_id: "agent-1" });
  });

  it("is hidden while searching so Enter picks the first match", async () => {
    seed([{ type: "member", id: "user-1" }, 6]);
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    renderPicker(onUpdate);

    await screen.findByText("Recent");
    await user.type(screen.getByPlaceholderText("Assign to..."), "grace");
    expect(screen.queryByText("Recent")).toBeNull();

    await user.keyboard("{Enter}");
    expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "member", assignee_id: "user-2" });
  });

  it("keeps the keyboard highlight on the same row when Recent loads late", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    const { rerender } = renderPicker(onUpdate);

    await screen.findByText("Members");
    await user.click(screen.getByPlaceholderText("Assign to..."));
    await user.keyboard("{ArrowDown}{ArrowDown}");

    act(() => seed([{ type: "agent", id: "agent-1" }, 4]));
    rerender(picker(onUpdate));
    await screen.findByText("Recent");

    await user.keyboard("{Enter}");
    expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "member", assignee_id: "user-1" });
  });
});

describe("AssigneePicker pick recording", () => {
  beforeEach(() => {
    fixture.members = DEFAULT_MEMBERS;
    fixture.agents = DEFAULT_AGENTS;
    fixture.squads = DEFAULT_SQUADS;
    useAssigneePicksStore.setState({ byScope: {} });
  });

  it("records one pick per click, and repeats add up", async () => {
    const user = userEvent.setup();
    renderPicker();

    await user.click(await screen.findByText("Builder"));
    await user.click(screen.getAllByText("Builder").at(-1)!);
    expect(queue()).toEqual([
      { type: "agent", id: "agent-1" },
      { type: "agent", id: "agent-1" },
    ]);
  });

  it("records a batch pick across mixed assignees once", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    renderPicker(onUpdate, { mixed: true });

    await user.click(await screen.findByText("Platform"));
    expect(onUpdate).toHaveBeenCalledTimes(1);
    expect(queue()).toEqual([{ type: "squad", id: "squad-1" }]);
  });

  it("does not record re-picking the current assignee or clearing it", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    renderPicker(onUpdate, { assigneeType: "member", assigneeId: "user-2" });

    await user.click(await screen.findByText("Grace Hopper"));
    await user.click(screen.getAllByText("Unassigned").at(-1)!);
    expect(onUpdate).toHaveBeenCalledTimes(2);
    expect(queue()).toEqual([]);
  });

  it("leaves recording to the host when recordPicks is off", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    renderPicker(onUpdate, { recordPicks: false });

    await user.click(await screen.findByText("Builder"));
    expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "agent", assignee_id: "agent-1" });
    expect(queue()).toEqual([]);
  });
});

describe("AssigneePicker search keyboard defaults", () => {
  const SEARCH_PLACEHOLDER = "Assign to...";

  beforeEach(() => {
    fixture.members = DEFAULT_MEMBERS;
    fixture.agents = DEFAULT_AGENTS;
    fixture.squads = DEFAULT_SQUADS;
    useAssigneePicksStore.setState({ byScope: {} });
  });

  it("assigns the first match on Enter instead of unassigning", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPicker(onUpdate);

    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "grace");
    await user.keyboard("{Enter}");

    expect(onUpdate).toHaveBeenCalledWith({
      assignee_type: "member",
      assignee_id: "user-2",
    });
  });

  it("leaves Enter inert when the query matches nobody", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPicker(onUpdate);

    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "zzzznomatch");
    await user.keyboard("{Enter}");

    expect(onUpdate).not.toHaveBeenCalled();
  });

  it("mounts MenuHighlight and keeps pointer hover, arrow navigation, and Enter aligned on the same row", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPicker(onUpdate);

    const input = await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);
    const pill = document.querySelector<HTMLElement>("[data-slot='menu-highlight']");
    expect(pill).not.toBeNull();

    const rows = Array.from(document.querySelectorAll<HTMLButtonElement>("button[data-picker-item]"));
    expect(rows.length).toBeGreaterThanOrEqual(3);
    const firstRow = rows[0]!;
    const secondRow = rows[1]!;

    fireEvent.pointerMove(firstRow, { clientX: 20, clientY: 40 });
    expect(firstRow).toHaveAttribute("data-highlighted");
    expect(secondRow).not.toHaveAttribute("data-highlighted");

    input.focus();
    await user.keyboard("{ArrowDown}");
    expect(secondRow).toHaveAttribute("data-highlighted");
    expect(firstRow).not.toHaveAttribute("data-highlighted");

    const expectedName = secondRow.textContent ?? "";
    await user.keyboard("{Enter}");
    expect(onUpdate).toHaveBeenCalledTimes(1);
    if (expectedName.includes("Grace")) {
      expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "member", assignee_id: "user-2" });
    } else if (expectedName.includes("Ada")) {
      expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "member", assignee_id: "user-1" });
    } else if (expectedName.includes("Builder")) {
      expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "agent", assignee_id: "agent-1" });
    } else {
      expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "squad", assignee_id: "squad-1" });
    }
  });
});
