import { useImperativeHandle, useState, type Ref } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Issue, Squad, SquadMember, SquadMemberStatus } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { SquadDetailPage } from "./squad-detail-page";

type QueryResult = { data?: unknown; isError?: boolean; isPending?: boolean };

const mocks = vi.hoisted(() => ({
  flushInstructions: vi.fn<() => string | null>(() => null),
  queries: {} as Record<string, QueryResult>,
  userId: "creator",
  openModal: vi.fn(),
  copyText: vi.fn(),
  api: {
    updateSquad: vi.fn(),
    deleteSquad: vi.fn(),
    removeSquadMember: vi.fn(),
  },
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[] }) => ({
    isError: false,
    isPending: false,
    refetch: vi.fn(),
    ...mocks.queries[(options.queryKey ?? []).join("/")],
  }),
  useQueryClient: () => ({ invalidateQueries: vi.fn(), setQueryData: vi.fn() }),
  useMutation: ({ mutationFn }: { mutationFn: (input?: unknown) => Promise<unknown> }) => ({
    mutate: (input?: unknown) => void mutationFn(input),
    mutateAsync: (input?: unknown) => mutationFn(input),
    isPending: false,
  }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
  memberListOptions: () => ({ queryKey: ["members"] }),
  squadMemberStatusOptions: () => ({ queryKey: ["member-status"] }),
  squadBriefsOptions: () => ({ queryKey: ["briefs"] }),
  workspaceKeys: { squads: () => ["squads"], squadBriefs: () => ["briefs"] },
}));
vi.mock("@multica/core/api", () => ({ api: mocks.api }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: mocks.userId } }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useWorkspacePaths: () => ({
    squads: () => "/acme/squads",
    newAgent: () => "/acme/agents/new",
    agentDetail: (id: string) => `/acme/agents/${id}`,
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: mocks.openModal }) },
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ categoryOf: () => "started", colorOf: () => undefined, iconOf: () => undefined }),
}));
vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => (status: string) => (status === "in_progress" ? "In Progress" : status),
}));
vi.mock("../../issues/components/status-icon", () => ({ StatusIcon: () => null }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => <span data-testid="avatar-upload" />,
}));
vi.mock("../../editor/readonly-content", () => ({
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
}));
vi.mock("../../editor/content-editor", () => ({
  ContentEditor: function Instructions({ ref, value, onUpdate }: {
    ref: Ref<{ flushPendingUpdate: () => string | null }>;
    value: string;
    onUpdate: (v: string) => void;
  }) {
    useImperativeHandle(ref, () => ({ flushPendingUpdate: mocks.flushInstructions }));
    return (
      <textarea
        aria-label="Instructions editor"
        value={value}
        onChange={(event) => onUpdate(event.target.value)}
      />
    );
  },
}));
vi.mock("../../editor/title-editor", () => ({
  TitleEditor: ({
    defaultValue,
    placeholder,
    onBlur,
  }: {
    defaultValue?: string;
    placeholder?: string;
    onBlur?: (value: string, base: string) => void;
  }) => {
    const [base] = useState(defaultValue ?? "");
    return (
      <input
        aria-label={placeholder}
        defaultValue={base}
        onBlur={(event) => onBlur?.(event.target.value, base)}
      />
    );
  },
}));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: mocks.copyText }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

// jsdom gives every element a zero-size rect, so a live resize handle claims
// every pointerdown on the page and no menu could open.
vi.mock("react-resizable-panels", () => ({
  useDefaultLayout: () => ({ defaultLayout: undefined, onLayoutChanged: vi.fn() }),
  usePanelRef: () => ({
    current: { isCollapsed: () => false, expand: vi.fn(), collapse: vi.fn() },
  }),
}));
vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  ResizablePanel: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  ResizableHandle: () => null,
}));

