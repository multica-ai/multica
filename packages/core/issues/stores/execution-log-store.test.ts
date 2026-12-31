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

import { useExecutionLogStore } from "./execution-log-store";

const KEY = "multica_execution_log";

beforeEach(() => {
  useExecutionLogStore.setState({ includeSubIssues: false });
  storage.clear();
});

describe("execution log preference", () => {
  it("restores the saved choice on rehydration", async () => {
    useExecutionLogStore.getState().setIncludeSubIssues(true);
    const saved = storage.get(KEY)!;
    useExecutionLogStore.getState().setIncludeSubIssues(false);
    storage.set(KEY, saved);
    await useExecutionLogStore.persist.rehydrate();
    expect(useExecutionLogStore.getState().includeSubIssues).toBe(true);
  });

  it.each([null, {}, { includeSubIssues: "yes" }])("excludes sub-issues for a missing or invalid choice: %j", async (state) => {
    useExecutionLogStore.getState().setIncludeSubIssues(true);
    storage.set(KEY, JSON.stringify({ state, version: 0 }));
    await useExecutionLogStore.persist.rehydrate();
    expect(useExecutionLogStore.getState().includeSubIssues).toBe(false);
  });
});
