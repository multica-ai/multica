import { createRef } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatWakeup, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import * as timezones from "../../common/timezone-select";
import autopilots from "../../locales/en/autopilots.json";
import chat from "../../locales/en/chat.json";
import common from "../../locales/en/common.json";
import inbox from "../../locales/en/inbox.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { ProjectWakeupControl } from "./project-wakeup-control";

const api = vi.hoisted(() => ({
  updateProject: vi.fn(),
  getProjectCheckin: vi.fn(),
  runProjectCheckin: vi.fn(),
  cancelChatWakeup: vi.fn(),
  restoreChatWakeup: vi.fn(),
  fireChatWakeup: vi.fn(),
  retryChatWakeup: vi.fn(),
  rescheduleChatWakeup: vi.fn(),
}));
const { error, success } = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }));
vi.mock("sonner", () => ({ toast: { error, success, dismiss: vi.fn() } }));
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ entryOf: () => undefined }),
}));

const project = {
  id: "project",
  chat_session_id: "session",
  lead_agent_id: "lead",
  checkin_enabled: true,
  checkin_interval_seconds: 14400,
} as Project;

function rule(id: string, fields: Partial<ChatWakeup> = {}): ChatWakeup {
  const now = Date.now();
  return {
    id,
    chat_session_id: "session",
    agent_id: "lead",
    title: id,
    instruction: "Report back when ready",
    kind: "check",
    interval_seconds: 600,
    next_eval_at: new Date(now + 600_000).toISOString(),
    fire_at: null,
    expires_at: new Date(now + 7_200_000).toISOString(),
    status: "active",
    check_count: 0,
    last_check_note: null,
    last_checked_at: null,
    last_task_id: null,
    last_fired_at: null,
    last_error: null,
    source_message_id: null,
    source_task_id: "task",
    end_reason: null,
    ended_at: null,
    created_at: new Date(now).toISOString(),
    updated_at: new Date(now).toISOString(),
    ...fields,
  };
}

const conditional = rule("Research", {
  kind: "condition",
  interval_seconds: null,
  progress: {
    ready: 1,
    total: 2,
    items: [
      { issue_id: "1", title: "Copy", identifier: "DEV-1", satisfied: true, status: "done" },
      { issue_id: "2", title: "Mockups", identifier: "DEV-2", satisfied: false, status: "in_progress" },
    ],
  },
});
const timed = rule("Attachments");
const failed = rule("Export", { status: "fired", last_task_id: "report", last_task_status: "failed" });

function mount(wakeups: ChatWakeup[], overrides: Partial<Project> = {}, props: { me?: string; canRun?: boolean } = {}) {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  const anchor = createRef<HTMLElement>();
  const ui = (rules: ChatWakeup[]) => (
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { autopilots, projects, chat, common, issues, inbox } }}>
        <header ref={anchor}>
          <ProjectWakeupControl
            anchor={anchor}
            project={{ ...project, ...overrides }}
            wakeups={rules}
            {...props}
          />
        </header>
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(ui(wakeups));
  const trigger = screen.getByTestId("project-wakeup-trigger");
  fireEvent.click(trigger);
  return { client, trigger, refresh: (rules: ChatWakeup[]) => view.rerender(ui(rules)) };
}

const openSettings = async () => fireEvent.click(await screen.findByRole("button", { name: "Check-in settings" }));
const back = () => fireEvent.click(screen.getByRole("button", { name: "Back" }));

beforeEach(() => {
  vi.clearAllMocks();
  api.getProjectCheckin.mockResolvedValue({ status: "idle" });
});

