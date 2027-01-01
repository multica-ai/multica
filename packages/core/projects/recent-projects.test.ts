// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { defaultStorage } from "../platform/storage";
import { projectChoiceOrder, recentProjectIds, recordProjectUse } from "./recent-projects";

beforeEach(() => localStorage.clear());

describe("project choices", () => {
  const projects = [
    { id: "a", updated_at: "2026-01-01T00:00:00Z", last_activity_at: "2026-01-02T00:00:00Z" },
    { id: "b", updated_at: "2026-01-02T01:00:00+02:00" },
    { id: "c", updated_at: "2026-01-03T00:00:00Z" },
    { id: "d", updated_at: "2026-01-01T00:00:00Z" },
  ];
  const order = () => [...projects].sort(projectChoiceOrder(projects, recentProjectIds("me", "ws"))).map((p) => p.id);

  it("uses activity on a new device, falling back to updated_at without mutating the query", () => {
    expect(order()).toEqual(["c", "a", "b", "d"]);
    expect(projects.map((p) => p.id)).toEqual(["a", "b", "c", "d"]);
  });

  it("ranks distinct uses ahead of activity, ignoring unavailable projects and clears", () => {
    for (const id of ["b", "b", "d", "gone", null]) recordProjectUse("me", "ws", id);
    expect(order()).toEqual(["d", "b", "c", "a"]);
    recordProjectUse("me", "ws", "b");
    expect(recentProjectIds("me", "ws")).toEqual(["b", "gone", "d"]);
    expect(order()).toEqual(["b", "d", "c", "a"]);
  });

  it("holds the order during live updates while using the latest available rows", () => {
    const compare = projectChoiceOrder(projects, []);
    const updated = [
      { id: "d", updated_at: "2026-01-04T00:00:00Z" },
      { id: "b", updated_at: "2026-01-02T01:00:00+02:00" },
    ];
    expect([...updated].sort(compare).map((p) => p.id)).toEqual(["b", "d"]);
    expect([...updated].sort(projectChoiceOrder(updated, [])).map((p) => p.id)).toEqual(["d", "b"]);
  });

  it("keeps separate, bounded histories per account and workspace", () => {
    for (let i = 0; i <= 100; i++) recordProjectUse("me", "ws", String(i));
    expect(recentProjectIds("me", "ws")).toHaveLength(100);
    expect(recentProjectIds("me", "ws")[0]).toBe("100");
    expect(recentProjectIds("me", "other")).toEqual([]);
    expect(recentProjectIds("other", "ws")).toEqual([]);
    expect(recentProjectIds(undefined, "ws")).toEqual([]);
  });

  it("keeps selection usable when storage is corrupt or unavailable", () => {
    vi.spyOn(defaultStorage, "getItem").mockReturnValueOnce("broken");
    expect(order()).toEqual(["c", "a", "b", "d"]);
    vi.spyOn(defaultStorage, "setItem").mockImplementationOnce(() => { throw new Error("full"); });
    expect(() => recordProjectUse("me", "ws", "d")).not.toThrow();
  });
});
