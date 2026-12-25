import { act, cleanup, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import type { Doc } from "@multica/core/types";
import { api } from "@multica/core/api";
import { useLiveDocTitle } from "./use-live-doc-title";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/api", () => ({ api: { updateDoc: vi.fn() } }));

const doc: Doc = {
  id: "doc",
  workspaceId: "ws",
  folderId: null,
  title: "Runbook",
  content: "Body",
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

beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  vi.mocked(api.updateDoc).mockImplementation(async (_id, data) => ({
    ...doc,
    title: (data.title ?? doc.title).trim(),
    revision: data.baseRevision + 1,
  }));
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function mount(initial: { doc: Doc; enabled: boolean }) {
  const client = new QueryClient();
  return renderHook((props: { doc: Doc; enabled: boolean }) => useLiveDocTitle(props.doc, props.enabled), {
    initialProps: initial,
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
}

it("saves after a pause, even while collaborators keep bumping the revision", async () => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Release runbook"));
  for (let revision = 2; revision <= 4; revision++) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(200);
    });
    view.rerender({ doc: { ...doc, revision }, enabled: true });
  }
  expect(api.updateDoc).not.toHaveBeenCalled();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(200);
  });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, { baseRevision: 4, title: "Release runbook" });
});

it("saves a title typed just before leaving the page", async () => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  view.unmount();
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, { baseRevision: 1, title: "Renamed" });
});

it("saves a title typed just before the page is reloaded, once", async () => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, { baseRevision: 1, title: "Renamed" });
  await act(async () => { await vi.advanceTimersByTimeAsync(800); });
  expect(api.updateDoc).toHaveBeenCalledOnce();
});

// Safari fails the request before `pagehide`, although the server may have it.
it.each(["in flight", "failed just before"])("undoes a save %s when the page is reloaded right after a revert", async (state) => {
  let fail = (_: unknown) => {};
  vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => { await vi.advanceTimersByTimeAsync(800); });
  act(() => view.result.current.change(doc.title));
  if (state !== "in flight") await act(async () => fail(new TypeError("Load failed")));
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(vi.mocked(api.updateDoc).mock.calls.map(([, data]) => data.title)).toEqual(["Renamed", doc.title]);
});

it.each(["saved", "refused"])("sends nothing on a reload once the title was %s", async (state) => {
  if (state === "refused") vi.mocked(api.updateDoc).mockRejectedValueOnce(new Error("refused"));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => { await vi.advanceTimersByTimeAsync(800); });
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(api.updateDoc).toHaveBeenCalledTimes(1);
});

it.each([
  ["reload", "pagehide", "in flight", 2],
  ["reload", "pagehide", "failed", 2],
  ["back", "popstate", "in flight", 1],
  ["back", "popstate", "failed", 2],
])("on a %s (%s), sends a title whose save is %s %i times in all", async (_how, event, state, times) => {
  let fail = (_: unknown) => {};
  vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => { await vi.advanceTimersByTimeAsync(800); });
  if (state === "failed") await act(async () => fail(new TypeError("Load failed")));
  act(() => { window.dispatchEvent(new Event(event)); });
  expect(vi.mocked(api.updateDoc).mock.calls.map(([, data]) => data.title)).toEqual(Array(times).fill("Renamed"));
});

// Safari closes a tab after `beforeunload`, without a `pagehide`.
it.each([
  ["typed just before", "", ["Renamed"]],
  ["undone behind a save in flight", doc.title, ["Renamed", doc.title]],
  ["changed behind a save in flight", "Final", ["Renamed", "Final"]],
])("sends a title %s on beforeunload, and only once", async (_state, latest, sent) => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  if (latest) {
    vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise(() => {}));
    await act(async () => { await vi.advanceTimersByTimeAsync(800); });
    act(() => view.result.current.change(latest));
  }
  const titles = () => vi.mocked(api.updateDoc).mock.calls.map(([, data]) => data.title);
  act(() => { window.dispatchEvent(new Event("beforeunload")); });
  expect(titles()).toEqual(sent);
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(titles()).toEqual(sent);
});

