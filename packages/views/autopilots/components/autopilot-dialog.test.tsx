import { useImperativeHandle, useRef, useState } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { AutopilotExecutionMode, AutopilotTrigger } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const flushRunbook = vi.hoisted(() => vi.fn<() => string | null>(() => null));
const mockCreateAutopilot = vi.hoisted(() => vi.fn());
const mockUpdateAutopilot = vi.hoisted(() => vi.fn());
const mockCreateTrigger = vi.hoisted(() => vi.fn());
const mockUpdateTrigger = vi.hoisted(() => vi.fn());
const mockProjects = vi.hoisted(() => ({
  current: [{ id: "proj-1", title: "Fleet", icon: null }] as Array<{
    id: string;
    title: string;
    icon: null;
  }>,
}));
const mockV1Enabled = vi.hoisted(() => ({ current: false }));

vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: mockV1Enabled.current }),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (state: { user: { id: string; chinese_holiday_calendar: boolean } }) => unknown) =>
      selector({ user: { id: "user-test", chinese_holiday_calendar: true } }),
    { getState: () => ({ user: { id: "user-test", chinese_holiday_calendar: true } }) },
  ),
}));
vi.mock("@multica/core/paths", () => ({ useCurrentWorkspace: () => ({ name: "Acme" }) }));

vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: (wsId: string) => ({
    queryKey: ["agents", wsId],
    queryFn: async () => [
      {
        id: "agent-1",
        name: "Scout",
        description: "Researches things",
        archived_at: null,
        runtime_id: "runtime-1",
      },
    ],
  }),
  agentNameListOptions: (wsId: string) => ({
    queryKey: ["agent-names", wsId],
    queryFn: async () => [],
  }),
  squadListOptions: (wsId: string) => ({
    queryKey: ["squads", wsId],
    queryFn: async () => [],
  }),
  memberListOptions: (wsId: string) => ({
    queryKey: ["members", wsId],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: (wsId: string) => ({
    queryKey: ["projects", wsId],
    queryFn: async () => mockProjects.current,
  }),
}));

vi.mock("@multica/core/autopilots/queries", () => ({
  cronPreviewOptions: (wsId: string, expr: string, tz: string) => ({
    queryKey: ["cron-preview", wsId, expr, tz],
    queryFn: async () => ({ next_runs: ["2126-07-14T01:00:00Z"] }),
    retry: false,
  }),
  holidayCalendarStatusOptions: (wsId: string, options?: { enabled?: boolean }) => ({
    queryKey: ["autopilots", wsId, "holiday-calendar"],
    queryFn: async () => ({ status: "ok", coverage_end: "2126-12-31" }),
    enabled: options?.enabled ?? true,
    retry: false,
  }),
}));

vi.mock("@multica/core/autopilots/mutations", () => ({
  useCreateAutopilot: () => ({ mutateAsync: mockCreateAutopilot }),
  useCreateAutopilotTrigger: () => ({ mutateAsync: mockCreateTrigger }),
  useUpdateAutopilot: () => ({ mutateAsync: mockUpdateAutopilot }),
  useUpdateAutopilotTrigger: () => ({ mutateAsync: mockUpdateTrigger }),
  useGrantAutopilotAccess: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useRevokeAutopilotAccess: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

vi.mock("../../editor", () => ({
  TitleEditor: ({ ref, defaultValue, placeholder, onChange, onSubmit }: any) => {
    const [value, setValue] = useState(defaultValue ?? "");
    const inputRef = useRef<HTMLInputElement>(null);
    useImperativeHandle(ref, () => ({
      getText: () => value,
      focus: () => inputRef.current?.focus(),
      focusAtCoords: () => inputRef.current?.focus(),
    }));
    return (
      <input
        ref={inputRef}
        aria-label="title"
        value={value}
        placeholder={placeholder}
        onChange={(e) => {
          setValue(e.target.value);
          onChange?.(e.target.value);
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter") onSubmit?.();
        }}
      />
    );
  },
  ContentEditor: function Runbook({ ref, defaultValue, placeholder, onUpdate }: any) {
    useImperativeHandle(ref, () => ({ flushPendingUpdate: flushRunbook }));
    return (
      <textarea
        aria-label="runbook"
        defaultValue={defaultValue}
        placeholder={placeholder}
        onChange={(e) => onUpdate?.(e.target.value)}
      />
    );
  },
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span data-testid="actor-avatar">{actorId}</span>,
}));

vi.mock("./subscriber-multi-select", () => ({
  SubscriberMultiSelect: ({ onChange }: { onChange: (ids: string[]) => void }) => (
    <button type="button" onClick={() => onChange([])}>
      clear subscribers
    </button>
  ),
}));

vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({
    triggerRender,
    onUpdate,
  }: {
    triggerRender: React.ReactElement;
    onUpdate: (updates: { project_id: string | null }) => void;
  }) => (
    <div>
      {triggerRender}
      <button type="button" onClick={() => onUpdate({ project_id: "proj-1" })}>
        pick Fleet
      </button>
    </div>
  ),
}));

