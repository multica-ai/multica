import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatMessage, ChatWakeup, Project } from "@multica/core/types";
import { createPopoverHandle } from "@multica/ui/components/ui/popover";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ChatWakeupDivider, CheckinCardContext, type CheckinCard } from "../../chat/components/chat-wakeups";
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

function mount(wakeups: ChatWakeup[], overrides: Partial<Project> = {}, conversation?: (card: CheckinCard) => ReactNode) {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  const card: CheckinCard = createPopoverHandle();
  const ui = (rules: ChatWakeup[]) => (
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { autopilots, projects, chat, common, issues, inbox } }}>
        <header>
          <ProjectWakeupControl
            card={card}
            project={{ ...project, ...overrides }}
            wakeups={rules}
          />
        </header>
        {conversation?.(card)}
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(ui(wakeups));
  const trigger = screen.getByTestId("project-wakeup-trigger");
  fireEvent.click(trigger);
  return { client, trigger, refresh: (rules: ChatWakeup[]) => view.rerender(ui(rules)) };
}

const openSettings = async () => fireEvent.click(await screen.findByRole("button", { name: "More check-in settings" }));
const back = () => fireEvent.click(screen.getByRole("button", { name: "Back" }));

beforeEach(() => {
  vi.clearAllMocks();
  api.getProjectCheckin.mockResolvedValue({ status: "idle" });
});

describe("Project wakeups", () => {
  it("keeps the short trigger text while follow-up details change", () => {
    const { trigger, refresh } = mount(["A", "B", "C", "D"].map((id) => rule(id)));
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("Check-in every 4 hr · 4 follow-ups");
    expect(trigger).toHaveAttribute("title", "Check-in every 4 hr · 4 follow-ups");

    refresh([]);
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("Check-in every 4 hr");
  });

  it("opts into one local overnight window without resending the cadence", async () => {
    mount([]);
    await openSettings();
    fireEvent.click(await screen.findByRole("switch", { name: "Quiet hours" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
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
      checkin_quiet_hours: { ...hours, start: "09:00" },
    }));
  });

  it("shows only the check-in when nothing is owed", async () => {
    const { trigger } = mount([], { checkin_enabled: false });
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("Check-in");
    expect(await screen.findByText("Off")).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "4 hr" })).toBeNull();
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

  it("does not count issues or check-ins and preserves the cadence when turning off", async () => {
    const { trigger } = mount([conditional, timed]);
    expect(trigger).toHaveAccessibleName("Check-in every 4 hr · 2 follow-ups");
    fireEvent.click(await screen.findByRole("switch", { name: "Automatic check-ins" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", { checkin_enabled: false }));
    expect(api.cancelChatWakeup).not.toHaveBeenCalled();
    expect(api.rescheduleChatWakeup).not.toHaveBeenCalled();
  });

  it("changes only the project interval and reports a failed save", async () => {
    api.updateProject.mockRejectedValueOnce(new Error("offline"));
    mount([timed]);
    fireEvent.click(await screen.findByRole("tab", { name: "30 min" }));
    await waitFor(() => expect(error).toHaveBeenCalledWith(projects.wakeup.update_failed));
    expect(api.updateProject).toHaveBeenCalledWith("project", { checkin_interval_seconds: 1800 });
    expect(api.rescheduleChatWakeup).not.toHaveBeenCalled();
  });

  it("stays usable while a change is saved, and saves the next one after it", async () => {
    let finish = () => {};
    api.updateProject.mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; }));
    const { refresh } = mount([]);
    fireEvent.click(await screen.findByRole("tab", { name: "1 hr" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledTimes(1));
    const next = screen.getByRole("tab", { name: "30 min" });
    expect(next).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(next);
    await waitFor(() => expect(next).toHaveAttribute("aria-selected", "true"));
    expect(api.updateProject).toHaveBeenCalledTimes(1);
    // A read of the older project lands before either change is saved.
    refresh([]);
    expect(next).toHaveAttribute("aria-selected", "true");
    finish();
    await waitFor(() => expect(api.updateProject).toHaveBeenLastCalledWith("project", { checkin_interval_seconds: 1800 }));
    expect(api.updateProject).toHaveBeenCalledTimes(2);
  });

  it("waits for the new next time after a save instead of showing the old one", async () => {
    const at = (hours: number) => ({ next_at: new Date(Date.now() + hours * 3_600_000).toISOString() });
    api.getProjectCheckin.mockResolvedValue(at(4));
    mount([]);
    const old = (await screen.findByText(/^next /)).textContent!;
    let read = (_: unknown) => {};
    api.getProjectCheckin.mockImplementation(() => new Promise((resolve) => { read = resolve; }));
    fireEvent.click(screen.getByRole("tab", { name: "1 hr" }));
    await waitFor(() => expect(api.getProjectCheckin).toHaveBeenCalledTimes(2));
    await act(async () => {});
    expect(screen.queryByText(old)).toBeNull();
    await act(async () => { read(at(1)); });
    expect((await screen.findByText(/^next /)).textContent).not.toBe(old);
  });

  it("prepares the schedule while check-ins are off without turning them on or forgetting the pause", async () => {
    mount([], { checkin_enabled: false, checkin_paused_reason: "idle_paused" });
    await openSettings();
    fireEvent.click(await screen.findByRole("switch", { name: "Quiet hours" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", {
      checkin_quiet_hours: expect.objectContaining({ enabled: true }),
    }));
  });

  it("follows the current issue progress and returns home when a selected rule ends elsewhere", async () => {
    const { trigger, refresh } = mount([conditional], { checkin_enabled: false });
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("1 follow-up");
    fireEvent.click(await screen.findByRole("button", { name: /Research/ }));
    expect(screen.getAllByText(/^(Mockups|Copy)$/).map((node) => node.textContent)).toEqual(["Mockups", "Copy"]);
    refresh([{ ...conditional, progress: { ready: 2, total: 2, items: [] } }]);
    expect(screen.getByRole("progressbar")).toHaveAccessibleName("2/2 ready");
    refresh([{ ...conditional, status: "fired" }]);
    expect(screen.queryByRole("button", { name: "Wake now" })).toBeNull();
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("Check-in");
    expect(screen.getByRole("button", { name: "More check-in settings" })).toHaveFocus();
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
    expect(trigger).toHaveTextContent(/^Check-in$/);
    expect(trigger).toHaveAccessibleName("Check-in paused");
    const toggle = await screen.findByRole("switch");
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(toggle);
    expect(api.updateProject).not.toHaveBeenCalled();
    expect(screen.getByText(projects.wakeup.archived)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "More check-in settings" })).toBeNull();
  });
});

