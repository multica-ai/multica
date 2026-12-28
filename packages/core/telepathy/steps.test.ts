// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  detectTelepathyToolCall,
  findTelepathyMarkers,
  isTelepathyToolCall,
  parseTelepathyMarkerLine,
  splitTelepathyMarkers,
  telepathyNotificationTitle,
  telepathyResultKind,
} from "./steps";

describe("detectTelepathyToolCall: the daemon's MCP tool", () => {
  it("reads an ask from the send tool", () => {
    expect(
      detectTelepathyToolCall("mcp__multica-telepathy__telepathy_send", {
        message: " Which staging account? ",
        sensitive_reply: true,
      }),
    ).toEqual({
      action: "send",
      via: "tool",
      kind: "ask",
      message: "Which staging account?",
      waits: false,
      sensitiveReply: true,
    });
  });

  it("reads a share, which never asks for a sensitive reply", () => {
    expect(
      detectTelepathyToolCall("mcp__multica-telepathy__telepathy_send", {
        message: "Tests are green",
        kind: "share",
        sensitive_reply: true,
      }),
    ).toMatchObject({ action: "send", kind: "share", message: "Tests are green", sensitiveReply: false });
  });

  it("accepts the bare and dotted tool names and nested arguments", () => {
    expect(detectTelepathyToolCall("telepathy_send", { message: "Hi" })?.message).toBe("Hi");
    expect(
      detectTelepathyToolCall("multica-telepathy.telepathy_send", { arguments: { message: "Hi", kind: "share" } }),
    ).toMatchObject({ kind: "share", message: "Hi" });
  });

  it("reads the wait tool as a hold for the reply", () => {
    expect(detectTelepathyToolCall("mcp__multica-telepathy__telepathy_wait", { id: "tp-1" })).toEqual({
      action: "wait",
      via: "tool",
      kind: "ask",
      message: "",
      waits: true,
      sensitiveReply: false,
    });
  });

  it("ignores other tools, including look-alike names", () => {
    expect(detectTelepathyToolCall("mcp__multica__send_message", { message: "Hi" })).toBeNull();
    expect(detectTelepathyToolCall("telepathy_sender", { message: "Hi" })).toBeNull();
    expect(detectTelepathyToolCall("mytelepathy_send", { message: "Hi" })).toBeNull();
    expect(detectTelepathyToolCall("Read", { file_path: "/tmp/telepathy_send" })).toBeNull();
    expect(isTelepathyToolCall("Bash", { command: "ls" })).toBe(false);
  });
});

describe("detectTelepathyToolCall: the CLI", () => {
  it("reads a positional message", () => {
    expect(detectTelepathyToolCall("Bash", { command: 'multica telepathy send "Which region?"' })).toEqual({
      action: "send",
      via: "cli",
      kind: "ask",
      message: "Which region?",
      waits: false,
      sensitiveReply: false,
    });
  });

  it("reads --kind share, --content and --wait in either flag form", () => {
    expect(
      detectTelepathyToolCall("Bash", { command: "multica telepathy send --kind share --content 'Deploy is out'" }),
    ).toMatchObject({ kind: "share", message: "Deploy is out", waits: false });
    expect(
      detectTelepathyToolCall("exec_command", {
        cmd: 'multica telepathy send --kind=ask --wait --timeout 2m --sensitive-reply "Code on your phone?"',
      }),
    ).toMatchObject({ kind: "ask", message: "Code on your phone?", waits: true, sensitiveReply: true });
  });

  it("reads the daemon's CLI path, a login-shell wrapper and a heredoc", () => {
    expect(
      detectTelepathyToolCall("Bash", { command: '"$MULTICA_CLI_PATH" telepathy send "Ready?" --wait' }),
    ).toMatchObject({ action: "send", message: "Ready?", waits: true });
    expect(
      detectTelepathyToolCall("shell", { command: "bash -lc 'multica telepathy send --kind share Done'" }),
    ).toMatchObject({ kind: "share", message: "Done" });
    expect(
      detectTelepathyToolCall("Bash", {
        command: "multica telepathy send --content-stdin <<'EOF'\nLine one\nLine two\nEOF",
      }),
    ).toMatchObject({ message: "Line one\nLine two" });
  });

  it("reads multica telepathy wait as a hold for the reply", () => {
    expect(detectTelepathyToolCall("Bash", { command: "multica telepathy wait tp-1 --timeout 5m" })).toMatchObject({
      action: "wait",
      via: "cli",
      waits: true,
    });
  });

  it("ignores other commands and other multica subcommands", () => {
    expect(detectTelepathyToolCall("Bash", { command: "multica issue comment add MUL-1" })).toBeNull();
    expect(detectTelepathyToolCall("Bash", { command: "multica telepathy read tp-1" })).toBeNull();
    expect(detectTelepathyToolCall("Bash", { command: "echo multica telepathy send hi" })).toBeNull();
    expect(detectTelepathyToolCall("Bash", { command: "grep -rn 'multica telepathy send' ." })).toBeNull();
  });
});