const SQUAD: Squad = {
  id: "sq-1",
  workspace_id: "ws-1",
  name: "Strike Team",
  description: "Ships the risky stuff",
  instructions: "Start with a failing test.",
  avatar_url: null,
  leader_id: "agent-lead",
  creator_id: "creator",
  created_at: "2026-10-01T00:00:00Z",
  updated_at: "2026-10-02T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

function member(id: string, type: "agent" | "member", role = ""): SquadMember {
  return { id: `m-${id}`, squad_id: "sq-1", member_type: type, member_id: id, role, created_at: SQUAD.created_at };
}

const MEMBERS = [member("agent-lead", "agent", "Coordinator"), member("agent-2", "agent"), member("creator", "member")];

const STATUSES: SquadMemberStatus[] = [
  {
    member_type: "agent",
    member_id: "agent-2",
    status: "working",
    active_issues: [
      { issue_id: "i-1", identifier: "ARIE-2", title: "Fix login", issue_status: "in_progress" },
    ],
    last_active_at: null,
  } as SquadMemberStatus,
];

const ISSUE = {
  id: "i-1",
  identifier: "ARIE-2",
  title: "Fix login",
  status: "in_progress",
  updated_at: "2026-10-02T00:00:00Z",
} as Issue;

function seed(squad: Squad | undefined = SQUAD, extra: Record<string, QueryResult> = {}) {
  mocks.queries = {
    "squads/sq-1": { data: squad },
    "squads/sq-1/members": { data: MEMBERS },
    "member-status": { data: { members: STATUSES } },
    "squads/sq-1/recent-issues": { data: { issues: [ISSUE], total: 1 } },
    briefs: {
      data: {
        handoff_mode: "leader",
        briefs: [
          { member_type: "agent", member_id: "agent-lead", is_leader: true, brief: "## Squad Operating Protocol" },
          { member_type: "agent", member_id: "agent-2", is_leader: false, brief: "## Squad Member Brief\nYou are Kappa" },
        ],
      },
    },
    agents: {
      data: [
        { id: "agent-lead", name: "Lambda", archived_at: null },
        { id: "agent-2", name: "Kappa", archived_at: null },
      ],
    },
    members: {
      data: [
        { user_id: "creator", name: "Jiayuan", role: "member" },
        { user_id: "viewer", name: "Viewer", role: "member" },
      ],
    },
    ...extra,
  };
}

function adapterFor(pathname = "/acme/squads/sq-1", search = ""): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname,
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path) => `https://multica.test${path}`,
  };
}

function renderPageWith(adapter: NavigationAdapter) {
  const ui = () => (
    <NavigationProvider value={adapter}>
      <SquadDetailPage />
    </NavigationProvider>
  );
  const result = renderWithI18n(ui());
  return {
    ...adapter,
    rerender: (element?: React.ReactElement) =>
      element ? result.rerender(element) : result.rerender(ui()),
  };
}

function renderPage(search = "") {
  return renderPageWith(adapterFor("/acme/squads/sq-1", search));
}

function section(name: string) {
  return screen.getByRole("heading", { level: 2, name }).closest("section") as HTMLElement;
}

beforeEach(() => {
  seed();
  mocks.userId = "creator";
  mocks.openModal.mockReset();
  mocks.copyText.mockReset().mockResolvedValue(true);
  mocks.api.updateSquad.mockReset().mockResolvedValue(SQUAD);
  mocks.api.deleteSquad.mockReset().mockResolvedValue(undefined);
  mocks.api.removeSquadMember.mockReset().mockResolvedValue(undefined);
});

