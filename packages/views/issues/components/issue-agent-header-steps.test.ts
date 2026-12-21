// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { TaskMessagePayload } from "@multica/core/types";
import {
  classifyHeaderToolKind,
  deriveHeaderLiveSteps,
  formatCompactClock,
  formatStepDuration,
} from "./issue-agent-header-steps";

const FALLBACKS = {
  thinking: "Thinking",
  error: "Error",
};

function msg(overrides: Partial<TaskMessagePayload> & { seq: number; type: TaskMessagePayload["type"] }): TaskMessagePayload {
  return {
    task_id: "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc",
    issue_id: "issue-1",
    ...overrides,
  };
}

describe("issue-agent-header-steps", () => {
  it("classifies common provider tool names into compact step kinds", () => {
    expect(classifyHeaderToolKind("read_file")).toBe("read");
    expect(classifyHeaderToolKind("view_file")).toBe("read");
    expect(classifyHeaderToolKind("grep_search")).toBe("search");
    expect(classifyHeaderToolKind("web_search")).toBe("search");
    expect(classifyHeaderToolKind("edit_file")).toBe("edit");
    expect(classifyHeaderToolKind("apply_patch")).toBe("edit");
    expect(classifyHeaderToolKind("run_command")).toBe("run");
    expect(classifyHeaderToolKind("Bash")).toBe("run");
    expect(classifyHeaderToolKind("mcp_custom_tool")).toBe("tool");
    expect(classifyHeaderToolKind(undefined)).toBe("tool");
  });

  it("formats compact m:ss and h:mm:ss clocks", () => {
    const base = Date.parse("2026-06-08T08:00:00Z");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 5_000)).toBe("0:05");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 84_000)).toBe("1:24");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 3_665_000)).toBe("1:01:05");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base - 5_000)).toBe("0:00");
    expect(formatCompactClock(null, base)).toBe("");
  });

  it("formats measured step durations without inventing values", () => {
    expect(formatStepDuration(undefined)).toBeUndefined();
    expect(formatStepDuration(0)).toBeUndefined();
    expect(formatStepDuration(420)).toBe("420ms");
    expect(formatStepDuration(2350)).toBe("2.4s");
    expect(formatStepDuration(18_400)).toBe("18s");
    expect(formatStepDuration(75_000)).toBe("1m 15s");
  });

  it("returns the latest 3 steps and prioritizes an unfinished tool call as current", () => {
    const messages: TaskMessagePayload[] = [
      msg({ seq: 1, type: "thinking", content: "Checking the header layout" }),
      msg({
        seq: 2,
        type: "tool_use",
        tool: "grep_search",
        input: { query: "IssueAgentHeaderChip" },
        created_at: "2026-06-08T08:00:01Z",
      }),
      msg({
        seq: 3,
        type: "tool_result",
        tool: "grep_search",
        output: "3 hits",
        created_at: "2026-06-08T08:00:02Z",
      }),
      msg({
        seq: 4,
        type: "tool_use",
        tool: "read_file",
        input: { path: "packages/views/issues/components/issue-detail.tsx" },
        created_at: "2026-06-08T08:00:03Z",
      }),
      msg({
        seq: 5,
        type: "tool_result",
        tool: "read_file",
        output: "ok",
        created_at: "2026-06-08T08:00:05Z",
      }),
      msg({
        seq: 6,
        type: "tool_use",
        tool: "run_command",
        input: { command: "pnpm test" },
        created_at: "2026-06-08T08:00:06Z",
      }),
      msg({
        seq: 7,
        type: "text",
        content: "   ",
      }),
    ];

    const { current, recent } = deriveHeaderLiveSteps(messages, FALLBACKS);

    expect(recent).toHaveLength(3);
    expect(recent.map((step) => step.kind)).toEqual(["search", "read", "run"]);
    expect(recent[0]?.detail).toBe("1.0s");
    expect(recent[1]?.detail).toBe("2.0s");
    expect(recent[2]?.isPending).toBe(true);
    expect(current?.id).toBe(recent[2]?.id);
    expect(current?.label).toContain("pnpm test");
  });

  it("keeps an earlier unfinished parallel call as current when a later call finishes first", () => {
    const messages: TaskMessagePayload[] = [
      msg({
        seq: 1,
        type: "tool_use",
        tool: "run_command",
        call_id: "call-test",
        input: { command: "pnpm test" },
        created_at: "2026-06-08T08:00:01Z",
      }),
      msg({
        seq: 2,
        type: "tool_use",
        tool: "read_file",
        call_id: "call-read",
        input: { path: "src/header.tsx" },
        created_at: "2026-06-08T08:00:02Z",
      }),
      msg({
        seq: 3,
        type: "tool_result",
        tool: "read_file",
        call_id: "call-read",
        output: "ok",
        created_at: "2026-06-08T08:00:03Z",
      }),
    ];

    const { current, recent } = deriveHeaderLiveSteps(messages, FALLBACKS);

    expect(recent).toHaveLength(2);
    expect(current?.id).toBe(recent[0]?.id);
    expect(current?.label).toContain("pnpm test");
    expect(recent[0]?.isPending).toBe(true);
    expect(recent[1]?.isPending).toBe(false);
    expect(recent[1]?.detail).toBe("1.0s");
  });

  it("redacts secrets in step summaries", () => {
    const messages: TaskMessagePayload[] = [
      msg({
        seq: 1,
        type: "tool_use",
        tool: "run_command",
        input: { command: "curl -H 'Authorization: Bearer sk-1234567890abcdefghijklmnop' https://example.com" },
      }),
    ];

    const { current } = deriveHeaderLiveSteps(messages, FALLBACKS);
    expect(current?.label).not.toContain("sk-1234567890");
  });
});