describe("Project wakeups", () => {
  it("opts into one local overnight window without resending the cadence", async () => {
    mount([]);
    await openSettings();
    fireEvent.click(await screen.findByRole("switch", { name: "Quiet hours" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_quiet_hours: { enabled: true, start: "23:00", end: "08:00", timezone: Intl.DateTimeFormat().resolvedOptions().timeZone },
    }));
  });

  it("shows the server plan, rejects equal endpoints and commits the group on Enter", async () => {
    const hours = { enabled: true, start: "23:00", end: "08:00", timezone: "Asia/Shanghai" };
    api.getProjectCheckin.mockResolvedValue({ status: "idle", next_at: new Date(Date.now() + 3600_000).toISOString(), quiet: true });
    mount([], { checkin_quiet_hours: hours });
    expect(await screen.findByText(/^In quiet hours · next /)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run now" })).toBeEnabled();
    await openSettings();
    const start = screen.getByLabelText("Window start hour");
    fireEvent.keyDown(start, { key: "0" });
    fireEvent.keyDown(start, { key: "8" });
    fireEvent.keyDown(start, { key: "Enter" });
    expect(screen.getByRole("alert")).toHaveTextContent(projects.wakeup.quiet_equal);
    expect(api.updateProject).not.toHaveBeenCalled();
    fireEvent.keyDown(start, { key: "ArrowUp" });
    fireEvent.keyDown(start, { key: "Enter" });
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_quiet_hours: { ...hours, start: "09:00" },
    }));
  });

  it("shows only the check-in when nothing is owed", async () => {
    const { trigger } = mount([], { checkin_enabled: false });
    expect(trigger).toHaveAccessibleName("Check-in");
    expect(await screen.findByText("Every 4 hr · Off")).toBeInTheDocument();
    expect(screen.queryByText("Follow-ups")).toBeNull();
  });

  it("drops ended follow-ups but keeps a failed report first and retryable", async () => {
    const { trigger } = mount([
      timed,
      failed,
      rule("Cancelled", { status: "cancelled" }),
      rule("Never ran", { status: "failed", end_reason: "dispatch_failed" }),
      rule("Reported", { status: "fired", last_task_id: "done", last_task_status: "completed" }),
    ]);
    expect(trigger).toHaveAccessibleName("Check-in every 4 hr · 2 follow-ups");
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(retry.compareDocumentPosition(screen.getByText("Attachments"))).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    for (const gone of ["Cancelled", "Never ran", "Reported"]) expect(screen.queryByText(gone)).toBeNull();
    fireEvent.click(retry);
    await waitFor(() => expect(api.retryChatWakeup).toHaveBeenCalledWith("session", "Export"));
  });

  it("shows up to four follow-ups, then three and a page with all of them", async () => {
    const rules = ["A", "B", "C", "D", "E"].map((id, i) =>
      rule(id, { expires_at: new Date(Date.now() + (i + 1) * 3_600_000).toISOString() }));
    const { refresh } = mount(rules);
    expect(await screen.findByText("C")).toBeInTheDocument();
    expect(screen.queryByText("D")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "2 more" }));
    fireEvent.click(screen.getByRole("button", { name: /^E/ }));
    expect(screen.getByRole("button", { name: "Cancel follow-up" })).toBeInTheDocument();
    back();
    expect(screen.getByRole("button", { name: /^E/ })).toHaveFocus();
    back();
    expect(screen.getByRole("button", { name: "2 more" })).toHaveFocus();
    refresh(rules.slice(0, 4));
    expect(screen.getByText("D")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /more$/ })).toBeNull();
  });

  it("names who asked in a shared list and lets only them change a follow-up", async () => {
    const asked = (id: string, by: string, fields: Partial<ChatWakeup> = {}) =>
      rule(id, { chat_session_id: `room-${id}`, requester_id: by, requester_name: by === "me" ? "Ana" : "Morgan", ...fields });
    mount([
      asked("Mine", "me"),
      asked("Theirs", "peer", { instruction: "" }),
      asked("Their export", "peer", { status: "fired", last_task_id: "report", last_task_status: "failed" }),
    ], {}, { me: "me" });
    expect(await screen.findByText("Asked by you")).toBeInTheDocument();
    expect(screen.getAllByText("Asked by Morgan")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /^Theirs/ }));
    expect(screen.queryByRole("button", { name: "Cancel follow-up" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Adjust timing" })).toBeNull();
    back();
    fireEvent.click(screen.getByRole("button", { name: /^Mine/ }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel follow-up" }));
    await waitFor(() => expect(api.cancelChatWakeup).toHaveBeenCalledWith("room-Mine", "Mine"));
  });

  it("does not count issues or check-ins and preserves the cadence when turning off", async () => {
    const { trigger } = mount([conditional, timed]);
    expect(trigger).toHaveAccessibleName("Check-in every 4 hr · 2 follow-ups");
    fireEvent.click(await screen.findByRole("switch", { name: "Automatic check-ins" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_enabled: false,
      checkin_interval_seconds: 14400,
    }));
    expect(api.cancelChatWakeup).not.toHaveBeenCalled();
    expect(api.rescheduleChatWakeup).not.toHaveBeenCalled();
  });

  it("changes only the project interval and reports a failed save", async () => {
    api.updateProject.mockRejectedValueOnce(new Error("offline"));
    mount([timed]);
    await openSettings();
    fireEvent.click(await screen.findByRole("tab", { name: "30 min" }));
    await waitFor(() => expect(error).toHaveBeenCalledWith(projects.wakeup.update_failed));
    expect(api.updateProject).toHaveBeenCalledWith("project", { expected_lead_agent_id: "lead", checkin_interval_seconds: 1800 });
    expect(api.rescheduleChatWakeup).not.toHaveBeenCalled();
  });

  it("prepares the schedule while check-ins are off without turning them on or forgetting the pause", async () => {
    mount([], { checkin_enabled: false, checkin_paused_reason: "idle_paused" });
    await openSettings();
    fireEvent.click(await screen.findByRole("tab", { name: "1 hr" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", {
      expected_lead_agent_id: "lead", checkin_interval_seconds: 3600,
    }));
  });

  it("follows the current issue progress and returns home when a selected rule ends elsewhere", async () => {
    const { trigger, refresh } = mount([conditional], { checkin_enabled: false });
    expect(trigger).toHaveAccessibleName("1 follow-up");
    fireEvent.click(await screen.findByRole("button", { name: /Research/ }));
    expect(screen.getAllByText(/^(Mockups|Copy)$/).map((node) => node.textContent)).toEqual(["Mockups", "Copy"]);
    refresh([{ ...conditional, progress: { ready: 2, total: 2, items: [] } }]);
    expect(screen.getByRole("progressbar")).toHaveAccessibleName("2/2 ready");
    refresh([{ ...conditional, status: "fired" }]);
    expect(screen.queryByRole("button", { name: "Wake now" })).toBeNull();
    expect(trigger).toHaveAccessibleName("Check-in");
    expect(screen.getByRole("button", { name: "Check-in settings" })).toHaveFocus();
    refresh([conditional]);
    expect(screen.getByRole("button", { name: /Research/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Wake now" })).toBeNull();
  });

  it("fires only the selected condition, including conditions without issue progress", async () => {
    mount([{ ...conditional, progress: undefined }, timed]);
    fireEvent.click(await screen.findByRole("button", { name: /Research/ }));
    fireEvent.click(screen.getByRole("button", { name: "Wake now" }));
    await waitFor(() => expect(api.fireChatWakeup).toHaveBeenCalledWith("session", "Research"));
    expect(api.updateProject).not.toHaveBeenCalled();
  });

  it("changes only the timed follow-up and restores focus on back", async () => {
    mount([conditional, timed]);
    fireEvent.click(await screen.findByRole("button", { name: /Attachments/ }));
    fireEvent.click(screen.getByRole("button", { name: "Adjust timing" }));
    fireEvent.click(screen.getByRole("button", { name: "30 minutes" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
    expect(api.rescheduleChatWakeup).toHaveBeenCalledWith("session", "Attachments", { interval_seconds: 1800 });
    expect(api.updateProject).not.toHaveBeenCalled();
    back();
    expect(screen.getByRole("button", { name: /Attachments/ })).toHaveFocus();
  });

  it("shows one-off reminders without a fictitious check interval and cancels one rule with Undo", async () => {
    const reminder = rule("Friday", { kind: "at", interval_seconds: null, fire_at: timed.expires_at });
    mount([conditional, reminder]);
    fireEvent.click(await screen.findByRole("button", { name: /Friday/ }));
    expect(screen.queryByText("Check interval")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Cancel follow-up" }));
    await waitFor(() => expect(api.cancelChatWakeup).toHaveBeenCalledWith("session", "Friday"));
    expect(api.updateProject).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(success).toHaveBeenCalledWith("Follow-up cancelled", expect.objectContaining({ description: "Friday" })),
    );
    success.mock.lastCall![1].action.onClick();
    await waitFor(() => expect(api.restoreChatWakeup).toHaveBeenCalledWith("session", "Friday"));
  });

  it("keeps an idle pause distinct from an active check-in and respects the archive lock", async () => {
    const { trigger } = mount([], { checkin_enabled: false, checkin_paused_reason: "idle_paused", archived_at: "2026-08-12" });
    expect(trigger).toHaveAccessibleName("Check-in paused");
    const toggle = await screen.findByRole("switch");
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(toggle);
    expect(api.updateProject).not.toHaveBeenCalled();
    expect(screen.getByText(projects.wakeup.archived)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Check-in settings" })).toBeNull();
  });

  it("warns on the first screen only while check-ins still go to the private chat", async () => {
    mount([], { channel_checkin: false }, { canRun: false });
    expect(await screen.findByText(projects.channel.legacyCheckin)).toBeInTheDocument();
    // The private result belongs to its owner, and so does running it.
    expect(screen.queryByTestId("project-checkin-run")).toBeNull();
    expect(screen.queryByText(projects.wakeup.description)).toBeNull();
  });

  it("moves the channel's connected-app limit to the instructions page", async () => {
    api.getProjectCheckin.mockResolvedValue({ status: "idle", instructions: "", default_instructions: "Default text" });
    mount([], { channel_checkin: true });
    await screen.findByText(projects.wakeup.description);
    expect(screen.queryByText(projects.channel.legacyCheckin)).toBeNull();
    expect(screen.queryByText(projects.channel.checkin)).toBeNull();
    await openSettings();
    fireEvent.click(await screen.findByRole("button", { name: /^Check-in instructions/ }));
    expect(screen.getByText(projects.channel.checkin)).toBeInTheDocument();
  });
});

describe("Daily check-in time", () => {
  const here = Intl.DateTimeFormat().resolvedOptions().timeZone;

  it("shows both dates in settings when quiet hours push a daily check-in to local midnight", async ({ onTestFinished }) => {
    const zone = vi.spyOn(timezones, "browserTimezone").mockReturnValue("Asia/Shanghai");
    onTestFinished(() => zone.mockRestore());
    const timezone = "America/Los_Angeles";
    api.getProjectCheckin.mockResolvedValue({ status: "idle", next_at: "2026-12-24T16:00:00Z", quiet: true });
    mount([], {
      checkin_interval_seconds: 86400,
      checkin_daily_time: { time: "07:00", timezone },
      checkin_quiet_hours: { enabled: true, start: "23:00", end: "08:00", timezone },
    });
    await screen.findByText(/^In quiet hours · next /);
    expect(screen.queryByText(/^Local /)).toBeNull();
    await openSettings();
    expect(screen.getByText(/^Next check-in Dec 24.*8:00 AM · Los Angeles$/)).toBeInTheDocument();
    expect(screen.getByText(/^Local Dec 25.*12:00 AM · Shanghai$/)).toBeInTheDocument();
  });

  it("uses the quiet-hours zone for an interval even if a daily time was saved", async () => {
    const timezone = here === "Asia/Tokyo" ? "UTC" : "Asia/Tokyo";
    api.getProjectCheckin.mockResolvedValue({ status: "idle", next_at: "2026-12-24T16:00:00Z" });
    mount([], {
      checkin_daily_time: { time: "07:00", timezone: here },
      checkin_quiet_hours: { enabled: true, start: "23:00", end: "08:00", timezone },
    });
    await openSettings();
    expect(await screen.findByText(/^Next check-in /)).toHaveTextContent(timezone === "UTC" ? "UTC" : "Tokyo");
    expect(screen.getByText(/^Local /)).toBeInTheDocument();
  });

  it("keeps one next time when the daily schedule is already local", async () => {
    api.getProjectCheckin.mockResolvedValue({ status: "idle", next_at: "2026-12-24T16:00:00Z" });
    mount([], { checkin_interval_seconds: 86400, checkin_daily_time: { time: "07:00", timezone: here } });
    await openSettings();
    expect(await screen.findByText(/^next /)).toBeInTheDocument();
    expect(screen.queryByText(/^Local /)).toBeNull();
  });

  it("starts Daily at a clock time, and keeps one that was already chosen", async () => {
    mount([]);
    await openSettings();
    expect(screen.queryByLabelText("Hour")).toBeNull();
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_interval_seconds: 86400, checkin_daily_time: { time: "10:00", timezone: here },
    }));
  });

  it("does not replace a stored time when Daily is picked again", async () => {
    mount([], { checkin_daily_time: { time: "18:30", timezone: "Asia/Tokyo" } });
    await openSettings();
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_interval_seconds: 86400,
    }));
  });

  it("shows the current moment of a Daily check-in without a time, and saves only a change", async () => {
    const next = new Date(2099, 0, 1, 14, 7);
    mount([], { checkin_interval_seconds: 86400, checkin_next_at: next.toISOString() });
    await openSettings();
    const hour = await screen.findByLabelText("Hour");
    expect(hour).toHaveValue("14");
    expect(screen.getByLabelText("Minute")).toHaveValue("07");
    fireEvent.keyDown(hour, { key: "Enter" });
    expect(api.updateProject).not.toHaveBeenCalled();
    fireEvent.keyDown(hour, { key: "ArrowUp" });
    expect(api.updateProject).not.toHaveBeenCalled();
    fireEvent.keyDown(hour, { key: "Enter" });
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", {
      expected_lead_agent_id: "lead",
      checkin_interval_seconds: 86400, checkin_daily_time: { time: "15:07", timezone: here },
    }));
  });
});