vi.mock("./pickers/timezone-picker", () => ({
  TimezonePicker: ({ value }: { value: string }) => <div data-testid="timezone-picker">{value}</div>,
}));

import { AutopilotDialog, type AutopilotInitial } from "./autopilot-dialog";

const AUTOPILOT_ID = "ap-1";
const saveButton = () => screen.getByRole("button", { name: "Save" });
const addScheduleButton = () => screen.getByRole("button", { name: "Add schedule" });

function trigger(overrides: Partial<AutopilotTrigger> = {}): AutopilotTrigger {
  return {
    id: "trg-1",
    autopilot_id: AUTOPILOT_ID,
    kind: "schedule",
    enabled: true,
    cron_expression: "TZ=Asia/Shanghai 30 8 * * *",
    timezone: "Asia/Shanghai",
    next_run_at: null,
    webhook_token: null,
    label: null,
    last_fired_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

// Regression cover for MUL-6681 (GH #7550): project binding for run_only & edit flows.
describe("AutopilotDialog project section", () => {
  function renderEditDialog(
    mode: AutopilotExecutionMode,
    projectId: string | null,
    saved: Partial<AutopilotInitial> = {},
  ) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const dialog = (overrides: Partial<AutopilotInitial>) => (
      <QueryClientProvider client={qc}>
        <AutopilotDialog
          mode="edit"
          open
          onOpenChange={vi.fn()}
          autopilotId={AUTOPILOT_ID}
          initial={{
            title: "Push fleet repo to GitHub",
            description: "",
            project_id: projectId,
            assignee_type: "agent",
            assignee_id: "agent-1",
            execution_mode: mode,
            subscriber_user_ids: [],
            ...overrides,
          }}
          triggers={[]}
          collaborators={[]}
          canManageAccess={false}
        />
      </QueryClientProvider>
    );
    const view = renderWithI18n(dialog(saved));
    // Another session saved the autopilot while this dialog was open.
    return { changeElsewhere: (next: Partial<AutopilotInitial>) => view.rerender(dialog(next)) };
  }

  function renderCreateDialog() {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return renderWithI18n(
      <QueryClientProvider client={qc}>
        <AutopilotDialog
          mode="create"
          open
          onOpenChange={vi.fn()}
          initial={{
            assignee_type: "agent",
            assignee_id: "agent-1",
            execution_mode: "run_only",
          }}
        />
      </QueryClientProvider>,
    );
  }

  beforeEach(() => {
    mockProjects.current = [{ id: "proj-1", title: "Fleet", icon: null }];
    flushRunbook.mockReset().mockReturnValue(null);
    mockCreateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset();
  });

  it.each(["Review only", ""])("saves a pending runbook edit (%j)", async (text) => {
    renderEditDialog("run_only", null, { description: "Original" });
    flushRunbook.mockReturnValueOnce(text);
    await userEvent.click(saveButton());
    await waitFor(() =>
      expect(mockUpdateAutopilot).toHaveBeenCalledWith({
        id: AUTOPILOT_ID,
        description: text || null,
      }),
    );
  });

  it("retains the flushed runbook when retrying a failed save", async () => {
    renderEditDialog("run_only", null, { description: "Original" });
    mockUpdateAutopilot.mockRejectedValueOnce(new Error("offline"));
    flushRunbook.mockReturnValueOnce("Review only");
    await userEvent.click(saveButton());
    await waitFor(() => expect(saveButton()).toBeEnabled());
    await userEvent.click(saveButton());
    await waitFor(() =>
      expect(mockUpdateAutopilot).toHaveBeenNthCalledWith(2, {
        id: AUTOPILOT_ID,
        description: "Review only",
      }),
    );
  });

  it("includes a paste immediately before creating an autopilot", async () => {
    renderCreateDialog();
    await userEvent.type(screen.getByLabelText("title"), "Review changes");
    flushRunbook.mockReturnValueOnce("Review only");
    await userEvent.click(screen.getByRole("button", { name: "Create autopilot" }));
    await waitFor(() =>
      expect(mockCreateAutopilot).toHaveBeenCalledWith(
        expect.objectContaining({ description: "Review only" }),
      ),
    );
  });

  it("offers the project picker to a run_only autopilot", async () => {
    renderEditDialog("run_only", "proj-1");

    expect(screen.getByText("Project")).toBeInTheDocument();
    // The bound project reads back instead of the empty-state label.
    expect(await screen.findByText("Fleet")).toBeInTheDocument();
    expect(screen.queryByText("No project")).not.toBeInTheDocument();
  });

  it("says the project also decides where runs execute", () => {
    renderEditDialog("run_only", null);

    expect(
      screen.getByText("Also sets where runs execute — the project's repository or local directory"),
    ).toBeInTheDocument();
  });

  it("keeps a run_only autopilot's project on save instead of clearing it", async () => {
    const user = userEvent.setup();
    renderEditDialog("run_only", "proj-1");

    await user.type(screen.getByLabelText("title"), " v2");
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateAutopilot.mock.calls[0]?.[0]).toEqual({
      id: AUTOPILOT_ID,
      title: "Push fleet repo to GitHub v2",
    });
  });

  it("keeps a create_issue autopilot's project on save", async () => {
    const user = userEvent.setup();
    renderEditDialog("create_issue", "proj-1");

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateAutopilot.mock.calls[0]?.[0]).toEqual({ id: AUTOPILOT_ID });
  });

  it("keeps fields saved elsewhere while the dialog was open", async () => {
    const user = userEvent.setup();
    const { changeElsewhere } = renderEditDialog("create_issue", null);

    await user.type(screen.getByLabelText("title"), " v2");
    changeElsewhere({
      description: "New runbook",
      project_id: "proj-1",
      assignee_type: "squad",
      assignee_id: "squad-1",
      execution_mode: "run_only",
      subscriber_user_ids: ["user-2"],
    });
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateAutopilot.mock.calls[0]?.[0]).toEqual({
      id: AUTOPILOT_ID,
      title: "Push fleet repo to GitHub v2",
    });
  });

  it("sends every field the user changed", async () => {
    const user = userEvent.setup();
    renderEditDialog("create_issue", null, { subscriber_user_ids: ["user-1"] });

    await user.type(screen.getByLabelText("runbook"), "Steps");
    await user.click(screen.getByRole("button", { name: "pick Fleet" }));
    await user.click(screen.getByRole("button", { name: "clear subscribers" }));
    await user.click(screen.getByRole("button", { name: /Run only/ }));
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateAutopilot.mock.calls[0]?.[0]).toEqual({
      id: AUTOPILOT_ID,
      description: "Steps",
      project_id: "proj-1",
      execution_mode: "run_only",
      subscribers: [],
    });
  });

  it("binds a project chosen while creating a run_only autopilot", async () => {
    const user = userEvent.setup();
    renderCreateDialog();

    await user.type(screen.getByLabelText("title"), "Push fleet repo to GitHub");
    await user.click(screen.getByRole("button", { name: "pick Fleet" }));
    await user.click(screen.getByRole("button", { name: "Create autopilot" }));

    await waitFor(() => expect(mockCreateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockCreateAutopilot.mock.calls[0]?.[0]).toMatchObject({
      execution_mode: "run_only",
      project_id: "proj-1",
    });
  });
});

