import { useImperativeHandle, useRef, useState } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { AutopilotTrigger } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Regression cover for MUL-5649: editing a manual-only autopilot (no triggers)
// showed the schedule panel seeded with the editor's default — 09:00 every day
// — as if that were the autopilot's schedule. Saving compared that default
// against itself, found no change, and wrote nothing, while the toast said the
// autopilot was updated and the detail page still read "No triggers
// configured". The panel now states what is true (no schedule) and asks for the
// schedule to be added explicitly; adding one writes it, default or not.

const mockCreateAutopilot = vi.hoisted(() => vi.fn());
const mockUpdateAutopilot = vi.hoisted(() => vi.fn());
const mockCreateTrigger = vi.hoisted(() => vi.fn());
const mockUpdateTrigger = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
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
  squadListOptions: (wsId: string) => ({
    queryKey: ["squads", wsId],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: (wsId: string) => ({
    queryKey: ["projects", wsId],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/autopilots/queries", () => ({
  cronPreviewOptions: (wsId: string, expr: string, tz: string) => ({
    queryKey: ["cron-preview", wsId, expr, tz],
    queryFn: async () => ({ next_runs: ["2126-07-14T01:00:00Z"] }),
    retry: false,
  }),
}));

vi.mock("@multica/core/autopilots/mutations", () => ({
  useCreateAutopilot: () => ({ mutateAsync: mockCreateAutopilot }),
  useCreateAutopilotTrigger: () => ({ mutateAsync: mockCreateTrigger }),
  useUpdateAutopilot: () => ({ mutateAsync: mockUpdateAutopilot }),
  useUpdateAutopilotTrigger: () => ({ mutateAsync: mockUpdateTrigger }),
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
  ContentEditor: ({ placeholder }: any) => <textarea aria-label="runbook" placeholder={placeholder} />,
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span data-testid="actor-avatar">{actorId}</span>,
}));

vi.mock("./subscriber-multi-select", () => ({
  SubscriberMultiSelect: () => <div data-testid="subscriber-multi-select" />,
}));

vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({ triggerRender }: { triggerRender: React.ReactElement }) => triggerRender,
}));

vi.mock("./pickers/timezone-picker", () => ({
  TimezonePicker: ({ value }: { value: string }) => <div data-testid="timezone-picker">{value}</div>,
}));

import { AutopilotDialog } from "./autopilot-dialog";

const AUTOPILOT_ID = "ap-1";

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

