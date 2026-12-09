import { cleanup, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { SteerBadge } from "./steer-receipts";
import { timelineAgentName } from "./issue-agent-name";

vi.mock("@multica/core/api", () => ({ api: { listTasksByIssue: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));
// The directory of a plain member lacks the owner's private agent.
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => (id === "listed" ? "Listed" : "Unknown Agent") }),
}));

const steer: TimelineEntry = {
  id: "steer", type: "comment", actor_type: "member", actor_id: "user", content: "Run the tests.",
  parent_id: "root", created_at: "2026-09-07T10:43:17Z",
  supplements: [{ task_id: "run", agent_id: "private", status: "delivered" }],
};
const agentReply: TimelineEntry = {
  id: "reply", type: "comment", actor_type: "agent", actor_id: "private", actor_name: "Release Bot",
  parent_id: "root", created_at: "2026-09-07T10:42:16Z",
};

function render(timeline: TimelineEntry[] | undefined) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const run: AgentTask = { id: "run", agent_id: "private", runtime_id: "runtime", issue_id: "issue", status: "completed",
    priority: 0, created_at: "2026-09-07T10:24:15Z", started_at: null, dispatched_at: null, completed_at: null, result: null, error: null };
  client.setQueryData(issueKeys.tasks("issue"), [run]);
  if (timeline) client.setQueryData(issueKeys.timeline("issue"), timeline);
  renderWithI18n(<QueryClientProvider client={client}><SteerBadge issueId="issue" entry={steer} /></QueryClientProvider>);
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("agent names for private agents", () => {
  it("names a private agent from the timeline when the directory cannot", () => {
    render([agentReply, steer]);
    expect(screen.getByText(/Release Bot/)).toBeInTheDocument();
    expect(screen.queryByText(/Unknown Agent/)).not.toBeInTheDocument();
  });

  it("falls back to the directory when the timeline has no name", () => {
    render(undefined);
    expect(screen.getByText(/Unknown Agent/)).toBeInTheDocument();
  });

  it("reads only agent rows with a name", () => {
    expect(timelineAgentName([{ ...agentReply, actor_name: undefined }, agentReply], "private")).toBe("Release Bot");
    expect(timelineAgentName([{ ...agentReply, actor_type: "member" }], "private")).toBeUndefined();
  });
});