describe("Opening the card from the conversation", () => {
  const divider = { id: "m", chat_session_id: "session", role: "user", content: "", task_id: "t", created_at: "2026-12-24T16:00:00Z", message_kind: "project_checkin" } as ChatMessage;

  it("opens the same card, with the same unsaved instructions", async () => {
    api.getProjectCheckin.mockResolvedValue({ status: "idle", instructions: "", default_instructions: "Default text" });
    const { trigger } = mount([], {}, (card) => (
      <CheckinCardContext value={card}><ChatWakeupDivider message={divider} wakeup={undefined} /></CheckinCardContext>
    ));
    await openSettings();
    const row = () => screen.findByRole("button", { name: /^Check-in instructions/ });
    await waitFor(async () => expect(await row()).toBeEnabled());
    fireEvent.click(await row());
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Half written" } });
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.queryByTestId("project-wakeup-panel")).toBeNull());

    const line = screen.getByRole("button", { name: /^Project check-in · / });
    fireEvent.click(line);
    expect(await screen.findAllByTestId("project-wakeup-panel")).toHaveLength(1);
    expect(line).toHaveAttribute("aria-expanded", "true");
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("tab", { name: "4 hr" })).toBeInTheDocument();
    await openSettings();
    await waitFor(async () => expect(await row()).toHaveAccessibleName("Check-in instructionsNot saved"));
  });

  it("closes when the row that opened it leaves the conversation", async () => {
    const line = (card: CheckinCard, shown: boolean) => shown && (
      <CheckinCardContext value={card}><ChatWakeupDivider message={divider} wakeup={undefined} /></CheckinCardContext>
    );
    let shown = true;
    const { trigger, refresh } = mount([], {}, (card) => line(card, shown));
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.queryByTestId("project-wakeup-panel")).toBeNull());
    fireEvent.click(screen.getByRole("button", { name: /^Project check-in · / }));
    expect(await screen.findByTestId("project-wakeup-panel")).toBeInTheDocument();
    refresh([timed]);
    expect(screen.getByTestId("project-wakeup-panel")).toBeInTheDocument();
    shown = false;
    refresh([]);
    await waitFor(() => expect(screen.queryByTestId("project-wakeup-panel")).toBeNull());
  });

  it("stays plain text where there is no card", () => {
    render(
      <I18nProvider locale="en" resources={{ en: { projects, chat } }}>
        <ChatWakeupDivider message={divider} wakeup={undefined} />
      </I18nProvider>,
    );
    expect(screen.getByText(/^Project check-in · /)).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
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
    expect(screen.queryByLabelText("Hour")).toBeNull();
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      checkin_interval_seconds: 86400, checkin_daily_time: { time: "10:00", timezone: here },
    }));
  });

  it("does not replace a stored time when Daily is picked again", async () => {
    mount([], { checkin_daily_time: { time: "18:30", timezone: "Asia/Tokyo" } });
    fireEvent.click(await screen.findByRole("tab", { name: "Daily" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledWith("project", {
      checkin_interval_seconds: 86400,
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
      checkin_interval_seconds: 86400, checkin_daily_time: { time: "15:07", timezone: here },
    }));
  });
});

describe("Check-in instructions", () => {
  const status = { status: "idle", instructions: "", default_instructions: "Default text" };
  const row = () => screen.findByRole("button", { name: /^Check-in instructions/ });
  const field = () => screen.getByRole("textbox", { name: "Check-in instructions" });
  const open = async (current: string) => {
    if (screen.queryByRole("button", { name: "More check-in settings" })) await openSettings();
    await waitFor(async () => expect(await row()).toHaveAccessibleName(`Check-in instructions${current}`));
    fireEvent.click(await row());
  };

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
    expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", { checkin_instructions: "Only blocked issues." });
  });

  it("restores the default only after saving", async () => {
    api.getProjectCheckin.mockResolvedValue({ ...status, instructions: "Mine" });
    mount([]);
    await open("Custom");
    expect(field()).toHaveValue("Mine");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Restore default" }));
    expect(field()).toHaveValue("Default text");
    expect(api.updateProject).not.toHaveBeenCalled();
    api.getProjectCheckin.mockResolvedValue(status);
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.updateProject).toHaveBeenCalledExactlyOnceWith("project", { checkin_instructions: null }));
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
    expect(screen.queryByRole("button", { name: "More check-in settings" })).toBeNull();
    expect(screen.getByRole("switch")).toHaveAttribute("aria-disabled", "true");
    expect(api.runProjectCheckin).not.toHaveBeenCalled();
  });
});
