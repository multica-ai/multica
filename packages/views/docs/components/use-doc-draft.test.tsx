import { act, renderHook, cleanup } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { StrictMode, useEffect, type ReactNode } from "react";
import type { Doc } from "@multica/core/types";
import { api, ApiError } from "@multica/core/api";
import { docKeys, setDocDraft, useDocDraftStore } from "@multica/core/docs";
import {
  clearClientSessionData,
  setCurrentWorkspace,
} from "@multica/core/platform";
import { useDocDraft } from "./use-doc-draft";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-review" }));
const auth = vi.hoisted(() => ({
  user: { id: "u1" } as { id: string } | null,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(vi.fn(), { getState: () => auth }),
}));
vi.mock("@multica/core/api", () => ({
  api: { updateDoc: vi.fn(), getDoc: vi.fn() },
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      public status: number,
      public statusText: string,
      public body: unknown,
    ) {
      super(message);
    }
  },
}));

const doc: Doc = {
  id: "doc-review",
  workspaceId: "ws-review",
  folderId: null,
  title: "Runbook",
  content: "Original",
  revision: 1,
  versionCount: 1,
  visibility: "workspace",
  ownerId: null,
  createdByType: "member",
  createdById: "u1",
  updatedByType: "member",
  updatedById: "u1",
  createdAt: "2026-11-09T00:00:00Z",
  updatedAt: "2026-11-09T00:00:00Z",
};

beforeEach(async () => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  auth.user = { id: "u1" };
  setCurrentWorkspace("review", "ws-review");
  await Promise.resolve();
  useDocDraftStore.getState().clearDraft();
  vi.mocked(api.getDoc).mockResolvedValue(doc);
  vi.mocked(api.updateDoc).mockImplementation(async (_id, data) => ({
    ...doc,
    ...data,
    revision: data.baseRevision + 1,
    versionCount: data.baseRevision + 1,
  }));
});
afterEach(() => {
  auth.user = null;
  cleanup();
  setCurrentWorkspace(null, null);
  vi.clearAllTimers();
  vi.useRealTimers();
});
function mount(strict = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const view = renderHook(() => useDocDraft(doc), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        {strict ? <StrictMode>{children}</StrictMode> : children}
      </QueryClientProvider>
    ),
  });
  return { ...view, client };
}

it("keeps the last synced revision for edits carried out of a live session", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Carried edit" }, { ...doc, revision: 7 }));
  await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
  expect(api.updateDoc).toHaveBeenCalledWith(doc.id, expect.objectContaining({
    baseRevision: 7, content: "Carried edit",
  }));
});

function deferredSave() {
  let resolve!: (value: Doc) => void;
  const promise = new Promise<Doc>((done) => {
    resolve = done;
  });
  vi.mocked(api.updateDoc).mockReturnValueOnce(promise);
  return resolve;
}

it("saves after the debounce while the editor stays mounted", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Edited" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledWith(doc.id, {
    title: doc.title,
    content: "Edited",
    baseRevision: 1,
  });
});

it("saves after the last edit even when the editor rerenders", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Edited" }));

  for (let elapsed = 500; elapsed < 1500; elapsed += 500) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });
    view.rerender();
    expect(api.updateDoc).not.toHaveBeenCalled();
  }

  await act(async () => {
    await vi.advanceTimersByTimeAsync(500);
  });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, {
    title: doc.title,
    content: "Edited",
    baseRevision: 1,
  });
});

it("saves the last edit when navigating away during the debounce", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Edited" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(100);
  });
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).toHaveBeenCalledWith(doc.id, {
    title: doc.title,
    content: "Edited",
    baseRevision: 1,
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
  expect(useDocDraftStore.getState().draft.entries).toEqual({});
});

it("keeps the debounce while typing and saves both the final title and content on exit", async () => {
  const view = mount(true);
  act(() => view.result.current.change({ title: "Renamed" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1000);
  });
  act(() => view.result.current.change({ content: "Final edit" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, {
    title: "Renamed",
    content: "Final edit",
    baseRevision: 1,
  });
});

it("includes the final update published by child editor cleanup", async () => {
  const client = new QueryClient();
  function EditorCleanup({
    change,
  }: {
    change: ReturnType<typeof useDocDraft>["change"];
  }) {
    useEffect(() => () => change({ content: "Last editor update" }), [change]);
    return null;
  }
  function Editor() {
    const { change } = useDocDraft(doc);
    return <EditorCleanup change={change} />;
  }
  const { render } = await import("@testing-library/react");
  const view = render(
    <QueryClientProvider client={client}>
      <Editor />
    </QueryClientProvider>,
  );
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, {
    title: doc.title,
    content: "Last editor update",
    baseRevision: 1,
  });
});

it("drains edits made during an in-flight save after navigation using its new revision", async () => {
  const resolve = deferredSave();
  const view = mount();
  act(() => view.result.current.change({ content: "First edit" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1500);
  });
  act(() =>
    view.result.current.change({ title: "Renamed", content: "Final edit" }),
  );
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);

  await act(async () => {
    resolve({ ...doc, content: "First edit", revision: 2 });
  });

  expect(api.updateDoc).toHaveBeenNthCalledWith(2, doc.id, {
    title: "Renamed",
    content: "Final edit",
    baseRevision: 2,
  });
  expect(useDocDraftStore.getState().draft.entries).toEqual({});
});