describe("telepathyResultKind", () => {
  it("reads the send tool's result", () => {
    expect(telepathyResultKind("Sent (id tp-1). Keep working")).toBe("ask");
    expect(telepathyResultKind('"Shared (id tp-2). Keep working"')).toBe("share");
    expect(telepathyResultKind("Sent the file")).toBeNull();
    expect(telepathyResultKind(undefined)).toBeNull();
  });
});

describe("marker lines", () => {
  it("parses both kinds in both spellings, with up to three spaces of indent", () => {
    expect(parseTelepathyMarkerLine("⟪telepathy⟫ Which branch?")).toEqual({ kind: "ask", message: "Which branch?" });
    expect(parseTelepathyMarkerLine("<<telepathy>> Which branch?")).toEqual({ kind: "ask", message: "Which branch?" });
    expect(parseTelepathyMarkerLine("   ⟪telepathy:share⟫ Build is green")).toEqual({
      kind: "share",
      message: "Build is green",
    });
    expect(parseTelepathyMarkerLine("<<telepathy:share>>\tHeads up\r")).toEqual({ kind: "share", message: "Heads up" });
  });

  it("refuses a marker mid-line, too deeply indented, glued to text, or with no message", () => {
    expect(parseTelepathyMarkerLine("Note: ⟪telepathy⟫ Which branch?")).toBeNull();
    expect(parseTelepathyMarkerLine("    ⟪telepathy⟫ Which branch?")).toBeNull();
    expect(parseTelepathyMarkerLine("⟪telepathy⟫Which branch?")).toBeNull();
    expect(parseTelepathyMarkerLine("⟪telepathy⟫   ")).toBeNull();
    expect(parseTelepathyMarkerLine("- ⟪telepathy⟫ in a list")).toBeNull();
    expect(parseTelepathyMarkerLine("> ⟪telepathy⟫ in a quote")).toBeNull();
  });

  it("splits text around marker lines and keeps the rest unchanged", () => {
    const text = "Working on it.\n\n⟪telepathy⟫ Which branch?\nStill going.\n<<telepathy:share>> FYI: tests pass";
    expect(splitTelepathyMarkers(text)).toEqual([
      { type: "text", text: "Working on it.\n" },
      { type: "marker", kind: "ask", message: "Which branch?" },
      { type: "text", text: "Still going." },
      { type: "marker", kind: "share", message: "FYI: tests pass" },
    ]);
  });

  it("returns text without a marker as one unchanged segment", () => {
    const text = "Plain **markdown**\n\n```ts\nconst a = 1;\n```\n";
    expect(splitTelepathyMarkers(text)).toEqual([{ type: "text", text }]);
  });

  it("never reads a marker inside a fenced code block", () => {
    const text = "Example:\n```\n⟪telepathy⟫ not sent\n```\n~~~\n<<telepathy>> nor this\n~~~\n⟪telepathy⟫ sent";
    expect(findTelepathyMarkers(text)).toEqual([{ kind: "ask", message: "sent" }]);
    const segments = splitTelepathyMarkers(text);
    expect(segments[0]).toEqual({ type: "text", text: "Example:\n```\n⟪telepathy⟫ not sent\n```\n~~~\n<<telepathy>> nor this\n~~~" });
  });

  it("finds nothing in empty text", () => {
    expect(findTelepathyMarkers(undefined)).toEqual([]);
    expect(findTelepathyMarkers("")).toEqual([]);
  });
});

describe("telepathyNotificationTitle", () => {
  it("leads with Telepathy", () => {
    expect(telepathyNotificationTitle("Lambda")).toBe("Telepathy · Lambda");
    expect(telepathyNotificationTitle("  ")).toBe("Telepathy");
  });
});