function renderEditDialog(triggers: AutopilotTrigger[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <AutopilotDialog
        mode="edit"
        open
        onOpenChange={vi.fn()}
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

const saveButton = () => screen.getByRole("button", { name: "Save" });
const addScheduleButton = () => screen.getByRole("button", { name: "Add schedule" });

describe("AutopilotDialog schedule section on an autopilot with no schedule", () => {
  beforeEach(() => {
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("says the autopilot has no schedule instead of showing a fabricated one", () => {
    renderEditDialog([]);

    expect(
      screen.getByText("No schedule — this autopilot only runs when triggered manually."),
    ).toBeInTheDocument();
    expect(addScheduleButton()).toBeInTheDocument();
    // The editor — and with it the next-run preview that reads as a promise —
    // stays out of sight until the user asks for a schedule, and the footer
    // stops promising automatic runs the autopilot will not make.
    expect(screen.queryByTestId("timezone-picker")).not.toBeInTheDocument();
    expect(
      screen.queryByText("Once saved, runs automatically until paused."),
    ).not.toBeInTheDocument();
  });

  it("restores the auto-run hint once a schedule is added", async () => {
    const user = userEvent.setup();
    renderEditDialog([]);

    await user.click(addScheduleButton());

    expect(
      await screen.findByText("Once saved, runs automatically until paused."),
    ).toBeInTheDocument();
  });

  it("writes the schedule on save even when the user keeps the default 09:00", async () => {
    const user = userEvent.setup();
    renderEditDialog([]);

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
    renderEditDialog([]);

    await user.type(screen.getByLabelText("title"), " v2");
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockCreateTrigger).not.toHaveBeenCalled();
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("never patches a cron into a non-schedule trigger", async () => {
    const user = userEvent.setup();
    // An api-kind trigger is not a schedule: the panel must offer to create one
    // rather than treat that row as the schedule it is about to overwrite.
    renderEditDialog([trigger({ kind: "api", cron_expression: null, timezone: null })]);

    await user.click(addScheduleButton());
    await user.click(saveButton());

    await waitFor(() => expect(mockCreateTrigger).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });
});

describe("AutopilotDialog schedule section on an autopilot that has one", () => {
  beforeEach(() => {
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-1" });
  });

  it("shows the stored schedule, not the empty state", () => {
    renderEditDialog([trigger()]);

    expect(screen.queryByRole("button", { name: "Add schedule" })).not.toBeInTheDocument();
    expect(screen.getByTestId("timezone-picker")).toHaveTextContent("Asia/Shanghai");
  });

  it("does not rewrite a schedule the user never changed", async () => {
    const user = userEvent.setup();
    renderEditDialog([trigger()]);

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });
});

// Regression cover for MUL-7478: the schedule panel counted triggers of every
// kind, so a 1 schedule + 1 webhook autopilot — where exactly one row can take
// a cron and the write below names it — was locked out of schedule editing
// entirely, with a notice pointing at a detail page that had no editor either.
describe("AutopilotDialog schedule section on an autopilot with several triggers", () => {
  beforeEach(() => {
    mockUpdateAutopilot.mockReset().mockResolvedValue({ id: AUTOPILOT_ID });
    mockCreateTrigger.mockReset().mockResolvedValue({ id: "trg-new" });
    mockUpdateTrigger.mockReset().mockResolvedValue({ id: "trg-sched" });
  });

  it("edits the one schedule of an autopilot that also has a webhook", async () => {
    const user = userEvent.setup();
    renderEditDialog([
      trigger({ id: "trg-sched" }),
      trigger({ id: "trg-hook", kind: "webhook", cron_expression: null, timezone: null }),
    ]);

    // The stored schedule, live — not the locked notice a second trigger of any
    // kind used to produce.
    expect(screen.getByTestId("timezone-picker")).toHaveTextContent("Asia/Shanghai");
    expect(screen.queryByText(/Close this dialog/)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "At an interval" }));
    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateTrigger).toHaveBeenCalledTimes(1));
    // The schedule row, never the webhook one: the API rejects a cron on any
    // other kind, and rotating the webhook's URL out from under its callers
    // would be the wrong write to guess at.
    expect(mockUpdateTrigger.mock.calls[0]?.[0]).toMatchObject({
      autopilotId: AUTOPILOT_ID,
      triggerId: "trg-sched",
    });
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });

  it("states which schedules to go and edit instead of showing the first of them", async () => {
    const user = userEvent.setup();
    renderEditDialog([
      trigger({ id: "trg-morning" }),
      trigger({ id: "trg-evening", cron_expression: "TZ=Asia/Shanghai 0 18 * * *" }),
    ]);

    expect(
      screen.getByText(
        "This autopilot has 2 schedules. Close this dialog and edit each one under Triggers below.",
      ),
    ).toBeInTheDocument();
    // A single-value editor cannot show two schedules, and a disabled one
    // showing the first is still the half-truth a reader would set a clock by.
    expect(screen.queryByTestId("timezone-picker")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "At an interval" })).not.toBeInTheDocument();

    await user.click(saveButton());

    // Other fields still save; the schedules are left to the trigger rows.
    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
    expect(mockCreateTrigger).not.toHaveBeenCalled();
  });
});

// Event filters are edited in one place, the per-webhook dialog. The webhook
// panel (rendered when the first trigger is a webhook) reads them back and
// opens that dialog; the autopilot's own Save never writes them.
describe("AutopilotDialog webhook section", () => {
  beforeEach(() => {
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
    renderEditDialog([webhook(), trigger({ id: "trg-sched" })]);

    expect(screen.getByTitle("pull_request")).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Event" })).not.toBeInTheDocument();
    expect(screen.getByText("Event filters save immediately — clicking Cancel here won't undo them.")).toBeInTheDocument();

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
    renderEditDialog([webhook()]);

    await user.click(saveButton());

    await waitFor(() => expect(mockUpdateAutopilot).toHaveBeenCalledTimes(1));
    expect(mockUpdateTrigger).not.toHaveBeenCalled();
  });

  it("sends the reader to the trigger rows instead of editing the first of several webhooks", async () => {
    const user = userEvent.setup();
    renderEditDialog([webhook(), webhook({ id: "trg-hook-2", webhook_token: "tok-2" })]);

    expect(
      screen.getByText(
        "This autopilot has more than one webhook. Close this dialog and edit each one under Triggers below.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit filters" })).not.toBeInTheDocument();

    await user.click(saveButton());

    // Other fields still save; the webhooks are left to their rows.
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
});
