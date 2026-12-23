import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { autopilotDetailOptions, autopilotListOptions } from "@multica/core/autopilots/queries";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { Autopilot, AutopilotTrigger, ChatWakeup, MemberWithUser, Workspace } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider } from "../../navigation";
import { ChatWakeupHeaderButton } from "../../chat/components/chat-wakeups";
import {
  QuietHoursOverrideControl,
  WorkspaceQuietHoursPopover,
} from "./automation-silence-sheet";
import {
  filterConversationFollowups,
  V1ConversationFollowups,
} from "./v1-conversation-followups";

let mockCurrentUserId = "user-admin";
let mockWorkspace: Workspace | null = null;
const mockUpdateAutopilot = vi.fn(async () => ({}));
const mockUpdateTrigger = vi.fn(async () => ({}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: mockCurrentUserId ? { id: mockCurrentUserId } : null }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  paths: {
    workspace: (slug: string) => ({
      autopilots: () => `/${slug}/autopilots`,
      autopilotDetail: (id: string) => `/${slug}/autopilots/${id}`,
      projectDetail: (id: string) => `/${slug}/projects/${id}`,
      chat: () => `/${slug}/chat`,
    }),
  },
  useWorkspaceSlug: () => "ws",
  useWorkspacePaths: () => ({
    autopilots: () => "/ws/autopilots",
    autopilotDetail: (id: string) => `/ws/autopilots/${id}`,
    projectDetail: (id: string) => `/ws/projects/${id}`,
    chat: () => "/ws/chat",
  }),
  useCurrentWorkspace: () => mockWorkspace,
}));
vi.mock("@multica/core/autopilots/mutations", () => ({
  useUpdateAutopilot: () => ({ mutateAsync: mockUpdateAutopilot, isPending: false }),
  useUpdateAutopilotTrigger: () => ({ mutateAsync: mockUpdateTrigger, isPending: false }),
}));
vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: true }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useCancelChatWakeup: () => ({ mutate: vi.fn(), isPending: false }),
  useFireChatWakeup: () => ({ mutate: vi.fn(), isPending: false }),
  useRetryChatWakeup: () => ({ mutate: vi.fn(), isPending: false }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

const wsDefaultQuiet = {
  enabled: true,
  start: "23:00",
  end: "08:00",
  timezone: "Asia/Shanghai",
};

const navAdapter = {
  pathname: "/ws/autopilots",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  forward: vi.fn(),
  getShareableUrl: (p: string) => p,
};

function wrap(ui: React.ReactElement, client = new QueryClient()) {
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <NavigationProvider value={navAdapter}>
        {ui}
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

describe("QuietHoursOverrideControl", () => {
  it("shows inherited workspace default and lets users customize or reset to default", () => {
    const onSave = vi.fn();
    const { rerender } = wrap(
      <QuietHoursOverrideControl
        value={null}
        workspaceDefault={wsDefaultQuiet}
        onSave={onSave}
      />,
    );

    expect(screen.getByText(/Default 23:00–08:00/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Customize" }));
    expect(onSave).toHaveBeenCalledWith(wsDefaultQuiet);

    onSave.mockClear();
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <NavigationProvider value={navAdapter}>
          <QuietHoursOverrideControl
            value={{ ...wsDefaultQuiet, start: "22:00" }}
            workspaceDefault={wsDefaultQuiet}
            onSave={onSave}
          />
        </NavigationProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    expect(onSave).toHaveBeenCalledWith(null);
  });
});

describe("WorkspaceQuietHoursPopover permissions", () => {
  const members: MemberWithUser[] = [
    {
      id: "m-1",
      workspace_id: "ws-1",
      user_id: "user-admin",
      role: "admin",
      created_at: "2026-01-01T00:00:00Z",
      name: "Admin",
      email: "admin@test.local",
      avatar_url: null,
    },
    {
      id: "m-2",
      workspace_id: "ws-1",
      user_id: "user-member",
      role: "member",
      created_at: "2026-01-01T00:00:00Z",
      name: "Member",
      email: "member@test.local",
      avatar_url: null,
    },
  ];

  it("renders interactive trigger for workspace admins and read-only badge for regular members", () => {
    mockWorkspace = {
      id: "ws-1",
      name: "Demo",
      slug: "demo",
      description: null,
      context: null,
      settings: { automation_quiet_hours: wsDefaultQuiet },
      repos: [],
      issue_prefix: "MUL",
      avatar_url: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };

    const client = new QueryClient();
    client.setQueryData(memberListOptions("ws-1").queryKey, members);

    mockCurrentUserId = "user-admin";
    const { unmount } = wrap(<WorkspaceQuietHoursPopover />, client);
    expect(screen.getByTestId("automation-quiet-hours-trigger")).toBeInTheDocument();
    unmount();

    mockCurrentUserId = "user-member";
    wrap(<WorkspaceQuietHoursPopover />, client);
    expect(screen.queryByTestId("automation-quiet-hours-trigger")).not.toBeInTheDocument();
    expect(screen.getByTestId("automation-quiet-hours-readonly")).toHaveTextContent("23:00–08:00");
  });
});

describe("V1ConversationFollowups", () => {
  const wakeups: ChatWakeup[] = [
    {
      id: "w-active",
      chat_session_id: "s-1",
      project_id: "proj-1",
      project_title: "Multica 1.0",
      is_project_main: true,
      agent_id: "agent-1",
      title: "Wait for MUL-11928 and MUL-11929",
      instruction: "Summarize once merged",
      kind: "condition",
      interval_seconds: null,
      fire_at: null,
      next_eval_at: "2026-12-23T10:00:00Z",
      expires_at: "2026-12-24T10:00:00Z",
      status: "active",
      end_reason: null,
      ended_at: null,
      check_count: 0,
      last_check_note: null,
      last_checked_at: null,
      last_task_id: null,
      last_fired_at: null,
      last_error: null,
      source_message_id: null,
      source_task_id: null,
      created_at: "2026-12-23T08:00:00Z",
      updated_at: "2026-12-23T08:00:00Z",
    },
    {
      id: "w-active-at",
      chat_session_id: "s-2",
      agent_id: "agent-2",
      title: "Remind me about release notes",
      instruction: "Post summary",
      kind: "at",
      interval_seconds: null,
      fire_at: "2026-12-23T18:00:00Z",
      next_eval_at: "2026-12-23T18:00:00Z",
      expires_at: "2026-12-23T18:00:00Z",
      status: "active",
      end_reason: null,
      ended_at: null,
      check_count: 0,
      last_check_note: null,
      last_checked_at: null,
      last_task_id: null,
      last_fired_at: null,
      last_error: null,
      source_message_id: null,
      source_task_id: null,
      created_at: "2026-12-23T08:30:00Z",
      updated_at: "2026-12-23T08:30:00Z",
    },
    {
      id: "w-silent",
      chat_session_id: "s-1",
      project_id: "proj-1",
      project_title: "Multica 1.0",
      is_project_main: true,
      agent_id: "agent-1",
      title: "Watch MUL-11935 merge",
      instruction: "Notify if blocked",
      kind: "condition",
      interval_seconds: null,
      fire_at: null,
      next_eval_at: "2026-12-23T09:00:00Z",
      expires_at: "2026-12-24T09:00:00Z",
      status: "fired",
      end_reason: "silent_dismissed",
      ended_at: "2026-12-23T09:05:00Z",
      check_count: 0,
      last_check_note: "Requester already approved in Inbox",
      last_checked_at: "2026-12-23T09:05:00Z",
      last_task_id: null,
      last_fired_at: "2026-12-23T09:00:00Z",
      last_error: null,
      source_message_id: null,
      source_task_id: null,
      created_at: "2026-12-23T07:00:00Z",
      updated_at: "2026-12-23T09:05:00Z",
    },
  ];

  it("shows only active conversation follow-ups in active scope and surfaces silent records in ended scope", () => {
    const client = new QueryClient();
    client.setQueryData(myChatWakeupsOptions("ws-1").queryKey, wakeups);

    const { unmount } = wrap(<V1ConversationFollowups scope="active" />, client);
    expect(screen.getByText("Wait for MUL-11928 and MUL-11929")).toBeInTheDocument();
    expect(screen.queryByText("Watch MUL-11935 merge")).not.toBeInTheDocument();
    unmount();

    wrap(<V1ConversationFollowups scope="ended" />, client);
    expect(screen.getByText("Watch MUL-11935 merge")).toBeInTheDocument();
    expect(screen.getByText("Requester already approved in Inbox")).toBeInTheDocument();
  });

  it("filters conversation follow-ups by agent, trigger kind, and source consistently", () => {
    expect(
      filterConversationFollowups(wakeups, { scope: "active", agent_id: "agent-2" }).map((w) => w.id),
    ).toEqual(["w-active-at"]);

    expect(
      filterConversationFollowups(wakeups, { scope: "active", kind: "event" }).map((w) => w.id),
    ).toEqual(["w-active"]);

    expect(
      filterConversationFollowups(wakeups, { scope: "active", kind: "at" }).map((w) => w.id),
    ).toEqual(["w-active-at"]);

    expect(
      filterConversationFollowups(wakeups, { scope: "active", kind: "recurring" }),
    ).toEqual([]);

    expect(
      filterConversationFollowups(wakeups, { scope: "active", source: "system" }),
    ).toEqual([]);

    expect(
      filterConversationFollowups(wakeups, { scope: "active", source: "agent" }).map((w) => w.id),
    ).toEqual(["w-active-at", "w-active"]);
  });
});

describe("ChatWakeupHeaderButton Agent routines", () => {
  it("supports in-place pause toggle and schedule button for writable routines, and read-only status otherwise", () => {
    mockUpdateAutopilot.mockClear();
    const routines: Autopilot[] = [
      {
        id: "ap-1",
        workspace_id: "ws-1",
        title: "Daily triage",
        description: null,
        project_id: null,
        assignee_type: "agent",
        assignee_id: "agent-1",
        status: "active",
        execution_mode: "create_issue",
        issue_title_template: null,
        created_by_type: "member",
        created_by_id: "user-admin",
        last_run_at: null,
        created_at: "2026-12-23T00:00:00Z",
        updated_at: "2026-12-23T00:00:00Z",
        trigger_kinds: ["schedule"],
        can_write: true,
      },
      {
        id: "ap-2",
        workspace_id: "ws-1",
        title: "Read-only patrol",
        description: null,
        project_id: null,
        assignee_type: "agent",
        assignee_id: "agent-1",
        status: "paused",
        execution_mode: "run_only",
        issue_title_template: null,
        created_by_type: "member",
        created_by_id: "user-other",
        last_run_at: null,
        created_at: "2026-12-23T00:00:00Z",
        updated_at: "2026-12-23T00:00:00Z",
        trigger_kinds: ["schedule"],
        can_write: false,
      },
    ];
    const client = new QueryClient();
    client.setQueryData(autopilotListOptions("ws-1").queryKey, {
      autopilots: routines,
      total: routines.length,
    });

    wrap(<ChatWakeupHeaderButton sessionId="s-1" wakeups={[]} agentId="agent-1" />, client);
    fireEvent.click(screen.getByRole("button", { name: "Wakeups" }));

    const toggle = screen.getByRole("switch", { name: "Daily triage" });
    expect(toggle).toHaveAttribute("aria-checked", "true");
    fireEvent.click(toggle);
    expect(mockUpdateAutopilot).toHaveBeenCalledWith({ id: "ap-1", status: "paused" });

    // Schedule edit button exists only for the writable scheduled routine.
    expect(screen.getAllByRole("button", { name: "Schedule" })).toHaveLength(1);
    // Read-only routine renders status text without a switch.
    expect(screen.queryByRole("switch", { name: "Read-only patrol" })).not.toBeInTheDocument();
    expect(screen.getByText("Paused")).toBeInTheDocument();
  });

  it("guides to detail page instead of editing the wrong trigger when multiple schedules exist (mixed disabled + enabled)", () => {
    mockUpdateTrigger.mockClear();
    const routine: Autopilot = {
      id: "ap-multi",
      workspace_id: "ws-1",
      title: "Multi-schedule routine",
      description: null,
      project_id: null,
      assignee_type: "agent",
      assignee_id: "agent-1",
      status: "active",
      execution_mode: "run_only",
      issue_title_template: null,
      created_by_type: "member",
      created_by_id: "user-admin",
      last_run_at: null,
      created_at: "2026-12-23T00:00:00Z",
      updated_at: "2026-12-23T00:00:00Z",
      trigger_kinds: ["schedule"],
      can_write: true,
    };
    const triggers: AutopilotTrigger[] = [
      {
        id: "trig-disabled",
        autopilot_id: "ap-multi",
        kind: "schedule",
        enabled: false,
        cron_expression: "0 9 * * *",
        timezone: "Asia/Shanghai",
        next_run_at: null,
        last_fired_at: null,
        webhook_token: null,
        label: "Disabled morning",
        created_at: "2026-12-23T00:00:00Z",
        updated_at: "2026-12-23T00:00:00Z",
      },
      {
        id: "trig-enabled",
        autopilot_id: "ap-multi",
        kind: "schedule",
        enabled: true,
        cron_expression: "0 18 * * *",
        timezone: "Asia/Shanghai",
        next_run_at: "2026-12-24T10:00:00Z",
        last_fired_at: null,
        webhook_token: null,
        label: "Active evening",
        created_at: "2026-12-23T00:00:00Z",
        updated_at: "2026-12-23T00:00:00Z",
      },
    ];
    const client = new QueryClient();
    client.setQueryData(autopilotListOptions("ws-1").queryKey, {
      autopilots: [routine],
      total: 1,
    });
    client.setQueryData(autopilotDetailOptions("ws-1", "ap-multi").queryKey, {
      autopilot: routine,
      triggers,
    });

    wrap(<ChatWakeupHeaderButton sessionId="s-1" wakeups={[]} agentId="agent-1" />, client);
    fireEvent.click(screen.getByRole("button", { name: "Wakeups" }));
    fireEvent.click(screen.getByRole("button", { name: "Schedule" }));

    expect(screen.getByTestId("agent-routine-multi-schedule-notice")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });
});
