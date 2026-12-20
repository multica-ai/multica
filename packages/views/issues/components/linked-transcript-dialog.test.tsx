import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { AgentTask } from "@multica/core/types/agent";
import { renderWithI18n } from "../../test/i18n";
import { AgentTranscriptDialog } from "../../common/task-transcript/agent-transcript-dialog";
import { LinkedTranscriptDialog } from "./linked-transcript-dialog";

vi.mock("../../common/task-transcript/agent-transcript-dialog", () => ({
  AgentTranscriptDialog: vi.fn(({ task }: { task: AgentTask }) => (
    <div data-testid="transcript-dialog">{task.id}</div>
  )),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Agent" }),
}));

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));

const ISSUE_ID = "cb240efb-154c-42a8-ae92-42b02676feca";
const TASK_ID = "0b7f3c2e-1d4a-4b6e-9f00-123456789abc";

function task(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: TASK_ID,
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: ISSUE_ID,
    status: "completed",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-01-01T00:00:00Z",
    ...overrides,
  } as AgentTask;
}

describe("LinkedTranscriptDialog", () => {
  let qc: QueryClient;
  const listTasksByIssue = vi.fn();
  const listTaskMessages = vi.fn();

  beforeEach(() => {
    listTasksByIssue.mockReset();
    listTaskMessages.mockReset().mockResolvedValue([]);
    vi.mocked(AgentTranscriptDialog).mockClear();
    vi.mocked(toast.error).mockClear();
    setApiInstance({ listTasksByIssue, listTaskMessages } as unknown as ApiClient);
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => qc.clear());

  function renderDialog(onClose = vi.fn()) {
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <LinkedTranscriptDialog issueId={ISSUE_ID} taskId={TASK_ID} onClose={onClose} />
      </QueryClientProvider>,
    );
    return onClose;
  }

  it("opens the transcript of a run in the issue's history", async () => {
    listTasksByIssue.mockResolvedValue([task({ id: "other" }), task()]);
    const onClose = renderDialog();
    expect(await screen.findByTestId("transcript-dialog")).toHaveTextContent(TASK_ID);
    expect(vi.mocked(AgentTranscriptDialog).mock.lastCall?.[0]).toMatchObject({ open: true, isLive: false });
    await waitFor(() => expect(listTaskMessages).toHaveBeenCalledWith(TASK_ID));
    expect(onClose).not.toHaveBeenCalled();
  });

  it("follows a running task live", async () => {
    listTasksByIssue.mockResolvedValue([task({ status: "running" })]);
    renderDialog();
    await screen.findByTestId("transcript-dialog");
    expect(vi.mocked(AgentTranscriptDialog).mock.lastCall?.[0]).toMatchObject({ isLive: true });
  });

  it("reports and closes when the run is not part of the issue", async () => {
    listTasksByIssue.mockResolvedValue([task({ id: "other" })]);
    const onClose = renderDialog();
    await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1));
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId("transcript-dialog")).not.toBeInTheDocument();
  });

  it("closes through onClose when the dialog is dismissed", async () => {
    listTasksByIssue.mockResolvedValue([task()]);
    const onClose = renderDialog();
    await screen.findByTestId("transcript-dialog");
    vi.mocked(AgentTranscriptDialog).mock.lastCall?.[0].onOpenChange(false);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