function renderScheduleEditDialog(triggers: AutopilotTrigger[], onOpenChange = vi.fn()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <AutopilotDialog
        mode="edit"
        open
        onOpenChange={onOpenChange}
        autopilotId={AUTOPILOT_ID}
        initial={{
          title: "Issue title sweep",
          description: "",
          project_id: null,
          assignee_type: "agent",
          assignee_id: "agent-1",
          execution_mode: "run_only",
          subscriber_user_ids: [],
        }}
        triggers={triggers}
        collaborators={[]}
        canManageAccess={false}
      />
    </QueryClientProvider>,
  );
}

// Regression cover for MUL-5649: schedule panel on manual-only autopilots.
describe("AutopilotDialog schedule section on an autopilot with no schedule", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("says the autopilot has no schedule instead of showing a fabricated one", () => {
    renderScheduleEditDialog([]);

    expect(
      screen.getByText("No schedule — this autopilot only runs when triggered manually."),
    ).toBeInTheDocument();
    expect(addScheduleButton()).toBeInTheDocument();
    expect(screen.queryByTestId("timezone-picker")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Once saved, runs automatically until paused."),
    ).not.toBeInTheDocument();
  });

  it("restores the auto-run hint once a schedule is added", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([]);

    await user.click(addScheduleButton());

    expect(
      await screen.findByText("Once saved, runs automatically until paused."),
    ).toBeInTheDocument();
  });

  it("writes the schedule on save even when the user keeps the default 09:00", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([]);

    await user.click(addScheduleButton());
    expect(await screen.findByTestId("timezone-picker")).toBeInTheDocument();

    await user.click(saveButton());

    await waitFor(() => expect(mockCreateTrigger).toHaveBeenCalledTimes(1));
    expect(mockCreateTrigger.mock.calls[0]?.[0]).toMatchObject({
      autopilotId: AUTOPILOT_ID,
      kind: "schedule",
    });
    expect(mockCreateTrigger.mock.calls[0]?.[0].cron_expression).toMatch(/(^|\s)0 9 \* \* \*$/);
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("leaves the autopilot manual when the user only edits other fields", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([]);

    await user.type(screen.getByLabelText("title"), " v2");
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockCreateTrigger).not.toHaveBeenCalled();
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("never patches a cron into a non-schedule trigger", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ kind: "api", cron_expression: null, timezone: null })]);

    await user.click(addScheduleButton());
    await user.click(saveButton());

    await waitFor(() => expect(mockCreateTrigger).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });
});

