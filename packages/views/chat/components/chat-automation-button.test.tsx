import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast, Toaster } from "sonner";
import { api } from "@multica/core/api";
import { autopilotDetailOptions, autopilotListOptions } from "@multica/core/autopilots/queries";
import type { Autopilot, AutopilotQuotaUsage, AutopilotTrigger, ChatWakeup } from "@multica/core/types";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { ChatAutomationButton, V1ChatFollowupStrip } from "./chat-automation-button";

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listAutopilots: vi.fn(() => new Promise(() => {})),
    getAutopilotQuotaUsage: vi.fn(() => new Promise<AutopilotQuotaUsage>(() => {})),
    getAutopilot: vi.fn(() => new Promise(() => {})),
    previewCron: vi.fn(() => new Promise(() => {})),
    updateAutopilot: vi.fn(async () => ({})),
    updateAutopilotTrigger: vi.fn(async () => ({})),
    cancelChatWakeup: vi.fn(async () => {}),
    restoreChatWakeup: vi.fn(async () => {}),
    fireChatWakeup: vi.fn(async () => {}),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...original,
    useCurrentWorkspace: () => ({ id: "ws", settings: {} }),
    useWorkspacePaths: () => original.paths.workspace("ws"),
  };
});
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "UTC" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({ useIssueStatuses: () => ({ entryOf: () => undefined }) }));

function routine(id: string, fields: Partial<Autopilot> = {}): Autopilot {
  return {
    id,
    title: id,
    status: "active",
    workspace_id: "ws",
    assignee_type: "agent",
    assignee_id: "agent-1",
    execution_mode: "run_only",
    trigger_kinds: ["schedule"],
    schedules: [{ cron_expression: "0 9 * * *", timezone: "UTC" }],
    next_run_at: null,
    can_write: true,
    ...fields,
  } as unknown as Autopilot;
}

function schedule(id: string, fields: Partial<AutopilotTrigger> = {}): AutopilotTrigger {
  return {
    id,
    autopilot_id: "Digest",
    kind: "schedule",
    enabled: true,
    cron_expression: "0 9 * * *",
    timezone: "UTC",
    next_run_at: null,
    ...fields,
  } as unknown as AutopilotTrigger;
}

const reminder = {
  id: "w-1",
  chat_session_id: "session",
  agent_id: "agent-1",
  title: "Check CI",
  instruction: "",
  kind: "at",
  fire_at: "2099-01-02T09:00:00Z",
  next_eval_at: "2099-01-02T09:00:00Z",
  expires_at: "2099-01-02T09:00:00Z",
  status: "active",
  end_reason: null,
  ended_at: null,
  created_at: "2026-12-23T08:00:00Z",
  updated_at: "2026-12-23T08:00:00Z",
} as unknown as ChatWakeup;

function mount(ui: React.ReactElement, routines: Autopilot[] = [], triggers: AutopilotTrigger[] = []) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } },
  });
  client.setQueryData(autopilotListOptions("ws").queryKey, { autopilots: routines, total: routines.length });
  if (routines[0]) {
    client.setQueryData(autopilotDetailOptions("ws", routines[0].id).queryKey, { autopilot: routines[0], triggers });
  }
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <NavigationProvider
        value={{
          pathname: "/ws/chat",
          searchParams: new URLSearchParams(),
          hash: "",
          push: vi.fn(),
          replace: vi.fn(),
          back: vi.fn(),
          getShareableUrl: (p) => p,
        }}
      >
        {ui}
        <Toaster />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

const button = (wakeups: ChatWakeup[] = []) => (
  <ChatAutomationButton sessionId="session" wakeups={wakeups} agentId="agent-1" />
);
const open = () => fireEvent.click(screen.getByRole("button", { name: /^Follow-ups and routines/ }));

beforeEach(() => {
  toast.dismiss();
  vi.clearAllMocks();
});

describe("ChatAutomationButton", () => {
  it("is absent while the agent has nothing to come back for", () => {
    mount(button(), [routine("Other agent", { assignee_id: "agent-2" }), routine("Gone", { status: "archived" })]);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("does not promise a routine's next run that the used-up allowance will skip", async () => {
    vi.mocked(api.getAutopilotQuotaUsage).mockResolvedValue({
      action: "enforce", used: 10, reserved: 0, total: 10, limit: 10, reached: true,
      period_start: null, period_end: null, reset_at: "2099-02-01T12:00:00Z", blocked_counts: null,
    });
    mount(button(), [routine("Digest", { next_run_at: "2099-01-02T09:00:00Z" })]);
    open();

    expect(await screen.findByText(/next After Feb 1/)).toBeVisible();
  });

  it("counts waiting follow-ups on the button and cancels one with Undo", async () => {
    mount(button([reminder]));
    expect(screen.getByRole("button", { name: "Follow-ups and routines · 1" })).toHaveTextContent("1");
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Cancel follow-up" }));

    await waitFor(() => expect(api.cancelChatWakeup).toHaveBeenCalledWith("session", "w-1"));
    fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.restoreChatWakeup).toHaveBeenCalledWith("session", "w-1"));
  });

  it("pauses a routine in place and only offers what the viewer may do", async () => {
    mount(button(), [routine("Digest"), routine("Theirs", { can_write: false, status: "paused" })]);
    open();

    fireEvent.click(await screen.findByRole("switch", { name: "Digest" }));
    await waitFor(() => expect(api.updateAutopilot).toHaveBeenCalledWith("Digest", { status: "paused" }));
    // The schedule can only be edited on the routine the viewer may change.
    expect(screen.getAllByRole("button", { name: "Schedule" })).toHaveLength(1);
    expect(screen.getByRole("switch", { name: "Theirs · You can’t edit this routine" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("saves a new schedule to the routine's only schedule", async () => {
    mount(button(), [routine("Digest")], [schedule("trigger-1")]);
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Schedule" }));
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(api.updateAutopilotTrigger).toHaveBeenCalledWith("Digest", "trigger-1", {
        cron_expression: "TZ=UTC 0 9 * * *",
        timezone: "UTC",
      }),
    );
  });

  it("leaves several schedules to the routine's page, even when one is disabled", async () => {
    mount(button(), [routine("Digest")], [schedule("off", { enabled: false }), schedule("on")]);
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Schedule" }));

    const notice = await screen.findByTestId("agent-routine-multi-schedule-notice");
    expect(within(notice).getByRole("link")).toHaveAttribute("href", "/ws/autopilots/Digest");
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });
});

describe("V1ChatFollowupStrip", () => {
  it("cancels from the strip with the same Undo", async () => {
    mount(<V1ChatFollowupStrip sessionId="session" wakeups={[reminder]} />);
    fireEvent.click(screen.getByRole("button", { name: /Cancel/ }));
    expect(await screen.findByText("Follow-up cancelled")).toBeVisible();
    expect(api.cancelChatWakeup).toHaveBeenCalledWith("session", "w-1");
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.restoreChatWakeup).toHaveBeenCalledWith("session", "w-1"));
  });
});
