/**
 * @vitest-environment jsdom
 */
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { ApiError, setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { UnansweredError } from "../api/errors";
import { resetAllRegisteredDrafts } from "../drafts/cleanup-registry";
import { WorkspaceSlugProvider } from "../paths";
import { defaultStorage } from "../platform/storage";
import { setCurrentWorkspace } from "../platform/workspace-storage";
import type { Issue, UpdateIssueRequest } from "../types";
import { issueKeys } from "./queries";
import { getUnsavedIssueText, issueTextKey, setUnsavedIssueText } from "./stores/unsaved-issue-text-store";
import { useIssueTextSave } from "./use-issue-text-save";

vi.mock("../hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const auth = vi.hoisted(() => ({ userId: "user-1" as string | undefined }));
vi.mock("../auth", () => ({
  useAuthStore: { getState: () => ({ user: auth.userId ? { id: auth.userId } : null }) },
}));

const ISSUE = {
  id: "issue-1",
  workspace_id: "ws-1",
  identifier: "TEST-1",
  title: "Title",
  description: "Saved text",
  description_revision: 4,
  revision: 10,
  status: "todo",
  priority: "none",
  labels: [],
  metadata: {},
  properties: {},
} as unknown as Issue;

const DESCRIPTION = issueTextKey("acme", "issue-1", "description");
const TITLE = issueTextKey("acme", "issue-1", "title");
/** The workspace the page shows. */
let slug: string;

const conflict = (code: string) => new ApiError("raw server text", 409, "Conflict", { code });

let updateIssue: ReturnType<typeof vi.fn<(id: string, data: UpdateIssueRequest) => Promise<Issue>>>;
let getIssue: ReturnType<typeof vi.fn<() => Promise<Issue>>>;
let client: QueryClient;
/** The issue as the server has it. */
let server: Issue;

/** Answers saves by hand, so a test decides when each one settles. */
function holdSaves() {
  const held: { data: UpdateIssueRequest; land: () => void; fail: (error?: unknown) => void }[] = [];
  updateIssue.mockImplementation(
    (_id, data) =>
      new Promise((resolve, reject) => {
        held.push({
          data,
          land: () => resolve({ ...ISSUE, ...text(data), description_revision: 5 }),
          fail: (error = new Error("boom")) => reject(error),
        });
      }),
  );
  return held;
}
const text = (data: UpdateIssueRequest) => ({
  ...(data.title !== undefined && { title: data.title }),
  ...(data.description !== undefined && { description: data.description }),
});

const Providers = ({ children }: { children: ReactNode }) => (
  <WorkspaceSlugProvider slug={slug}>
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  </WorkspaceSlugProvider>
);

function render(field: "title" | "description" = "description", merges = false) {
  return renderHook(
    ({ issueId }) => {
      const { data } = useQuery<Issue>({ queryKey: issueKeys.detail("ws-1", issueId), queryFn: async () => server, staleTime: Infinity });
      return useIssueTextSave(issueId, field, data, () => merges);
    },
    { wrapper: Providers, initialProps: { issueId: "issue-1" } },
  );
}
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
/** Someone else changes the issue, and the page shows it. */
const changeOnServer = async (patch: Partial<Issue>) => {
  server = { ...server, ...patch };
  act(() => { client.setQueryData<Issue>(issueKeys.detail("ws-1", "issue-1"), (old) => ({ ...old!, ...patch })); });
  await flush();
};

beforeEach(() => {
  auth.userId = "user-1";
  slug = "acme";
  server = ISSUE;
  window.localStorage.clear();
  resetAllRegisteredDrafts();
  client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  client.setQueryData(issueKeys.detail("ws-1", "issue-1"), ISSUE);
  updateIssue = vi.fn(async (_id, data) => ({ ...ISSUE, ...text(data), description_revision: 5 }));
  getIssue = vi.fn(async () => server);
  setApiInstance({ updateIssue, getIssue } as unknown as ApiClient);
});
afterEach(() => {
  setCurrentWorkspace(null, null);
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event("pageshow"));
});

describe("useIssueTextSave", () => {
  it("saves quietly: nothing is reported or stored on the device", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "Edited", base: "Saved text", attachmentIds: ["a-1"] }));
    await flush();
    expect(held[0]!.data).toMatchObject({ description: "Edited", description_base: "Saved text", attachment_ids: ["a-1"] });
    expect(held[0]!.data.description_base_revision).toBeUndefined();
    expect(result.current.status).toBe("saved");
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
    act(() => held[0]!.land());
    await flush();
    expect(result.current.status).toBe("saved");
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
  });

  it("sends one save at a time and ends with the latest edit", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    act(() => result.current.save({ text: "Three", base: "Saved text" }));
    await flush();
    expect(held).toHaveLength(1);
    act(() => held[0]!.land());
    await flush();
    expect(held).toHaveLength(2);
    expect(held[1]!.data).toMatchObject({ description: "Three", description_base: "One" });
  });

  it("keeps the text of a failed save, later edits included, until a retry lands", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    await flush();
    act(() => held[0]!.fail());
    await flush();
    expect(result.current.status).toBe("failed");
    expect(result.current.unsaved).toMatchObject({ text: "Two", base: "Saved text", baseRevision: 4 });
    expect(JSON.parse(window.localStorage.getItem(DESCRIPTION)!).text).toBe("Two");

    act(() => result.current.retry());
    await waitFor(() => expect(held).toHaveLength(2));
    // The bar stays while the retry runs.
    expect(result.current).toMatchObject({ status: "failed", saving: true });
    expect(held[1]!.data).toMatchObject({ description: "Two", description_base: "Saved text", description_base_revision: 4 });
    act(() => held[1]!.land());
    await waitFor(() => expect(result.current.status).toBe("saved"));
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
  });

  it("tries again by itself when the reader keeps typing after a failure", async () => {
    updateIssue.mockRejectedValueOnce(new Error("boom"));
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("failed"));
    act(() => result.current.save({ text: "One more", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("saved"));
    expect(updateIssue).toHaveBeenLastCalledWith("issue-1", expect.objectContaining({ description: "One more", description_base_revision: 4 }));
  });

  it("drops the text when it is discarded", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("failed"));
    act(() => result.current.discard());
    expect(result.current).toMatchObject({ status: "saved", unsaved: undefined });
    expect(updateIssue).toHaveBeenCalledTimes(1);
  });

  it("has nothing left to save once the reader types the server's text back", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("failed"));
    act(() => result.current.save({ text: "Saved text", base: "Saved text" }));
    expect(result.current.status).toBe("saved");
    expect(updateIssue).toHaveBeenCalledTimes(1);
  });

  it("says offline and saves by itself once the connection is back", async () => {
    onlineManager.setOnline(false);
    const { result } = render();
    act(() => result.current.save({ text: "Written offline", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("offline"));
    expect(updateIssue).not.toHaveBeenCalled();
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Written offline");
    act(() => result.current.save({ text: "Written offline, twice", base: "Saved text" }));
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Written offline, twice");

    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(result.current.status).toBe("saved"));
    expect(updateIssue).toHaveBeenLastCalledWith("issue-1", expect.objectContaining({ description: "Written offline, twice" }));
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
  });

  it("waits for the connection when it drops while a save is on its way", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    act(() => onlineManager.setOnline(false));
    act(() => held[0]!.fail(new TypeError("Failed to fetch")));
    await waitFor(() => expect(result.current.status).toBe("offline"));
    act(() => onlineManager.setOnline(true));
    await waitFor(() => expect(held).toHaveLength(2));
    expect(held[1]!.data).toMatchObject({ description: "One", description_base_revision: 4 });

    // On its way for the first time, so there is no failure to report yet.
    await flush();
    expect(result.current).toMatchObject({ status: "saved", saving: true, unsaved: { text: "One" } });
    act(() => held[1]!.fail());
    await waitFor(() => expect(result.current.status).toBe("failed"));
  });

  it("keeps reporting a failure while it is tried again", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    act(() => held[0]!.fail());
    await waitFor(() => expect(result.current.status).toBe("failed"));
    act(() => result.current.retry());
    await flush();
    expect(result.current).toMatchObject({ status: "failed", saving: true });
    act(() => held[1]!.land());
    await waitFor(() => expect(result.current.status).toBe("saved"));
  });

  it("finds the text again after a reload, and leaves sending it to the reader", async () => {
    setUnsavedIssueText(DESCRIPTION, { text: "From before", base: "Saved text", baseRevision: 4 });
    const { result } = render();
    expect(result.current).toMatchObject({ status: "failed", unsaved: { text: "From before" } });
    await flush();
    expect(updateIssue).not.toHaveBeenCalled();
  });

  it("forgets stored text that reached the server after all", async () => {
    setUnsavedIssueText(DESCRIPTION, { text: "Saved text\n", base: "Older" });
    const { result } = render();
    expect(result.current.status).toBe("saved");
    await waitFor(() => expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined());
  });

  it("keeps an unfinished save when the page closes, and forgets it if the save lands", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("One");
    // Text the editor flushes on the same event.
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Two");
    act(() => { window.dispatchEvent(new Event("pageshow")); });
    act(() => held[0]!.land());
    await waitFor(() => expect(held).toHaveLength(2));
    act(() => held[1]!.land());
    await waitFor(() => expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined());
  });

  // Safari closes one of several tabs after `beforeunload`, without a `pagehide`.
  it("keeps unfinished saves from beforeunload on, unless the page stays", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    act(() => { window.dispatchEvent(new Event("beforeunload")); });
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("One");
    // Text the editor flushes on the same event.
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Two");

    // A link to a download leaves the page where it is.
    act(() => held[0]!.land());
    await waitFor(() => expect(held).toHaveLength(2));
    act(() => held[1]!.land());
    await waitFor(() => expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined());
    act(() => result.current.save({ text: "Three", base: "Two" }));
    await flush();
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
  });

  // Safari does not say how a save went that was on its way when the page stayed.
  describe("when leaving the page costs a save its answer", () => {
    /** Applies saves by the server's own rules, when a test says so. */
    function holdServer() {
      const held: { data: UpdateIssueRequest; arrive: () => void; answer: () => void; lose: (error?: Error) => void }[] = [];
      const apply = (data: UpdateIssueRequest) => {
        if (![undefined, server.revision].includes(data.expected_revision)) throw conflict("revision_conflict");
        if (data.title !== undefined && ![data.title_base, data.title].includes(server.title)) throw conflict("revision_conflict");
        if (data.description !== undefined && ![undefined, server.description_revision].includes(data.description_base_revision))
          throw conflict("revision_conflict");
        server = {
          ...server,
          ...text(data),
          revision: server.revision! + 1,
          description_revision: server.description_revision! + (data.description === undefined ? 0 : 1),
        };
        return server;
      };
      updateIssue.mockImplementation((_id, data) => new Promise((resolve, reject) => {
        held.push({
          data,
          arrive: () => { apply(data); },
          answer: () => { try { resolve(apply(data)); } catch (error) { reject(error as Error); } },
          lose: (error = new UnansweredError()) => reject(error),
        });
      }));
      return held;
    }
    /** Saves "One" as the page asks to close, and types on once it stayed. */
    async function stay(field: "title" | "description", next?: string, merges = false) {
      const held = holdServer();
      const { result } = render(field, merges);
      const base = ISSUE[field]!;
      act(() => {
        window.dispatchEvent(new Event("beforeunload"));
        result.current.save({ text: "One", base });
      });
      await flush();
      if (next) act(() => result.current.save({ text: next, base }));
      return { held, result };
    }
    const settled = (status: string) => async (result: { current: { status: string; saving: boolean } }) => {
      await flush();
      await waitFor(() => expect(result.current).toMatchObject({ status, saving: false }));
    };
    const saved = settled("saved");
    const failed = settled("failed");

    it("names the revision it started from, unlike other first saves", async () => {
      const { held } = await stay("description");
      expect(held[0]!.data).toMatchObject({ description: "One", description_base_revision: 4 });
    });

    it.each(["title", "description"] as const)("goes on from the save the server turns out to have (%s)", async (field) => {
      const { held, result } = await stay(field, "One two");
      act(() => { held[0]!.arrive(); held[0]!.lose(); });
      await waitFor(() => expect(held).toHaveLength(2));
      expect(result.current.status).toBe("saved");
      // Still on this device, in case the page does go away.
      expect(getUnsavedIssueText(issueTextKey("acme", "issue-1", field))?.text).toBe("One two");
      act(() => held[1]!.answer());
      await saved(result);
      expect(server[field]).toBe("One two");
      expect(getUnsavedIssueText(issueTextKey("acme", "issue-1", field))).toBeUndefined();
    });

    it("sends nothing more when the server has the latest text, and shows that", async () => {
      const { held, result } = await stay("description");
      act(() => { held[0]!.arrive(); held[0]!.lose(); });
      await saved(result);
      expect(held).toHaveLength(1);
      expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
      expect(client.getQueryData<Issue>(issueKeys.detail("ws-1", "issue-1"))?.description).toBe("One");
    });

    it.each(["title", "description"] as const)("never replaces what someone else saved after it (%s)", async (field) => {
      const { held, result } = await stay(field);
      act(() => held[0]!.arrive());
      server = { ...server, [field]: "Theirs", description_revision: 9 };
      act(() => held[0]!.lose());
      await failed(result);
      expect(held).toHaveLength(1);
      expect(server[field]).toBe("Theirs");
      expect(result.current.unsaved?.text).toBe("One");
      act(() => result.current.retry());
      await waitFor(() => expect(held).toHaveLength(2));
      act(() => held[1]!.answer());
      await waitFor(() => expect(result.current.status).toBe("conflict"));
      expect(server[field]).toBe("Theirs");
    });

    it.each(["title", "description"] as const)("keeps the newer text when the lost save arrives after it (%s)", async (field) => {
      const { held, result } = await stay(field, "One two");
      act(() => held[0]!.lose());
      await waitFor(() => expect(held).toHaveLength(2));
      act(() => held[1]!.answer());
      await waitFor(() => expect(held).toHaveLength(3));
      act(() => held[2]!.answer());
      await saved(result);
      expect(() => held[0]!.arrive()).toThrow();
      expect(server[field]).toBe("One two");
    });

    it.each(["title", "description"] as const)("does not call its own late save someone else's (%s)", async (field) => {
      const { held, result } = await stay(field, "One two");
      act(() => held[0]!.lose());
      await waitFor(() => expect(held).toHaveLength(2));
      act(() => { held[0]!.arrive(); held[1]!.answer(); });
      await waitFor(() => expect(held).toHaveLength(3));
      expect(result.current.status).toBe("saved");
      act(() => held[2]!.answer());
      await saved(result);
      expect(server[field]).toBe("One two");
    });

    it("offers a retry when the server cannot be asked", async () => {
      const { held, result } = await stay("description");
      getIssue.mockRejectedValue(new TypeError("Load failed"));
      act(() => held[0]!.lose());
      await failed(result);
      expect(held).toHaveLength(1);
      expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("One");
    });

    // Live editing merges a late description in: only the whole issue's
    // revision makes the server refuse it.
    it("pins the save where the server would merge a late copy", async () => {
      const { held, result } = await stay("description", undefined, true);
      expect(held[0]!.data).toMatchObject({ description_base_revision: 4, expected_revision: 10 });
      act(() => held[0]!.lose());
      await waitFor(() => expect(held).toHaveLength(2));
      act(() => held[1]!.answer());
      await saved(result);
      act(() => result.current.save({ text: "Two", base: "One" }));
      await waitFor(() => expect(held).toHaveLength(3));
      expect(held[2]!.data.expected_revision).toBeUndefined();
      act(() => held[2]!.answer());
      await saved(result);
      expect(() => held[0]!.arrive()).toThrow();
      expect(server.description).toBe("Two");
    });

    it("sends a pinned save again when only something else on the issue changed", async () => {
      const { held, result } = await stay("description", undefined, true);
      server = { ...server, status: "done", revision: 11 };
      act(() => held[0]!.answer());
      await waitFor(() => expect(held).toHaveLength(2));
      expect(held[1]!.data).toMatchObject({ description: "One", expected_revision: 11 });
      act(() => held[1]!.answer());
      await saved(result);
      expect(server.description).toBe("One");
    });

    it.each(["title", "description"] as const)("retries on top of its own save that landed after all (%s)", async (field) => {
      const { held, result } = await stay(field, "One two");
      getIssue.mockRejectedValueOnce(new TypeError("Load failed"));
      act(() => held[0]!.lose());
      await failed(result);
      act(() => held[0]!.arrive());
      act(() => result.current.retry());
      await waitFor(() => expect(held).toHaveLength(2));
      act(() => held[1]!.answer());
      await waitFor(() => expect(held).toHaveLength(3));
      act(() => held[2]!.answer());
      await saved(result);
      expect(server[field]).toBe("One two");
    });

    it("remembers, for the next visit, the save that text was waiting behind", async () => {
      const { result } = await stay("description", "One two");
      act(() => { window.dispatchEvent(new Event("pagehide")); });
      expect(result.current.unsaved).toMatchObject({ text: "One two", unconfirmed: "One" });
    });

    it.each(["user", "workspace"])("sends nothing again after the %s changed", async (what) => {
      const { held } = await stay("description");
      let tell = () => {};
      getIssue.mockImplementation(() => new Promise((resolve) => { tell = () => resolve(server); }));
      act(() => held[0]!.lose());
      await flush();
      if (what === "user") auth.userId = "user-2";
      else setCurrentWorkspace("other", "ws-2");
      act(() => tell());
      await flush();
      await flush();
      expect(held).toHaveLength(1);
    });

    it("keeps text started from an older description than the page now has", async () => {
      const held = holdServer();
      const { result } = render();
      await changeOnServer({ description: "Theirs", description_revision: 5 });
      act(() => {
        window.dispatchEvent(new Event("beforeunload"));
        result.current.save({ text: "One", base: "Saved text" });
      });
      await failed(result);
      expect(held).toHaveLength(0);
      expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("One");
    });

    // The editor skips the echo of its own save while someone types (MUL-6971).
    it("sends text typed on top of this page's own last save", async () => {
      const held = holdServer();
      const { result } = render();
      act(() => result.current.save({ text: "One", base: "Saved text" }));
      await waitFor(() => expect(held).toHaveLength(1));
      act(() => held[0]!.answer());
      await saved(result);
      act(() => {
        window.dispatchEvent(new Event("beforeunload"));
        result.current.save({ text: "One two", base: "Saved text" });
      });
      await waitFor(() => expect(held).toHaveLength(2));
      expect(held[1]!.data.description_base_revision).toBe(5);
      act(() => held[1]!.answer());
      await saved(result);
      expect(server.description).toBe("One two");
    });

    it("keeps what is typed while it asks", async () => {
      const { held, result } = await stay("description");
      let tell = () => {};
      getIssue.mockImplementation(() => new Promise((resolve) => { tell = () => resolve(server); }));
      act(() => { held[0]!.arrive(); held[0]!.lose(); });
      await flush();
      expect(result.current).toMatchObject({ status: "saved", saving: true });
      act(() => result.current.save({ text: "One two", base: "Saved text" }));
      expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("One two");
      expect(held).toHaveLength(1);
      act(() => tell());
      await waitFor(() => expect(held).toHaveLength(2));
      expect(held[1]!.data).toMatchObject({ description: "One two", description_base: "One", description_base_revision: 5 });
    });

    // An ordinary autosave names no revision: arriving late, it would win.
    it("offers a retry after an ordinary save that may still arrive", async () => {
      const held = holdServer();
      const { result } = render();
      act(() => result.current.save({ text: "One", base: "Saved text" }));
      await flush();
      act(() => { window.dispatchEvent(new Event("beforeunload")); });
      await flush();
      act(() => held[0]!.lose(new TypeError("Load failed")));
      await failed(result);
      expect(held).toHaveLength(1);
    });

    // On a reload the timer can run before `pagehide`, as if the page had stayed.
    it("sends nothing from a page that turns out to be going away", async () => {
      const { held, result } = await stay("description", "One two");
      getIssue.mockImplementation(() => new Promise(() => {}));
      act(() => held[0]!.lose(new TypeError("Load failed")));
      await flush();
      act(() => { window.dispatchEvent(new Event("pagehide")); });
      await flush();
      expect(held).toHaveLength(1);
      expect(result.current.unsaved?.text).toBe("One two");
      expect(JSON.parse(window.localStorage.getItem(DESCRIPTION)!)).toMatchObject({ text: "One two", base: "Saved text", baseRevision: 4 });
    });
  });

  it("leaves it to the reader when the page comes back with an unanswered save", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    act(() => { window.dispatchEvent(new Event("beforeunload")); });
    await flush();
    act(() => { window.dispatchEvent(new Event("pagehide")); window.dispatchEvent(new Event("pageshow")); });
    // Others may have changed the text for as long as the page was away.
    act(() => held[0]!.fail(new TypeError("Load failed")));
    await waitFor(() => expect(result.current.status).toBe("failed"));
    expect(held).toHaveLength(1);
  });

  it("asks which version to keep only when a retry cannot be merged", async () => {
    updateIssue.mockRejectedValue(conflict("issue_description_merge_conflict"));
    const { result } = render();
    act(() => result.current.save({ text: "Mine", base: "Saved text" }));
    await waitFor(() => expect(result.current.status).toBe("failed"));
    act(() => result.current.retry());
    await waitFor(() => expect(result.current.status).toBe("conflict"));
    // Further edits are kept, but not sent over the undecided conflict.
    act(() => result.current.save({ text: "Mine, longer", base: "Saved text" }));
    await flush();
    expect(updateIssue).toHaveBeenCalledTimes(2);
    expect(result.current.unsaved?.text).toBe("Mine, longer");

    await changeOnServer({ description: "Theirs", description_revision: 7 });
    updateIssue.mockImplementation(async (_id, data) => ({ ...ISSUE, ...text(data), description_revision: 8 }));
    act(() => result.current.overwrite());
    await waitFor(() => expect(result.current.status).toBe("saved"));
    expect(updateIssue).toHaveBeenLastCalledWith(
      "issue-1",
      expect.objectContaining({ description: "Mine, longer", description_base: "Theirs", description_base_revision: 7 }),
    );
  });

  it("never sends late text over a change it knows nothing about", async () => {
    setUnsavedIssueText(DESCRIPTION, { text: "Mine", base: "Old text" });
    const { result } = render();
    expect(result.current.status).toBe("failed");
    act(() => result.current.save({ text: "Mine, longer", base: "Old text" }));
    expect(result.current.status).toBe("failed");
    act(() => result.current.retry());
    expect(result.current.status).toBe("conflict");
    await flush();
    expect(updateIssue).not.toHaveBeenCalled();
  });

  it("opens the comparison for a title someone else changed", async () => {
    updateIssue.mockRejectedValue(conflict("revision_conflict"));
    const { result } = render("title");
    act(() => result.current.save({ text: "Mine", base: "Title" }));
    await waitFor(() => expect(result.current.status).toBe("conflict"));
    expect(updateIssue).toHaveBeenCalledWith("issue-1", { title: "Mine", title_base: "Title" });
    expect(result.current.unsaved?.text).toBe("Mine");
  });

  it("keeps a failed title even while the page still shows it as saved", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));
    const { result, rerender } = renderHook(({ issue }) => useIssueTextSave("issue-1", "title", issue), {
      wrapper: Providers,
      initialProps: { issue: ISSUE },
    });
    act(() => result.current.save({ text: "New title", base: "Title" }));
    rerender({ issue: { ...ISSUE, title: "New title" } });
    await flush();
    expect(getUnsavedIssueText(TITLE)?.text).toBe("New title");
    rerender({ issue: ISSUE });
    expect(result.current).toMatchObject({ status: "failed", unsaved: { text: "New title" } });
  });

  it("keeps the title and the description apart", async () => {
    updateIssue.mockRejectedValue(new Error("boom"));
    const title = render("title");
    const description = render("description");
    act(() => title.result.current.save({ text: "Mine", base: "Title" }));
    await waitFor(() => expect(title.result.current.status).toBe("failed"));
    expect(description.result.current.status).toBe("saved");
  });

  it("still sends the last edit, or keeps it, after the issue leaves the screen", async () => {
    const held = holdSaves();
    const { result, unmount } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    await flush();
    unmount();
    held[0]!.land();
    await waitFor(() => expect(held).toHaveLength(2));
    held[1]!.fail();
    await waitFor(() => expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Two"));
  });

  it("sends the last edit to its own issue when the page shows another one by then", async () => {
    const held = holdSaves();
    const { result, rerender } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    await flush();
    client.setQueryData(issueKeys.detail("ws-1", "issue-2"), { ...ISSUE, id: "issue-2" });
    rerender({ issueId: "issue-2" });
    act(() => held[0]!.land());
    await flush();
    expect(updateIssue.mock.calls.map(([id, data]) => [id, data.description])).toEqual([["issue-1", "One"], ["issue-1", "Two"]]);
  });

  it("files text under the workspace it was written in, however late its save fails", async () => {
    const held = holdSaves();
    const { result, rerender } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    await flush();
    slug = "other";
    client.setQueryData(issueKeys.detail("ws-1", "issue-2"), { ...ISSUE, id: "issue-2" });
    rerender({ issueId: "issue-2" });
    act(() => held[0]!.fail());
    await flush();

    expect(defaultStorage.keys!().filter((key) => key.includes("unsaved_issue_text"))).toEqual([DESCRIPTION]);
    expect(getUnsavedIssueText(DESCRIPTION)?.text).toBe("Two");
  });

  it("offers the edit on its way to an issue reopened before it lands", async () => {
    const held = holdSaves();
    const first = render();
    act(() => first.result.current.save({ text: "One", base: "Saved text" }));
    await flush();
    expect(first.result.current.sending).toBe("One");
    act(() => first.result.current.save({ text: "One two", base: "Saved text" }));
    first.unmount();

    const again = render();
    await flush();
    expect(again.result.current).toMatchObject({ sending: "One two", status: "saved" });
    act(() => again.result.current.save({ text: "One two three", base: "One two" }));
    again.unmount();
    act(() => held[0]!.land());
    await flush();
    act(() => held[1]!.land());
    await flush();
    // The edit queued by the first visit never follows the newer one.
    expect(held.map(({ data }) => [data.description_base, data.description])).toEqual([
      ["Saved text", "One"],
      ["One", "One two three"],
    ]);
    expect(render().result.current.sending).toBeUndefined();
  });

  it("saves an edit back to the text whose save is still on its way", async () => {
    const held = holdSaves();
    const { result } = render("title");
    act(() => result.current.save({ text: "One", base: "Title" }));
    act(() => result.current.save({ text: "Two", base: "One" }));
    expect(result.current.sending).toBe("Two");
    act(() => result.current.save({ text: "One", base: "Two" }));
    expect(result.current.sending).toBe("One");
    await flush();
    act(() => held[0]!.land());
    await flush();
    expect(held.map(({ data }) => data.title)).toEqual(["One", "One"]);
  });

  describe("files an earlier edit brought in", () => {
    const image = (id: string) => `![](/api/attachments/${id}/download)`;
    const cdnImage = (id: string) => `![](https://cdn.example.com/workspaces/ws-1/${id}.png)`;
    const sent = () => updateIssue.mock.calls.at(-1)![1].attachment_ids;

    it("stay with a restored edit for as long as its text shows them", async () => {
      const text = `Mine ${image("file-1")} ${cdnImage("file-2")}`;
      setUnsavedIssueText(DESCRIPTION, { text, base: "Saved text", baseRevision: 4, attachmentIds: ["file-1", "file-2"], failed: true });
      updateIssue.mockRejectedValue(new Error("boom"));
      const { result } = render();
      // The page starts over after a reload, so it only knows new uploads.
      act(() => result.current.save({ text: `${text} more`, base: "Saved text", attachmentIds: [] }));
      await flush();
      expect(sent()).toEqual(["file-1", "file-2"]);
      act(() => result.current.save({ text: `${text} ${image("file-3")}`, base: "Saved text", attachmentIds: ["file-3"] }));
      await flush();
      expect(sent()).toEqual(["file-1", "file-2", "file-3"]);

      act(() => result.current.save({ text: `Mine ${cdnImage("file-2")}`, base: "Saved text", attachmentIds: [] }));
      await flush();
      expect(sent()).toEqual(["file-2"]);
      act(() => result.current.save({ text: "Mine", base: "Saved text", attachmentIds: [] }));
      await flush();
      expect(sent()).toBeUndefined();
    });

    it("stay with an edit continued in a reopened issue", async () => {
      const held = holdSaves();
      const first = render();
      act(() => first.result.current.save({ text: "One", base: "Saved text", attachmentIds: [] }));
      act(() => first.result.current.save({ text: `One ${image("file-1")}`, base: "Saved text", attachmentIds: ["file-1"] }));
      first.unmount();
      const again = render();
      act(() => again.result.current.save({ text: `One ${image("file-1")} more`, base: "Saved text", attachmentIds: [] }));
      await flush();
      act(() => held[0]!.land());
      await flush();
      expect(held[1]!.data.attachment_ids).toEqual(["file-1"]);
    });
  });

  it("neither sends nor keeps text in another person's session", async () => {
    const held = holdSaves();
    const { result } = render();
    act(() => result.current.save({ text: "One", base: "Saved text" }));
    act(() => result.current.save({ text: "Two", base: "Saved text" }));
    await flush();
    auth.userId = "user-2";
    act(() => held[0]!.fail());
    await flush();
    expect(held).toHaveLength(1);
    expect(getUnsavedIssueText(DESCRIPTION)).toBeUndefined();
  });
});