it("sends a title again when its save was cut off between beforeunload and pagehide", async () => {
  vi.mocked(api.updateDoc).mockRejectedValue(new TypeError("Load failed"));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => { window.dispatchEvent(new Event("beforeunload")); });
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(api.updateDoc).toHaveBeenCalledTimes(2);
});

it("sends a title typed between beforeunload and pagehide", () => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  act(() => { window.dispatchEvent(new Event("beforeunload")); });
  act(() => view.result.current.change("Final"));
  act(() => { window.dispatchEvent(new Event("pagehide")); });
  expect(vi.mocked(api.updateDoc).mock.calls.map(([, data]) => data.title)).toEqual(["Renamed", "Final"]);
});

it("saves at once when the field loses focus", async () => {
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  act(() => view.result.current.blur());
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, { baseRevision: 1, title: "Renamed" });
});

it("offers a retry after a failed save", async () => {
  vi.mocked(api.updateDoc).mockRejectedValueOnce(new Error("Offline"));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(900);
  });
  expect(view.result.current.failed).toBe(true);
  await act(async () => {
    view.result.current.retry();
  });
  expect(api.updateDoc).toHaveBeenCalledTimes(2);
  expect(view.result.current.failed).toBe(false);
});

describe("undoing a title whose save got no answer", () => {
  async function undone() {
    const view = mount({ doc, enabled: true });
    act(() => view.result.current.change("Renamed"));
    vi.mocked(api.updateDoc).mockRejectedValueOnce(new TypeError("No answer"));
    await act(async () => { window.dispatchEvent(new Event("beforeunload")); });
    act(() => view.result.current.change(doc.title));
    return view;
  }

  it("is saved by a retry", async () => {
    const view = await undone();
    expect(view.result.current.failed).toBe(true);
    await act(async () => view.result.current.retry());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 1, title: doc.title });
    expect(api.updateDoc).toHaveBeenCalledTimes(2);
    expect(view.result.current.failed).toBe(false);
  });

  it("is saved when the field loses focus", async () => {
    const view = await undone();
    await act(async () => view.result.current.blur());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 1, title: doc.title });
    expect(view.result.current).toMatchObject({ failed: false, value: doc.title });
  });

  it("is what a retry sends, even after the first title came in late", async () => {
    const view = await undone();
    vi.mocked(api.updateDoc).mockRejectedValueOnce(new TypeError("Load failed"));
    await act(async () => view.result.current.blur());
    view.rerender({ doc: { ...doc, title: "Renamed", revision: 2 }, enabled: true });
    await act(async () => { await vi.advanceTimersByTimeAsync(900); });
    expect(api.updateDoc).toHaveBeenCalledTimes(2);

    await act(async () => view.result.current.retry());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 2, title: doc.title });
  });

  it("is sent again when the page closes before the field's own save is answered", async () => {
    const view = await undone();
    vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise(() => {}));
    act(() => view.result.current.blur());
    act(() => { window.dispatchEvent(new Event("beforeunload")); });
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(vi.mocked(api.updateDoc).mock.calls.map(([, data]) => data.title)).toEqual([
      "Renamed", doc.title, doc.title,
    ]);
  });

  it.each(["saved", "failed", "in flight"])("gives way to a title someone else chose (undo %s)", async (state) => {
    const view = await undone();
    if (state === "failed") vi.mocked(api.updateDoc).mockRejectedValueOnce(new TypeError("Load failed"));
    let fail = (_: unknown) => {};
    if (state === "in flight") vi.mocked(api.updateDoc).mockReturnValueOnce(new Promise((_, reject) => { fail = reject; }));
    await act(async () => view.result.current.blur());
    view.rerender({ doc: { ...doc, title: "Theirs", revision: 3 }, enabled: true });
    await act(async () => fail(new TypeError("Load failed")));
    expect(view.result.current).toMatchObject({ value: "Theirs", failed: false });

    await act(async () => view.result.current.retry());
    await act(async () => { await vi.advanceTimersByTimeAsync(900); });
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(api.updateDoc).toHaveBeenCalledTimes(2);
  });

  it("is saved even if the first title was refused when sent again", async () => {
    const view = mount({ doc, enabled: true });
    vi.mocked(api.updateDoc)
      .mockRejectedValueOnce(new TypeError("No answer"))
      .mockRejectedValueOnce(new Error("refused"));
    act(() => view.result.current.change("Renamed"));
    await act(async () => { await vi.advanceTimersByTimeAsync(800); });
    await act(async () => view.result.current.retry());
    act(() => view.result.current.change(doc.title));
    await act(async () => view.result.current.blur());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 1, title: doc.title });
    expect(view.result.current.failed).toBe(false);
  });

  // The doc's own titles, in the order the page hears of them.
  it.each([
    ["the first title came in before the undo was sent", ["Renamed"], ["Theirs"]],
    ["they put the first title back", [], ["Theirs", "Renamed"]],
  ])("gives way to someone else when %s", async (_when, before, after) => {
    const view = await undone();
    let revision = 1;
    const hear = (title: string) => {
      revision += 1;
      view.rerender({ doc: { ...doc, title, revision }, enabled: true });
    };
    before.forEach(hear);
    vi.mocked(api.updateDoc).mockRejectedValueOnce(new TypeError("Load failed"));
    await act(async () => view.result.current.blur());
    expect(view.result.current.failed).toBe(true);
    after.forEach(hear);
    expect(view.result.current).toMatchObject({ value: after.at(-1), failed: false });

    await act(async () => { await vi.advanceTimersByTimeAsync(900); });
    await act(async () => view.result.current.retry());
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(api.updateDoc).toHaveBeenCalledTimes(2);

    act(() => view.result.current.change(doc.title));
    act(() => view.result.current.blur());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: revision, title: doc.title });
  });

  it("does not hold back a title typed after it when someone else changes the doc's", async () => {
    const view = await undone();
    vi.mocked(api.updateDoc).mockRejectedValueOnce(new TypeError("Load failed"));
    await act(async () => view.result.current.blur());
    act(() => view.result.current.change("Typed since"));
    view.rerender({ doc: { ...doc, title: "Theirs", revision: 3 }, enabled: true });
    await act(async () => { await vi.advanceTimersByTimeAsync(900); });
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 3, title: "Typed since" });
    expect(view.result.current).toMatchObject({ value: "Typed since", failed: false });
  });

  it("can be renamed back to the undone title after someone else changed it", async () => {
    const view = await undone();
    await act(async () => view.result.current.blur());
    view.rerender({ doc: { ...doc, title: "Theirs", revision: 3 }, enabled: true });
    act(() => view.result.current.change(doc.title));
    act(() => view.result.current.blur());
    expect(api.updateDoc).toHaveBeenLastCalledWith(doc.id, { baseRevision: 3, title: doc.title });
  });
});

