// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  enqueuePendingChatTask,
  hasOrderedFollowUps,
  hideQueuedChatMessages,
  prioritizePendingChatTask,
  promotePendingChatTask,
  removePendingChatTask,
  reorderPendingChatTasks,
  updatePendingChatTaskContent,
} from "./pending";

const task = (task_id: string, created_at: string) => ({
  task_id,
  status: "queued",
  created_at,
  content: `message ${task_id}`,
});

describe("pending chat queue", () => {
  it("keeps automatic follow-ups together only until removal or promotion", () => {
    const current = task("head", "2026-01-01T00:00:00Z");
    const first = { ...task("first", "2026-01-01T00:00:01Z"), queue_after_task_id: "head" };
    const second = { ...first, task_id: "second" };
    const batch = enqueuePendingChatTask(enqueuePendingChatTask(current, first), second);
    expect(hasOrderedFollowUps(batch)).toBe(true);
    const remaining = removePendingChatTask(batch, "first");
    expect(hasOrderedFollowUps(remaining)).toBe(true);
    expect(hasOrderedFollowUps(removePendingChatTask(remaining, "second"))).toBe(false);
    expect(hasOrderedFollowUps(promotePendingChatTask(batch, "first", "running"))).toBe(false);
  });

  it("keeps the active task at the head and follow-ups in FIFO order", () => {
    const active = { ...task("active", "2026-01-01T00:00:00Z"), status: "running" };
    const withLater = enqueuePendingChatTask(active, task("later", "2026-01-01T00:00:02Z"));
    const result = enqueuePendingChatTask(withLater, task("next", "2026-01-01T00:00:01Z"));

    expect(result.task_id).toBe("active");
    expect(result.queued_tasks?.map((item) => item.task_id)).toEqual(["next", "later"]);
  });

  it("treats the first accepted task as the current head before it starts running", () => {
    const queued = {
      ...task("next", "2026-01-01T00:00:01Z"),
      message_id: "message-next",
    };
    const pending = enqueuePendingChatTask(undefined, queued);

    expect(pending.queued_tasks).toEqual([]);
    expect(promotePendingChatTask(pending, "next", "running").queued_tasks).toEqual([]);
  });

  it("keeps an authoritative queued send hidden while its head is still loading", () => {
    const queued = {
      ...task("next", "2026-01-01T00:00:01Z"),
      message_id: "message-next",
    };

    expect(enqueuePendingChatTask(undefined, queued, true)).toEqual({
      queued_tasks: [queued],
    });
  });

  it.each(["FIFO", "reversed"])(
    "preserves multiple follow-ups before the head loads (%s responses)",
    (order) => {
      const first = {
        ...task("first", "2026-01-01T00:00:01Z"),
        message_id: "message-first",
      };
      const second = {
        ...task("second", "2026-01-01T00:00:02Z"),
        message_id: "message-second",
      };
      const earlier = order === "FIFO" ? first : second;
      const later = order === "FIFO" ? second : first;
      const waitingForHead = {
        ...enqueuePendingChatTask(undefined, earlier, true),
        supports_queue: true,
      };

      const result = enqueuePendingChatTask(waitingForHead, later, true);

      expect(result.task_id).toBeUndefined();
      expect(result.supports_queue).toBe(true);
      expect(result.queued_tasks).toEqual([first, second]);
      expect(waitingForHead.queued_tasks).toEqual([earlier]);

      const head = task("head", "2026-01-01T00:00:00Z");
      expect(enqueuePendingChatTask(result, head, false)).toEqual({
        ...head,
        supports_queue: true,
        queued_tasks: [first, second],
      });
    },
  );

  it.each(["rich-first", "sparse-first"])(
    "deduplicates headless follow-ups without losing previews or siblings (%s)",
    (order) => {
      const rich = {
        ...task("first", "2026-01-01T00:00:01Z"),
        message_id: "message-first",
      };
      const sparse = {
        task_id: rich.task_id,
        status: rich.status,
        created_at: rich.created_at,
      };
      const sibling = {
        ...task("second", "2026-01-01T00:00:02Z"),
        message_id: "message-second",
      };
      const initial = order === "rich-first" ? rich : sparse;
      const duplicate = order === "rich-first" ? sparse : rich;
      const waitingForHead = enqueuePendingChatTask(undefined, initial, true);
      const withSibling = enqueuePendingChatTask(waitingForHead, sibling, true);

      const result = enqueuePendingChatTask(withSibling, duplicate, true);

      expect(result.task_id).toBeUndefined();
      expect(result.queued_tasks).toEqual([rich, sibling]);
    },
  );

  it("preserves a follow-up when its response arrives before the head response", () => {
    const followUp = {
      ...task("next", "2026-01-01T00:00:01Z"),
      message_id: "message-next",
    };
    const waitingForHead = enqueuePendingChatTask(undefined, followUp, true);
    const head = {
      ...task("head", "2026-01-01T00:00:00Z"),
      message_id: "message-head",
    };

    expect(enqueuePendingChatTask(waitingForHead, head, false)).toEqual({
      ...head,
      queued_tasks: [followUp],
    });
  });

  it("keeps a send response preview when a sparse queued event arrives later", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [
        {
          ...task("next", "2026-01-01T00:00:01Z"),
          message_id: "message-next",
          content: "Keep this visible preview",
        },
      ],
    };

    const result = enqueuePendingChatTask(current, {
      task_id: "next",
      status: "queued",
      created_at: "2026-01-01T00:00:03Z",
    });

    expect(result.queued_tasks).toEqual([
      expect.objectContaining({
        task_id: "next",
        created_at: "2026-01-01T00:00:01Z",
        message_id: "message-next",
        content: "Keep this visible preview",
      }),
    ]);
  });

  it("enriches a sparse queued event when the send response arrives later", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [{
        task_id: "next",
        status: "queued",
        created_at: "2026-01-01T00:00:01Z",
      }],
    };

    const result = enqueuePendingChatTask(current, {
      ...task("next", "2026-01-01T00:00:01Z"),
      message_id: "message-next",
      content: "Visible accepted prompt",
    });

    expect(result.queued_tasks).toEqual([
      expect.objectContaining({
        task_id: "next",
        message_id: "message-next",
        content: "Visible accepted prompt",
      }),
    ]);
  });

  it("does not downgrade a dispatched task when its send response arrives later", () => {
    const current = {
      ...task("first", "2026-01-01T00:00:00Z"),
      status: "dispatched",
      queued_tasks: [],
    };

    const result = enqueuePendingChatTask(current, {
      ...task("first", "2026-01-01T00:00:00Z"),
      message_id: "message-first",
      content: "Keep the accepted prompt",
    });

    expect(result).toEqual(expect.objectContaining({
      task_id: "first",
      status: "dispatched",
      message_id: "message-first",
      content: "Keep the accepted prompt",
      queued_tasks: [],
    }));
  });

  it("promotes a queued task without losing later work", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      supports_queue: true,
      queued_tasks: [
        task("next", "2026-01-01T00:00:01Z"),
        task("later", "2026-01-01T00:00:02Z"),
      ],
    };

    const result = promotePendingChatTask(current, "next", "running");
    expect(result.task_id).toBe("next");
    expect(result.status).toBe("running");
    expect(result.supports_queue).toBe(true);
    expect(result.queued_tasks?.map((item) => item.task_id)).toEqual(["later"]);
  });

  it("ignores a stale dispatch for an unknown task while another task is active", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [task("next", "2026-01-01T00:00:01Z")],
    };

    expect(promotePendingChatTask(current, "stale", "running")).toBe(current);
  });

  it("does not resurrect an unknown task after the pending query cleared", () => {
    expect(promotePendingChatTask(undefined, "stale", "running")).toEqual({});
    expect(promotePendingChatTask({ supports_queue: true }, "stale", "running")).toEqual({
      supports_queue: true,
    });
  });

  it("removes only the selected queued task", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [task("next", "2026-01-01T00:00:01Z")],
    };

    expect(removePendingChatTask(current, "next")).toEqual({
      ...current,
      queued_tasks: [],
    });
  });

  it("promotes the first queued task when the active task finishes", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      supports_queue: true,
      queued_tasks: [
        task("next", "2026-01-01T00:00:01Z"),
        task("later", "2026-01-01T00:00:02Z"),
      ],
    };

    const result = removePendingChatTask(current, "active");
    expect(result.task_id).toBe("next");
    expect(result.supports_queue).toBe(true);
    expect(result.queued_tasks?.map((item) => item.task_id)).toEqual(["later"]);
  });

  it("keeps queued prompts out of the settled transcript", () => {
    const messages = [
      {
        id: "message-active",
        chat_session_id: "session",
        role: "user" as const,
        content: "active",
        task_id: "active",
        created_at: "2026-01-01T00:00:00Z",
      },
      {
        id: "message-next",
        chat_session_id: "session",
        role: "user" as const,
        content: "next",
        task_id: "next",
        created_at: "2026-01-01T00:00:01Z",
      },
    ];
    const pending = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [{ ...task("next", "2026-01-01T00:00:01Z"), message_id: "message-next" }],
    };

    expect(hideQueuedChatMessages(messages, pending)).toEqual([messages[0]]);
    const promotedMessage = { ...messages[1]!, steer_status: "rejected" as const };
    expect(hideQueuedChatMessages([promotedMessage], pending)).toEqual([promotedMessage]);
    const waiting = removePendingChatTask(pending, "active");
    expect(hideQueuedChatMessages(messages, waiting)).toEqual(messages);
    expect(
      hideQueuedChatMessages(messages, promotePendingChatTask(waiting, "next", "running")),
    ).toEqual(
      messages,
    );
  });

  it("keeps a queued retry's historical root prompt in the transcript", () => {
    const root = {
      id: "message-root",
      chat_session_id: "session",
      role: "user" as const,
      content: "retry this",
      task_id: "task-root",
      created_at: "2026-01-01T00:00:00Z",
    };
    const pending = {
      ...task("task-retry", "2026-01-01T00:00:01Z"),
      queued_tasks: [{
        ...task("task-retry", "2026-01-01T00:00:01Z"),
        message_id: root.id,
      }],
    };

    expect(hideQueuedChatMessages([root], pending)).toEqual([root]);
  });

  it("moves a send-now task to the front without disturbing the remaining queue", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [
        task("next", "2026-01-01T00:00:01Z"),
        task("send-now", "2026-01-01T00:00:02Z"),
        task("later", "2026-01-01T00:00:03Z"),
      ],
    };

    expect(
      prioritizePendingChatTask(current, "send-now").queued_tasks?.map((item) => item.task_id),
    ).toEqual(["send-now", "next", "later"]);
  });

  it("preserves send-now order when the active task is removed", () => {
    const current = prioritizePendingChatTask({
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [
        task("next", "2026-01-01T00:00:01Z"),
        task("send-now", "2026-01-01T00:00:02Z"),
      ],
    }, "send-now");

    const result = removePendingChatTask(current, "active");
    expect(result.task_id).toBe("send-now");
    expect(result.queued_tasks?.map((item) => item.task_id)).toEqual(["next"]);
  });
});

