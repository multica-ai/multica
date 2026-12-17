import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, type InfiniteData } from "@tanstack/react-query";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { ApiError } from "../api/errors";
import { ChatTopicSchema } from "../api/schemas";
import type {
  ChatMessage,
  ChatMessagesPage,
  ChatTopic,
  ChatTopicNote,
  ChatTopicNoteBody,
} from "../types";
import { chatKeys } from "./queries";
import {
  applyChatTopicChangedToCache,
  applyChatTopicNoteChangedToCache,
  chatTopicKeys,
  editChatTopicNote,
  sortChatTopics,
} from "./topics";

function topic(overrides: Partial<ChatTopic> & Pick<ChatTopic, "id" | "number">): ChatTopic {
  return {
    chat_session_id: "s1",
    ref: `T${overrides.number}`,
    title: `Topic ${overrides.number}`,
    status: "open",
    merged_into_id: null,
    open_question_count: 0,
    status_line: "",
    last_activity_at: "2026-07-10T00:00:00Z",
    created_at: "2026-07-10T00:00:00Z",
    updated_at: "2026-07-10T00:00:00Z",
    created_by_type: "member",
    created_by_id: "user-1",
    restarted_at: null,
    ...overrides,
  };
}

function note(overrides: Partial<ChatTopicNote> = {}): ChatTopicNote {
  return {
    topic_id: "t1",
    revision: 1,
    summary: "",
    status: "",
    decisions: [],
    open_questions: [],
    links: [],
    updated_at: null,
    updated_by_type: null,
    updated_by_id: null,
    ...overrides,
  };
}

function stubApi(put: (revision: number, body: ChatTopicNoteBody) => Promise<ChatTopicNote>) {
  const putChatTopicNote = vi.fn((_s: string, _t: string, revision: number, body: ChatTopicNoteBody) =>
    put(revision, body),
  );
  setApiInstance({ putChatTopicNote } as unknown as ApiClient);
  return putChatTopicNote;
}

function newClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false } } });
}

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ChatTopicSchema restarted_at", () => {
  const row = { id: "t1", number: 1, title: "Release" };

  it("defaults to null for a topic that never started fresh or a server without it", () => {
    expect(ChatTopicSchema.parse(row).restarted_at).toBeNull();
    expect(ChatTopicSchema.parse({ ...row, restarted_at: null }).restarted_at).toBeNull();
  });

  it("keeps the timestamp and drops a malformed value rather than the topic", () => {
    expect(ChatTopicSchema.parse({ ...row, restarted_at: "2026-07-10T00:00:00Z" }).restarted_at).toBe(
      "2026-07-10T00:00:00Z",
    );
    expect(ChatTopicSchema.parse({ ...row, restarted_at: 42 }).restarted_at).toBeNull();
  });
});

describe("sortChatTopics", () => {
  it("puts open topics with open questions first, then latest activity, without merged ones", () => {
    const sorted = sortChatTopics([
      topic({ id: "a", number: 1, last_activity_at: "2026-07-10T01:00:00Z" }),
      topic({ id: "b", number: 2, last_activity_at: "2026-07-10T03:00:00Z" }),
      topic({ id: "c", number: 3, open_question_count: 2 }),
      topic({ id: "d", number: 4, status: "merged", last_activity_at: "2026-07-11T00:00:00Z" }),
      topic({ id: "e", number: 5, status: "closed", open_question_count: 1, last_activity_at: "2026-07-10T02:00:00Z" }),
    ]);
    expect(sorted.map((t) => t.id)).toEqual(["c", "b", "e", "a"]);
  });
});

describe("applyChatTopicChangedToCache", () => {
  it("adds, updates and drops merged topics in the chat's list", () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.list("s1"), [topic({ id: "a", number: 1 })]);

    applyChatTopicChangedToCache(qc, {
      chat_session_id: "s1",
      topic: topic({ id: "b", number: 2, last_activity_at: "2026-07-12T00:00:00Z" }),
    });
    applyChatTopicChangedToCache(qc, {
      chat_session_id: "s1",
      topic: topic({ id: "a", number: 1, title: "Renamed" }),
    });
    expect(qc.getQueryData<ChatTopic[]>(chatTopicKeys.list("s1"))?.map((t) => [t.id, t.title])).toEqual([
      ["b", "Topic 2"],
      ["a", "Renamed"],
    ]);

    applyChatTopicChangedToCache(qc, {
      chat_session_id: "s1",
      topic: topic({ id: "b", number: 2, status: "merged", merged_into_id: "a" }),
    });
    expect(qc.getQueryData<ChatTopic[]>(chatTopicKeys.list("s1"))?.map((t) => t.id)).toEqual(["a"]);
  });
});