describe("SquadDetailPage", () => {
  it("puts the squads list in the breadcrumb and the squad in the leaf", () => {
    renderPage();
    const header = screen.getByRole("banner");
    expect(within(header).getByRole("link", { name: "Squads" })).toHaveAttribute("href", "/acme/squads");
    expect(within(header).getByText("Strike Team")).toBeInTheDocument();
    expect(within(header).queryByRole("tab")).toBeNull();
  });

  it("assigns work to the squad from the header's one solid action", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("button", { name: "Assign work" }));
    expect(mocks.openModal).toHaveBeenCalledWith("create-issue", {
      assignee_type: "squad",
      assignee_id: "sq-1",
    });
  });

  it("keeps the other page actions in the more menu", async () => {
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Copy link" }));
    expect(mocks.copyText).toHaveBeenCalledWith("https://multica.test/acme/squads/sq-1");

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Export squad" }));
    expect(mocks.openModal).toHaveBeenCalledWith("export-squad", {
      squadId: "sq-1",
      squadName: "Strike Team",
    });

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Create agent" }));
    expect(push).toHaveBeenCalledWith("/acme/agents/new?squad=sq-1");

    await user.click(screen.getByRole("button", { name: "More actions" }));
    await user.click(await screen.findByRole("menuitem", { name: "Archive" }));
    await user.click(await screen.findByRole("button", { name: "Archive" }));
    expect(mocks.api.deleteSquad).toHaveBeenCalledWith("sq-1");
  });

  it("shows identity, members, instructions and recent work as sections", () => {
    renderPage();

    expect(screen.getByRole("heading", { level: 1, name: "Strike Team" })).toBeInTheDocument();
    expect(screen.getByText("Ships the risky stuff")).toBeInTheDocument();

    const members = section("Members");
    expect(within(members).getByText("3")).toBeInTheDocument();
    expect(within(members).getByRole("button", { name: "Add member" })).toBeInTheDocument();
    expect(within(members).getByText("Lambda")).toBeInTheDocument();
    expect(within(members).getByText("Leader")).toBeInTheDocument();
    expect(within(members).getByText("Working on")).toBeInTheDocument();
    expect(within(members).getByRole("link", { name: "ARIE-2" })).toHaveAttribute("href", "/acme/issues/ARIE-2");

    expect(within(section("Instructions")).getByText("Start with a failing test.")).toBeInTheDocument();
    expect(within(section("Instructions")).getByRole("button", { name: "Edit" })).toBeInTheDocument();

    const recent = section("Recent work");
    expect(within(recent).getByRole("link", { name: /Fix login/ })).toHaveAttribute("href", "/acme/issues/ARIE-2");
  });

  it("keeps per-member actions in the row menu", async () => {
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.click(screen.getByRole("button", { name: "Actions for Kappa" }));
    await user.click(await screen.findByRole("menuitem", { name: "Make squad leader" }));
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", { leader_id: "agent-2" });

    await user.click(screen.getByRole("button", { name: "Actions for Kappa" }));
    await user.click(await screen.findByRole("menuitem", { name: "Open agent detail" }));
    expect(push).toHaveBeenCalledWith("/acme/agents/agent-2");

    await user.click(screen.getByRole("button", { name: "Actions for Jiayuan" }));
    await user.click(await screen.findByRole("menuitem", { name: "Remove from squad" }));
    expect(mocks.api.removeSquadMember).toHaveBeenCalledWith("sq-1", {
      member_type: "member",
      member_id: "creator",
    });
  });

  it("switches how members hand off and previews what they receive", async () => {
    const user = userEvent.setup();
    renderPage();

    const collaboration = section("Collaboration");
    expect(within(collaboration).getByRole("radio", { name: /Leader assigns/ })).toHaveAttribute("aria-checked", "true");
    expect(within(collaboration).queryByText(/up to 3 rounds/)).toBeNull();
    await user.click(within(collaboration).getByRole("radio", { name: /Members hand off directly/ }));
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", { handoff_mode: "direct" });

    const preview = section("What members receive");
    expect(within(preview).getByRole("tab", { name: "Kappa" })).toHaveAttribute("aria-selected", "true");
    expect(within(preview).getByText(/You are Kappa/)).toBeInTheDocument();
    await user.click(within(preview).getByRole("tab", { name: "Lambda" }));
    expect(within(preview).getByText("## Squad Operating Protocol")).toBeInTheDocument();
  });

  it("states the direct mode's fixed guardrails", () => {
    seed({ ...SQUAD, handoff_mode: "direct" });
    renderPage();

    const collaboration = section("Collaboration");
    expect(within(collaboration).getByRole("radio", { name: /Members hand off directly/ })).toHaveAttribute("aria-checked", "true");
    expect(within(collaboration).getByText("Back-and-forth: up to 3 rounds")).toBeInTheDocument();
    expect(within(collaboration).getByText("Run failed → back to leader")).toBeInTheDocument();
  });

  it.each(["Review only", ""])("saves pending instructions (%j) over an earlier edit", async (text) => {
    const user = userEvent.setup();
    renderPage();
    await user.click(within(section("Instructions")).getByRole("button", { name: "Edit" }));
    const editor = screen.getByRole("textbox", { name: "Instructions editor" });
    await user.clear(editor);
    if (!text) await user.type(editor, "Earlier");
    mocks.flushInstructions.mockReturnValueOnce(text);
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", { instructions: text });
  });

  it("keeps flushed instructions available for retry", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(within(section("Instructions")).getByRole("button", { name: "Edit" }));
    await user.clear(screen.getByRole("textbox", { name: "Instructions editor" }));
    mocks.api.updateSquad.mockRejectedValueOnce(new Error("offline"));
    mocks.flushInstructions.mockReturnValueOnce("Review only");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(screen.getByRole("textbox", { name: "Instructions editor" })).toHaveValue("Review only");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(mocks.api.updateSquad).toHaveBeenNthCalledWith(2, "sq-1", { instructions: "Review only" });
  });

  it("edits instructions in place", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(within(section("Instructions")).getByRole("button", { name: "Edit" }));
    const editor = screen.getByRole("textbox", { name: "Instructions editor" });
    await user.clear(editor);
    await user.type(editor, "Ship small.");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", { instructions: "Ship small." });
  });

  it("renames the squad in place and keeps the name when it is cleared", async () => {
    const user = userEvent.setup();
    renderPage();

    const name = screen.getByRole("textbox", { name: "Squad name" });
    await user.clear(name);
    await user.type(name, "  Night Shift ");
    await user.tab();
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", { name: "Night Shift" });

    mocks.api.updateSquad.mockClear();
    await user.clear(screen.getByRole("textbox", { name: "Squad name" }));
    await user.tab();
    expect(mocks.api.updateSquad).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "Squad name" })).toHaveValue("Strike Team");
  });

  it("discards a name edit on Escape", async () => {
    const user = userEvent.setup();
    renderPage();

    const name = screen.getByRole("textbox", { name: "Squad name" });
    await user.type(name, " typo");
    await user.keyboard("{Escape}");
    await user.tab();
    expect(mocks.api.updateSquad).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "Squad name" })).toHaveValue("Strike Team");
  });

  it("keeps a name someone else saved when the edit over it is undone", async () => {
    const user = userEvent.setup();
    const { rerender } = renderPage();

    const name = screen.getByRole("textbox", { name: "Squad name" });
    await user.type(name, "!");
    seed({ ...SQUAD, name: "Night Shift" });
    rerender();
    await user.type(name, "{Backspace}");
    expect(name).toHaveValue("Strike Team");
    await user.tab();
    expect(mocks.api.updateSquad).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "Squad name" })).toHaveValue("Night Shift");
  });

  it("edits the description in place: blur saves, Escape discards", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("button", { name: "Ships the risky stuff" }));
    const field = screen.getByRole("textbox", { name: "What is this squad responsible for?" });
    expect(field).toHaveFocus();
    await user.type(field, " carefully");
    await user.tab();
    expect(mocks.api.updateSquad).toHaveBeenCalledWith("sq-1", {
      description: "Ships the risky stuff carefully",
    });

    mocks.api.updateSquad.mockClear();
    await user.click(screen.getByRole("button", { name: /Ships the risky stuff/ }));
    await user.type(screen.getByRole("textbox", { name: "What is this squad responsible for?" }), " never");
    await user.keyboard("{Escape}");
    expect(mocks.api.updateSquad).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox", { name: "What is this squad responsible for?" })).toBeNull();
  });

  it("saves the description when the page goes away", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("button", { name: "Ships the risky stuff" }));
    await user.type(screen.getByRole("textbox", { name: "What is this squad responsible for?" }), " carefully");
    act(() => {
      window.dispatchEvent(new Event("pagehide"));
    });
    expect(mocks.api.updateSquad).toHaveBeenCalledExactlyOnceWith("sq-1", {
      description: "Ships the risky stuff carefully",
    });
  });

  it("keeps a description draft whose save failed so it can be retried", async () => {
    const user = userEvent.setup();
    mocks.api.updateSquad.mockRejectedValueOnce(new Error("offline"));
    renderPage();

    await user.click(screen.getByRole("button", { name: "Ships the risky stuff" }));
    await user.type(screen.getByRole("textbox", { name: "What is this squad responsible for?" }), " carefully");
    await user.tab();
    expect(mocks.api.updateSquad).toHaveBeenCalledTimes(1);
    expect(await screen.findByRole("button", { name: "Ships the risky stuff" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Ships the risky stuff" }));
    expect(screen.getByRole("textbox", { name: "What is this squad responsible for?" })).toHaveValue(
      "Ships the risky stuff carefully",
    );
    await user.tab();
    expect(mocks.api.updateSquad).toHaveBeenCalledTimes(2);
    expect(mocks.api.updateSquad).toHaveBeenLastCalledWith("sq-1", {
      description: "Ships the risky stuff carefully",
    });
  });

  it("lists the squad's properties in the panel", () => {
    renderPage();

    expect(screen.getByRole("button", { name: "Toggle right sidebar" })).toBeInTheDocument();
    expect(screen.getByText("Properties")).toBeInTheDocument();
    expect(screen.getByText("Visibility")).toBeInTheDocument();
    expect(screen.getByText("Workspace")).toBeInTheDocument();
    expect(screen.getByText("3 members")).toBeInTheDocument();
    expect(screen.getByText("Created by")).toBeInTheDocument();
  });

  it("gives viewers who cannot manage the squad a read-only page", async () => {
    const user = userEvent.setup();
    mocks.userId = "viewer";
    renderPage();

    expect(screen.getByRole("button", { name: "Assign work" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1, name: "Strike Team" })).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Squad name" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Ships the risky stuff" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add member" })).toBeNull();
    expect(within(section("Instructions")).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(screen.queryByTestId("avatar-upload")).toBeNull();
    expect(within(section("Collaboration")).getByRole("radio", { name: /Members hand off directly/ })).toBeDisabled();
    expect(screen.queryByRole("heading", { level: 2, name: "What members receive" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "More actions" }));
    expect(await screen.findByRole("menuitem", { name: "Copy link" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Export squad" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Archive" })).toBeNull();
  });

  it("drops assigning and editing on an archived squad", () => {
    seed({ ...SQUAD, archived_at: "2026-10-03T00:00:00Z" });
    renderPage();

    expect(screen.queryByRole("button", { name: "Assign work" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add member" })).toBeNull();
    expect(screen.getAllByText("Archived").length).toBeGreaterThan(0);
  });

  it("ignores a legacy ?tab= link", () => {
    renderPage("tab=instructions");
    expect(screen.getByRole("heading", { level: 1, name: "Strike Team" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Members" })).toBeInTheDocument();
  });

  it("shows not found in the body when the squad fails to load", () => {
    seed(undefined, { "squads/sq-1": { data: undefined, isError: true } });
    renderPage();
    expect(screen.getByRole("link", { name: "Squads" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Squad not found" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "All squads" })).toBeInTheDocument();
  });

  it("renders the briefs hint as a paragraph outside the fixed-height heading row and keeps agent tabs single-line", () => {
    renderPage();
    const briefsSection = section("What members receive");
    const heading = within(briefsSection).getByRole("heading", { level: 2, name: "What members receive" });
    const hint = within(briefsSection).getByText("Added to every run on an issue assigned to this squad");
    expect(hint.tagName).toBe("P");
    expect(heading.parentElement?.contains(hint)).toBe(false);
    for (const tab of within(briefsSection).getAllByRole("tab")) {
      expect(tab).toHaveClass("whitespace-nowrap");
    }
  });
});

describe("SquadDetailPage member env", () => {
  // The squad creator owns Kappa; Lambda belongs to someone else.
  const ownedAgent = { id: "agent-2", name: "Kappa", archived_at: null, owner_id: "creator" };
  const foreignAgent = { id: "agent-lead", name: "Lambda", archived_at: null, owner_id: "someone-else" };
  const viewerMembership = { data: [{ user_id: "creator", name: "Jiayuan", role: "member" }, { user_id: "viewer", name: "Viewer", role: "admin" }] };

  function rowMenu(name: string) {
    return screen.getByRole("button", { name: `Actions for ${name}` });
  }

  it("offers member env only for agents the squad creator owns", async () => {
    seed(SQUAD, { agents: { data: [foreignAgent, ownedAgent] } });
    const user = userEvent.setup();
    renderPage();

    await user.click(rowMenu("Kappa"));
    expect(await screen.findByRole("menuitem", { name: "Environment variables" })).toBeInTheDocument();

    await user.keyboard("{Escape}");
    await user.click(rowMenu("Lambda"));
    expect(await screen.findByRole("menuitem", { name: "Open agent detail" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Environment variables" })).toBeNull();
  });

  it("hides member env from a viewer who cannot manage the squad", async () => {
    // The default seed has "viewer" as a plain member who did not create
    // the squad, and Kappa is not theirs either.
    mocks.userId = "viewer";
    seed(SQUAD, { agents: { data: [foreignAgent, ownedAgent] } });
    const user = userEvent.setup();
    renderPage();

    await user.click(rowMenu("Kappa"));
    expect(await screen.findByRole("menuitem", { name: "Open agent detail" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Environment variables" })).toBeNull();
  });

  it("offers member env to a workspace admin for every agent member", async () => {
    mocks.userId = "viewer";
    seed(SQUAD, { agents: { data: [foreignAgent, ownedAgent] }, members: viewerMembership });
    const user = userEvent.setup();
    renderPage();

    await user.click(rowMenu("Lambda"));
    expect(await screen.findByRole("menuitem", { name: "Environment variables" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(rowMenu("Kappa"));
    expect(await screen.findByRole("menuitem", { name: "Environment variables" })).toBeInTheDocument();
  });

  it("opens the member env dialog for that member", async () => {
    seed(SQUAD, { agents: { data: [foreignAgent, ownedAgent] } });
    const user = userEvent.setup();
    renderPage();

    await user.click(rowMenu("Kappa"));
    await user.click(await screen.findByRole("menuitem", { name: "Environment variables" }));

    expect(await screen.findByText("Injected into Kappa when it runs as a member of this squad.")).toBeInTheDocument();
    expect(screen.getByText("No environment variables configured.")).toBeInTheDocument();
  });

  it("drops an open member env dialog when the route moves to another squad", async () => {
    seed(SQUAD, { agents: { data: [foreignAgent, ownedAgent] } });
    const user = userEvent.setup();
    const { rerender } = renderPageWith(adapterFor());

    await user.click(rowMenu("Kappa"));
    await user.click(await screen.findByRole("menuitem", { name: "Environment variables" }));
    expect(await screen.findByText("Injected into Kappa when it runs as a member of this squad.")).toBeInTheDocument();

    // The same desktop tab switches to another squad's already cached detail
    // page. The dialog must not survive with the previous squad's member and
    // form, or its next Save would write there.
    const nextSquad = { ...SQUAD, id: "sq-2", name: "Night Shift" };
    seed(SQUAD, {
      agents: { data: [foreignAgent, ownedAgent] },
      "squads/sq-2": { data: nextSquad },
      "squads/sq-2/members": { data: MEMBERS },
      "squads/sq-2/recent-issues": { data: { issues: [], total: 0 } },
    });
    rerender(
      <NavigationProvider value={adapterFor("/acme/squads/sq-2")}>
        <SquadDetailPage />
      </NavigationProvider>,
    );

    await waitFor(() => expect(
      screen.queryByText("Injected into Kappa when it runs as a member of this squad."),
    ).toBeNull());
  });
});