describe("Check-in instructions", () => {
  const status = { status: "idle", instructions: "", default_instructions: "Default text" };
  const row = () => screen.findByRole("button", { name: /^Check-in instructions/ });
  const field = () => screen.getByRole("textbox", { name: "Check-in instructions" });
  const open = async (current: string) => {
    if (!screen.queryByRole("tab", { name: "Daily" })) await openSettings();
    await waitFor(async () => expect(await row()).toHaveAccessibleName(`Check-in instructions${current}`));
    fireEvent.click(await row());
  };

  it("starts the public editor from defaults even when the owner has private instructions", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...status, instructions: "Private instructions" });
    mount([], { channel_checkin: false });
    await open("Default");
    expect(field()).toHaveValue("Default text");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("saves the text once it differs, then returns to its row", async () => {
    api.getProjectCheckin.mockResolvedValue(status);
    mount([], { checkin_enabled: false });
    await open("Default");
    expect(field()).toHaveValue("Default text");
    const save = screen.getByRole("button", { name: "Save" });
    const restore = screen.getByRole("button", { name: "Restore default" });
    expect(save).toBeDisabled();
    expect(restore).toBeDisabled();
    fireEvent.change(field(), { target: { value: " Default text\n" } });
    expect(save).toBeDisabled();
    fireEvent.change(field(), { target: { value: "Only blocked issues.\n" } });
    api.getProjectCheckin.mockResolvedValue({ ...status, instructions: "Only blocked issues." });
    fireEvent.click(save);
    await waitFor(async () => expect(await row()).toHaveAccessibleName("Check-in instructionsCustom"));
    expect(await row()).toHaveFocus();
    expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", { expected_lead_agent_id: "lead", checkin_instructions: "Only blocked issues." });
  });

  it("restores the default only after saving", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...status, instructions: "Mine" });
    mount([]);
    await open("Custom");
    fireEvent.click(screen.getByRole("button", { name: "Restore default" }));
    expect(field()).toHaveValue("Default text");
    expect(api.updateProject).not.toHaveBeenCalled();
    api.getProjectCheckin.mockResolvedValue(status);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", { expected_lead_agent_id: "lead", checkin_instructions: null }));
    await waitFor(async () => expect(await row()).toHaveAccessibleName("Check-in instructionsDefault"));
  });

  it("keeps an unsaved text when the popover closes or the save fails", async () => {
    api.getProjectCheckin.mockResolvedValue(status);
    const { trigger } = mount([]);
    await open("Default");
    fireEvent.change(field(), { target: { value: "Half written" } });
    fireEvent.click(trigger);
    await waitFor(() => expect(trigger).toHaveAttribute("aria-expanded", "false"));
    fireEvent.click(trigger);
    await open("Not saved");
    expect(field()).toHaveValue("Half written");
    api.updateProject.mockRejectedValueOnce(new Error("offline"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(error).toHaveBeenCalledWith(projects.wakeup.update_failed));
    expect(field()).toHaveValue("Half written");
  });

  it("is not offered by a server that cannot store it", async () => {
    mount([]);
    await waitFor(() => expect(screen.getByTestId("project-checkin-run")).toBeEnabled());
    await openSettings();
    expect(screen.queryByRole("button", { name: /^Check-in instructions/ })).toBeNull();
  });
});

