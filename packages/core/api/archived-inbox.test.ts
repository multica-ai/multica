// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { EMPTY_INBOX_FILTERS, type InboxFilters } from "../inbox/filter-store";

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown) {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

describe("archived inbox API", () => {
  it("sends cursor, lookup and every archive filter dimension and maps the page", async () => {
    const fetch = respond({ items: [], next_cursor: null, has_more: false });
    const api = new ApiClient("https://api.example.test");
    // The archive has no agent dimension; a selection carried in from the
    // active inbox must not reach the server.
    const filters: InboxFilters = {
      ...EMPTY_INBOX_FILTERS,
      statuses: ["in_review"], priorities: ["high"], actors: ["system"], unreadOnly: true, agent: "idle",
      labels: ["label-1"], negated: ["label"],
    };
    await expect(api.listArchivedInboxPage(filters, { cursor: "cursor-value", groupId: "group" })).resolves.toEqual({ items: [], nextCursor: null, hasMore: false });
    const url = new URL(fetch.mock.calls[0]![0]);
    expect(url.pathname).toBe("/api/inbox/archived/page");
    expect(Object.fromEntries(url.searchParams)).toEqual({
      statuses: "in_review", priorities: "high", actors: "system", unread_only: "true",
      labels: "label-1", negated: "label", limit: "50", cursor: "cursor-value", group_id: "group",
    });
  });

  it.each([
    {}, [], { items: [] }, { items: "wrong", next_cursor: null, has_more: false },
    { items: [], next_cursor: null, has_more: true },
    { items: [], next_cursor: "next", has_more: true },
    { items: [{ id: "broken" }], next_cursor: null, has_more: false },
  ])("rejects malformed pages instead of presenting an empty archive: %j", async (body) => {
    respond(body);
    await expect(new ApiClient("https://api.example.test").listArchivedInboxPage(EMPTY_INBOX_FILTERS))
      .rejects.toThrow("Invalid archived inbox page response");
  });

  it("maps complete facets and rejects incomplete or invalid counts", async () => {
    respond({ statuses: { in_review: 2 }, priorities: {}, actors: { system: 0 }, unread_count: 1 });
    const api = new ApiClient("https://api.example.test");
    // An older server sends no type / project / assignee / label counts.
    await expect(api.getArchivedInboxFacets(EMPTY_INBOX_FILTERS)).resolves.toEqual({
      statuses: { in_review: 2 }, priorities: {}, actors: { system: 0 }, unreadCount: 1,
      types: {}, projects: {}, assignees: {}, labels: {},
    });
    respond({ statuses: {}, priorities: {}, actors: {}, types: { mention: 1 }, projects: { none: 2 }, assignees: {}, labels: { l: 1 }, unread_count: 0 });
    await expect(api.getArchivedInboxFacets(EMPTY_INBOX_FILTERS)).resolves.toMatchObject({
      types: { mention: 1 }, projects: { none: 2 }, labels: { l: 1 },
    });
    for (const body of [{}, { statuses: {}, priorities: {}, actors: {}, unread_count: -1 }]) {
      respond(body);
      await expect(api.getArchivedInboxFacets(EMPTY_INBOX_FILTERS)).rejects.toThrow("Invalid archived inbox facets response");
    }
  });

  it("preserves source_context_retry_available across active and archived inbox responses", async () => {
    const api = new ApiClient("https://api.example.test");
    const baseRow = {
      id: "inbox-1",
      workspace_id: "ws-1",
      recipient_type: "member",
      recipient_id: "user-1",
      type: "quick_create_cancelled",
      severity: "info",
      issue_id: null,
      title: "Quick create cancelled",
      body: null,
      issue_status: null,
      read: false,
      archived: false,
      created_at: "2026-12-18T00:00:00Z",
      details: { task_id: "task-1", source_context_id: "ctx-1" },
    };
    respond([
      { ...baseRow, source_context_retry_available: true },
      { ...baseRow, id: "inbox-2", source_context_retry_available: false },
    ]);
    const list = await api.listInbox();
    expect(list.map((row) => row.source_context_retry_available)).toEqual([true, false]);

    respond({
      items: [{ ...baseRow, id: "inbox-3", archived: true, source_context_retry_available: false }],
      next_cursor: null,
      has_more: false,
    });
    const page = await api.listArchivedInboxPage(EMPTY_INBOX_FILTERS);
    expect(page.items[0]?.source_context_retry_available).toBe(false);
  });
});