describe("a merged topic", () => {
  it("leaves the list, records where it went and moves its cached messages", () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.list("s1"), [topic({ id: "a", number: 1 }), topic({ id: "b", number: 2 })]);
    const message = (id: string, topicId: string | null): ChatMessage => ({
      id,
      chat_session_id: "s1",
      role: "user",
      content: id,
      task_id: null,
      created_at: "2026-07-10T00:00:00Z",
      topic_id: topicId,
      topic_filed_by: "router",
    });
    const pages = (messages: ChatMessage[]): InfiniteData<ChatMessagesPage> => ({
      pages: [{ messages, limit: 50, has_more: false, next_cursor: null }],
      pageParams: [null],
    });
    qc.setQueryData(chatKeys.messagesPage("s1"), pages([message("m1", "b"), message("m2", null)]));
    qc.setQueryData(chatKeys.messagesPageForTopic("s1", "b"), pages([message("m1", "b")]));

    applyChatTopicChangedToCache(qc, {
      chat_session_id: "s1",
      topic: topic({ id: "b", number: 2, status: "merged", merged_into_id: "a" }),
    });

    expect(qc.getQueryData<ChatTopic[]>(chatTopicKeys.list("s1"))?.map((t) => t.id)).toEqual(["a"]);
    expect(qc.getQueryData(chatTopicKeys.merges("s1"))).toEqual({ b: "a" });
    expect(
      qc.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage("s1"))?.pages[0]?.messages.map(
        (m) => [m.id, m.topic_id],
      ),
    ).toEqual([
      ["m1", "a"],
      ["m2", null],
    ]);
    expect(qc.getQueryData(chatKeys.messagesPageForTopic("s1", "b"))).toBeUndefined();
  });
});

describe("applyChatTopicNoteChangedToCache", () => {
  it("leaves a note alone when the cache already has that revision", () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.note("t1"), note({ revision: 3 }));
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    applyChatTopicNoteChangedToCache(qc, { chat_session_id: "s1", topic_id: "t1", revision: 3 });
    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatTopicKeys.list("s1") });
  });
});

describe("editChatTopicNote", () => {
  it("shows the edit at once and stores the saved revision", async () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.note("t1"), note({ revision: 1 }));
    let resolve: (value: ChatTopicNote) => void = () => {};
    const put = stubApi(() => new Promise((r) => (resolve = r)));

    const result = editChatTopicNote(qc, "s1", "t1", (body) => ({ ...body, summary: "Draft plan" }));
    expect(qc.getQueryData<ChatTopicNote>(chatTopicKeys.note("t1"))?.summary).toBe("Draft plan");

    await vi.waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(put.mock.calls[0]?.[2]).toBe(1);
    resolve(note({ revision: 2, summary: "Draft plan" }));
    await expect(result).resolves.toBe("saved");
    expect(qc.getQueryData<ChatTopicNote>(chatTopicKeys.note("t1"))?.revision).toBe(2);
  });

  it("sends quick successive edits one after another on the latest revision", async () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.note("t1"), note({ revision: 1 }));
    const put = stubApi(async (revision, body) => note({ ...body, revision: revision + 1 }));

    const first = editChatTopicNote(qc, "s1", "t1", (body) => ({ ...body, status: "One" }));
    const second = editChatTopicNote(qc, "s1", "t1", (body) => ({ ...body, summary: "Two" }));
    await expect(first).resolves.toBe("saved");
    await expect(second).resolves.toBe("superseded");

    expect(put).toHaveBeenCalledTimes(1);
    expect(put.mock.calls[0]?.[3]).toMatchObject({ status: "One", summary: "Two" });
    expect(qc.getQueryData<ChatTopicNote>(chatTopicKeys.note("t1"))).toMatchObject({
      revision: 2,
      status: "One",
      summary: "Two",
    });
  });

  it("replaces the edit with the server's note on a revision conflict", async () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.note("t1"), note({ revision: 1 }));
    const server = note({ revision: 4, summary: "Written elsewhere" });
    stubApi(() => Promise.reject(new ApiError("conflict", 409, "Conflict", server)));

    const result = editChatTopicNote(qc, "s1", "t1", (body) => ({ ...body, summary: "Mine" }));
    await expect(result).resolves.toBe("conflict");
    expect(qc.getQueryData<ChatTopicNote>(chatTopicKeys.note("t1"))).toMatchObject({
      revision: 4,
      summary: "Written elsewhere",
    });
  });

  it("rolls back to the last saved note when the save fails", async () => {
    const qc = newClient();
    qc.setQueryData(chatTopicKeys.note("t1"), note({ revision: 1, summary: "Saved" }));
    stubApi(() => Promise.reject(new ApiError("boom", 500, "Server Error")));

    const result = editChatTopicNote(qc, "s1", "t1", (body) => ({ ...body, summary: "Lost" }));
    await expect(result).resolves.toBe("failed");
    expect(qc.getQueryData<ChatTopicNote>(chatTopicKeys.note("t1"))?.summary).toBe("Saved");
  });
});
