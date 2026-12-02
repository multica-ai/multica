// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createI18n } from "@multica/core/i18n/react";
import type { AgentTask } from "@multica/core/types";
import zhHansIssues from "../../locales/zh-Hans/issues.json";
import enIssues from "../../locales/en/issues.json";
import { canRetryRun } from "./retry-run-button";
import {
  resolveRunRecovery,
  runRecoveryLabel,
  runRecoveryViewLabel,
} from "./run-recovery";

const zhI18n = createI18n("zh-Hans", {
  en: { issues: enIssues },
  "zh-Hans": { issues: zhHansIssues },
});
const zhT = zhI18n.getFixedT("zh-Hans", "issues");

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-failed",
    agent_id: "agent-leader",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "failed",
    priority: 0,
    dispatched_at: "2026-12-02T09:53:36Z",
    started_at: "2026-12-02T09:53:36Z",
    completed_at: "2026-12-02T09:53:47Z",
    created_at: "2026-12-02T09:53:36Z",
    result: null,
    error: "devin session/prompt failed (empty_response)",
    failure_reason: "agent_error.unknown",
    ...overrides,
  };
}

describe("resolveRunRecovery", () => {
  it("resolves directly linked completed takeover on a done issue as completed without retry", () => {
    const failed = makeTask({
      id: "task-failed",
      is_leader_task: true,
      squad_id: "squad-1",
      attribution: {
        source: "delegation",
        precise: true,
        delegated_from_task_id: "task-worker",
      },
    });
    const takeover = makeTask({
      id: "task-takeover",
      agent_id: "agent-coordinator",
      status: "completed",
      error: null,
      failure_reason: undefined,
      created_at: "2026-12-02T09:53:47Z",
      completed_at: "2026-12-02T09:54:24Z",
      attribution: {
        source: "delegation",
        precise: true,
        delegated_from_task_id: failed.id,
        evidence: { kind: "delegated_failure", ref_id: failed.id },
      },
    });

    const context = {
      tasks: [failed, takeover],
      issue: { id: "issue-1", status: "done", status_category: "done" as const },
    };
    const state = resolveRunRecovery(failed, context);
    expect(state).toEqual({
      kind: "takeover_completed_issue_done",
      relatedTask: takeover,
      allowRetry: false,
    });
    expect(canRetryRun(failed, context)).toBe(false);

    expect(runRecoveryLabel(state, zhT as never)).toBe("任务已完成，无需重试");
    expect(runRecoveryViewLabel(state, zhT as never)).toBe("查看接手记录");
  });

  it("recognizes custom done statuses via status_category", () => {
    const failed = makeTask({ id: "task-failed" });
    const takeover = makeTask({
      id: "task-takeover",
      status: "completed",
      attribution: {
        source: "delegation",
        precise: true,
        evidence: { kind: "delegated_failure", ref_id: failed.id },
      },
    });
    const state = resolveRunRecovery(failed, {
      tasks: [failed, takeover],
      issue: { id: "issue-1", status: "shipped", status_category: "done" },
    });
    expect(state.kind).toBe("takeover_completed_issue_done");
    expect(state.allowRetry).toBe(false);
  });

  it("distinguishes completed takeover on an open issue from issue completion", () => {
    const failed = makeTask({ id: "task-failed" });
    const takeover = makeTask({
      id: "task-takeover",
      status: "completed",
      attribution: {
        source: "delegation",
        precise: true,
        evidence: { kind: "delegated_failure", ref_id: failed.id },
      },
    });
    const context = {
      tasks: [failed, takeover],
      issue: { id: "issue-1", status: "in_progress", status_category: "started" as const },
    };
    const state = resolveRunRecovery(failed, context);
    expect(state.kind).toBe("takeover_completed");
    expect(canRetryRun(failed, context)).toBe(false);

    expect(runRecoveryLabel(state, zhT as never)).toBe("协调者已接手，无需重试");
    expect(runRecoveryViewLabel(state, zhT as never)).toBe("查看接手记录");
  });

  it.each([
    ["queued", "takeover_queued", "已通知协调者"],
    ["waiting_local_directory", "takeover_queued", "已通知协调者"],
    ["dispatched", "takeover_running", "协调者正在处理"],
    ["running", "takeover_running", "协调者正在处理"],
  ] as const)(
    "reports active takeover (%s) as %s without allowing retry",
    (status, expectedKind, expectedZh) => {
      const failed = makeTask({ id: "task-failed" });
      const takeover = makeTask({
        id: "task-takeover",
        status,
        attribution: {
          source: "delegation",
          precise: true,
          evidence: { kind: "delegated_failure", ref_id: failed.id },
        },
      });
      const state = resolveRunRecovery(failed, { tasks: [failed, takeover] });
      expect(state.kind).toBe(expectedKind);
      expect(state.allowRetry).toBe(false);

      expect(runRecoveryLabel(state, zhT as never)).toBe(expectedZh);
      expect(runRecoveryViewLabel(state, zhT as never)).toBe("查看接手记录");
    },
  );

  it.each([
    ["queued", "retry_queued", "已安排重试"],
    ["running", "retry_running", "正在重试"],
    ["completed", "retry_completed", "自动重试已完成"],
  ] as const)(
    "reports directly linked auto-retry (%s) as %s without allowing retry",
    (status, expectedKind, expectedZh) => {
      const failed = makeTask({ id: "task-failed", failure_reason: "timeout" });
      const retry = makeTask({
        id: "task-retry",
        status,
        attribution: {
          source: "direct_human",
          precise: true,
          retry_of_task_id: failed.id,
        },
      });
      const state = resolveRunRecovery(failed, { tasks: [failed, retry] });
      expect(state.kind).toBe(expectedKind);
      expect(state.allowRetry).toBe(false);

      expect(runRecoveryLabel(state, zhT as never)).toBe(expectedZh);
      expect(runRecoveryViewLabel(state, zhT as never)).toBe("查看运行记录");
    },
  );

  it("treats a done issue with an unrelated later success as insufficient evidence, never claiming takeover", () => {
    const failed = makeTask({
      id: "task-failed",
      failure_reason: "timeout",
      attribution: undefined,
    });
    const unrelatedSuccess = makeTask({
      id: "task-later",
      status: "completed",
      created_at: "2026-12-02T09:55:00Z",
      completed_at: "2026-12-02T09:56:00Z",
      attribution: {
        source: "comment_source",
        precise: true,
        evidence: { kind: "comment", ref_id: "comment-2" },
      },
    });
    const context = {
      tasks: [failed, unrelatedSuccess],
      issue: { id: "issue-1", status: "done", status_category: "done" as const },
    };
    const state = resolveRunRecovery(failed, context);
    expect(state).toEqual({ kind: "insufficient_evidence", allowRetry: false });
    expect(canRetryRun(failed, context)).toBe(false);

    expect(runRecoveryLabel(state, zhT as never)).toBe("本次运行已中断");
    expect(runRecoveryViewLabel(state, zhT as never)).toBe("查看运行记录");
  });

  it("treats unlinked unknown or squad/delegated failures as insufficient evidence", () => {
    const unknownLegacy = makeTask({
      id: "legacy-unknown",
      failure_reason: "agent_error.unknown",
      attribution: undefined,
    });
    expect(resolveRunRecovery(unknownLegacy, { tasks: [unknownLegacy] })).toEqual({
      kind: "insufficient_evidence",
      allowRetry: false,
    });

    const unlinkedSquad = makeTask({
      id: "squad-unlinked",
      failure_reason: "timeout",
      is_leader_task: true,
      squad_id: "squad-1",
    });
    expect(resolveRunRecovery(unlinkedSquad, { tasks: [unlinkedSquad] })).toEqual({
      kind: "insufficient_evidence",
      allowRetry: false,
    });
  });

  it("does not apply parent issue completion status to a child issue task", () => {
    const childFailed = makeTask({
      id: "child-failed",
      issue_id: "child-issue",
      failure_reason: "timeout",
      attribution: { source: "direct_human", precise: true },
    });
    const state = resolveRunRecovery(childFailed, {
      tasks: [childFailed],
      issue: { id: "parent-issue", status: "done", status_category: "done" },
    });
    expect(state).toEqual({ kind: "none", allowRetry: true });
    expect(canRetryRun(childFailed, {
      tasks: [childFailed],
      issue: { id: "parent-issue", status: "done", status_category: "done" },
    })).toBe(true);
  });

  it("keeps actionable config errors, concrete open-issue failures, and cancelled runs retryable", () => {
    const authError = makeTask({
      id: "auth-failed",
      failure_reason: "agent_error.provider_auth_or_access",
    });
    expect(resolveRunRecovery(authError, { tasks: [authError] })).toEqual({
      kind: "none",
      allowRetry: true,
    });

    const timeout = makeTask({
      id: "timeout-failed",
      failure_reason: "timeout",
      attribution: { source: "direct_human", precise: true },
    });
    expect(resolveRunRecovery(timeout, {
      tasks: [timeout],
      issue: { id: "issue-1", status: "in_progress", status_category: "started" },
    })).toEqual({ kind: "none", allowRetry: true });

    const cancelled = makeTask({
      id: "cancelled-run",
      status: "failed",
      failure_reason: "cancelled",
    });
    expect(resolveRunRecovery(cancelled, { tasks: [cancelled] })).toEqual({
      kind: "none",
      allowRetry: true,
    });
  });
});
