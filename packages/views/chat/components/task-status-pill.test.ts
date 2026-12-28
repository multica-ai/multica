// @vitest-environment node
import { describe, it, expect } from "vitest";
import { classifyToolKey, effectiveTaskStatus, pickStageKeys } from "./chat-stage";

describe("pickStageKeys", () => {
  it("returns retrying while a deferred chat retry waits for backoff", () => {
    expect(pickStageKeys("deferred", [], "offline")).toEqual({ stageKey: "retrying" });
  });

  it("keeps deferred authoritative over task messages from the earlier attempt", () => {
    expect(
      effectiveTaskStatus("deferred", [
        {
          task_id: "task-1",
          issue_id: "",
          seq: 1,
          type: "thinking",
          created_at: "2026-07-01T00:00:00Z",
        },
      ]),
    ).toBe("deferred");
  });

  it("returns queued when status is queued and agent is online", () => {
    expect(pickStageKeys("queued", [], "online")).toEqual({ stageKey: "queued" });
  });

  it("returns offline when status is queued and agent is offline", () => {
    expect(pickStageKeys("queued", [], "offline")).toEqual({
      stageKey: "offline",
      static: true,
    });
  });

  it("returns waiting_local_directory on the daemon-emitted hold status", () => {
    // Daemon publishes this when it dequeues a task but another task owns the
    // local_directory's lock. The pill becomes static (no shimmer) because
    // nothing is actively happening from the user's point of view.
    expect(pickStageKeys("waiting_local_directory", [], "online")).toEqual({
      needsWaitReason: true,
      stageKey: "waiting_local_directory",
      static: true,
    });
  });

  it("waiting_local_directory wins over availability hints", () => {
    // Even if availability says reconnecting/offline, the directory-release
    // status is the more specific signal — surface it.
    expect(
      pickStageKeys("waiting_local_directory", [], "unstable"),
    ).toEqual({
      stageKey: "waiting_local_directory",
      static: true,
      needsWaitReason: true,
    });
    expect(
      pickStageKeys("waiting_local_directory", [], "offline"),
    ).toEqual({
      stageKey: "waiting_local_directory",
      static: true,
      needsWaitReason: true,
    });
  });

  it("returns thinking for running with no messages", () => {
    expect(pickStageKeys("running", [], "online")).toEqual({ stageKey: "thinking" });
  });
});

describe("pickStageKeys wait reason", () => {
  it("flags the hold status as wanting a reason", () => {
    // The flag is what lets the renderer choose the explaining label; every
    // other stage leaves it unset so no other status can pick up stale text.
    expect(
      pickStageKeys("waiting_local_directory", [], "online").needsWaitReason,
    ).toBe(true);
    for (const status of ["queued", "dispatched", "running", "deferred"]) {
      expect(pickStageKeys(status, [], "online").needsWaitReason).toBeUndefined();
    }
  });
});

describe("classifyToolKey", () => {
  it("classifies Claude, Codex, Gemini/Agy, and MCP tools via unified regex rules", () => {
    expect(classifyToolKey("exec_command")).toBe("running_command");
    expect(classifyToolKey("run_command")).toBe("running_command");
    expect(classifyToolKey("Bash")).toBe("running_command");
    expect(classifyToolKey("read_file")).toBe("reading_files");
    expect(classifyToolKey("view_file")).toBe("reading_files");
    expect(classifyToolKey("list_dir")).toBe("reading_files");
    expect(classifyToolKey("grep_search")).toBe("searching_code");
    expect(classifyToolKey("find_by_name")).toBe("searching_code");
    expect(classifyToolKey("apply_patch")).toBe("making_edits");
    expect(classifyToolKey("edit_file")).toBe("making_edits");
    expect(classifyToolKey("search_web")).toBe("searching_web");
    expect(classifyToolKey("mcp__github__search_code")).toBe("searching_code");
    expect(classifyToolKey("mcp__custom__do_magic")).toBe("fallback");
  });
});

describe("pickStageKeys — Telepathy", () => {
  const msg = (seq: number, type: "tool_use" | "tool_result" | "text", extra: Record<string, unknown> = {}) => ({
    task_id: "task-1",
    issue_id: "",
    seq,
    type,
    ...extra,
  });

  it("says a Telepathy send is a message, not a command", () => {
    expect(
      pickStageKeys("running", [msg(1, "tool_use", { tool: "mcp__multica-telepathy__telepathy_send", input: { message: "Hi" } })], "online"),
    ).toEqual({ stageKey: "thinking", toolKey: "telepathy_send" });
    expect(
      pickStageKeys("running", [msg(1, "tool_use", { tool: "Bash", input: { command: "multica telepathy send 'Hi'" } })], "online"),
    ).toEqual({ stageKey: "thinking", toolKey: "telepathy_send" });
  });

  it("says the agent is waiting for the reply on a wait or a send --wait", () => {
    expect(
      pickStageKeys("running", [msg(1, "tool_use", { tool: "mcp__multica-telepathy__telepathy_wait", input: { id: "tp-1" } })], "online"),
    ).toEqual({ stageKey: "thinking", toolKey: "telepathy_wait" });
    expect(
      pickStageKeys("running", [msg(1, "tool_use", { tool: "Bash", input: { command: "multica telepathy send --wait 'Ready?'" } })], "online"),
    ).toEqual({ stageKey: "thinking", toolKey: "telepathy_wait" });
  });

  it("goes back to thinking once the send's result is in", () => {
    expect(
      pickStageKeys(
        "running",
        [
          msg(1, "tool_use", { tool: "mcp__multica-telepathy__telepathy_wait", input: { id: "tp-1" } }),
          msg(2, "tool_result", { tool: "mcp__multica-telepathy__telepathy_wait", output: "yes" }),
        ],
        "online",
      ),
    ).toEqual({ stageKey: "thinking" });
  });

  it("keeps an ordinary command a command", () => {
    expect(pickStageKeys("running", [msg(1, "tool_use", { tool: "Bash", input: { command: "ls" } })], "online")).toEqual({
      stageKey: "thinking",
      toolKey: "running_command",
    });
  });
});
