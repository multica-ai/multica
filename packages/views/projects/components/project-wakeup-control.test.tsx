import { createRef } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatWakeup, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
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

function mount(wakeups: ChatWakeup[], overrides: Partial<Project> = {}) {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  const anchor = createRef<HTMLElement>();
  const arrange = vi.fn();
  const ui = (rules: ChatWakeup[]) => (
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { autopilots, projects, chat, common, issues, inbox } }}>
        <header ref={anchor}>
          <ProjectWakeupControl
            anchor={anchor}
            sessionId="session"
            project={{ ...project, ...overrides }}
            wakeups={rules}
            onArrange={arrange}
          />
        </header>
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(ui(wakeups));
  const trigger = screen.getByTestId("project-wakeup-trigger");
  fireEvent.click(trigger);
  return { client, trigger, arrange, refresh: (rules: ChatWakeup[]) => view.rerender(ui(rules)) };
}

beforeEach(() => {
  vi.clearAllMocks();
  api.getProjectCheckin.mockResolvedValue({ status: "idle" });
});

describe("Project wakeups", () => {
  it("opts into one local overnight window without resending the cadence", async () => {
    mount([]);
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
    expect(await screen.findByText("Quiet hours active")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run now" })).toBeEnabled();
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

  it("keeps an empty entry and returns to the composer without scheduling anything", async () => {
    const { trigger, arrange } = mount([], { checkin_enabled: false });
    expect(trigger).toHaveAccessibleName("Wakeups");
    fireEvent.click(await screen.findByRole("button", { name: "Arrange in chat" }));
    expect(arrange).toHaveBeenCalledOnce();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(api.updateProject).not.toHaveBeenCalled();
  });

  it("shows only the project cadence when all follow-ups ended, and keeps failed reports retryable", async () => {
    const { trigger } = mount([failed, rule("Cancelled", { status: "cancelled" })]);
    expect(trigger).toHaveAccessibleName("Wakeups · Check-in every 4 hr");
    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() => expect(api.retryChatWakeup).toHaveBeenCalledWith("session", "Export"));
  });

  it("does not count issues, ended rules or check-ins and preserves the cadence when turning off", async () => {
    const { trigger } = mount([conditional, timed, failed]);
    expect(trigger).toHaveAccessibleName("Wakeups · 2 follow-ups · Check-in every 4 hr");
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
    fireEvent.click(await screen.findByRole("tab", { name: "30 min" }));
    await waitFor(() => expect(error).toHaveBeenCalledWith(projects.wakeup.update_failed));
    expect(api.updateProject).toHaveBeenCalledWith("project", { expected_lead_agent_id: "lead", checkin_enabled: true, checkin_interval_seconds: 1800 });
    expect(api.rescheduleChatWakeup).not.toHaveBeenCalled();
  });

  it("follows the current issue progress and returns home when a selected rule ends elsewhere", async () => {
    const { trigger, refresh } = mount([conditional], { checkin_enabled: false });
    expect(trigger).toHaveAccessibleName("Wakeups · 1 follow-up");
    fireEvent.click(await screen.findByRole("button", { name: /Research/ }));
    expect(screen.getAllByText(/^(Mockups|Copy)$/).map((node) => node.textContent)).toEqual(["Mockups", "Copy"]);
    refresh([{ ...conditional, progress: { ready: 2, total: 2, items: [] } }]);
    expect(screen.getByRole("progressbar")).toHaveAccessibleName("2/2 ready");
    refresh([{ ...conditional, status: "fired" }]);
    expect(screen.queryByRole("button", { name: "Wake now" })).toBeNull();
    expect(trigger).toHaveAccessibleName("Wakeups");
    expect(screen.getByRole("button", { name: "Arrange in chat" })).toHaveFocus();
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
    fireEvent.click(screen.getByRole("button", { name: "Wakeups" }));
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
    expect(trigger).toHaveAccessibleName("Wakeups · Check-in paused");
    const toggle = await screen.findByRole("switch");
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(toggle);
    expect(api.updateProject).not.toHaveBeenCalled();
    expect(screen.queryByRole("tab")).toBeNull();
  });
});

describe("Daily check-in time", () => {
  const here = Intl.DateTimeFormat().resolvedOptions().timeZone;

  it("starts Daily at a clock time, and keeps one that was already chosen", async () => {
    mount([]);
    expect(screen.queryByLabelText("Hour")).toBeNull();
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_enabled: true, checkin_interval_seconds: 86400, checkin_daily_time: { time: "10:00", timezone: here },
    }));
  });

  it("does not replace a stored time when Daily is picked again", async () => {
    mount([], { checkin_daily_time: { time: "18:30", timezone: "Asia/Tokyo" } });
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      expected_lead_agent_id: "lead",
      checkin_enabled: true, checkin_interval_seconds: 86400,
    }));
  });

  it("shows the current moment of a Daily check-in without a time, and saves only a change", async () => {
    const next = new Date(2099, 0, 1, 14, 7);
    mount([], { checkin_interval_seconds: 86400, checkin_next_at: next.toISOString() });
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
      checkin_enabled: true, checkin_interval_seconds: 86400, checkin_daily_time: { time: "15:07", timezone: here },
    }));
  });
});

describe("Check-in instructions", () => {
  const status = { status: "idle", instructions: "", default_instructions: "Default text" };
  const row = () => screen.findByRole("button", { name: /^Check-in instructions/ });
  const field = () => screen.getByRole("textbox", { name: "Check-in instructions" });
  const open = async (current: string) => {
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
    expect(screen.queryByRole("tab")).toBeNull();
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
    ["lead_offline", projects.wakeup.outcomes.skipped_offline],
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
    ["lead_offline", projects.wakeup.outcomes.skipped_offline],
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

  it("keeps the brief at its natural height with reduced motion", async ({ onTestFinished }) => {
    const { reduceMotion } = useAppearanceStore.getState();
    onTestFinished(() => { useAppearanceStore.setState({ reduceMotion }); });
    useAppearanceStore.setState({ reduceMotion: true });
    api.getProjectCheckin.mockResolvedValue({ ...started, status: "reported", message_id: "reply", brief: "Check permissions." });
    mount([]);
    fireEvent.click(await screen.findByText("View brief"));
    const content = (await screen.findByText("Check permissions.")).closest('[data-slot="collapsible-content"]');
    expect(content).toHaveClass("h-auto", "transition-none");
  });

  it("hides the action after loss of permission", async () => {
    api.getProjectCheckin.mockRejectedValue(new ApiError("Forbidden", 403, "Forbidden"));
    mount([]);
    await screen.findByText(projects.wakeup.unavailable);
    expect(screen.queryByTestId("project-checkin-run")).toBeNull();
    expect(api.runProjectCheckin).not.toHaveBeenCalled();
  });
});
