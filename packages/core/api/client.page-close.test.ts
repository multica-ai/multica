// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

function stubFetch() {
  const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({}));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("ApiClient saves sent while the page closes", () => {
  afterEach(() => {
    window.dispatchEvent(new Event("pageshow"));
    vi.unstubAllGlobals();
  });

  it("keeps a save alive only when the page is closing", async () => {
    const fetchMock = stubFetch();
    const client = new ApiClient("https://api.example.test");

    await client.updateIssue("issue-1", { description: "open" });
    window.dispatchEvent(new Event("pagehide"));
    await client.updateIssue("issue-1", { description: "closing" });
    // The back/forward cache can bring the same page back.
    window.dispatchEvent(new Event("pageshow"));
    await client.updateIssue("issue-1", { description: "open again" });

    expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([
      false,
      true,
      false,
    ]);
  });

  // Safari closes a tab after this event, without a `pagehide`. The page can
  // also stay: a link to a download fires it too.
  it("keeps a save alive from beforeunload on, unless the page stays", async () => {
    vi.useFakeTimers();
    const fetchMock = stubFetch();
    const client = new ApiClient("https://api.example.test");

    window.dispatchEvent(new Event("beforeunload"));
    await client.updateIssue("issue-1", { description: "closing" });
    vi.runAllTimers();
    vi.useRealTimers();
    await client.updateIssue("issue-1", { description: "still open" });

    expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([true, false]);
  });

  describe("without an answer", () => {
    const docText = (content: string) => ({ baseRevision: 1, title: "Runbook", content });
    let answerAll = () => {};
    function stubSilentFetch() {
      const fetchMock = stubFetch();
      const silence = new Promise<Response>((resolve) => { answerAll = () => resolve(Response.json({})); });
      fetchMock.mockReturnValue(silence);
      return fetchMock;
    }
    beforeEach(() => { vi.useFakeTimers(); });
    afterEach(async () => {
      // Hands back the keepalive allowance, which every test shares.
      answerAll();
      await vi.runAllTimersAsync();
      vi.useRealTimers();
    });

    // Safari delivers the save, but never answers a page that then stays.
    it.each([
      ["a doc's text", (c: ApiClient, text: string) => c.updateDoc("doc-1", docText(text))],
      ["an issue's description", (c: ApiClient, text: string) => c.updateIssue("issue-1", { description: text })],
      ["an issue's title", (c: ApiClient, text: string) => c.updateIssue("issue-1", { title: text })],
      [
        "a project's description that names its revision",
        (c: ApiClient, text: string) => c.updateProject("project-1", { description: text, expected_description_revision: 1 }),
      ],
    ])("fails a save of %s after the page stayed", async (_what, save) => {
      const fetchMock = stubSilentFetch();
      const client = new ApiClient("https://api.example.test");

      window.dispatchEvent(new Event("beforeunload"));
      const failed = expect(save(client, "a".repeat(65_000))).rejects.toBeInstanceOf(TypeError);
      await vi.advanceTimersByTimeAsync(10_000);
      await failed;
      // The next one has the whole keepalive allowance again.
      window.dispatchEvent(new Event("beforeunload"));
      void save(client, "b".repeat(65_000)).catch(() => {});

      expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([true, true]);
    });

    it.each([
      ["a doc's text while the page is open", false, (c: ApiClient) => c.updateDoc("doc-1", docText("slow"))],
      ["an issue's description while the page is open", false, (c: ApiClient) => c.updateIssue("issue-1", { description: "slow" })],
      ["a doc's title on its own", true, (c: ApiClient) => c.updateDoc("doc-1", { baseRevision: 1, title: "Slow" })],
      ["another field of an issue", true, (c: ApiClient) => c.updateIssue("issue-1", { status: "done" })],
      ["a project's description that names no revision", true, (c: ApiClient) => c.updateProject("project-1", { description: "slow" })],
    ])("keeps waiting for a save of %s", async (_what, closing, save) => {
      stubSilentFetch();
      const settled = vi.fn();

      if (closing) window.dispatchEvent(new Event("beforeunload"));
      void save(new ApiClient("https://api.example.test")).then(settled, settled);
      await vi.advanceTimersByTimeAsync(60_000);
      expect(settled).not.toHaveBeenCalled();
    });
  });

  it("sends a body over the keepalive limit as an ordinary request", async () => {
    const fetchMock = stubFetch();
    const client = new ApiClient("https://api.example.test");
    window.dispatchEvent(new Event("pagehide"));

    // Under the limit in characters, over it in UTF-8 bytes.
    await client.updateIssue("issue-1", { description: "字".repeat(30_000) });

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(fetchMock.mock.calls[0]?.[1]?.keepalive ?? false).toBe(false);
  });

  it("shares one keepalive allowance between saves still on their way", async () => {
    // The browser counts every keepalive body in flight, across clients, and
    // fails the request that goes over.
    const finish: Array<() => void> = [];
    const fetchMock = vi.fn(
      (_url: string, _init?: RequestInit) =>
        new Promise<Response>((resolve) => finish.push(() => resolve(Response.json({})))),
    );
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    const otherClient = new ApiClient("https://api.example.test");
    window.dispatchEvent(new Event("pagehide"));

    const description = client.updateIssue("issue-1", { description: "a".repeat(65_000) });
    const project = otherClient.updateProject("project-1", { description: "b".repeat(1_000) });
    finish.forEach((done) => done());
    await Promise.all([description, project]);
    const later = client.updateIssue("issue-1", { description: "c".repeat(65_000) });
    finish.at(-1)?.();
    await later;

    expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([
      true,
      false,
      true,
    ]);
  });

  it("gives the allowance back when a save fails", async () => {
    const fetchMock = vi.fn(async (_url: string, _init?: RequestInit): Promise<Response> => {
      throw new TypeError("Failed to fetch");
    });
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    window.dispatchEvent(new Event("pagehide"));

    for (const text of ["a", "b"]) {
      await expect(
        client.updateIssue("issue-1", { description: text.repeat(65_000) }),
      ).rejects.toThrow("Failed to fetch");
    }

    expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([true, true]);
  });
});