it.each(["error", "conflict"])(
  "preserves the local draft on %s without retrying on unmount",
  async (kind) => {
    const { ApiError } = await import("@multica/core/api");
    vi.mocked(api.updateDoc).mockRejectedValue(
      kind === "conflict"
        ? new ApiError("Changed", 409, "Conflict", {
            code: "revision_conflict",
          })
        : new Error("Offline"),
    );
    const view = mount();
    act(() => view.result.current.change({ content: "Local edit" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1500);
    });
    expect(view.result.current.status).toBe(kind);
    view.unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(api.updateDoc).toHaveBeenCalledTimes(1);
    expect(
      useDocDraftStore.getState().draft.entries["ws-review:doc-review"],
    ).toMatchObject({
      content: "Local edit",
      baseContent: "Original",
      baseRevision: 1,
    });
  },
);

it("retains the draft if the navigation flush conflicts and preserves it when reloading", async () => {
  const { ApiError } = await import("@multica/core/api");
  vi.mocked(api.updateDoc).mockRejectedValue(
    new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
  );
  const view = mount();
  act(() => view.result.current.change({ content: "Local edit" }));
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
  const reopened = mount();
  expect(reopened.result.current.draft.content).toBe("Local edit");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1500);
  });
  expect(reopened.result.current.status).toBe("conflict");
  vi.mocked(api.getDoc).mockResolvedValue({
    ...doc,
    content: "Remote edit",
    revision: 2,
  });
  await act(async () => {
    await reopened.result.current.reload();
  });
  expect(reopened.result.current.draft).toMatchObject({
    content: "Remote edit",
    baseRevision: 2,
    backup: { title: doc.title, content: "Local edit" },
  });
});