describe("AutopilotDialog schedule section on an autopilot that has one", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("shows the stored schedule, not the empty state", () => {
    renderScheduleEditDialog([trigger()]);

    expect(screen.queryByRole("button", { name: "Add schedule" })).not.toBeInTheDocument();
    expect(screen.getByTestId("timezone-picker")).toHaveTextContent("Asia/Shanghai");
  });

  it("does not rewrite a schedule the user never changed", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger()]);

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });
});

describe("calendar persistence", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("hydrates a holiday trigger without silently changing it to daily", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ calendar: "holiday" })]);
    expect(screen.getByText("Runs only on statutory holidays and holiday breaks; skips adjusted working weekends.")).toBeInTheDocument();
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("clears holiday identity when switched to daily even though cron is unchanged", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ calendar: "holiday" })]);
    await user.click(screen.getByLabelText("Day pattern"));
    await user.click(await screen.findByRole("option", { name: "Every day" }));
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledWith(expect.objectContaining({ calendar: "none" })));
  });

  it("sets holiday identity on an existing daily trigger despite identical cron", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ calendar: "none" })]);
    await user.click(screen.getByLabelText("Day pattern"));
    await user.click(await screen.findByRole("option", { name: /Holidays.*runs only/ }));
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledWith(expect.objectContaining({ calendar: "holiday" })));
  });
});

describe("weekly exclusion persistence", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("saves checkbox-only edits with both explicit flags and no timezone prefix", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ cron_expression: "0 9 * * 1,5" })]);
    await user.click(screen.getByRole("checkbox", { name: /^Exclude holidays/ }));
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledWith(expect.objectContaining({
      cron_expression: "0 9 * * 1,5", calendar: "none", exclude_holidays: true, exclude_swap_workdays: false,
    })));
  });

  it("reads flags back and explicitly clears both when leaving weekly", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ cron_expression: "0 9 * * 0", exclude_holidays: true, exclude_swap_workdays: true })]);
    expect(screen.getByRole("checkbox", { name: /^Exclude holidays/ })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: /^Exclude adjusted workdays/ })).toBeChecked();
    expect(screen.getByRole("button", { name: "click to edit" })).toBeDisabled();
    await user.click(screen.getByLabelText("Day pattern"));
    await user.click(await screen.findByRole("option", { name: "Every day" }));
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledWith(expect.objectContaining({
      exclude_holidays: false, exclude_swap_workdays: false,
    })));
  });

  it("does not rewrite a stored excluded schedule when only the title changes", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([trigger({ cron_expression: "0 9 * * 0", exclude_swap_workdays: true })]);
    await user.type(screen.getByLabelText("title"), " v2");
    await user.click(saveButton());
    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });
});

