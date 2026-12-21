// @vitest-environment node
import { describe, it, expect } from "vitest";
import type { ChatMessage } from "@multica/core/types";
import type { ChatTimelineItem } from "@multica/core/chat";
import {
  canonicalAnswerText,
  countProcessSteps,
  extractCopyText,
  liftLatestNarration,
  resolveSettledAnswer,
  splitTimeline,
} from "./copy-text";

const text = (seq: number, content: string): ChatTimelineItem => ({
  seq,
  type: "text",
  content,
});

const thinking = (seq: number, content = "..."): ChatTimelineItem => ({
  seq,
  type: "thinking",
  content,
});

const tool = (seq: number, name = "Read", callId?: string): ChatTimelineItem => ({
  seq,
  type: "tool_use",
  tool: name,
  input: { path: "/x" },
  ...(callId ? { callId } : {}),
});

const toolResult = (seq: number, name = "Read", callId?: string): ChatTimelineItem => ({
  seq,
  type: "tool_result",
  tool: name,
  output: "ok",
  ...(callId ? { callId } : {}),
});

const message = (content: string): ChatMessage => ({
  id: "m1",
  chat_session_id: "s1",
  role: "assistant",
  content,
  task_id: "t1",
  created_at: "2026-05-06T00:00:00Z",
});

describe("splitTimeline", () => {
  it("treats an all-text timeline as final (no fold)", () => {
    const items = [text(1, "hello"), text(2, "world")];
    expect(splitTimeline(items)).toEqual({
      preface: [],
      middle: [],
      final: items,
    });
  });

  it("treats an all-non-text timeline as middle with no final", () => {
    const items = [thinking(1), tool(2), thinking(3)];
    const out = splitTimeline(items);
    expect(out.preface).toEqual([]);
    expect(out.middle).toEqual(items);
    expect(out.final).toEqual([]);
  });

  it("standard shape: thinking → tool → text → tool → final-text", () => {
    const t1 = thinking(1);
    const u1 = tool(2);
    const x1 = text(3, "intermediate");
    const u2 = tool(4);
    const f1 = text(5, "final answer");
    const out = splitTimeline([t1, u1, x1, u2, f1]);
    expect(out.preface).toEqual([]);
    expect(out.middle).toEqual([t1, u1, x1, u2]);
    expect(out.final).toEqual([f1]);
  });

  it("collects multiple trailing text segments into final", () => {
    const u = tool(1);
    const f1 = text(2, "para 1");
    const f2 = text(3, "para 2");
    const out = splitTimeline([u, f1, f2]);
    expect(out.middle).toEqual([u]);
    expect(out.final).toEqual([f1, f2]);
  });

  it("collects leading text into preface", () => {
    const p = text(1, "preface");
    const u = tool(2);
    const f = text(3, "final");
    const out = splitTimeline([p, u, f]);
    expect(out.preface).toEqual([p]);
    expect(out.middle).toEqual([u]);
    expect(out.final).toEqual([f]);
  });
});

describe("liftLatestNarration", () => {
  it("lifts the latest contiguous text run and keeps the rest in order", () => {
    const t1 = thinking(1);
    const early = text(2, "early narration");
    const u1 = tool(3);
    const latest = text(4, "latest instruction");
    const latestContinued = text(5, " continued");
    const u2 = tool(6);
    expect(
      liftLatestNarration([t1, early, u1, latest, latestContinued, u2]),
    ).toEqual({
      fold: [t1, early, u1, u2],
      narration: [latest, latestContinued],
    });
  });

  it("skips a whitespace-only trailing run and lifts the earlier non-blank one", () => {
    const u1 = tool(1);
    const latest = text(2, "latest instruction");
    const u2 = tool(3);
    const blank = text(4, "  \n ");
    expect(liftLatestNarration([u1, latest, u2, blank])).toEqual({
      fold: [u1, u2, blank],
      narration: [latest],
    });
  });

  it("returns the input unchanged when no non-blank text exists", () => {
    const items = [thinking(1), tool(2), text(3, "   ")];
    expect(liftLatestNarration(items)).toEqual({ fold: items, narration: [] });
  });
});

