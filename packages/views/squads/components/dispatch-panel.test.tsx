// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent, MemberWithUser, Squad, SquadMember } from "@multica/core/types";
import { DispatchPanel } from "./dispatch-panel";
import enSquads from "../../locales/en/squads.json";
import enCommon from "../../locales/en/common.json";

const TEST_RESOURCES = {
  en: { squads: enSquads, common: enCommon },
};

const mocks = vi.hoisted(() => ({
  squadMembers: [] as SquadMember[],
  agents: [] as Agent[],
  members: [] as MemberWithUser[],
  createIssue: vi.fn(),
  invalidate: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (opts: { queryKey?: unknown[] }) => {
    const key = JSON.stringify(opts.queryKey ?? []);
    if (key.includes("agents")) return { data: mocks.agents };
    // Squad roster (["squads", ws, squad, "members"]) vs workspace member
    // directory (["members"]) — both contain "members", so the squad key
    // must be distinguished before the directory check.
    if (key.includes('"squads"') && key.includes('"members"')) {
      return { data: mocks.squadMembers };
    }
    if (key.includes('"members"')) return { data: mocks.members };
    return { data: [] };
  },
  useQueryClient: () => ({ invalidateQueries: mocks.invalidate }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listSquadMembers: () => Promise.resolve(mocks.squadMembers),
    createIssue: (...args: unknown[]) => mocks.createIssue(...args),
  },
}));

vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
  memberListOptions: () => ({ queryKey: ["members"] }),
  workspaceKeys: { squads: (id: string) => ["squads", id] },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/ui/components/ui/popover", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/ui/components/ui/popover")>()),
  PopoverContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogHeader: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogTitle: ({ children }: { children: ReactNode }) => <h2>{children}</h2>,
}));

vi.mock("@multica/ui/components/ui/button", () => ({
  Button: ({
    children,
    disabled,
    onClick,
    variant,
  }: {
    children: ReactNode;
    disabled?: boolean;
    onClick?: () => void;
    variant?: string;
  }) => (
    <button
      type="button"
      data-variant={variant}
      disabled={disabled}
      onClick={onClick}
    >
      {children}
    </button>
  ),
}));

vi.mock("@multica/ui/components/ui/textarea", () => ({
  Textarea: (props: Record<string, unknown>) => (
    <textarea {...props} onChange={(e: React.ChangeEvent<HTMLTextAreaElement>) => (props.onChange as (e: unknown) => void)(e)} />
  ),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));

function memberSquad(): Squad {
  return {
    id: "sq-1",
    workspace_id: "ws-1",
    name: "Human Led",
    description: "",
    instructions: "",
    avatar_url: null,
    leader_id: "user-lead",
    leader_type: "member",
    creator_id: "user-lead",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
    handoff_mode: "leader",
  };
}

function rosterMember(id: string): SquadMember {
  return {
    id: `sm-${id}`,
    squad_id: "sq-1",
    member_type: "member",
    member_id: id,
    role: "",
    created_at: "2026-01-01T00:00:00Z",
  };
}

function rosterAgent(id: string): SquadMember {
  return {
    id: `sm-${id}`,
    squad_id: "sq-1",
    member_type: "agent",
    member_id: id,
    role: "",
    created_at: "2026-01-01T00:00:00Z",
  };
}

function wsMember(id: string, name: string): MemberWithUser {
  return {
    id: `m-${id}`,
    user_id: id,
    workspace_id: "ws-1",
    role: "member",
    name,
    email: `${id}@example.com`,
    avatar_url: null,
    created_at: "2026-01-01T00:00:00Z",
  };
}

function wsAgent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: "ws-1",
    name,
    description: "",
    owner_id: "user-lead",
    archived_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    runtime_mode: "cloud",
  } as Agent;
}

describe("DispatchPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mocks.squadMembers = [rosterMember("user-lead"), rosterAgent("agent-kappa")];
    mocks.agents = [wsAgent("agent-kappa", "Kappa")];
    mocks.members = [wsMember("user-lead", "Leader"), wsMember("user-jiayuan", "Jiayuan")];
    mocks.createIssue.mockResolvedValue({ id: "new" });
  });

  it("fans pasted lines into rows and creates them under the parent with the picked assignee", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <DispatchPanel
          issue={{ id: "issue-1", title: "Ship the release" }}
          squad={memberSquad()}
          onClose={onClose}
        />
      </I18nProvider>,
    );

    // Paste a two-line plan and parse it into rows.
    await user.click(screen.getByText("Paste a plan"));
    const textarea = screen.getByPlaceholderText(/One sub-task per line/i);
    fireEvent.change(textarea, {
      target: { value: "- [ ] design the API\nbuild the client" },
    });
    await user.click(screen.getByText("Add rows"));

    // Two rows appeared (the paste button's own label still exists).
    const titles = screen.getAllByPlaceholderText(/Sub-task title/i);
    expect(titles).toHaveLength(2);
    expect(titles[0]).toHaveValue("design the API");
    expect(titles[1]).toHaveValue("build the client");

    // Assign the second row to the agent member via its picker. The closed
    // row picker's content stays mounted through its jsdom exit (no
    // transitionend), so the open picker's item is the LAST match.
    const unassigned = screen.getAllByText("Unassigned");
    const trigger = unassigned[unassigned.length - 1];
    if (!trigger) throw new Error("assignee trigger not found");
    await user.click(trigger);
    const kappaItems = await screen.findAllByText("Kappa");
    const kappa = kappaItems[kappaItems.length - 1];
    if (!kappa) throw new Error("agent item not found");
    await user.click(kappa);

    await user.click(screen.getByText("Create sub-tasks"));

    await waitFor(() => {
      expect(mocks.createIssue).toHaveBeenCalledTimes(2);
    });
    expect(mocks.createIssue).toHaveBeenNthCalledWith(1, {
      title: "design the API",
      parent_issue_id: "issue-1",
    });
    expect(mocks.createIssue).toHaveBeenNthCalledWith(2, {
      title: "build the client",
      parent_issue_id: "issue-1",
      assignee_type: "agent",
      assignee_id: "agent-kappa",
    });
    expect(mocks.invalidate).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
  });

  it("keeps failed rows as drafts when creation errors", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    mocks.createIssue.mockRejectedValueOnce(new Error("boom"));
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <DispatchPanel
          issue={{ id: "issue-2", title: "Retry me" }}
          squad={memberSquad()}
          onClose={onClose}
        />
      </I18nProvider>,
    );

    await user.click(screen.getByText("Paste a plan"));
    fireEvent.change(screen.getByPlaceholderText(/One sub-task per line/i), {
      target: { value: "first\nsecond" },
    });
    await user.click(screen.getByText("Add rows"));
    await user.click(screen.getByText("Create sub-tasks"));

    // Both rows were attempted; the failed one returns as a draft and the
    // succeeded one drops out of the panel.
    await waitFor(() => {
      expect(mocks.createIssue).toHaveBeenCalledTimes(2);
    });
    expect(onClose).not.toHaveBeenCalled();
    const drafts = screen.getAllByPlaceholderText(/Sub-task title/i);
    expect(drafts).toHaveLength(1);
    expect(drafts[0]).toHaveValue("first");
  });
});
