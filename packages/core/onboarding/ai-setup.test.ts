import { describe, expect, it } from "vitest";
import type { StorageAdapter } from "../types/storage";
import { aiSetupTarget, isAiSetupActive, setAiSetupActive } from "./ai-setup";

describe("aiSetupTarget", () => {
  it("points Cloud at the official manual", () => {
    expect(aiSetupTarget({ status: "ready", target: "cloud" })).toEqual({
      status: "ready",
      manualUrl: "https://multica.ai/setup.md",
      selfHost: null,
    });
  });

  it("points a self-hosted server at its own manual and names both URLs", () => {
    expect(
      aiSetupTarget({
        status: "ready",
        target: "self_host",
        serverUrl: " https://api.example.com/ ",
        appUrl: "https://app.example.com//",
      }),
    ).toEqual({
      status: "ready",
      manualUrl: "https://app.example.com/setup.md",
      selfHost: { serverUrl: "https://api.example.com", appUrl: "https://app.example.com" },
    });
  });

  it("offers nothing it cannot point at", () => {
    expect(aiSetupTarget({ status: "loading", target: "unknown" })).toEqual({ status: "loading" });
    expect(aiSetupTarget({ status: "error", target: "cloud" })).toEqual({ status: "unavailable" });
    expect(aiSetupTarget({ status: "ready", target: "unknown" })).toEqual({ status: "unavailable" });
    expect(
      aiSetupTarget({ status: "ready", target: "self_host", serverUrl: "https://api.example.com" }),
    ).toEqual({ status: "unavailable" });
  });
});

describe("AI setup hand-off", () => {
  it("is remembered per workspace until cleared", () => {
    const items = new Map<string, string>();
    const storage: StorageAdapter = {
      getItem: (key) => items.get(key) ?? null,
      setItem: (key, value) => void items.set(key, value),
      removeItem: (key) => void items.delete(key),
    };

    setAiSetupActive("ws-1", true, storage);
    expect(isAiSetupActive("ws-1", storage)).toBe(true);
    expect(isAiSetupActive("ws-2", storage)).toBe(false);

    setAiSetupActive("ws-1", false, storage);
    expect(isAiSetupActive("ws-1", storage)).toBe(false);
  });
});