it("has nothing to retry once a refused title was undone", async () => {
  vi.mocked(api.updateDoc).mockRejectedValueOnce(new Error("refused"));
  const view = mount({ doc, enabled: true });
  act(() => view.result.current.change("Renamed"));
  await act(async () => { await vi.advanceTimersByTimeAsync(800); });
  expect(view.result.current.failed).toBe(true);
  act(() => view.result.current.change(doc.title));
  act(() => view.result.current.blur());
  expect(view.result.current.failed).toBe(false);
  await act(async () => view.result.current.retry());
  expect(api.updateDoc).toHaveBeenCalledOnce();
});

it("holds a title typed while connecting and saves it once live", async () => {
  const view = mount({ doc, enabled: false });
  act(() => view.result.current.change("Typed early"));
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2000);
  });
  expect(api.updateDoc).not.toHaveBeenCalled();
  expect(view.result.current.value).toBe("Typed early");
  view.rerender({ doc, enabled: true });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(900);
  });
  expect(api.updateDoc).toHaveBeenCalledExactlyOnceWith(doc.id, { baseRevision: 1, title: "Typed early" });
});

it("hands a title typed while connecting to the solo draft", () => {
  const view = mount({ doc, enabled: false });
  act(() => view.result.current.change("Typed early"));
  let taken: string | null = null;
  act(() => {
    taken = view.result.current.take();
  });
  expect(taken).toBe("Typed early");
  expect(view.result.current.value).toBe(doc.title);
  view.unmount();
  expect(api.updateDoc).not.toHaveBeenCalled();
});