describe("promotePendingChatTask wait_reason", () => {
  const waiting = "waiting_local_directory";

  it("keeps the reason a hold arrives with", () => {
    const promoted = promotePendingChatTask(
      { task_id: "t1", status: "dispatched" },
      "t1",
      waiting,
      undefined,
      "NuvioTV (held by task a1b2c3d4)",
    );
    expect(promoted.status).toBe(waiting);
    expect(promoted.wait_reason).toBe("NuvioTV (held by task a1b2c3d4)");
  });

  it("carries the cached reason across repeat events for the same hold", () => {
    // The daemon stamps wait_reason once; a later event for the same parked
    // task may arrive without it, and the pill must not blank mid-wait.
    const promoted = promotePendingChatTask(
      { task_id: "t1", status: waiting, wait_reason: "NuvioTV" },
      "t1",
      waiting,
    );
    expect(promoted.wait_reason).toBe("NuvioTV");
  });

  it("drops the reason the moment the task stops waiting", () => {
    // The server never clears the column, so a task that has been running for
    // ten minutes would otherwise still claim to be held by another task.
    const promoted = promotePendingChatTask(
      { task_id: "t1", status: waiting, wait_reason: "NuvioTV" },
      "t1",
      "running",
    );
    expect(promoted.status).toBe("running");
    expect(promoted.wait_reason).toBeUndefined();
  });

  it("does not inherit a reason when a queued follow-up is promoted", () => {
    const promoted = promotePendingChatTask(
      {
        task_id: "t1",
        status: waiting,
        wait_reason: "NuvioTV",
        queued_tasks: [{ task_id: "t2", status: "queued", created_at: "2026-07-01T00:00:00Z" }],
      },
      "t2",
      "running",
    );
    expect(promoted.task_id).toBe("t2");
    expect(promoted.wait_reason).toBeUndefined();
  });

  it("reorders only the requested queued tasks while keeping unlisted items in place", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [
        task("q1", "2026-01-01T00:00:01Z"),
        { ...task("w1", "2026-01-01T00:00:02Z"), wakeup_id: "wakeup-1" },
        task("q2", "2026-01-01T00:00:03Z"),
      ],
    };

    const reordered = reorderPendingChatTasks(current, ["q2", "q1"]);
    expect(reordered.queued_tasks?.map((item) => item.task_id)).toEqual(["q2", "w1", "q1"]);
    // Invalid / unknown ids leave cache unchanged.
    expect(reorderPendingChatTasks(current, ["q2", "missing"])).toBe(current);
  });

  it("updates a queued task's content in place without altering order", () => {
    const current = {
      ...task("active", "2026-01-01T00:00:00Z"),
      status: "running",
      queued_tasks: [
        task("q1", "2026-01-01T00:00:01Z"),
        task("q2", "2026-01-01T00:00:02Z"),
      ],
    };

    const updated = updatePendingChatTaskContent(current, "q2", "Updated follow-up");
    expect(updated.queued_tasks?.map((item) => [item.task_id, item.content])).toEqual([
      ["q1", "message q1"],
      ["q2", "Updated follow-up"],
    ]);
    expect(updatePendingChatTaskContent(current, "missing", "Ignored")).toBe(current);
  });
});
