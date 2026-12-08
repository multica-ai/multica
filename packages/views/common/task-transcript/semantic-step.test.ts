import { describe, expect, it } from "vitest";
import { buildSteps, groupSteps } from "./build-steps";
import { buildRunOutcome } from "./run-outcome";
import {
  describeSemanticStep,
  formatStepDuration,
  humanizeMcpTool,
  parseCommandExitStatus,
  type SemanticStepVerbs,
} from "./semantic-step";
import { semanticStepCategory } from "./step-icon";

const VERBS: SemanticStepVerbs = {
  run: "Run",
  edit: "Edit",
  write: "Write",
  search: "Search",
  read: "Read",
  tool: "Tool",
  thinking: "Thought",
  message: "Agent message",
  error: "Error",
  groupCount: (count) => `${count} steps`,
};

describe("semantic-step helpers", () => {
  it("humanizes MCP tool slugs while preserving raw tool provenance", () => {
    expect(humanizeMcpTool("mcp__github__create_pull_request")).toBe("GitHub · Create pull request");
    expect(humanizeMcpTool("mcp__treg__call")).toBe("Treg · Call");
    expect(humanizeMcpTool("Bash")).toBeNull();
  });

  it("reports command exit status honestly without matching mid-stdout log text", () => {
    expect(parseCommandExitStatus("Command exited with code 0.\nAll green")).toBe("passed");
    expect(parseCommandExitStatus("Command exited with code 0.\nFAIL case: expected exit code 1")).toBe("passed");
    expect(parseCommandExitStatus("running checks...\nExit code: 1")).toBe("failed");
    expect(parseCommandExitStatus('"Command exited with code 0\\nok"')).toBe("passed");
    expect(parseCommandExitStatus("12 passed")).toBe("unknown");
    expect(parseCommandExitStatus("FAIL test: expected exit code 1 to be handled\n1 passed")).toBe("unknown");
    expect(parseCommandExitStatus("semantic-step.ts:53: exit code: 0")).toBe("unknown");
    expect(parseCommandExitStatus(undefined)).toBe("unknown");
  });

  it("classifies steps by input shape across providers without misclassifying editor commands", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "run_command", input: { command: "pnpm test" } },
      { seq: 2, type: "tool_use", tool: "multi_edit", input: { file_path: "a.ts", old_string: "a", new_string: "b" } },
      { seq: 3, type: "tool_use", tool: "write_file", input: { file_path: "b.ts", content: "hello" } },
      { seq: 4, type: "tool_use", tool: "grep_search", input: { pattern: "StepIcon" } },
      { seq: 5, type: "tool_use", tool: "read_file", input: { path: "c.ts" } },
      { seq: 6, type: "tool_use", tool: "str_replace_editor", input: { command: "view", path: "d.ts" } },
      { seq: 7, type: "tool_use", tool: "mcp__github__list_issues", input: { repo: "multica" } },
    ]);
    expect(steps.map((s) => semanticStepCategory(s))).toEqual([
      "command",
      "edit",
      "write",
      "search",
      "read",
      "read",
      "tool",
    ]);
  });

  it("describes edit steps with diff stats and keeps raw tool only in rawTool/tooltip", () => {
    const [step] = buildSteps([
      {
        seq: 1,
        type: "tool_use",
        tool: "multi_edit",
        input: {
          file_path: "packages/views/button.tsx",
          old_string: "one\ntwo",
          new_string: "one\nthree\nfour",
        },
      },
      { seq: 2, type: "tool_result", tool: "multi_edit", output: "ok" },
    ]);
    const desc = describeSemanticStep(step!, VERBS);
    expect(desc.verb).toBe("Edit");
    expect(desc.target).toBe("packages/views/button.tsx");
    expect(desc.diffStat).toEqual({ added: 2, removed: 1 });
    expect(desc.rawTool).toBe("multi_edit");
    expect(desc.tooltip).toBe("multi_edit · packages/views/button.tsx");
  });

  it("folds grouped reads under semantic verb instead of raw slug", () => {
    const rows = groupSteps(
      buildSteps(
        ["a.ts", "b.ts", "c.ts"].map((file, i) => ({
          seq: i + 1,
          type: "tool_use" as const,
          tool: "read_file",
          input: { path: `src/${file}` },
        })),
      ),
    );
    expect(rows).toHaveLength(1);
    const desc = describeSemanticStep(rows[0]!, VERBS);
    expect(desc.verb).toBe("Read");
    expect(desc.target).toBe("3 steps · src/a.ts");
  });

  it("formats compact durations", () => {
    expect(formatStepDuration(undefined)).toBe("");
    expect(formatStepDuration(0)).toBe("");
    expect(formatStepDuration(420)).toBe("400ms");
    expect(formatStepDuration(4200)).toBe("4.2s");
    expect(formatStepDuration(78000)).toBe("1m 18s");
  });
});

