// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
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

  // Safari delivers the save, but never answers a page that then stays.
  it("fails a save that gets no answer after the page stayed", async () => {
    vi.useFakeTimers();
    const fetchMock = stubFetch();
    fetchMock.mockReturnValueOnce(new Promise(() => {}));
    const client = new ApiClient("https://api.example.test");

    window.dispatchEvent(new Event("beforeunload"));
    const save = client.updateIssue("issue-1", { description: "a".repeat(65_000) });
    const failed = expect(save).rejects.toBeInstanceOf(TypeError);
    await vi.advanceTimersByTimeAsync(10_000);
    await failed;
    // The next one has the whole keepalive allowance again.
    window.dispatchEvent(new Event("beforeunload"));
    await client.updateIssue("issue-1", { description: "b".repeat(65_000) });
    vi.useRealTimers();

    expect(fetchMock.mock.calls.map(([, init]) => init?.keepalive ?? false)).toEqual([true, true]);
  });

  it("waits as long as it takes for an ordinary save", async () => {
    vi.useFakeTimers();
    const fetchMock = stubFetch();
    let answer = (_: Response) => {};
    fetchMock.mockReturnValueOnce(new Promise((resolve) => { answer = resolve; }));
    const client = new ApiClient("https://api.example.test");

    const settled = vi.fn();
    const save = client.updateIssue("issue-1", { description: "slow" }).then(settled, settled);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(settled).not.toHaveBeenCalled();
    answer(Response.json({}));
    await save;
    vi.useRealTimers();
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
