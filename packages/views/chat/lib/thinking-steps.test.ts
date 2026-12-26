// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildThinkingEntries,
  extractWebSources,
  summarizeShellCommand,
  VISIBLE_SOURCE_CHIPS,
  type ThinkingStepLabels,
} from "./thinking-steps";

const LABELS: ThinkingStepLabels = {
  morePaths: (path, extra) => `${path} +${extra} more`,
  searchWeb: (query) => `Search "${query}"`,
  searchWebActive: (query) => `Searching "${query}"`,
  searchWebFallback: "Searching the web",
  readFiles: (count) => (count === 1 ? "Read 1 file" : `Read ${count} files`),
  readFile: (target) => `Read ${target}`,
  searchCode: (query) => `Search code "${query}"`,
  runCommand: (command) => `Run ${command}`,
  editTarget: (target) => `Edit ${target}`,
  skill: (name) => `Skill · ${name}`,
  mcp: (server, tool) => `MCP · ${server} / ${tool}`,
};

describe("extractWebSources", () => {
  it("extracts and deduplicates web sources from JSON, markdown links, and bare URLs", () => {
    const output = JSON.stringify({
      results: [
        { title: "Webhook Retries", url: "https://stripe.com/docs/webhooks" },
        { title: "Redeliveries", url: "https://docs.github.com/en/webhooks" },
        { title: "Duplicate trailing slash", url: "https://stripe.com/docs/webhooks/" },
        { title: "Blocked protocol", url: "javascript:alert(1)" },
        { title: "Blocked localhost", url: "http://localhost:3000/secret" },
        { title: "Blocked creds", url: "https://user:pass@example.com/private" },
      ],
    });
    const chips = extractWebSources(
      { url: "https://svix.com/resources/webhooks" },
      output,
    );

    expect(chips.map((c) => c.href)).toEqual([
      "https://svix.com/resources/webhooks",
      "https://stripe.com/docs/webhooks",
      "https://docs.github.com/en/webhooks",
    ]);
    expect(chips[1]).toMatchObject({
      kind: "web",
      badge: "S",
      label: "stripe.com · Webhook Retries",
    });
    expect(chips[2]).toMatchObject({
      kind: "web",
      badge: "G",
      label: "docs.github.com · Redeliveries",
    });
  });

  it("extracts markdown and bare links from plain tool text", () => {
    const chips = extractWebSources(
      undefined,
      'See [React Docs](https://react.dev/reference) and https://vercel.com/blog/ai-sdk.',
    );
    expect(chips).toHaveLength(2);
    expect(chips[0]?.label).toBe("react.dev · React Docs");
    expect(chips[1]?.href).toBe("https://vercel.com/blog/ai-sdk");
  });
});

