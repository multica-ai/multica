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
  useIssueOpeningStore.setState({ openMode: "page", seenPeekHints: [], dockedPeekWidth: DOCKED_PEEK_WIDTH.default });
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

  it("remembers which peek hints were shown, once each", async () => {
    const { markPeekHintSeen } = useIssueOpeningStore.getState();
    markPeekHintSeen("card");
    markPeekHintSeen("card");
    expect(useIssueOpeningStore.getState().seenPeekHints).toEqual(["card"]);
    const saved = storage.get("multica_issue_opening")!;
    useIssueOpeningStore.setState({ seenPeekHints: [] });
    storage.set("multica_issue_opening", saved);
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState().seenPeekHints).toEqual(["card"]);
  });

  it("keeps only known hints and a clamped width from storage", async () => {
    storage.set(
      "multica_issue_opening",
      JSON.stringify({ state: { seenPeekHints: ["mention", "bogus"], dockedPeekWidth: 99999 }, version: 0 }),
    );
    await useIssueOpeningStore.persist.rehydrate();
    expect(useIssueOpeningStore.getState().seenPeekHints).toEqual(["mention"]);
    expect(useIssueOpeningStore.getState().dockedPeekWidth).toBe(DOCKED_PEEK_WIDTH.max);
  });

  it("clamps the docked width it is given", () => {
    useIssueOpeningStore.getState().setDockedPeekWidth(10);
    expect(useIssueOpeningStore.getState().dockedPeekWidth).toBe(DOCKED_PEEK_WIDTH.min);
  });
});
