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

  it("sends a body over the keepalive limit as an ordinary request", async () => {
    const fetchMock = stubFetch();
    const client = new ApiClient("https://api.example.test");
    window.dispatchEvent(new Event("pagehide"));

    // Under the limit in characters, over it in UTF-8 bytes.
    await client.updateIssue("issue-1", { description: "字".repeat(30_000) });

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(fetchMock.mock.calls[0]?.[1]?.keepalive ?? false).toBe(false);
  });
});
