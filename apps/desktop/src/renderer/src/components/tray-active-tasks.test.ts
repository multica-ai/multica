import { describe, expect, it } from "vitest";
import {
  selectLocalDaemonTrayTasks,
  type TrayTaskSnapshotItem,
} from "./tray-active-tasks";

function makeTask(
  overrides: Partial<TrayTaskSnapshotItem> = {},
): TrayTaskSnapshotItem {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "rt-local",
    issue_id: "issue-uuid-1",
    issue_identifier: "MUL-10800",
    issue_title: "Desktop native menu",
    status: "running",
    ...overrides,
  };
}

describe("selectLocalDaemonTrayTasks", () => {
  const agents = [
    { id: "agent-1", name: "Lambda" },
    { id: "agent-2", name: "CloudBot" },
  ];
  const runtimes = [
    { id: "rt-local", daemon_id: "daemon-this-mac", provider: "claude" },
    { id: "rt-cloud", daemon_id: "daemon-cloud-node", provider: "codex" },
  ];

  it("returns empty when localDaemonId is null (never leaks remote/cloud tasks)", () => {
    expect(
      selectLocalDaemonTrayTasks({
        slug: "acme",
        localDaemonId: null,
        snapshot: [makeTask({ runtime_id: "rt-cloud", agent_id: "agent-2" })],
        agents,
        runtimes,
      }),
    ).toEqual([]);
  });

  it("returns empty when workspace has no runtimes registered to this local daemon", () => {
    expect(
      selectLocalDaemonTrayTasks({
        slug: "acme",
        localDaemonId: "daemon-unregistered",
        snapshot: [makeTask({ runtime_id: "rt-cloud", agent_id: "agent-2" })],
        agents,
        runtimes,
      }),
    ).toEqual([]);
  });

  it("includes only running/dispatched tasks whose runtime belongs to localDaemonId", () => {
    const result = selectLocalDaemonTrayTasks({
      slug: "acme",
      localDaemonId: "daemon-this-mac",
      snapshot: [
        makeTask({ id: "t-local-run", runtime_id: "rt-local", status: "running" }),
        makeTask({
          id: "t-local-dispatched",
          runtime_id: "rt-local",
          status: "dispatched",
          issue_id: "",
          issue_identifier: undefined,
          issue_title: undefined,
          chat_session_id: "chat-1",
        }),
        makeTask({
          id: "t-local-wait",
          runtime_id: "rt-local",
          status: "waiting_local_directory",
          issue_identifier: "MUL-10801",
          issue_title: "Waiting task",
        }),
        makeTask({ id: "t-local-done", runtime_id: "rt-local", status: "completed" }),
        makeTask({ id: "t-cloud-run", runtime_id: "rt-cloud", agent_id: "agent-2", status: "running" }),
      ],
      agents,
      runtimes,
    });

    expect(result).toEqual([
      {
        taskId: "t-local-run",
        agentName: "Lambda",
        identifier: "MUL-10800",
        title: "Desktop native menu",
        workspaceSlug: "acme",
        path: "/acme/issues/MUL-10800",
        kind: "issue",
        provider: "claude",
        phase: "running",
      },
      {
        taskId: "t-local-dispatched",
        agentName: "Lambda",
        title: "Chat session",
        workspaceSlug: "acme",
        path: "/acme/chat",
        kind: "chat",
        provider: "claude",
        phase: "running",
      },
      {
        taskId: "t-local-wait",
        agentName: "Lambda",
        identifier: "MUL-10801",
        title: "Waiting task",
        workspaceSlug: "acme",
        path: "/acme/issues/MUL-10801",
        kind: "issue",
        provider: "claude",
        phase: "waiting_local_directory",
      },
    ]);
  });
});
