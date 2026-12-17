import { describe, expect, it } from "vitest";
import {
  ChatMessageListSchema,
  ChatPendingTaskSchema,
  SendChatMessageResponseSchema,
} from "./schemas";

describe("ChatPendingTaskSchema", () => {
  it("keeps the pending head and valid queue rows when one row is malformed", () => {
    const parsed = ChatPendingTaskSchema.parse({
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        {
          task_id: "task-next",
          status: "queued",
          created_at: "2026-08-03T00:00:00Z",
        },
        { status: "queued" },
      ],
    });

    expect(parsed.task_id).toBe("task-active");
    expect(parsed.queued_tasks).toEqual([
      {
        task_id: "task-next",
        status: "queued",
        created_at: "2026-08-03T00:00:00Z",
      },
    ]);
  });
});

describe("SendChatMessageResponseSchema", () => {
  const base = {
    message_id: "message-1",
    task_id: "task-1",
    created_at: "2026-08-05T00:00:00Z",
  };

  it("keeps queue position parity with web", () => {
    expect(SendChatMessageResponseSchema.parse({ ...base, queued: false }).queued).toBe(false);
  });

  it("ignores a malformed additive queue position", () => {
    expect(SendChatMessageResponseSchema.parse({ ...base, queued: "no" }).queued).toBeUndefined();
  });

  it("reads steering acceptance and the message's own input owner", () => {
    const parsed = SendChatMessageResponseSchema.parse({
      ...base,
      task_id: "task-retry",
      steered: true,
      message_task_id: "task-root",
      message_created_at: "2026-08-05T00:01:00Z",
    });
    expect(parsed).toMatchObject({
      steered: true,
      message_task_id: "task-root",
      message_created_at: "2026-08-05T00:01:00Z",
    });
  });

  it("degrades malformed steering fields to the legacy queued reading", () => {
    const parsed = SendChatMessageResponseSchema.parse({
      ...base,
      steered: "yes",
      message_task_id: "",
      message_created_at: 42,
    });
    expect(parsed.task_id).toBe("task-1");
    expect(parsed.steered).toBeUndefined();
    expect(parsed.message_task_id).toBeUndefined();
    expect(parsed.message_created_at).toBeUndefined();
  });

  it("accepts slash-command receipts (/help, bare /clear, bare /new, /issue)", () => {
    expect(
      SendChatMessageResponseSchema.parse({
        command: "help",
        command_output: "/clear — reset",
      }),
    ).toMatchObject({ command: "help", command_output: "/clear — reset", message_id: "", task_id: "" });

    expect(
      SendChatMessageResponseSchema.parse({
        command: "clear",
        message_id: "msg-divider",
        message_created_at: "2026-08-05T00:02:00Z",
      }),
    ).toMatchObject({ command: "clear", message_id: "msg-divider", task_id: "" });

    expect(
      SendChatMessageResponseSchema.parse({
        command: "new",
        new_session_id: "sess-2",
        new_session: { id: "sess-2", workspace_id: "ws-1", agent_id: "agent-1" },
      }),
    ).toMatchObject({ command: "new", new_session_id: "sess-2", new_session: { id: "sess-2" } });

    expect(
      SendChatMessageResponseSchema.parse({
        command: "issue",
        message_id: "msg-issue",
        command_output: "Created issue [MUL-99](mention://issue/00000000-0000-0000-0000-000000000099)",
        created_issue_id: "00000000-0000-0000-0000-000000000099",
        created_issue_identifier: "MUL-99",
      }),
    ).toMatchObject({ command: "issue", created_issue_identifier: "MUL-99" });
  });
});

describe("ChatMessageListSchema", () => {
  it("preserves context_reset dividers and command_result cards on history reload", () => {
    const parsed = ChatMessageListSchema.parse([
      {
        id: "m-reset",
        chat_session_id: "s-1",
        role: "assistant",
        content: "",
        task_id: null,
        message_kind: "context_reset",
        created_at: "2026-08-05T00:00:00Z",
      },
      {
        id: "m-cmd",
        chat_session_id: "s-1",
        role: "assistant",
        content: "Created issue [MUL-42](mention://issue/00000000-0000-0000-0000-000000000042)",
        task_id: null,
        message_kind: "command_result",
        created_at: "2026-08-05T00:01:00Z",
      },
    ]);

    expect(parsed.map((m) => m.message_kind)).toEqual(["context_reset", "command_result"]);
  });
});