it("stops saving a doc refused as too long until the next edit", async () => {
  const { ApiError } = await import("@multica/core/api");
  vi.mocked(api.updateDoc).mockRejectedValueOnce(
    new ApiError("too long", 413, "Payload Too Large", {
      code: "field_too_long",
      field: "content",
      max_chars: 65536,
      actual_chars: 65600,
    }),
  );
  const view = mount();
  act(() => view.result.current.change({ content: "Long" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(view.result.current.status).toBe("too_long");
  expect(view.result.current.tooLong).toEqual({ max: 65536, actual: 65600 });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);

  act(() => view.result.current.change({ content: "Short" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(2);
  expect(view.result.current.status).toBe("saved");
});

it("saves a draft shortened while a save refused as too long was in flight", async () => {
  const { ApiError } = await import("@multica/core/api");
  let refuse!: (error: unknown) => void;
  vi.mocked(api.updateDoc).mockReturnValueOnce(
    new Promise<Doc>((_, reject) => {
      refuse = reject;
    }),
  );
  const view = mount();
  act(() => view.result.current.change({ content: "Long" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
  act(() => view.result.current.change({ content: "Short" }));
  await act(async () => {
    refuse(
      new ApiError("too long", 413, "Payload Too Large", {
        code: "field_too_long",
        max_chars: 65536,
        actual_chars: 65600,
      }),
    );
    await vi.advanceTimersByTimeAsync(0);
  });
  expect(view.result.current.status).not.toBe("too_long");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(2);
  expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, expect.objectContaining({ content: "Short" }));
  expect(view.result.current.status).toBe("saved");
});

it("does not flush or resurrect drafts after session cleanup", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "A's draft" }));
  act(() => {
    clearClientSessionData(view.client);
    auth.user = null;
  });
  view.unmount();
  // A pending child editor callback must not restore the erased draft.
  act(() => view.result.current.change({ content: "A's pending update" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
  expect(useDocDraftStore.getState().draft.entries).toEqual({});
});

it("does not repopulate another account's cache or draft from a late save response", async () => {
  const resolve = deferredSave();
  const view = mount();
  act(() => view.result.current.change({ content: "A's edit" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1500);
  });
  act(() => {
    clearClientSessionData(view.client);
    auth.user = { id: "u2" };
    setDocDraft("ws-review:doc-review", {
      title: doc.title,
      content: "B's edit",
      baseTitle: doc.title,
      baseContent: doc.content,
      baseRevision: 1,
    });
  });
  const nextAccountDrafts = useDocDraftStore.getState().draft.entries;
  view.unmount();
  await act(async () => {
    resolve({ ...doc, content: "A's edit", revision: 2 });
  });
  expect(view.client.getQueryCache().getAll()).toEqual([]);
  expect(useDocDraftStore.getState().draft.entries).toEqual(nextAccountDrafts);
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
});

it("does not send the old document to a different workspace on exit", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "A's draft" }));
  act(() => setCurrentWorkspace("other", "ws-other"));
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
});

it("settles an in-flight save without writing the old workspace's draft into the new one", async () => {
  const resolve = deferredSave();
  const view = mount();
  act(() => view.result.current.change({ content: "A's edit" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1500);
  });
  act(() => setCurrentWorkspace("other", "ws-other"));
  await act(async () => {
    resolve({ ...doc, content: "A's edit", revision: 2 });
  });
  expect(view.result.current.status).toBe("saved");
  expect(view.client.getQueryCache().getAll()).toEqual([]);
  expect(useDocDraftStore.getState().draft.entries).toEqual({});
});

it("keeps showing the saved content while the doc prop catches up", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Edited at the end" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
  // The hook still receives the pre-save `doc`; the editor must not be handed
  // the old content (it would reset the caret).
  expect(view.result.current.draft.content).toBe("Edited at the end");
  expect(view.result.current.dirty).toBe(false);
  act(() => view.result.current.change({ title: "Renamed" }));
  expect(view.result.current.draft).toMatchObject({
    title: "Renamed",
    content: "Edited at the end",
    baseRevision: 2,
  });
});

it("keeps a space typed at the end of the title after the server saves it trimmed", async () => {
  // The API trims titles. Pausing after a space must not drop it from the
  // field, or the next word typed joins the previous one.
  vi.mocked(api.updateDoc).mockImplementation(async (_id, data) => ({
    ...doc,
    ...data,
    title: (data.title ?? doc.title).trim(),
    revision: data.baseRevision + 1,
    versionCount: data.baseRevision + 1,
  }));
  const view = mount();
  act(() => view.result.current.change({ title: "Release " }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
  expect(view.result.current.draft.title).toBe("Release ");
  expect(view.result.current.dirty).toBe(false);

  // The trimmed title is saved: nothing is sent again while the field rests.
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);

  // A body edit keeps the space too.
  act(() => view.result.current.change({ content: "Body" }));
  expect(view.result.current.draft.title).toBe("Release ");
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
    title: "Release",
    content: "Body",
    baseRevision: 2,
  });
  expect(view.result.current.draft.title).toBe("Release ");

  act(() => view.result.current.change({ title: "Release notes" }));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1600);
  });
  expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
    title: "Release notes",
    content: "Body",
    baseRevision: 3,
  });
  expect(view.result.current.draft.title).toBe("Release notes");
});