it("keeps the weekly draft open when its PATCH fails and retries the same trigger", async () => {
  mockProjects.current = [];
  flushRunbook.mockReset().mockReturnValue(null);
  mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
  mockUpdateTrigger.mockReset().mockRejectedValueOnce(new Error("Temporary failure")).mockResolvedValue({ id: "trg-1" });
  const close = vi.fn();
  const user = userEvent.setup();
  renderScheduleEditDialog([trigger({ cron_expression: "0 9 * * 0" })], close);
  await user.click(screen.getByRole("checkbox", { name: /^Exclude adjusted workdays/ }));
  await user.click(saveButton());
  await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledTimes(1));
  expect(close).not.toHaveBeenCalled();
  expect(screen.getByRole("checkbox", { name: /^Exclude adjusted workdays/ })).toBeChecked();
  await user.click(saveButton());
  await waitFor(() => expect(close).toHaveBeenCalledWith(false));
  expect(mockUpdateTrigger).toHaveBeenCalledTimes(2);
});

// Regression cover for MUL-7478: editing schedule alongside webhook triggers.
describe("AutopilotDialog schedule section on an autopilot with several triggers", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-sched" });
  });

  it("edits the one schedule of an autopilot that also has a webhook", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([
      trigger({ id: "trg-sched" }),
      trigger({ id: "trg-hook", kind: "webhook", cron_expression: null, timezone: null }),
    ]);

    expect(screen.getByTestId("timezone-picker")).toHaveTextContent("Asia/Shanghai");
    expect(screen.queryByText(/Close this dialog/)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "At an interval" }));
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger.mock.calls[0]?.[0]).toMatchObject({
      autopilotId: AUTOPILOT_ID,
      triggerId: "trg-sched",
    });
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });

  it("states which schedules to go and edit instead of showing the first of them", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([
      trigger({ id: "trg-morning" }),
      trigger({ id: "trg-evening", cron_expression: "TZ=Asia/Shanghai 0 18 * * *" }),
    ]);

    expect(
      screen.getByText(
        "This autopilot has 2 schedules. Close this dialog and edit each one under Triggers below.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("timezone-picker")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "At an interval" })).not.toBeInTheDocument();

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });
});

describe("AutopilotDialog webhook section", () => {
  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-hook" });
  });

  const webhook = (overrides: Partial<AutopilotTrigger> = {}) =>
    trigger({
      id: "trg-hook",
      kind: "webhook",
      cron_expression: null,
      timezone: null,
      webhook_token: "tok-1",
      event_filters: [{ event: "pull_request" }],
      ...overrides,
    });

  it("reads the filters back and edits them in the webhook's own dialog", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([webhook(), trigger({ id: "trg-sched" })]);

    expect(screen.getByTitle("pull_request")).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Event" })).not.toBeInTheDocument();
    expect(
      screen.getByText("Event filters save immediately — clicking Cancel here won't undo them."),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Edit filters" }));
    const filters = await screen.findByRole("dialog", { name: "Edit webhook" });
    await user.click(within(filters).getByRole("button", { name: "Remove rule" }));
    await user.click(within(filters).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger.mock.calls[0]?.[0]).toEqual({
      autopilotId: AUTOPILOT_ID,
      triggerId: "trg-hook",
      event_filters: [],
    });
  });

  it("leaves the filters alone when the autopilot itself is saved", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([webhook()]);

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("sends the reader to the trigger rows instead of editing the first of several webhooks", async () => {
    const user = userEvent.setup();
    renderScheduleEditDialog([webhook(), webhook({ id: "trg-hook-2", webhook_token: "tok-2" })]);

    expect(
      screen.getByText(
        "This autopilot has more than one webhook. Close this dialog and edit each one under Triggers below.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit filters" })).not.toBeInTheDocument();

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });
});

