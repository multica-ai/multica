import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiClient,
  ApiTimeoutError,
  DEFAULT_API_REQUEST_TIMEOUT_MS,
} from "./client";

function hangUntilAborted(init?: RequestInit) {
  return new Promise<Response>((_resolve, reject) => {
    const signal = init?.signal;
    if (signal?.aborted) {
      reject(signal.reason);
      return;
    }
    signal?.addEventListener(
      "abort",
      () => reject(signal.reason ?? new DOMException("Aborted", "AbortError")),
      { once: true },
    );
  });
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("ApiClient request deadline", () => {
  it("aborts a stalled JSON request at the default deadline", async () => {
    vi.useFakeTimers();
    let seenSignal: AbortSignal | null | undefined;
    const fetchMock = vi.fn((_input: string, init?: RequestInit) => {
      seenSignal = init?.signal;
      return hangUntilAborted(init);
    });
    vi.stubGlobal("fetch", fetchMock);

    const pending = new ApiClient("https://api.example.test").getIssue("issue-1").catch((err) => err);
    await vi.advanceTimersByTimeAsync(DEFAULT_API_REQUEST_TIMEOUT_MS - 1);
    expect(seenSignal?.aborted).toBe(false);
    await vi.advanceTimersByTimeAsync(1);

    const err = await pending;
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect((err as ApiTimeoutError).timeoutMs).toBe(DEFAULT_API_REQUEST_TIMEOUT_MS);
    expect((err as Error).name).toBe("TimeoutError");
    expect(seenSignal?.aborted).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("keeps the deadline through JSON body parsing after headers arrive", async () => {
    vi.useFakeTimers();
    let seenSignal: AbortSignal | null | undefined;
    const fetchMock = vi.fn(async (_input: string, init?: RequestInit) => {
      seenSignal = init?.signal;
      return {
        ok: true,
        status: 200,
        statusText: "OK",
        json: () => hangUntilAborted(init),
      } as unknown as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const pending = new ApiClient("https://api.example.test")
      .getIssue("issue-1")
      .catch((err) => err);
    await vi.advanceTimersByTimeAsync(DEFAULT_API_REQUEST_TIMEOUT_MS);
    const err = await pending;
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect(seenSignal?.aborted).toBe(true);
  });

  it("preserves caller cancellation instead of reporting a timeout", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn((_input: string, init?: RequestInit) => hangUntilAborted(init));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();
    const reason = new Error("cancelled by caller");

    const pending = new ApiClient("https://api.example.test")
      .listInbox(controller.signal)
      .catch((err) => err);
    controller.abort(reason);
    const err = await pending;
    expect(err).toBe(reason);
    expect(fetchMock.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(DEFAULT_API_REQUEST_TIMEOUT_MS + 1);
    expect(await pending).toBe(reason);
  });

  it("clears the deadline after a successful request", async () => {
    vi.useFakeTimers();
    let seenSignal: AbortSignal | null | undefined;
    const fetchMock = vi.fn(async (_input: string, init?: RequestInit) => {
      seenSignal = init?.signal;
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    vi.stubGlobal("fetch", fetchMock);

    const client = new ApiClient("https://api.example.test");
    await expect(client.listInbox()).resolves.toEqual([]);
    await vi.advanceTimersByTimeAsync(DEFAULT_API_REQUEST_TIMEOUT_MS * 2);
    expect(seenSignal?.aborted).toBe(false);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("honors a client-specific timeout override and disables it at zero", async () => {
    vi.useFakeTimers();
    const stall = vi.fn((_input: string, init?: RequestInit) => hangUntilAborted(init));
    vi.stubGlobal("fetch", stall);

    const short = new ApiClient("https://api.example.test", { requestTimeoutMs: 50 });
    const pending = short.listInbox().catch((err) => err);
    await vi.advanceTimersByTimeAsync(50);
    const err = await pending;
    expect(err).toBeInstanceOf(ApiTimeoutError);
    expect((err as ApiTimeoutError).timeoutMs).toBe(50);

    let seenSignal: AbortSignal | null | undefined;
    const okFetch = vi.fn(async (_input: string, init?: RequestInit) => {
      seenSignal = init?.signal;
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });
    vi.stubGlobal("fetch", okFetch);
    const disabled = new ApiClient("https://api.example.test", { requestTimeoutMs: 0 });
    await expect(disabled.listInbox()).resolves.toEqual([]);
    expect(seenSignal).toBeUndefined();
  });
});
