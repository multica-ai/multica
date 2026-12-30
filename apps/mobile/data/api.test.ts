// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "./api";
import { subscribeApiToken } from "./auth-token";

// api.ts refuses to load without a base URL; set it before the import runs.
vi.hoisted(() => {
  process.env.EXPO_PUBLIC_API_URL = "https://api.example.test";
});

// The real store pulls in expo-secure-store; the client only reads the slug
// and id.
const workspace = vi.hoisted(() => ({ slug: null as string | null, id: null as string | null }));
vi.mock("@/data/workspace-store", () => ({
  getCurrentSlug: () => workspace.slug,
  getCurrentWorkspaceId: () => workspace.id,
}));

// The server counts a request against the workspace's rate limit by its id
// (MUL-11336); a per-call slug for another workspace does not carry it along.
describe("workspace headers", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    workspace.slug = null;
    workspace.id = null;
  });

  it("sends the current workspace's id with its slug", async () => {
    workspace.slug = "acme";
    workspace.id = "ws-1";
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) => Response.json([]));
    vi.stubGlobal("fetch", fetchMock);
    await api.listAgents();
    await api.updateNotificationPreferences({}, "other");
    const [current, other] = fetchMock.mock.calls.map((call) => call[1]?.headers as Record<string, string>);
    expect(current).toMatchObject({ "X-Workspace-Slug": "acme", "X-Workspace-ID": "ws-1" });
    expect(other?.["X-Workspace-Slug"]).toBe("other");
    expect(other).not.toHaveProperty("X-Workspace-ID");
  });
});

describe("api.searchIssues", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    [true, true],
    ["yes", undefined],
  ])("asks for partial results and reads comments_incomplete %j as %j", async (raw, want) => {
    const fetchMock = vi.fn(async () => Response.json({ issues: [], comments_incomplete: raw }));
    vi.stubGlobal("fetch", fetchMock);
    const res = await api.searchIssues({ q: "bug", allow_partial: true });
    expect(res).toEqual({ issues: [], comments_incomplete: want });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "https://api.example.test/api/issues/search?q=bug&allow_partial=true",
      expect.any(Object),
    );
  });
});

describe("api.listAgents", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    [undefined, "/api/agents"],
    [{ includeArchived: false }, "/api/agents"],
    [{ includeArchived: true }, "/api/agents?include_archived=true"],
  ])("with %j requests %s", async (opts, path) => {
    const fetchMock = vi.fn(async () => Response.json([]));
    vi.stubGlobal("fetch", fetchMock);
    await expect(api.listAgents(opts)).resolves.toEqual([]);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`https://api.example.test${path}`, expect.any(Object));
  });
});

describe("api.createComment", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("sends the comment's idempotency key as a header", async () => {
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({}));
    vi.stubGlobal("fetch", fetchMock);
    await api.createComment("issue-1", "ping", { idempotencyKey: "key-1" });
    expect(fetchMock.mock.calls[0]?.[1]?.headers).toMatchObject({ "Idempotency-Key": "key-1" });
  });
});

// The server leaves guests out of the member list unless the caller declares
// it can render them; useIsGuest reads the caller's own row from that list.
describe("api.listMembers", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("advertises the guest capability", async () => {
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) => Response.json([]));
    vi.stubGlobal("fetch", fetchMock);
    await api.listMembers("ws-1");
    const headers = fetchMock.mock.calls[0]?.[1]?.headers as Record<string, string>;
    expect(headers["X-Client-Capabilities"]).toBe("workspace-guests-v1");
  });
});

