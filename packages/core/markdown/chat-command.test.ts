import { describe, expect, it } from "vitest";
import { isChatControlCommand, parseChatControlCommand } from "./chat-command";

describe("parseChatControlCommand", () => {
  it("parses all supported chat control commands with optional arguments", () => {
    expect(parseChatControlCommand("/clear")).toEqual({ kind: "clear", args: "" });
    expect(parseChatControlCommand("\n  /clear   Start fresh\nnext line  ")).toEqual({
      kind: "clear",
      args: "Start fresh\nnext line",
    });
    expect(parseChatControlCommand("/new Investigate bug")).toEqual({
      kind: "new",
      args: "Investigate bug",
    });
    expect(parseChatControlCommand("/compact keep auth details")).toEqual({
      kind: "compact",
      args: "keep auth details",
    });
    expect(parseChatControlCommand("/plan Design schema")).toEqual({
      kind: "plan",
      args: "Design schema",
    });
    expect(parseChatControlCommand("/help")).toEqual({ kind: "help", args: "" });
    expect(parseChatControlCommand("/issue Fix race\nLine 1\nLine 2")).toEqual({
      kind: "issue",
      args: "Fix race\nLine 1\nLine 2",
      title: "Fix race",
      description: "Line 1\nLine 2",
    });
  });

  it("enforces first-line, case-sensitive, and whole-token boundaries", () => {
    expect(isChatControlCommand("/CLEAR")).toBe(false);
    expect(isChatControlCommand("/cleared")).toBe(false);
    expect(isChatControlCommand("hello\n/clear")).toBe(false);
    expect(isChatControlCommand("/unknown")).toBe(false);
    expect(isChatControlCommand("   ")).toBe(false);
  });
});