describe("AutopilotDialog required-field feedback", () => {
  function renderCreateDialog() {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return renderWithI18n(
      <QueryClientProvider client={qc}>
        <AutopilotDialog mode="create" open onOpenChange={vi.fn()} />
      </QueryClientProvider>,
    );
  }

  const createButton = () => screen.getByRole("button", { name: "Create autopilot" });
  const assigneeTrigger = () => screen.getByRole("button", { name: /Select agent or squad/ });

  beforeEach(() => {
    mockProjects.current = [];
    flushRunbook.mockReset().mockReturnValue(null);
    mockCreateAutopilot.mockReset();
    mockCreateTrigger.mockReset();
  });

  it("leaves the create button fully live while required fields are empty", () => {
    renderCreateDialog();
    expect(createButton()).not.toBeDisabled();
    expect(createButton()).not.toHaveAttribute("aria-disabled");
  });

  it("names the missing title on a blocked submit instead of doing nothing", async () => {
    const user = userEvent.setup();
    renderCreateDialog();

    expect(screen.queryByText("Enter a name for this autopilot.")).not.toBeInTheDocument();
    await user.click(createButton());

    expect(await screen.findByText("Enter a name for this autopilot.")).toBeInTheDocument();
    expect(mockCreateAutopilot).not.toHaveBeenCalled();
  });

  it("names the missing assignee once the title is filled, and marks the picker invalid", async () => {
    const user = userEvent.setup();
    renderCreateDialog();

    await user.type(screen.getByLabelText("title"), "Daily digest");
    await user.click(createButton());

    expect(
      await screen.findByText("Choose the agent or squad that will run this autopilot."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Enter a name for this autopilot.")).not.toBeInTheDocument();
    expect(assigneeTrigger()).toHaveAttribute("aria-invalid", "true");
    expect(mockCreateAutopilot).not.toHaveBeenCalled();
  });

  it("clears the assignee error and submits once an agent is picked", async () => {
    const user = userEvent.setup();
    mockCreateAutopilot.mockResolvedValue({ id: "ap-1" });
    mockCreateTrigger.mockResolvedValue({ id: "tr-1" });
    renderCreateDialog();

    await user.type(screen.getByLabelText("title"), "Daily digest");
    await user.click(createButton());
    await screen.findByText("Choose the agent or squad that will run this autopilot.");

    await user.click(assigneeTrigger());
    await user.click(await screen.findByRole("button", { name: /Scout/ }));

    await waitFor(() => {
      expect(
        screen.queryByText("Choose the agent or squad that will run this autopilot."),
      ).not.toBeInTheDocument();
    });

    await user.click(createButton());
    await waitFor(() => expect(mockCreateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockCreateAutopilot.mock.calls[0]?.[0]).toMatchObject({
      title: "Daily digest",
      assignee_type: "agent",
      assignee_id: "agent-1",
    });
  });

  it("gates quiet hours control behind Multica 1.0 v1Enabled flag", () => {
    mockV1Enabled.current = false;
    const { unmount } = renderCreateDialog();
    expect(screen.queryByTestId("project-quiet-hours")).not.toBeInTheDocument();
    unmount();

    mockV1Enabled.current = true;
    renderCreateDialog();
    expect(screen.getByTestId("project-quiet-hours")).toBeInTheDocument();
    mockV1Enabled.current = false;
  });

  it("truncates header title and collapses Manage access label on narrow viewports", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <AutopilotDialog
          mode="edit"
          open
          onOpenChange={vi.fn()}
          autopilotId="ap-1"
          initial={{
            title: "Daily digest",
            description: "Check status",
            project_id: null,
            assignee_type: "agent",
            assignee_id: "agent-1",
            execution_mode: "create_issue",
          }}
          triggers={[]}
          collaborators={[]}
          canManageAccess
        />
      </QueryClientProvider>,
    );

    const title = screen.getByTitle("Edit autopilot");
    expect(title).toHaveTextContent("Edit autopilot");
    expect(title).toHaveClass("min-w-0", "truncate");

    const manageAccess = screen.getByRole("button", { name: "Manage access" });
    expect(manageAccess).toHaveClass("shrink-0", "whitespace-nowrap");
    expect(manageAccess).toHaveAttribute("aria-label", "Manage access");
    expect(within(manageAccess).getByText("Manage access")).toHaveClass("hidden", "sm:inline");
    expect(screen.getByRole("button", { name: "Close" })).toBeInTheDocument();
  });
});