describe("Manual project check-ins", () => {
  const started = { status: "running", manual: true, at: new Date().toISOString() };

  it("runs once while automatic check-ins are paused and picks up the result on reopen", async () => {
    const { trigger } = mount([conditional], { checkin_enabled: false, checkin_paused_reason: "idle_paused" });
    const button = await screen.findByTestId("project-checkin-run");
    await waitFor(() => expect(button).toBeEnabled());
    api.runProjectCheckin.mockResolvedValueOnce(started);
    api.getProjectCheckin.mockResolvedValue(started);
    fireEvent.click(button);
    await screen.findByText("Running...");
    expect(button).toBeDisabled();
    fireEvent.click(button);
    expect(api.runProjectCheckin).toHaveBeenCalledTimes(1);
    expect(api.runProjectCheckin).toHaveBeenCalledWith("project");
    expect(api.updateProject).not.toHaveBeenCalled();
    expect(api.fireChatWakeup).not.toHaveBeenCalled();
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.queryByTestId("project-checkin-run")).toBeNull());
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "silent" });
    fireEvent.click(trigger);
    await screen.findByText(/Manual .*No report needed/);
    expect(screen.getByRole("switch")).not.toBeChecked();
    expect(screen.getByText(projects.wakeup.idle)).toBeInTheDocument();
    expect(api.runProjectCheckin).toHaveBeenCalledTimes(1);
  });

  it("verifies a stale schedule before showing overdue and preserves the warning after success", async () => {
    const old = new Date(0).toISOString();
    api.getProjectCheckin.mockResolvedValue({ status: "idle", next_at: new Date(Date.now() + 60_000).toISOString() });
    mount([], { checkin_next_at: old });
    await waitFor(() => expect(screen.getByTestId("project-checkin-run")).toBeEnabled());
    expect(screen.queryByText(projects.wakeup.overdue)).toBeNull();
    api.runProjectCheckin.mockResolvedValue({ ...started, next_at: old, overdue: true });
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "silent", next_at: old, overdue: true });
    fireEvent.click(screen.getByTestId("project-checkin-run"));
    await screen.findByText(/Manual .*No report needed/);
    expect(screen.getByText(projects.wakeup.overdue)).toBeInTheDocument();
  });

  it("reflects a scheduled run in progress without requesting another", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...started, manual: false });
    mount([]);
    await screen.findByText(/Started /);
    expect(screen.getByTestId("project-checkin-run")).toBeDisabled();
    expect(api.runProjectCheckin).not.toHaveBeenCalled();
  });

  it.each([
    ["chat_busy", projects.wakeup.busy],
    ["lead_offline", projects.wakeup.offline],
  ])("explains %s and retries only on request", async (code, message) => {
    api.runProjectCheckin.mockRejectedValueOnce(new ApiError(code, 409, "Conflict", { code }));
    mount([]);
    const button = await screen.findByTestId("project-checkin-run");
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    await screen.findByText(message);
    expect(button).toHaveTextContent("Retry");
    expect(api.runProjectCheckin).toHaveBeenCalledTimes(1);
    api.runProjectCheckin.mockResolvedValueOnce(started);
    api.getProjectCheckin.mockResolvedValue(started);
    fireEvent.click(button);
    await screen.findByText("Running...");
    expect(api.runProjectCheckin).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["chat_busy", projects.wakeup.busy],
    ["lead_offline", projects.wakeup.offline],
  ])("replaces %s with a later check-in without reopening the panel", async (code, message) => {
    if (code === "lead_offline") {
      api.getProjectCheckin.mockResolvedValue({ ...started, status: "silent", at: "2026-01-01T00:00:00Z" });
    }
    api.runProjectCheckin.mockRejectedValueOnce(new ApiError(code, 409, "Conflict", { code }));
    const { client } = mount([]);
    const button = await screen.findByTestId("project-checkin-run");
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    await screen.findByText(message);
    await client.invalidateQueries();
    expect(screen.getByText(message)).toBeInTheDocument();

    // A fast run in another window may finish between two polls.
    if (code === "chat_busy") {
      api.getProjectCheckin.mockResolvedValue(started);
      await client.invalidateQueries();
      await screen.findByText("Running...");
    }
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "reported", message_id: "reply", brief: "New brief" });
    await client.invalidateQueries();
    fireEvent.click(await screen.findByText("View brief"));
    expect(await screen.findByText("New brief")).toBeInTheDocument();
    expect(screen.queryByText(message)).toBeNull();
    expect(api.runProjectCheckin).toHaveBeenCalledTimes(1);
  });

  it("shows the saved brief even with automatic check-ins off", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "reported", message_id: "reply", brief: "Choose a release." });
    mount([], { checkin_enabled: false });
    fireEvent.click(await screen.findByText("View brief"));
    expect(await screen.findByText("Choose a release.")).toBeInTheDocument();
    expect(api.runProjectCheckin).not.toHaveBeenCalled();
  });

  it("keeps an open brief when the next check-in starts", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "reported", message_id: "reply", brief: "Check permissions." });
    const { client } = mount([]);
    fireEvent.click(await screen.findByText("View brief"));
    expect(await screen.findByText("Check permissions.")).toBeInTheDocument();
    api.getProjectCheckin.mockResolvedValue(started);
    await act(() => client.invalidateQueries());
    expect(screen.getByText("Check permissions.")).toBeInTheDocument();
    back();
    expect(await screen.findByText("Running...")).toBeInTheDocument();
  });

  it.each([
    ["skipped_offline", projects.wakeup.offline, "Retry"],
    ["skipped_no_change", /^Last .* · No changes$/, "Run now"],
  ])("reports a scheduled check-in that was %s", async (outcome, text, action) => {
    api.getProjectCheckin.mockResolvedValue({ ...started, manual: false, status: "silent" });
    mount([], { checkin_last_outcome: outcome, checkin_last_checked_at: new Date().toISOString() });
    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(screen.getByTestId("project-checkin-run")).toHaveTextContent(action);
  });

  it("hides the action after loss of permission", async () => {
    api.getProjectCheckin.mockRejectedValue(new ApiError("Forbidden", 403, "Forbidden"));
    mount([]);
    await screen.findByText("Every 4 hr · You can’t change this");
    expect(screen.queryByTestId("project-checkin-run")).toBeNull();
    expect(screen.queryByRole("button", { name: "Check-in settings" })).toBeNull();
    expect(screen.getByRole("switch")).toHaveAttribute("aria-disabled", "true");
    expect(api.runProjectCheckin).not.toHaveBeenCalled();
  });
});
