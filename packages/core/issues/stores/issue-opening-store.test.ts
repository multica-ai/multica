// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";

const storage = vi.hoisted(() => new Map<string, string>());
vi.mock("../../platform/storage", () => ({
  defaultStorage: {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
  },
}));

import { DOCKED_PEEK_WIDTH, useIssueOpeningStore } from "./issue-opening-store";

beforeEach(() => {
  storage.clear();
  useIssueOpeningStore.setState({ newTabTarget: "create", openMode: "page", dockedPeekWidth: DOCKED_PEEK_WIDTH.default });
});

describe("issue opening preference", () => {
  it("restores the saved choice on rehydration", async () => {
    useIssueOpeningStore.getState().setOpenMode("peek");
    const saved = storage.get("multica_issue_opening")!;
    expect(JSON.parse(saved).state).toMatchObject({ openMode: "peek" });
    useIssueOpeningStore.getState().setOpenMode("page");
    storage.set("multica_issue_opening", saved);
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState().openMode).toBe("peek");
  });

  it.each([null, {}, { openMode: "unknown" }])("defaults to full pages for missing or invalid preferences: %j", async (state) => {
    useIssueOpeningStore.getState().setOpenMode("peek");
    storage.set("multica_issue_opening", JSON.stringify({ state, version: 0 }));
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState().openMode).toBe("page");
  });

  it("keeps the new-tab choice independent of the click action", async () => {
    useIssueOpeningStore.getState().setNewTabTarget("issues");
    useIssueOpeningStore.getState().setOpenMode("peek");
    const saved = storage.get("multica_issue_opening")!;
    useIssueOpeningStore.getState().setNewTabTarget("create");
    storage.set("multica_issue_opening", saved);
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState()).toMatchObject({ newTabTarget: "issues", openMode: "peek" });
  });

  it.each([undefined, null, "unknown"])("opens a draft for missing or invalid new-tab settings: %j", async (newTabTarget) => {
    const state = { newTabTarget, openMode: "peek", dockedPeekWidth: 600 };
    storage.set("multica_issue_opening", JSON.stringify({ state, version: 0 }));
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState()).toMatchObject({ ...state, newTabTarget: "create" });
  });

  it("restores a clamped docked width from storage", async () => {
    storage.set("multica_issue_opening", JSON.stringify({ state: { dockedPeekWidth: 99999 }, version: 0 }));
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState().dockedPeekWidth).toBe(DOCKED_PEEK_WIDTH.max);
  });

  it("clamps the docked width it is given", () => {
    useIssueOpeningStore.getState().setDockedPeekWidth(10);
    expect(useIssueOpeningStore.getState().dockedPeekWidth).toBe(DOCKED_PEEK_WIDTH.min);
  });
});
