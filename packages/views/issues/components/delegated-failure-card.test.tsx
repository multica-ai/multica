import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { issueTasksOptions } from "@multica/core/issues";
import { I18nProvider } from "@multica/core/i18n/react";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { getTestResources } from "../../test/i18n";
import {
  DelegatedFailureActivityRow,
  DelegatedFailureExhaustionBanner,
  DelegatedFailureLegacyRootStrip,
} from "./delegated-failure-card";
import { DelegatedFailureSourceChip } from "./delegated-failure-source-chip";

const rerunIssueMock = vi.fn();

vi.mock("@multica/core/api", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api");
  return {
    ...actual,
    api: {
      ...actual.api,
      rerunIssue: (...args: unknown[]) => rerunIssueMock(...args),
    },
  };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
  }),
}));

vi.mock("@multica/core/issues/canonical-id", () => ({
  useIssueRouteRef: (_wsId: string, issueId: string) => issueId || "MUL-10855",
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => (id === "lambda" ? "Lambda" : id === "xeon" ? "Xeon" : id),
  }),
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, className }: { href: string; children: React.ReactNode; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));

vi.mock("../../editor", () => ({
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
}));

function renderWithProviders(ui: React.ReactElement, tasks: AgentTask[] = []) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(issueTasksOptions("issue-1").queryKey, tasks);
  return render(
    <I18nProvider locale="en" resources={getTestResources("en")}>
      <QueryClientProvider client={qc}>
        <TooltipProvider>{ui}</TooltipProvider>
      </QueryClientProvider>
    </I18nProvider>,
  );
}

describe("delegated failure UI components", () => {
  beforeEach(() => {
    rerunIssueMock.mockReset();
    rerunIssueMock.mockResolvedValue({});
  });

  it("renders cross-issue delegated failure activity row with issue link and run-failed chip", () => {
    const entry: TimelineEntry = {
      type: "activity",
      id: "rec-1",
      actor_type: "agent",
      actor_id: "lambda",
      action: "delegated_failure_recovery",
      created_at: "2026-12-09T08:40:00Z",
      delegated_failure: {
        failed_task_id: "task-failed",
        failed_agent_id: "lambda",
        failed_agent_name: "Lambda",
        failed_issue_id: "issue-child",
        failed_issue_identifier: "MUL-10855",
        coordinator_agent_id: "xeon",
        coordinator_agent_name: "Xeon",
        failure_reason: "agent_error.unknown",
        error_summary: "NOT_FOUND (code 404): Requested entity was not found.",
        same_issue: false,
      },
    };

    renderWithProviders(
      <DelegatedFailureActivityRow
        entry={entry}
        getActorName={(_t, id) => id}
        timeAgo={() => "6m ago"}
        locale="en"
      />,
    );

    const link = screen.getByRole("link", { name: "MUL-10855" });
    expect(link).toHaveAttribute("href", "/acme/issues/issue-child");
    expect(screen.getByText(/notified Xeon/)).toBeInTheDocument();
    expect(screen.getByText("run failed")).toBeInTheDocument();
  });

  it("renders exhaustion banner with localized copy and retries the failed issue task", async () => {
    const entry: TimelineEntry = {
      type: "comment",
      id: "exh-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "system",
      source_task_id: "task-failed-1",
      created_at: "2026-12-09T08:45:00Z",
      content: "Automatic recovery stopped after 3 attempts.",
      delegated_failure: {
        failed_task_id: "task-failed-1",
        failed_agent_id: "lambda",
        failed_agent_name: "Lambda",
        failed_issue_id: "issue-child",
        failed_issue_identifier: "MUL-10855",
        coordinator_agent_id: "xeon",
        coordinator_agent_name: "Xeon",
        same_issue: false,
        max_attempts: 3,
      },
    };

    renderWithProviders(
      <DelegatedFailureExhaustionBanner issueId="issue-1" entry={entry} canRetry />,
    );

    expect(screen.getByText(/Automatic recovery stopped/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "MUL-10855" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Retry run/i }));
    await waitFor(() => {
      expect(rerunIssueMock).toHaveBeenCalledWith("issue-child", "task-failed-1");
    });
  });

  it("renders legacy recovery root strip collapsed by default and toggles stored text", () => {
    const entry: TimelineEntry = {
      type: "comment",
      id: "legacy-1",
      actor_type: "system",
      actor_id: "",
      comment_type: "progress_update",
      source_task_id: "task-failed-legacy",
      created_at: "2026-12-09T08:40:00Z",
      content: "Legacy raw signal text",
      delegated_failure: {
        failed_task_id: "task-failed-legacy",
        failed_agent_name: "Lambda",
        coordinator_agent_name: "Xeon",
        same_issue: true,
      },
    };

    renderWithProviders(<DelegatedFailureLegacyRootStrip entry={entry} />);
    expect(screen.queryByText("Legacy raw signal text")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Toggle raw system notice/i }));
    expect(screen.getByText("Legacy raw signal text")).toBeInTheDocument();
  });

  it("renders DelegatedFailureSourceChip for both same-issue and cross-issue recovery runs", () => {
    const tasks: AgentTask[] = [
      {
        id: "rec-same",
        agent_id: "xeon",
        runtime_id: "rt-1",
        issue_id: "issue-1",
        status: "completed",
        priority: 0,
        dispatched_at: null,
        started_at: null,
        completed_at: null,
        result: null,
        error: null,
        created_at: "2026-12-09T08:42:00Z",
        delegated_failure: {
          failed_task_id: "failed-1",
          failed_agent_name: "Lambda",
          same_issue: true,
        },
      },
      {
        id: "rec-cross",
        agent_id: "xeon",
        runtime_id: "rt-1",
        issue_id: "issue-1",
        status: "completed",
        priority: 0,
        dispatched_at: null,
        started_at: null,
        completed_at: null,
        result: null,
        error: null,
        created_at: "2026-12-09T08:43:00Z",
        delegated_failure: {
          failed_task_id: "failed-2",
          failed_agent_name: "Lambda",
          failed_issue_id: "issue-child",
          failed_issue_identifier: "MUL-10855",
          same_issue: false,
        },
      },
    ];

    const { rerender } = renderWithProviders(
      <DelegatedFailureSourceChip issueId="issue-1" taskId="rec-same" />,
      tasks,
    );
    expect(screen.getByText("Recovered Lambda failure")).toBeInTheDocument();

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    qc.setQueryData(issueTasksOptions("issue-1").queryKey, tasks);
    rerender(
      <I18nProvider locale="en" resources={getTestResources("en")}>
        <QueryClientProvider client={qc}>
          <TooltipProvider>
            <DelegatedFailureSourceChip issueId="issue-1" taskId="rec-cross" />
          </TooltipProvider>
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect(screen.getByText("Recovered MUL-10855 failure")).toBeInTheDocument();
  });
});
