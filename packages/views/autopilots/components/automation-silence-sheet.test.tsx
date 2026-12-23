import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import type { ChatWakeup, Project } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider } from "../../navigation";
import { QuietHoursOverrideControl } from "./automation-silence-sheet";
import { V1ProjectCheckinsSection } from "./v1-project-checkins-section";
import { V1ConversationFollowups } from "./v1-conversation-followups";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    autopilots: () => "/ws/autopilots",
    autopilotDetail: (id: string) => `/ws/autopilots/${id}`,
    projectDetail: (id: string) => `/ws/projects/${id}`,
    chat: () => "/ws/chat",
  }),
  useCurrentWorkspace: () => null,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));
vi.mock("@multica/core/projects/mutations", () => ({
  useUpdateProject: () => ({ mutateAsync: vi.fn(), isPending: false }),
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

describe("V1ProjectCheckinsSection", () => {
  it("renders enabled project check-ins with inherited quiet hours", () => {
    const project: Project = {
      id: "proj-1",
      workspace_id: "ws-1",
      title: "Multica 1.0",
      description: null,
      icon: null,
      status: "in_progress",
      priority: "high",
      lead_type: "agent",
      lead_id: "agent-1",
      lead_agent_id: "agent-1",
      start_date: null,
      due_date: null,
      created_at: "2026-12-20T00:00:00Z",
      updated_at: "2026-12-23T00:00:00Z",
      issue_count: 5,
      done_count: 2,
      resource_count: 1,
      checkin_enabled: true,
      checkin_interval_seconds: 14400,
      checkin_quiet_hours: null,
      checkin_last_outcome: "skipped_no_change",
      checkin_last_checked_at: "2026-12-23T08:00:00Z",
    };

    wrap(
      <V1ProjectCheckinsSection
        projects={[project]}
        workspaceDefaultQuiet={wsDefaultQuiet}
        scope="all"
      />,
    );

    expect(screen.getByText("Multica 1.0")).toBeInTheDocument();
    expect(screen.getByText(/Default 23:00–08:00/)).toBeInTheDocument();
  });
});

describe("V1ConversationFollowups", () => {
  it("surfaces active chat follow-ups and recently silent-dismissed records", () => {
    const client = new QueryClient();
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
        id: "w-silent",
        chat_session_id: "s-1",
        project_id: "proj-1",
        project_title: "Multica 1.0",
        is_project_main: true,
        agent_id: "agent-1",
        title: "MUL-11927 hover link callback",
        instruction: "Report back once merged",
        kind: "condition",
        interval_seconds: null,
        fire_at: null,
        next_eval_at: "2026-12-23T08:00:00Z",
        expires_at: "2026-12-24T08:00:00Z",
        status: "fired",
        end_reason: "silent_dismissed",
        ended_at: "2026-12-23T08:30:00Z",
        check_count: 0,
        last_check_note: "Requester already approved and closed in Inbox",
        last_checked_at: "2026-12-23T08:30:00Z",
        last_task_id: "t-1",
        last_fired_at: "2026-12-23T08:29:00Z",
        last_error: null,
        source_message_id: null,
        source_task_id: null,
        created_at: "2026-12-23T07:00:00Z",
        updated_at: "2026-12-23T08:30:00Z",
      },
    ];
    client.setQueryData(myChatWakeupsOptions("ws-1").queryKey, wakeups);
    client.setQueryData(projectListOptions("ws-1").queryKey, { projects: [], total: 0 });

    wrap(<V1ConversationFollowups sourceFilter="all" />, client);

    expect(screen.getByText("Wait for MUL-11928 and MUL-11929")).toBeInTheDocument();
    expect(screen.getByText("MUL-11927 hover link callback")).toBeInTheDocument();
    expect(screen.getByText("Requester already approved and closed in Inbox")).toBeInTheDocument();
  });
});
