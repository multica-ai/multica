// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { traceToolArgSummary } from "./trace-event-presenter";
import {
  resolveToolCall,
  resolveToolCallEvent,
  toolCallEventSummary,
  toolCallLabel,
  toolCallText,
} from "./tool-call-semantics";

const LABELS = {
  skill: (name: string) => `技能 · ${name}`,
  mcp: (server: string, tool: string) => `MCP · ${server} / ${tool}`,
};

describe("tool call recognition", () => {
  it.each([
    ["mcp__company-knowledge-base__search_documents", { query: "release" }, { kind: "mcp", server: "company-knowledge-base", tool: "search_documents" }],
    ["web_search_exa", { server: "exa", arguments: { query: "release" } }, { kind: "mcp", server: "exa", tool: "web_search_exa" }],
    ["read_file", { server: "filesystem", arguments: { path: "a" } }, { kind: "mcp", server: "filesystem", tool: "read_file" }],
    ["list_dir", { server: "filesystem" }, { kind: "mcp", server: "filesystem", tool: "list_dir" }],
    ["mcpToolCall", { server: "docs", tool: "search", arguments: { query: "release" } }, { kind: "mcp", server: "docs", tool: "search" }],
    ["call_mcp_tool", { ServerName: "apps", ToolName: "apps_list" }, { kind: "mcp", server: "apps", tool: "apps_list" }],
    ["Skill", { skill: "ponytail" }, { kind: "skill", name: "ponytail" }],
    ["Read", { file_path: "/repo/.agents/skills/ponytail/SKILL.md" }, { kind: "skill", name: "ponytail" }],
    ["read_file", { path: "/repo/.omp/skills/review/SKILL.md" }, { kind: "skill", name: "review" }],
    ["view_file", { file_path: "C:\\repo\\skills\\design\\SKILL.md" }, { kind: "skill", name: "design" }],
    ["read_file", { server: "nfs", file_path: "/repo/skills/ponytail/SKILL.md" }, { kind: "skill", name: "ponytail" }],
  ])("resolves %s", (tool, input, expected) => {
    expect(resolveToolCall(tool, input)).toMatchObject(expected);
  });

  it.each([
    ["Skill", {}],
    ["Read", { file_path: "/repo/skills/ponytail/README.md" }],
    ["Read", { file_path: "/repo/skills/ponytail/nested/SKILL.md" }],
    ["Write", { file_path: "/repo/skills/ponytail/SKILL.md" }],
    ["Edit", { file_path: "/repo/skills/ponytail/SKILL.md" }],
    ["Bash", { command: "cat /repo/skills/ponytail/SKILL.md" }],
    ["mcp__missing-separator", {}],
    ["mcp____search", {}],
    ["mcp__docs__", {}],
    ["call_mcp_tool", { ServerName: "docs" }],
    ["transparent_tool", { query: "no server evidence" }],
    ["Bash", { server: "prod", command: "ssh deploy" }],
    ["read_file", { server: "nfs", file_path: "/etc/hosts" }],
    ["search", { server: "exa", tool: "search" }],
    ["mcpToolCall", { server: "docs" }],
    ["mcpToolCall", { server: "docs", tool: "search", timeout: 5 }],
  ])("leaves an indeterminate or mutating call unchanged: %s", (tool, input) => {
    expect(resolveToolCall(tool, input)).toBeNull();
  });
});

describe("tool call presentation", () => {
  it("uses nested MCP arguments and removes target-only summaries", () => {
    const call = resolveToolCall("web_search_exa", { server: "exa" });
    expect(toolCallEventSummary(call, {
      input: { server: "exa", arguments: { query: "release checklist" } },
    }, false, (input) => typeof input?.query === "string" ? input.query : "")).toBe("release checklist");

    const skillCall = resolveToolCall("Skill", { skill: "ponytail" })!;
    expect(toolCallText(skillCall, "ponytail")).toBe("Skill · ponytail");
    expect(toolCallText(skillCall, "strict mode")).toBe("Skill · ponytail · strict mode");
    expect(toolCallText(skillCall, "strict mode", LABELS)).toBe("技能 · ponytail · strict mode");
    expect(toolCallLabel(skillCall, LABELS)).toBe("技能 · ponytail");
  });

  it("removes the Skill target before summarizing its remaining arguments", () => {
    const call = resolveToolCall("Skill", { skill: "review", args: "--strict" })!;
    const summary = toolCallEventSummary(
      call,
      { input: { skill: "review", args: "--strict" } },
      false,
      traceToolArgSummary,
    );
    const text = toolCallText(call, summary);

    expect(text).toBe("Skill · review · --strict");
    expect(text.split("review")).toHaveLength(2);
  });

  it("keeps different targets on different grouping identities", () => {
    const first = resolveToolCall("Skill", { skill: "ponytail" })!;
    const second = resolveToolCall("Skill", { skill: "pr" })!;
    expect(first.identity).not.toBe(second.identity);
  });
});

describe("withheld tool details", () => {
  it("does not read hidden input under either field or expose it to the summarizer", () => {
    const summarize = vi.fn(() => "secret");
    for (const hiddenKey of ["details_hidden", "detailsHidden"] as const) {
      const item = {
        [hiddenKey]: true,
        get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
      };
      expect(() => resolveToolCallEvent("call_mcp_tool", item)).not.toThrow();
      expect(resolveToolCallEvent("call_mcp_tool", item)).toBeNull();
      expect(toolCallEventSummary(null, item, false, summarize)).toBe("");
      expect(toolCallEventSummary(null, item, false, summarize)).toBe("");
    }
    expect(summarize).not.toHaveBeenCalled();
  });

  it("still resolves an MCP target carried entirely by its tool name", () => {
    const item = {
      detailsHidden: true,
      get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
    };
    expect(resolveToolCallEvent("mcp__docs__search", item)).toMatchObject({ server: "docs", tool: "search" });
    expect(toolCallEventSummary(resolveToolCallEvent("mcp__docs__search", item), item, false, () => "secret")).toBe("");
  });
});