it("sends nothing while the doc is edited live, not even on exit", async () => {
  const client = new QueryClient();
  setDocDraft("ws-review:doc-review", {
    title: doc.title,
    content: "Left over from an earlier solo session",
    baseTitle: doc.title,
    baseContent: doc.content,
    baseRevision: 1,
  });
  const view = renderHook(() => useDocDraft(doc, false), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  view.unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
});

it("sets unsaved edits aside as a backup instead of saving them", async () => {
  const view = mount();
  act(() => view.result.current.change({ content: "Stale edit" }));
  act(() => view.result.current.setAside());
  expect(view.result.current.dirty).toBe(false);
  expect(useDocDraftStore.getState().draft.entries["ws-review:doc-review"]).toMatchObject({
    content: doc.content,
    backup: { title: doc.title, content: "Stale edit" },
  });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
});

describe("a save sent as the page closed", () => {
  // Its answer had no page left to reach, so the draft outlives it.
  const landed = { ...doc, content: "Last words", revision: 2 };
  const leftover = {
    title: doc.title,
    content: "Last words",
    baseTitle: doc.title,
    baseContent: doc.content,
    baseRevision: 1,
  };
  const open = (initial: Doc) => {
    const client = new QueryClient();
    const view = renderHook((props: { doc: Doc }) => useDocDraft(props.doc), {
      initialProps: { doc: initial },
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    });
    /** What the page does when the doc query has a newer doc. */
    const refresh = (next: Doc) => {
      act(() => { client.setQueryData(docKeys.detail("ws-review", doc.id), next); });
      view.rerender({ doc: next });
    };
    return { ...view, client, refresh };
  };

  it("does not send the draft again once the server has it", async () => {
    setDocDraft("ws-review:doc-review", leftover);
    const view = open(landed);
    await act(async () => { await vi.advanceTimersByTimeAsync(1600); });

    expect(api.updateDoc).not.toHaveBeenCalled();
    expect(useDocDraftStore.getState().draft.entries["ws-review:doc-review"]).toBeUndefined();
    expect(view.result.current.draft.content).toBe("Last words");
  });

  describe("with another edit typed while it was in flight", () => {
    // Types `content` while "First edit" is being saved, then loses the page
    // without ever seeing the answer. Safari fails the request first (`failed`).
    async function leave(content: string, failed = false) {
      let fail = (_: unknown) => {};
      vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
      const view = open(doc);
      act(() => view.result.current.change({ content: "First edit" }));
      await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
      act(() => view.result.current.change({ content }));
      if (failed) await act(async () => fail(new TypeError("Load failed")));
      act(() => view.result.current.saveOnLeave());
      expect(api.updateDoc).toHaveBeenCalledTimes(1);
      view.unmount();
      vi.mocked(api.updateDoc).mockClear();
    }

    it.each([
      ["Second edit", false],
      [doc.content, false],
      ["Second edit", true],
      [doc.content, true],
    ])("saves it (%s, request failed: %s) on the next open, without a conflict", async (content, failed) => {
      await leave(content, failed);
      const view = open({ ...doc, content: "First edit", revision: 2 });
      expect(view.result.current.draft.content).toBe(content);
      await act(async () => { await vi.advanceTimersByTimeAsync(1600); });

      expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, {
        title: doc.title, content, baseRevision: 2,
      });
      expect(view.result.current.status).toBe("saved");
    });

    it("settles the conflict when the page came back before that save landed", async () => {
      await leave("Second edit");
      vi.mocked(api.updateDoc).mockRejectedValueOnce(
        new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
      );
      const view = open(doc);
      await act(async () => { await vi.advanceTimersByTimeAsync(1600); });
      expect(view.result.current.status).toBe("conflict");

      view.rerender({ doc: { ...doc, content: "First edit", revision: 2 } });
      await act(async () => { await vi.advanceTimersByTimeAsync(1600); });
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: "Second edit", baseRevision: 2,
      });
      expect(view.result.current.status).toBe("saved");
    });

    it("still builds on the old revision when that save never landed", async () => {
      await leave("Second edit");
      open(doc);
      await act(async () => { await vi.advanceTimersByTimeAsync(1600); });
      expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, {
        title: doc.title, content: "Second edit", baseRevision: 1,
      });
    });

    it("still conflicts with a change someone else made", async () => {
      await leave("Second edit");
      vi.mocked(api.updateDoc).mockRejectedValueOnce(
        new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
      );
      const view = open({ ...doc, content: "Someone else's edit", revision: 2 });
      await act(async () => { await vi.advanceTimersByTimeAsync(1600); });
      expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, expect.objectContaining({ baseRevision: 1 }));
      expect(view.result.current.status).toBe("conflict");
    });
  });

  // Safari delivers a save sent as the page asks to close, but never answers a
  // page that then stays. The request fails after a while.
  describe("when the page stays and the save gets no answer", () => {
    const refreshed = { ...doc, content: "First edit", revision: 2 };
    /** Sends "First edit", types `next` behind it, then fails that save. The server has `latest`. */
    async function unanswered(next: string, latest: Doc | Error) {
      if (latest instanceof Error) vi.mocked(api.getDoc).mockRejectedValue(latest);
      else vi.mocked(api.getDoc).mockResolvedValue(latest);
      let fail = (_: unknown) => {};
      vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
      const view = open(doc);
      act(() => view.result.current.change({ content: "First edit" }));
      act(() => view.result.current.saveOnLeave());
      act(() => view.result.current.change({ content: next }));
      await act(async () => fail(new TypeError("No answer")));
      return view;
    }
    const wait = () => act(async () => { await vi.advanceTimersByTimeAsync(1600); });

    it.each(["Second edit", doc.content])("goes on saving (%s) when the server has it", async (next) => {
      const view = await unanswered(next, refreshed);
      await wait();
      expect(api.updateDoc).toHaveBeenCalledTimes(2);
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: next, baseRevision: 2,
      });
      expect(view.result.current).toMatchObject({ status: "saved", draft: { content: next } });
    });

    it("is saved when nothing was typed since", async () => {
      const view = await unanswered("First edit", refreshed);
      await wait();
      expect(api.updateDoc).toHaveBeenCalledTimes(1);
      expect(view.result.current).toMatchObject({
        status: "saved", dirty: false, draft: { content: "First edit" },
      });
    });

    it("offers a retry when the server does not have it, and sends nothing by itself", async () => {
      const view = await unanswered("Second edit", doc);
      await wait();
      expect(api.updateDoc).toHaveBeenCalledTimes(1);
      expect(view.result.current.status).toBe("error");

      await act(() => view.result.current.retry());
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: "Second edit", baseRevision: 1,
      });
      expect(view.result.current.status).toBe("saved");
    });

    it("saves the next edit after an undo of a save that never landed", async () => {
      const view = await unanswered(doc.content, doc);
      expect(view.result.current.status).toBe("saved");
      act(() => view.result.current.change({ content: "Third edit" }));
      await wait();
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: "Third edit", baseRevision: 1,
      });
    });

    it("undoes the save again when it lands late", async () => {
      const view = await unanswered(doc.content, doc);
      view.rerender({ doc: refreshed });
      await wait();
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: doc.content, baseRevision: 2,
      });
      expect(view.result.current).toMatchObject({ status: "saved", draft: { content: doc.content } });
    });

    it("keeps the draft, as a conflict, when someone else changed the doc", async () => {
      const view = await unanswered("Second edit", { ...doc, content: "Someone else's edit", revision: 3 });
      await wait();
      expect(api.updateDoc).toHaveBeenCalledTimes(1);
      vi.mocked(api.updateDoc).mockRejectedValueOnce(
        new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
      );
      await act(() => view.result.current.retry());
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, expect.objectContaining({ baseRevision: 1 }));
      expect(view.result.current).toMatchObject({ status: "conflict", draft: { content: "Second edit" } });
    });

    it("keeps an undo, as a conflict, when someone else changed the title on top of the save", async () => {
      const view = await unanswered(doc.content, { ...refreshed, title: "Renamed", revision: 3 });
      await wait();
      expect(api.updateDoc).toHaveBeenCalledTimes(1);
      expect(view.result.current).toMatchObject({ status: "conflict", draft: { content: doc.content } });
    });

    it("ignores a check that comes back after the doc was refreshed past it", async () => {
      let answer = (_: Doc) => {};
      vi.mocked(api.getDoc).mockReturnValueOnce(new Promise((resolve) => { answer = resolve; }));
      const view = await unanswered("First edit", refreshed);
      const theirs = { ...doc, content: "Someone else's edit", revision: 3 };
      view.refresh(refreshed);
      view.refresh(theirs);

      await act(async () => answer(refreshed));
      view.rerender({ doc: theirs });
      expect(view.client.getQueryData(docKeys.detail("ws-review", doc.id))).toEqual(theirs);
      expect(view.result.current).toMatchObject({ status: "saved", draft: { content: theirs.content } });
    });

    it("ignores a check that comes back after a newer save", async () => {
      let answer = (_: Doc) => {};
      vi.mocked(api.getDoc).mockReturnValueOnce(new Promise((resolve) => { answer = resolve; }));
      const view = await unanswered(doc.content, refreshed);
      await act(() => view.result.current.retry());
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, expect.objectContaining({ baseRevision: 2 }));

      await act(async () => answer(refreshed));
      view.rerender({ doc });
      expect(view.result.current).toMatchObject({ status: "saved", draft: { content: doc.content } });
    });

    it.each(["Second edit", doc.content])("goes on from a retry once the server can be asked (%s)", async (next) => {
      const view = await unanswered(next, new TypeError("Load failed"));
      expect(view.result.current.status).toBe("error");
      vi.mocked(api.getDoc).mockResolvedValue(refreshed);
      await act(() => view.result.current.retry());
      expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, {
        title: doc.title, content: next, baseRevision: 2,
      });
      expect(view.result.current.status).toBe("saved");
    });
  });

  it("settles the conflict when the page came back before the save landed", async () => {
    vi.mocked(api.updateDoc).mockRejectedValueOnce(
      new ApiError("Changed", 409, "Conflict", { code: "revision_conflict" }),
    );
    setDocDraft("ws-review:doc-review", leftover);
    const view = open(doc);
    await act(async () => { await vi.advanceTimersByTimeAsync(1600); });
    expect(view.result.current.status).toBe("conflict");

    view.rerender({ doc: landed });

    expect(view.result.current.status).toBe("saved");
    expect(useDocDraftStore.getState().draft.entries["ws-review:doc-review"]).toBeUndefined();
  });
});
