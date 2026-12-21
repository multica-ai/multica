import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import { useGithubStars } from "./use-github-stars";

afterEach(() => {
  configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
  configStore.getState().setConfigStatus("idle");
  vi.restoreAllMocks();
});

describe("useGithubStars", () => {
  it("never asks GitHub when the deployment disabled star counts", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, githubStarsDisabled: true });
    configStore.getState().setConfigStatus("ready");
    const { result } = renderHook(() => useGithubStars());
    await act(async () => {});
    expect(result.current).toBeNull();
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it("asks GitHub once the config allows it", async () => {
    const fetchSpy = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ stargazers_count: 1234 })));
    const { result } = renderHook(() => useGithubStars());
    expect(fetchSpy).not.toHaveBeenCalled();
    act(() => configStore.getState().setConfigStatus("ready"));
    await waitFor(() => expect(result.current).toBe(1234));
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });
});