describe("buildThinkingEntries", () => {
  it("splits web search sources beyond VISIBLE_SOURCE_CHIPS into moreSources", () => {
    const results = Array.from({ length: VISIBLE_SOURCE_CHIPS + 2 }, (_, idx) => ({
      title: `Source ${idx + 1}`,
      url: `https://site${idx + 1}.example.com/article`,
    }));
    const { entries, stepCount } = buildThinkingEntries(
      [
        {
          seq: 1,
          type: "tool_use",
          tool: "web_search",
          callId: "c1",
          input: { query: "webhook jitter" },
        },
        {
          seq: 2,
          type: "tool_result",
          tool: "web_search",
          callId: "c1",
          output: JSON.stringify({ results }),
        },
      ],
      LABELS,
    );

    expect(stepCount).toBe(1);
    expect(entries).toHaveLength(1);
    const entry = entries[0]!;
    expect(entry.kind).toBe("search");
    if (entry.kind === "search") {
      expect(entry.icon).toBe("globe");
      expect(entry.label).toBe('Search "webhook jitter"');
      expect(entry.activeLabel).toBe('Searching "webhook jitter"');
      expect(entry.sources).toHaveLength(VISIBLE_SOURCE_CHIPS);
      expect(entry.moreSources).toHaveLength(2);
      expect(entry.running).toBe(false);
    }
  });

  it("folds consecutive file reads into one lookup step with file chips and overflow", () => {
    const files = [
      "server/internal/handler/webhook_delivery_worker.go",
      "server/internal/handler/webhook_delivery.go",
      "server/internal/handler/webhook_delivery_test.go",
      "server/internal/handler/config.go",
    ];
    const items = files.flatMap((file_path, idx) => [
      {
        seq: idx * 2 + 1,
        type: "tool_use" as const,
        tool: "Read",
        callId: `r-${idx}`,
        input: { file_path },
      },
      {
        seq: idx * 2 + 2,
        type: "tool_result" as const,
        tool: "Read",
        callId: `r-${idx}`,
        output: "package handler",
      },
    ]);

    const { entries, stepCount } = buildThinkingEntries(items, LABELS);
    expect(stepCount).toBe(4);
    expect(entries).toHaveLength(1);
    const entry = entries[0]!;
    expect(entry.kind).toBe("search");
    if (entry.kind === "search") {
      expect(entry.icon).toBe("files");
      expect(entry.label).toBe("Read 4 files");
      expect(entry.sources.map((s) => s.label)).toEqual([
        "webhook_delivery_worker.go",
        "webhook_delivery.go",
        "webhook_delivery_test.go",
      ]);
      expect(entry.moreSources.map((s) => s.label)).toEqual(["config.go"]);
      expect(entry.inspectable).toBe(true);
    }
  });

  it("marks multi-line thinking steps as inspectable while keeping single-line thoughts quiet", () => {
    const { entries } = buildThinkingEntries(
      [
        { seq: 1, type: "thinking", content: "Short single line thought." },
        {
          seq: 2,
          type: "thinking",
          content: "First line summary\nSecond line with deeper reasoning",
        },
      ],
      LABELS,
    );

    expect(entries).toHaveLength(2);
    expect(entries[0]).toMatchObject({
      kind: "step",
      label: "Short single line thought.",
      inspectable: false,
    });
    expect(entries[1]).toMatchObject({
      kind: "step",
      label: "First line summary",
      fullThinkingText: "First line summary\nSecond line with deeper reasoning",
      inspectable: true,
    });
  });

  it("strips login shell wrappers on commands and resolves custom MCP targets", () => {
    const { entries } = buildThinkingEntries(
      [
        {
          seq: 1,
          type: "tool_use",
          tool: "Bash",
          input: { command: "zsh -lc 'go test ./...'" },
        },
        {
          seq: 2,
          type: "tool_use",
          tool: "mcp__treg__call",
          input: { endpoint_id: "verify.email", query: { email: "a@example.com" } },
        },
      ],
      LABELS,
    );

    expect(entries).toHaveLength(2);
    expect(entries[0]).toMatchObject({
      kind: "step",
      label: "Run go test ./...",
      running: true,
    });
    expect(entries[1]).toMatchObject({
      kind: "search",
      label: "MCP · treg / call · verify.email",
      running: true,
      toolCall: { kind: "mcp", server: "treg", tool: "call" },
      toolCallSummary: "verify.email",
    });
  });

  it("unwraps mixed-quote Codex shell wrappers and keeps heredoc commands single-line", () => {
    const mixedQuoteCmd = `/bin/zsh -lc 'du -x -k -d 2 "$HOME" 2> >(awk '"'END {print \\"Unreadable\\" NR}' >&2) | head -90"`;
    expect(summarizeShellCommand(mixedQuoteCmd)).not.toContain("/bin/zsh");
    expect(summarizeShellCommand(mixedQuoteCmd)).toContain('du -x -k -d 2 "$HOME"');

    const heredocCmd = `/bin/zsh -lc "python3 - <<'PY'\nimport os, time\nprint(os.getcwd())\nPY"`;
    expect(summarizeShellCommand(heredocCmd)).toBe("python3 - <<'PY'");

    const { entries } = buildThinkingEntries(
      [
        {
          seq: 1,
          type: "tool_use",
          tool: "exec_command",
          callId: "c1",
          input: { command: mixedQuoteCmd },
        },
      ],
      LABELS,
    );
    expect(entries[0]).toMatchObject({
      kind: "step",
      commandParts: {
        prefix: "Run",
        command: expect.stringContaining('du -x -k -d 2 "$HOME"'),
        suffix: "",
      },
    });
  });

  it("keeps Skill reads out of file batches and preserves MCP web sources", () => {
    const { entries } = buildThinkingEntries(
      [
        { seq: 1, type: "tool_use", tool: "Read", callId: "s1", input: { file_path: "/repo/skills/review/SKILL.md" } },
        { seq: 2, type: "tool_result", tool: "Read", callId: "s1", output: "# Review" },
        { seq: 3, type: "tool_use", tool: "Read", callId: "r1", input: { file_path: "/repo/src/app.ts" } },
        { seq: 4, type: "tool_result", tool: "Read", callId: "r1", output: "export {}" },
        { seq: 5, type: "tool_use", tool: "mcp__docs__search", callId: "m1", input: { query: "release" } },
        { seq: 6, type: "tool_result", tool: "mcp__docs__search", callId: "m1", output: JSON.stringify({ results: [{ title: "Release", url: "https://example.com/release" }] }) },
      ],
      LABELS,
    );

    expect(entries.map((entry) => entry.kind === "narration" || entry.kind === "error" ? entry.kind : entry.label)).toEqual([
      "Skill · review",
      "Read .../src/app.ts",
      "MCP · docs / search · release",
    ]);
    expect(entries[2]).toMatchObject({
      kind: "search",
      sources: [expect.objectContaining({ href: "https://example.com/release" })],
    });
  });

  it("keeps a hidden lookahead read out of a visible file batch without reading its payload", () => {
    const { entries } = buildThinkingEntries(
      [
        { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/repo/src/visible.ts" } },
        {
          seq: 2,
          type: "tool_use",
          tool: "Read",
          detailsHidden: true,
          get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
        },
      ],
      LABELS,
    );

    expect(entries.map((entry) => entry.kind === "narration" || entry.kind === "error" ? entry.kind : entry.label)).toEqual([
      "Read .../src/visible.ts",
      "Read",
    ]);
    expect(entries[0]).toMatchObject({ sources: [], inspectable: true });
    expect(entries[1]).toMatchObject({ inspectable: false });
    expect(entries[1]).not.toHaveProperty("sources");
  });

  it("ends a visible file batch before structured MCP reads and keeps different targets separate", () => {
    const { entries } = buildThinkingEntries(
      [
        { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/repo/src/visible.ts" } },
        { seq: 2, type: "tool_use", tool: "read_file", input: { server: "docs", arguments: { path: "b.ts" } } },
        { seq: 3, type: "tool_use", tool: "read_file", input: { server: "git", arguments: { path: "c.ts" } } },
      ],
      LABELS,
    );

    expect(entries.map((entry) => entry.kind === "narration" || entry.kind === "error" ? entry.kind : entry.label)).toEqual([
      "Read .../src/visible.ts",
      "MCP · docs / read_file · b.ts",
      "MCP · git / read_file · c.ts",
    ]);
  });

  it("does not inspect withheld input or output", () => {
    const { entries } = buildThinkingEntries(
      [
        {
          seq: 1,
          type: "tool_use",
          tool: "Read",
          detailsHidden: true,
          get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
        },
        {
          seq: 2,
          type: "tool_use",
          tool: "mcp__docs__search",
          detailsHidden: true,
          get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
        },
      ],
      LABELS,
    );

    expect(entries).toEqual([
      expect.objectContaining({ label: "Read", inspectable: false }),
      expect.objectContaining({ label: "MCP · docs / search", inspectable: false, sources: [] }),
    ]);
  });

  it("recovers Codex web_search query and source chips from completed result output", () => {
    const { entries } = buildThinkingEntries(
      [
        {
          seq: 1,
          type: "tool_use",
          tool: "web_search",
          callId: "ws1",
          input: {},
        },
        {
          seq: 2,
          type: "tool_result",
          tool: "web_search",
          callId: "ws1",
          output: JSON.stringify({
            query: "Shanghai weather tomorrow",
            results: [
              {
                title: "上海天气预报",
                url: "https://www.weather.com.cn/textFC/shanghai.shtml",
              },
            ],
          }),
        },
      ],
      LABELS,
    );

    expect(entries).toHaveLength(1);
    expect(entries[0]).toMatchObject({
      kind: "search",
      icon: "globe",
      label: 'Search "Shanghai weather tomorrow"',
      running: false,
      sources: [
        expect.objectContaining({
          kind: "web",
          badge: "W",
          href: "https://www.weather.com.cn/textFC/shanghai.shtml",
        }),
      ],
    });
  });
});