describe("canonicalAnswerText", () => {
  it("uses persisted message content", () => {
    expect(canonicalAnswerText(message("legacy body"))).toBe("legacy body");
  });

  it("applies a surface transform to hidden protocols", () => {
    expect(
      canonicalAnswerText(
        message("visible<agent_draft>hidden</agent_draft>"),
        (content) => content.replace(/<agent_draft>[\s\S]*<\/agent_draft>/, ""),
      ),
    ).toBe("visible");
  });
});

describe("extractCopyText", () => {
  it("copies canonical message content without transcript inference", () => {
    expect(
      extractCopyText(message("complete canonical answer"), [
        text(1, "partial timeline answer"),
        thinking(2),
      ]),
    ).toBe("complete canonical answer");
  });

  it("falls back to visible timeline text for legacy empty-content rows", () => {
    expect(
      extractCopyText(message(""), [text(1, "preface"), tool(2), text(3, "final")]),
    ).toBe("preface\n\nfinal");
  });

  it("returns empty text for an attachment-only row", () => {
    expect(extractCopyText(message(""), [])).toBe("");
  });

  it("recovers only the trailing post-tool draft on a synthetic Stopped. row and never leaks preface", () => {
    // Preface before tool + partial HTML after tool -> copy ONLY final, never preface.
    expect(
      extractCopyText(message("Stopped."), [
        text(1, "pre-tool note"),
        tool(2),
        text(3, "```html\n<div>partial"),
      ]),
    ).toBe("```html\n<div>partial");

    // Stopped before any post-tool output -> keep "Stopped." (never leak preface).
    expect(
      extractCopyText(message("Stopped."), [
        text(1, "pre-tool note"),
        tool(2),
      ]),
    ).toBe("Stopped.");

    // Normal completed reply whose text is literally "Stopped." -> no duplicate notice.
    expect(
      resolveSettledAnswer("Stopped.", [text(1, "Stopped.")]),
    ).toEqual({ answer: "Stopped." });
    expect(
      extractCopyText(message("Stopped."), [text(1, "Stopped.")]),
    ).toBe("Stopped.");

    // Codex-style completed turn: progress narration immediately followed by
    // final reply "Stopped." (persisted content is only "Stopped."). Must keep
    // "Stopped." once for both display and Copy, never leaking progress text.
    const progressPlusStopped = [
      text(1, "Stopping the preview server."),
      text(2, "Stopped."),
    ];
    expect(resolveSettledAnswer("Stopped.", progressPlusStopped)).toEqual({
      answer: "Stopped.",
    });
    expect(extractCopyText(message("Stopped."), progressPlusStopped)).toBe("Stopped.");

    // Completed turn carrying quick actions is never treated as stopped even if text is "Stopped.".
    expect(
      resolveSettledAnswer("Stopped.", [text(1, "```html\n<div>partial")], { hasQuickActions: true }),
    ).toEqual({ answer: "Stopped." });
    expect(extractCopyText(message("Stopped."), [])).toBe("Stopped.");
  });
});

describe("countProcessSteps", () => {
  it("folds a tool call and its result into one step", () => {
    expect(countProcessSteps([tool(1, "Bash"), toolResult(2, "Bash")])).toBe(1);
  });

  it("pairs by call id when tools interleave", () => {
    const items = [
      tool(1, "Read", "a"),
      tool(2, "Bash", "b"),
      toolResult(3, "Bash", "b"),
      toolResult(4, "Read", "a"),
    ];
    expect(countProcessSteps(items)).toBe(2);
  });

  it("counts thinking, in-flight calls, and unmatched results separately", () => {
    const items = [
      thinking(1),
      tool(2, "Read"),
      toolResult(3, "Read"),
      tool(4, "Bash"),
      toolResult(5, "Write"),
    ];
    // thinking + paired Read + in-flight Bash + orphan Write result
    expect(countProcessSteps(items)).toBe(4);
  });

  it("matches the task-transcript count on a long run", () => {
    const items: ChatTimelineItem[] = [];
    let seq = 1;
    for (let i = 0; i < 25; i++) items.push(thinking(seq++));
    for (let i = 0; i < 40; i++) {
      const id = "call-" + String(i);
      items.push(tool(seq++, "Read", id));
      items.push(toolResult(seq++, "Read", id));
    }
    // 25 thinking + 40 calls (not 25 + 80 raw rows)
    expect(countProcessSteps(items)).toBe(65);
  });
});
