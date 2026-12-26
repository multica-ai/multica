// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { noopLogger } from "../logger";
import { ApiClient, ApiError } from "./client";
import { setSchemaLogger } from "./schema";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function validWakeupRow(overrides: Record<string, unknown> = {}) {
  return {
    id: "wakeup-1",
    chat_session_id: "session-1",
    agent_id: "agent-1",
    title: "Check PR",
    instruction: "Follow up on CI",
    kind: "at",
    condition: null,
    interval_seconds: null,
    fire_at: "2026-12-17T00:00:00Z",
    next_eval_at: "2026-12-17T00:00:00Z",
    expires_at: "2026-12-18T00:00:00Z",
    status: "active",
    end_reason: null,
    ended_at: null,
    check_count: 0,
    last_check_note: null,
    last_checked_at: null,
    last_task_id: null,
    last_fired_at: null,
    last_error: null,
    source_message_id: null,
    source_task_id: null,
    created_at: "2026-12-16T00:00:00Z",
    updated_at: "2026-12-16T00:00:00Z",
    ...overrides,
  };
}

afterEach(() => {
  setSchemaLogger(noopLogger);
  vi.unstubAllGlobals();
});

describe("ApiClient.listMyChatWakeups strict validation", () => {
  it("rejects HTTP 404 and HTTP 503 instead of returning an empty list", async () => {
    const client = new ApiClient("https://api.example.test");

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse({ error: "not found" }, 404)),
    );
    await expect(client.listMyChatWakeups()).rejects.toMatchObject({
      status: 404,
    });
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse({ error: "not found" }, 404)),
    );
    await expect(client.listMyChatWakeups()).rejects.toBeInstanceOf(ApiError);

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse({ error: "unavailable" }, 503)),
    );
    await expect(client.listMyChatWakeups()).rejects.toMatchObject({
      status: 503,
    });
  });

  it("rejects HTTP 204 and logs + throws on malformed non-array 200 payloads", async () => {
    const warn = vi.fn();
    setSchemaLogger({ ...noopLogger, warn });
    const client = new ApiClient("https://api.example.test");

    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 204 })));
    await expect(client.listMyChatWakeups()).rejects.toThrow("Invalid API response from GET /api/chat/my-wakeups");

    for (const payload of [{}, null, { wakeups: [] }, "bad", 123]) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(payload, 200)));
      await expect(client.listMyChatWakeups()).rejects.toThrow(
        "Invalid API response from GET /api/chat/my-wakeups",
      );
    }

    expect(warn).toHaveBeenCalledTimes(6);
    expect(warn).toHaveBeenCalledWith(
      "API response failed strict schema validation: GET /api/chat/my-wakeups",
      expect.objectContaining({ endpoint: "GET /api/chat/my-wakeups" }),
    );
  });

  it("rejects 200 arrays containing malformed wakeup items instead of dropping rows", async () => {
    const warn = vi.fn();
    setSchemaLogger({ ...noopLogger, warn });
    const client = new ApiClient("https://api.example.test");

    const malformedArrays = [
      [null],
      [{}],
      [{ id: "w1" }],
      [validWakeupRow({ kind: "invalid" })],
      [validWakeupRow({ status: "bogus" })],
      [validWakeupRow(), { id: "broken-row" }],
    ];

    for (const payload of malformedArrays) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(payload, 200)));
      await expect(client.listMyChatWakeups()).rejects.toThrow(
        "Invalid API response from GET /api/chat/my-wakeups",
      );
    }

    expect(warn).toHaveBeenCalledTimes(malformedArrays.length);
  });

  it("accepts confirmed empty array [], valid wakeup rows, and forwards X-Workspace-ID", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse([], 200))
      .mockResolvedValueOnce(jsonResponse([validWakeupRow()], 200));
    vi.stubGlobal("fetch", fetchMock);

    const client = new ApiClient("https://api.example.test");
    await expect(
      client.listMyChatWakeups({ workspaceId: "ws-1" }),
    ).resolves.toEqual([]);
    await expect(
      client.listMyChatWakeups({ workspaceId: "ws-2" }),
    ).resolves.toEqual([
      expect.objectContaining({
        id: "wakeup-1",
        chat_session_id: "session-1",
        status: "active",
      }),
    ]);

    const firstHeaders = new Headers((fetchMock.mock.calls[0]?.[1] as RequestInit)?.headers);
    const secondHeaders = new Headers((fetchMock.mock.calls[1]?.[1] as RequestInit)?.headers);
    expect(firstHeaders.get("X-Workspace-ID")).toBe("ws-1");
    expect(secondHeaders.get("X-Workspace-ID")).toBe("ws-2");
  });
});

describe("ApiClient.listPendingChatTasks strict validation", () => {
  it("rejects HTTP 404, HTTP 503, and malformed 200 bodies", async () => {
    const warn = vi.fn();
    setSchemaLogger({ ...noopLogger, warn });
    const client = new ApiClient("https://api.example.test");

    for (const status of [404, 503]) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ error: "err" }, status)));
      await expect(client.listPendingChatTasks({ workspaceId: "ws-1" })).rejects.toMatchObject({
        status,
      });
    }

    const malformedPayloads = [{}, null, [], { tasks: null }, { tasks: [{}] }];
    for (const payload of malformedPayloads) {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(payload, 200)));
      await expect(client.listPendingChatTasks({ workspaceId: "ws-1" })).rejects.toThrow(
        "Invalid API response from GET /api/chat/pending-tasks",
      );
    }

    expect(warn).toHaveBeenCalledTimes(malformedPayloads.length);
  });

  it("accepts valid empty tasks list and valid task rows", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ tasks: [] }, 200))
      .mockResolvedValueOnce(
        jsonResponse(
          {
            tasks: [{ task_id: "t1", status: "running", chat_session_id: "s1" }],
          },
          200,
        ),
      );
    vi.stubGlobal("fetch", fetchMock);

    const client = new ApiClient("https://api.example.test");
    await expect(client.listPendingChatTasks({ workspaceId: "ws-1" })).resolves.toEqual({
      tasks: [],
    });
    await expect(client.listPendingChatTasks({ workspaceId: "ws-1" })).resolves.toEqual({
      tasks: [{ task_id: "t1", status: "running", chat_session_id: "s1" }],
    });
  });
});

describe("ApiClient.listChatSessionWakeups compatibility fallback", () => {
  it("still returns [] on 404 and drops malformed rows for per-session strips", async () => {
    const client = new ApiClient("https://api.example.test");

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse({ error: "not found" }, 404)),
    );
    await expect(client.listChatSessionWakeups("session-1")).resolves.toEqual([]);

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(jsonResponse([validWakeupRow(), { bad: true }], 200)),
    );
    const rows = await client.listChatSessionWakeups("session-1");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ id: "wakeup-1" });
  });
});