describe("api.deleteComment", () => {
  const fetchMock = vi.fn(async () => new Response(null, { status: 204 }));

  beforeEach(() => {
    fetchMock.mockClear();
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(console, "log").mockImplementation(() => {});
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  // #8296: servers that keep a deleted comment's replies also route
  // /keep-replies; older servers do not, so a keep-replies delete that reaches
  // one fails instead of deleting the replies too.
  it.each([
    [{ keepReplies: true }, "https://api.example.test/api/comments/comment-1/keep-replies"],
    [{ keepReplies: false }, "https://api.example.test/api/comments/comment-1"],
    [undefined, "https://api.example.test/api/comments/comment-1"],
  ])("with %j sends DELETE %s", async (opts, url) => {
    await api.deleteComment("comment-1", opts);

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(url, expect.objectContaining({ method: "DELETE" }));
  });
});


describe("api.listIssues requester compatibility", () => {
  afterEach(() => vi.unstubAllGlobals());
  it.each([false, true])("checks server support before returning Created rows (supported=%s)", async (supported) => {
    const fetchMock = vi.fn(async (_url: string) => Response.json({ issues: [], total: 0, ...(supported ? { created_by_user_id: "me" } : {}) }));
    vi.stubGlobal("fetch", fetchMock);
    await api.listIssues({ created_by_user_id: "me" });
    expect(fetchMock).toHaveBeenCalledTimes(supported ? 1 : 2);
    if (!supported) expect(String(fetchMock.mock.calls[1]?.[0])).toContain("creator_id=me");
  });
});

describe("api.sendChatMessage steering", () => {
  const accepted = {
    message_id: "message-1",
    task_id: "task-1",
    created_at: "2026-11-16T00:00:00Z",
  };

  afterEach(() => vi.unstubAllGlobals());

  // The server decides whether a send can join the running reply; the client
  // only states intent. Default sends ask to steer, the explicit queue does not.
  it.each([
    [undefined, true],
    [{ attachmentIds: ["attachment-1"] }, true],
    [{ queue: false }, true],
    [{ queue: true }, false],
  ])("with %j sends steer=%s", async (opts, steer) => {
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) =>
      Response.json(accepted, { status: 201 }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await api.sendChatMessage("session-1", "use the new path", opts);

    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body));
    expect(body.steer).toBe(steer);
    expect(body.content).toBe("use the new path");
  });
});

