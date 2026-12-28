// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Telepathy } from "../types";
import {
  answeredTelepathy,
  isTelepathyShare,
  telepathyLivenessFromPendingChatTask,
  telepathyLivenessFromTask,
} from "./index";

const base: Telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "tool",
  kind: "ask",
  sensitive_reply: false,
  run_live: true,
  waiting: true,
  status: "open",
};

describe("isTelepathyShare", () => {
  it("is true only for a share", () => {
    expect(isTelepathyShare({ ...base, kind: "share" })).toBe(true);
    expect(isTelepathyShare(base)).toBe(false);
  });
});

describe("telepathy liveness", () => {
  it("follows the issue's run when the task list has it", () => {
    expect(telepathyLivenessFromTask(base, { status: "running" })).toEqual({ live: true, waiting: true });
    expect(telepathyLivenessFromTask(base, { status: "completed" })).toEqual({ live: false, waiting: false });
    expect(telepathyLivenessFromTask({ ...base, run_live: false }, { status: "running" }).live).toBe(true);
  });

  it("falls back to the payload when the run is not in the task list", () => {
    expect(telepathyLivenessFromTask(base, undefined)).toEqual({ live: true, waiting: true });
    expect(telepathyLivenessFromTask({ ...base, run_live: false }, undefined)).toEqual({ live: false, waiting: false });
  });

  it("follows the chat's in-flight task once it is loaded", () => {
    expect(telepathyLivenessFromPendingChatTask(base, { task_id: "task-1", status: "running" })).toEqual({ live: true, waiting: true });
    expect(telepathyLivenessFromPendingChatTask(base, { task_id: "task-2", status: "running" }).live).toBe(false);
    expect(telepathyLivenessFromPendingChatTask(base, {}).live).toBe(false);
    expect(telepathyLivenessFromPendingChatTask(base, null).live).toBe(false);
    expect(telepathyLivenessFromPendingChatTask({ ...base, waiting: false }, undefined)).toEqual({ live: true, waiting: false });
  });

  it("marks a carrier answered with the server's reply", () => {
    const reply = { author_id: "user-1", comment_id: "c-2", sensitive: false, delivery: "run" as const, replied_at: "2026-12-18T10:00:00Z" };
    expect(answeredTelepathy(base, reply)).toEqual({ ...base, status: "answered", reply });
  });
});
