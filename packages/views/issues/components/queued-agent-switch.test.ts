// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Agent, AgentRuntime, AgentTask } from "@multica/core/types";
import {
  canSwitchQueuedTask,
  classifySwitchCandidates,
  deriveQueuedWaitKind,
  willSwitchUpdateIssueAssignee,
} from "./queued-agent-switch";

const NOW = Date.parse("2026-12-07T13:00:00Z");

function makeAgent(id: string, name: string, overrides: Partial<Agent> = {}): Agent {
  return {
    id,
    workspace_id: "ws-1",
    runtime_id: `rt-${id}`,
    runtime_bound: true,
    name,
    description: "",
    instructions: "",
    avatar_url: null,
    runtime_mode: "local",
    runtime_config: {},
    model: "",
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [],
    status: "idle",
    max_concurrent_tasks: 2,
    owner_id: "user-1",
    skills: [],
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

function makeRuntime(id: string, overrides: Partial<AgentRuntime> = {}): AgentRuntime {
  return {
    id,
    workspace_id: "ws-1",
    daemon_id: "daemon-1",
    name: id,
    runtime_mode: "local",
    provider: "codex",
    launch_header: "",
    status: "online",
    device_info: "",
    metadata: {},
    owner_id: "user-1",
    visibility: "public",
    last_seen_at: "2026-12-07T12:59:50Z",
    max_concurrent_tasks: null,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-07T12:59:50Z",
    ...overrides,
  };
}

function makeTask(id: string, overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id,
    agent_id: "mika",
    runtime_id: "rt-mika",
    issue_id: "issue-1",
    status: "queued",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-12-07T12:59:00Z",
    ...overrides,
  };
}

describe("canSwitchQueuedTask", () => {
  it("allows only queued issue-linked non-quick-create tasks", () => {
    expect(canSwitchQueuedTask(makeTask("t1", { status: "queued" }))).toBe(true);
    expect(canSwitchQueuedTask(makeTask("t2", { status: "running" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t3", { status: "dispatched" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t4", { status: "waiting_local_directory" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t5", { kind: "quick_create" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t6", { issue_id: "" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t7", { chat_session_id: "chat-1" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t8", { autopilot_run_id: "ap-1" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t9", { doc_id: "doc-1" }))).toBe(false);
    expect(canSwitchQueuedTask(makeTask("t10", { wakeup_id: "wakeup-1" }))).toBe(false);
  });
});

describe("willSwitchUpdateIssueAssignee", () => {
  it("updates assignee only for direct-assign queued tasks matching current assignee", () => {
    const direct = makeTask("t1", { agent_id: "mika" });
    expect(willSwitchUpdateIssueAssignee(direct, { assignee_type: "agent", assignee_id: "mika" })).toBe(true);
    expect(willSwitchUpdateIssueAssignee(direct, { assignee_type: "agent", assignee_id: "other" })).toBe(false);
    expect(
      willSwitchUpdateIssueAssignee(
        makeTask("t2", { agent_id: "xeon", squad_id: "sq-1" }),
        { assignee_type: "squad", assignee_id: "sq-1" },
      ),
    ).toBe(true);
    expect(
      willSwitchUpdateIssueAssignee(
        makeTask("t3", { agent_id: "mika", trigger_comment_id: "c-1" }),
        { assignee_type: "agent", assignee_id: "mika" },
      ),
    ).toBe(false);
    expect(
      willSwitchUpdateIssueAssignee(
        makeTask("t4", { agent_id: "mika", wakeup_id: "w-1" }),
        { assignee_type: "agent", assignee_id: "mika" },
      ),
    ).toBe(false);
  });
});

describe("classifySwitchCandidates", () => {
  it("groups candidates into available, busy (agent/runtime/same-issue), and offline", () => {
    const sharedRuntime = makeRuntime("rt-shared", { max_concurrent_tasks: 1 });
    const mika = makeAgent("mika", "Mika");
    const codex = makeAgent("codex", "Codex", { max_concurrent_tasks: 3 });
    const claude = makeAgent("claude", "Claude", { max_concurrent_tasks: 2 });
    const lambda = makeAgent("lambda", "Lambda", { max_concurrent_tasks: 1 });
    const emacs = makeAgent("emacs", "Emacs", { runtime_id: "rt-shared", max_concurrent_tasks: 3 });
    const sameIssue = makeAgent("busy-here", "BusyHere", { max_concurrent_tasks: 3 });
    const offline = makeAgent("devbox", "DevBox");

    const runtimes = [
      makeRuntime("rt-mika"),
      makeRuntime("rt-codex"),
      makeRuntime("rt-claude"),
      makeRuntime("rt-lambda"),
      sharedRuntime,
      makeRuntime("rt-busy-here"),
      makeRuntime("rt-devbox", { status: "offline", last_seen_at: "2026-12-07T10:00:00Z" }),
    ];

    const snapshot = [
      makeTask("r-claude", { agent_id: "claude", runtime_id: "rt-claude", issue_id: "issue-2", status: "running" }),
      makeTask("r-lambda", { agent_id: "lambda", runtime_id: "rt-lambda", issue_id: "issue-3", status: "running" }),
      makeTask("r-shared", { agent_id: "other-on-shared", runtime_id: "rt-shared", issue_id: "issue-4", status: "running" }),
      makeTask("r-same", { agent_id: "busy-here", runtime_id: "rt-busy-here", issue_id: "issue-1", status: "running" }),
    ];

    const grouped = classifySwitchCandidates({
      agents: [mika, claude, codex, lambda, emacs, sameIssue, offline],
      runtimes,
      snapshot,
      issueTasks: [snapshot[3]!],
      currentAgentId: "mika",
      issueId: "issue-1",
      now: NOW,
    });

    // Current agent excluded; completely idle Codex ranks ahead of partially busy Claude.
    expect(grouped.available.map((c) => c.agent.id)).toEqual(["codex", "claude"]);
    expect(grouped.busy.map((c) => [c.agent.id, c.busyReason])).toEqual([
      ["busy-here", "busy_on_issue"],
      ["emacs", "runtime_full"],
      ["lambda", "agent_full"],
    ]);
    expect(grouped.offline.map((c) => c.agent.id)).toEqual(["devbox"]);
  });
});

describe("deriveQueuedWaitKind", () => {
  it("distinguishes offline, same-issue serialization, runtime full, agent busy, and generic", () => {
    const queued = makeTask("q1");
    expect(
      deriveQueuedWaitKind({
        task: queued,
        presence: { availability: "offline", workload: "queued", runningCount: 0, queuedCount: 1, capacity: 1 },
      }),
    ).toBe("offline");

    expect(
      deriveQueuedWaitKind({
        task: queued,
        presence: { availability: "online", workload: "working", runningCount: 1, queuedCount: 1, capacity: 3 },
        issueTasks: [queued, makeTask("r1", { status: "running" })],
      }),
    ).toBe("busy_same_issue");

    expect(
      deriveQueuedWaitKind({
        task: queued,
        presence: { availability: "online", workload: "queued", runningCount: 0, queuedCount: 1, capacity: 2 },
        runtime: makeRuntime("rt-mika", { max_concurrent_tasks: 2 }),
        runtimeActiveCount: 2,
      }),
    ).toBe("runtime_full");

    expect(
      deriveQueuedWaitKind({
        task: queued,
        presence: { availability: "online", workload: "working", runningCount: 2, queuedCount: 1, capacity: 2 },
      }),
    ).toBe("agent_busy");

    expect(deriveQueuedWaitKind({ task: queued, presence: null })).toBe("generic");
  });
});
