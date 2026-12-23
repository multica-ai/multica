import { describe, it, expect, vi, beforeEach } from "vitest";
import {
  registerDraftCleanup,
  clearRegisteredWorkspaceDrafts,
  resetAllRegisteredDrafts,
  __clearDraftCleanupRegistryForTest,
  __getRegisteredDraftKeysForTest,
} from "./cleanup-registry";

beforeEach(() => {
  __clearDraftCleanupRegistryForTest();
});

describe("draft cleanup registry", () => {
  it("clears workspace-scoped keys with the slug suffix and global keys bare", () => {
    const adapter = { getItem: vi.fn(), setItem: vi.fn(), removeItem: vi.fn() };
    registerDraftCleanup({ storageKey: "scoped_a", workspaceScoped: true, resetInMemory: vi.fn() });
    registerDraftCleanup({ storageKey: "global_b", workspaceScoped: false, resetInMemory: vi.fn() });

    clearRegisteredWorkspaceDrafts(adapter, "acme");

    expect(adapter.removeItem).toHaveBeenCalledWith("scoped_a:acme");
    expect(adapter.removeItem).toHaveBeenCalledWith("global_b");
    expect(adapter.removeItem).toHaveBeenCalledTimes(2);
  });

  it("removes every key of a store that has one per item, and only those", () => {
    const stored = ["per_item:a:title", "per_item:b", "per_item_other:a", "scoped_a:acme"];
    const adapter = { getItem: vi.fn(), setItem: vi.fn(), removeItem: vi.fn(), keys: () => stored };
    registerDraftCleanup({ storageKey: "per_item", workspaceScoped: false, perItem: true, resetInMemory: vi.fn() });

    clearRegisteredWorkspaceDrafts(adapter, "acme");

    expect(adapter.removeItem.mock.calls).toEqual([["per_item:a:title"], ["per_item:b"]]);
  });

  it("resets every registered store's in-memory state", () => {
    const resetA = vi.fn();
    const resetB = vi.fn();
    registerDraftCleanup({ storageKey: "a", workspaceScoped: true, resetInMemory: resetA });
    registerDraftCleanup({ storageKey: "b", workspaceScoped: true, resetInMemory: resetB });

    resetAllRegisteredDrafts();

    expect(resetA).toHaveBeenCalledTimes(1);
    expect(resetB).toHaveBeenCalledTimes(1);
  });

  it("is idempotent per key — re-registering overwrites, never duplicates", () => {
    registerDraftCleanup({ storageKey: "dupe", workspaceScoped: true, resetInMemory: vi.fn() });
    registerDraftCleanup({ storageKey: "dupe", workspaceScoped: true, resetInMemory: vi.fn() });

    expect(__getRegisteredDraftKeysForTest()).toEqual(["dupe"]);
  });
});