describe("buildRunOutcome for Work Digest", () => {
  it("aggregates per-file diffs, commands with honest exit status, and PR links", () => {
    const steps = buildSteps([
      {
        seq: 1,
        type: "tool_use",
        tool: "edit_file",
        input: { file_path: "src/app.ts", old_string: "x", new_string: "y\nz" },
        created_at: "2026-12-08T10:00:00Z",
      },
      { seq: 2, type: "tool_result", tool: "edit_file", output: "ok", created_at: "2026-12-08T10:00:01Z" },
      {
        seq: 3,
        type: "tool_use",
        tool: "run_command",
        input: { command: "zsh -lc 'pnpm test'" },
        created_at: "2026-12-08T10:00:02Z",
      },
      {
        seq: 4,
        type: "tool_result",
        tool: "run_command",
        output: "Command exited with code 0.\nOpened https://github.com/multica-ai/multica/pull/12299",
        created_at: "2026-12-08T10:00:06Z",
      },
    ]);

    const outcome = buildRunOutcome(steps)!;
    expect(outcome.files).toHaveLength(1);
    expect(outcome.files[0]).toMatchObject({
      path: "src/app.ts",
      changeKind: "update",
      addedLines: 2,
      removedLines: 1,
    });
    expect(outcome.files[0]?.diffLines?.length).toBeGreaterThan(0);
    expect(outcome.commands).toEqual([
      expect.objectContaining({
        command: "pnpm test",
        status: "passed",
        durationMs: 4000,
      }),
    ]);
    expect(outcome.pullRequests).toEqual([
      {
        url: "https://github.com/multica-ai/multica/pull/12299",
        repo: "multica-ai/multica",
        number: 12299,
      },
    ]);
  });

  it("unwraps JSON-quoted command output before redacting secrets and preserves following lines", () => {
    const steps = buildSteps([
      {
        seq: 1,
        type: "tool_use",
        tool: "shell",
        input: { cmd: "env | head" },
      },
      {
        seq: 2,
        type: "tool_result",
        tool: "shell",
        output: JSON.stringify("API_KEY=sk_live_secret123456\nnext normal line"),
      },
      {
        seq: 3,
        type: "tool_use",
        tool: "str_replace_editor",
        input: { command: "view", path: "src/app.ts" },
      },
    ]);
    const outcome = buildRunOutcome(steps)!;
    expect(outcome.commandCount).toBe(1);
    expect(outcome.commands).toHaveLength(1);
    expect(outcome.commands[0]?.command).toBe("env | head");
    expect(outcome.commands[0]?.output).toContain("\nnext normal line");
    expect(outcome.commands[0]?.output).not.toContain("sk_live_secret123456");
    expect(outcome.commands[0]?.output).not.toMatch(/^"/);
  });

  it("never leaks detailsHidden tool calls into Work Digest", () => {
    const steps = buildSteps([
      {
        seq: 1,
        type: "tool_use",
        tool: "edit_file",
        input: { file_path: "secret.env", old_string: "a", new_string: "b" },
        detailsHidden: true,
      },
      {
        seq: 2,
        type: "tool_result",
        tool: "edit_file",
        output: "https://github.com/multica-ai/multica/pull/1",
        detailsHidden: true,
      },
    ]);
    expect(buildRunOutcome(steps)).toBeNull();
  });
});