describe("api.getAttachmentForDownload & subscribeApiToken", () => {
  afterEach(() => {
    api.setToken(null);
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("fetches /api/attachments/:id/download-metadata with Bearer auth and parses capability URLs", async () => {
    const id = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";
    api.setToken("jwt-mobile-1");
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) =>
      Response.json({
        id,
        filename: "spec.pdf",
        url: `/api/attachments/${id}/download`,
        download_url: `/api/attachments/${id}/signed-download?exp=1700000060&uid=u1&sig=abc`,
        attachment_download_url: `/api/attachments/${id}/signed-download?dl=1&exp=1700000060&uid=u1&sig=def`,
        content_type: "application/pdf",
        size_bytes: 1024,
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const meta = await api.getAttachmentForDownload(id);
    expect(fetchMock).toHaveBeenCalledWith(
      `https://api.example.test/api/attachments/${id}/download-metadata`,
      expect.objectContaining({
        headers: expect.objectContaining({ Authorization: "Bearer jwt-mobile-1" }),
      }),
    );
    expect(meta.download_url).toBe(
      `/api/attachments/${id}/signed-download?exp=1700000060&uid=u1&sig=abc`,
    );
    expect(meta.attachment_download_url).toBe(
      `/api/attachments/${id}/signed-download?dl=1&exp=1700000060&uid=u1&sig=def`,
    );
  });

  it("notifies subscribeApiToken listeners on api.setToken changes and stops after unsubscribe", () => {
    const listener = vi.fn();
    const unsubscribe = subscribeApiToken(listener);
    api.setToken("tok-a");
    api.setToken("tok-a");
    api.setToken("tok-b");
    unsubscribe();
    api.setToken("tok-c");

    expect(listener).toHaveBeenCalledTimes(2);
  });
});

describe("api.uploadFile (Expo 57 multipart encoding)", () => {
  const ATT_ID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";
  const SESSION_ID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d499";

  beforeEach(() => {
    vi.spyOn(console, "log").mockImplementation(() => {});
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  afterEach(() => {
    api.setToken(null);
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("reads local file:// bytes and posts a Uint8Array multipart payload accepted by Expo 57 fetch with chat_session_id", async () => {
    const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 42]);
    api.setToken("jwt-upload-1");

    const fetchMock = vi.fn(async (input: string, init?: RequestInit) => {
      if (input.startsWith("file://")) {
        return new Response(pngBytes, { status: 200 });
      }
      expect(input).toBe("https://api.example.test/api/upload-file");
      expect(init?.method).toBe("POST");
      // Expo 57's expo/fetch normalizes Uint8Array via ArrayBuffer.isView
      // without invoking convertFormDataAsync's RN FormDataPart branch.
      expect(ArrayBuffer.isView(init?.body)).toBe(true);
      const headers = init?.headers as Record<string, string>;
      expect(headers["Authorization"]).toBe("Bearer jwt-upload-1");
      expect(headers["Content-Type"]).toMatch(/^multipart\/form-data; boundary=/);

      const parsed = (await new Response(init?.body as Uint8Array<ArrayBuffer>, {
        headers: { "Content-Type": headers["Content-Type"] },
      }).formData()) as unknown as { get(name: string): string | File | null };
      expect(parsed.get("chat_session_id")).toBe(SESSION_ID);
      const uploaded = parsed.get("file") as File;
      expect(uploaded.name).toBe("photo 1.png");
      expect(uploaded.type).toBe("image/png");
      expect(new Uint8Array(await uploaded.arrayBuffer())).toEqual(pngBytes);

      return Response.json({
        id: ATT_ID,
        filename: uploaded.name,
        url: `/api/attachments/${ATT_ID}/download`,
        download_url: `/api/attachments/${ATT_ID}/download`,
        markdown_url: `/api/attachments/${ATT_ID}/download`,
        content_type: "image/png",
        size_bytes: pngBytes.byteLength,
        chat_session_id: SESSION_ID,
      });
    });
    vi.stubGlobal("fetch", fetchMock);

    const res = await api.uploadFile(
      { uri: "file:///var/mobile/Caches/photo.png", name: "photo 1.png", type: "image/png" },
      { chatSessionId: SESSION_ID },
    );

    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(res.id).toBe(ATT_ID);
    expect(res.chat_session_id).toBe(SESSION_ID);
  });

  it("uploads a non-image document and supports retry after transient network failure", async () => {
    const pdfBytes = new TextEncoder().encode("%PDF-1.7 sample");
    api.setToken("jwt-upload-2");
    let postAttempts = 0;

    const fetchMock = vi.fn(async (input: string, init?: RequestInit) => {
      if (input.startsWith("file://")) {
        return new Response(pdfBytes, { status: 200 });
      }
      postAttempts += 1;
      if (postAttempts === 1) {
        return new Response(JSON.stringify({ message: "temporary error" }), { status: 503 });
      }
      const headers = init?.headers as Record<string, string>;
      const parsed = (await new Response(init?.body as Uint8Array<ArrayBuffer>, {
        headers: { "Content-Type": headers["Content-Type"] },
      }).formData()) as unknown as { get(name: string): string | File | null };
      expect(parsed.get("chat_session_id")).toBe(SESSION_ID);
      expect((parsed.get("file") as File).name).toBe("需求.pdf");
      return Response.json({
        id: ATT_ID,
        filename: "需求.pdf",
        url: `/api/attachments/${ATT_ID}/download`,
        download_url: `/api/attachments/${ATT_ID}/download`,
        markdown_url: `/api/attachments/${ATT_ID}/download`,
        content_type: "application/pdf",
        size_bytes: pdfBytes.byteLength,
        chat_session_id: SESSION_ID,
      });
    });
    vi.stubGlobal("fetch", fetchMock);

    const asset = {
      uri: "file:///var/mobile/Caches/DocumentPicker/doc.pdf",
      name: "需求.pdf",
      type: "application/pdf",
    };
    await expect(api.uploadFile(asset, { chatSessionId: SESSION_ID })).rejects.toThrow(
      "temporary error",
    );
    const retried = await api.uploadFile(asset, { chatSessionId: SESSION_ID });
    expect(retried.id).toBe(ATT_ID);
    expect(postAttempts).toBe(2);
  });

  it("fails cleanly when the local file cannot be read without sending an upload request", async () => {
    const fetchMock = vi.fn(async (input: string) => {
      expect(input).toBe("file:///missing.png");
      return new Response(null, { status: 404 });
    });
    vi.stubGlobal("fetch", fetchMock);

    await expect(
      api.uploadFile(
        { uri: "file:///missing.png", name: "missing.png", type: "image/png" },
        { chatSessionId: SESSION_ID },
      ),
    ).rejects.toThrow("Failed to read local file: 404");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});

// iOS can suspend a backgrounded network task without settling its fetch.
describe("request timeouts", () => {
  // Never responds; rejects on abort the way expo/fetch does, with a plain
  // error whose name is not "AbortError".
  const hangUntilAborted = (signal: AbortSignal) =>
    new Promise<Response>((_resolve, reject) => {
      const fail = () => reject(new Error("fetch failed: The operation was aborted."));
      if (signal.aborted) fail();
      else signal.addEventListener("abort", fail);
    });
  const fetchMock = vi.fn((input: string, init?: RequestInit) =>
    input.startsWith("file://")
      ? Promise.resolve(new Response(new Uint8Array([1])))
      : hangUntilAborted(init!.signal!),
  );

  beforeEach(() => {
    fetchMock.mockClear();
    vi.useFakeTimers();
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(console, "log").mockImplementation(() => {});
    vi.spyOn(console, "warn").mockImplementation(() => {});
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it.each([
    ["an upload", 600_000, () => api.uploadFile({ uri: "file:///a.txt", name: "a.txt", type: "text/plain" })],
    ["a JSON request", 30_000, () => api.listAgents()],
  ])("fails %s that never settles after %ims", async (_label, timeoutMs, send) => {
    const settled = vi.fn();
    const result = send().catch((err: unknown) => err).finally(settled);

    await vi.advanceTimersByTimeAsync(timeoutMs - 1);
    expect(settled).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(settled).toHaveBeenCalled();
    expect(await result).toMatchObject({
      name: "ApiError",
      status: 0,
      message: `Request timed out after ${timeoutMs}ms`,
    });
  });

  it.each(["before", "after"])("does not report a caller abort %s sending as a timeout", async (when) => {
    const caller = new AbortController();
    if (when === "before") caller.abort();
    const result = api.listAgents({ signal: caller.signal }).catch((err: unknown) => err);
    caller.abort();

    expect(await result).toMatchObject({ message: "fetch failed: The operation was aborted." });
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("api.answerCommentQuestion", () => {
  beforeEach(() => {
    vi.spyOn(console, "log").mockImplementation(() => {});
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("posts answers and validates the returned question + answer comments", async () => {
    const response = {
      question: {
        id: "comment-q1",
        issue_id: "issue-1",
        author_type: "agent",
        author_id: "agent-1",
        content: "Choose mode",
        type: "comment",
        parent_id: null,
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:00:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        question_answered_at: "2026-12-25T10:02:00Z",
        question_answer_comment_id: "comment-a1",
      },
      answer: {
        id: "comment-a1",
        issue_id: "issue-1",
        author_type: "member",
        author_id: "user-1",
        content: "Canary",
        type: "comment",
        parent_id: "comment-q1",
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:02:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        question_answer: {
          question_comment_id: "comment-q1",
          answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
        },
      },
      agent_started: true,
    };
    const fetchMock = vi.fn(async () => Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    const result = await api.answerCommentQuestion("comment-q1", [
      { question_id: "q1", option_ids: ["opt-a"] },
    ]);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "https://api.example.test/api/comments/comment-q1/question-answer",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ answers: [{ question_id: "q1", option_ids: ["opt-a"] }] }),
      }),
    );
    await api.answerCommentQuestion("comment-q1", [], "Please use the default");
    expect(fetchMock).toHaveBeenLastCalledWith(
      "https://api.example.test/api/comments/comment-q1/question-answer",
      expect.objectContaining({ body: JSON.stringify({ answers: [], note: "Please use the default" }) }),
    );
    expect(result.agent_started).toBe(true);
    expect(result.question.question_answer_comment_id).toBe("comment-a1");
    expect(result.answer.question_answer?.answers).toEqual([
      { question_id: "q1", option_ids: ["opt-a"] },
    ]);
  });
});
