// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildIssueStatusCatalog,
  canConfigureStatusParking,
  compareIssueStatusEntries,
  isIssueStatusCategory,
  isIssueStatusEntryParked,
  issueStatusColor,
} from "./queries";
import type { IssueStatusEntry } from "../types";

function entry(key: string, category: string, name = key, archivedAt: string | null = null): IssueStatusEntry {
  return {
    id: key, workspace_id: "ws-1", key, name, description: "",
    category: category as IssueStatusEntry["category"], color: "#123456",
    is_system: false, position: 0, archived_at: archivedAt,
    created_at: "", updated_at: "",
  };
}

describe("buildIssueStatusCatalog", () => {
  it("resolves custom geometry including archived statuses but never overrides built-ins", () => {
    const catalog = buildIssueStatusCatalog([
      { ...entry("qa", "started"), icon: "three_quarters" },
      { ...entry("retired", "started", "Retired", "2026-01-01"), icon: "slash" },
      { ...entry("todo", "unstarted"), is_system: true, icon: "check" },
    ]);
    expect(catalog.iconOf("qa")).toBe("three_quarters");
    expect(catalog.iconOf("retired")).toBe("slash");
    expect(catalog.iconOf("todo")).toBeNull();
    expect(catalog.iconOf("unknown")).toBeNull();
    expect(buildIssueStatusCatalog(undefined).iconOf("qa")).toBeNull();
  });
  // The catalog is fetched async, but a status must render on the very first
  // paint. Built-in keys are their own category, so an unloaded catalog still
  // resolves all 7 — which is what keeps the default workspace identical
  // before the request lands.
  it("resolves every built-in with no catalog loaded", () => {
    const c = buildIssueStatusCatalog(undefined);
    expect(c.isLoaded).toBe(false);
    expect(c.categoryOf("backlog")).toBe("unstarted");
    expect(c.categoryOf("todo")).toBe("unstarted");
    expect(c.categoryOf("in_progress")).toBe("started");
    expect(c.categoryOf("in_review")).toBe("started");
    expect(c.categoryOf("blocked")).toBe("started");
    expect(c.categoryOf("done")).toBe("done");
    expect(c.categoryOf("cancelled")).toBe("closed");
    expect(c.labelOf("in_review")).toBe("In Review");
  });

  it("maps a custom status to its category and name", () => {
    const c = buildIssueStatusCatalog([entry("human_review", "in_review", "Human Review")]);
    expect(c.categoryOf("human_review")).toBe("started");
    expect(c.labelOf("human_review")).toBe("Human Review");
    expect(c.entryOf("human_review")?.key).toBe("human_review");
  });

  // An issue can carry a status created moments ago in another session. Falling
  // back to a renderable category beats dropping the issue.
  it("falls back for a status the catalog does not know", () => {
    const c = buildIssueStatusCatalog([]);
    expect(c.categoryOf("ghost")).toBe("unstarted");
    expect(c.labelOf("ghost")).toBe("ghost");
    expect(c.entryOf("ghost")).toBeUndefined();
  });

  it("ignores a corrupt category rather than trusting it", () => {
    const c = buildIssueStatusCatalog([entry("weird", "not_a_category")]);
    expect(c.categoryOf("weird")).toBe("unstarted");
  });

  // The 7 built-ins carry a seeded hex the server refuses to let anyone edit,
  // and every surface paints them from their category token instead. A caller
  // that read the seed drew the SAME status in two different greens depending
  // on which control it was looking at. (MUL-6440)
  it("gives a built-in no color of its own", () => {
    const builtIn = { ...entry("in_review", "in_review", "In Review"), is_system: true, color: "#22c55e" };
    const c = buildIssueStatusCatalog([builtIn, entry("qa", "in_review", "QA")]);
    expect(c.colorOf("in_review")).toBeNull();
    expect(c.colorOf("qa")).toBe("#123456");
  });

  it("gives no color to a status it cannot resolve", () => {
    const c = buildIssueStatusCatalog(undefined);
    expect(c.colorOf("in_review")).toBeNull();
    expect(c.colorOf("ghost")).toBeNull();
  });

  it("issueStatusColor answers the same question for an entry in hand", () => {
    expect(issueStatusColor(undefined)).toBeNull();
    expect(issueStatusColor({ ...entry("qa", "in_review"), is_system: true })).toBeNull();
    expect(issueStatusColor(entry("qa", "in_review"))).toBe("#123456");
  });

  it("groups by category in catalog order", () => {
    const c = buildIssueStatusCatalog([
      entry("human_review", "in_review"),
      entry("gate_approved", "done"),
    ]);
    expect(c.inCategory("started").map((e) => e.key)).toEqual(["human_review"]);
    expect(c.inCategory("unstarted")).toEqual([]);
  });

  it("isIssueStatusCategory accepts exactly the 5", () => {
    expect(isIssueStatusCategory("started")).toBe(true);
    expect(isIssueStatusCategory("in_review")).toBe(false);
    expect(isIssueStatusCategory("human_review")).toBe(false);
  });
});

// Archiving retires a status from FUTURE assignment but leaves existing issues
// on it. Those issues must keep their real name, colour and category — dropping
// archived rows from resolution would degrade them to a raw key with a guessed
// category, which is exactly what the product decision rules out.
describe("archived statuses stay resolvable", () => {
  const archived = entry("gate_approved", "done", "Gate Approved", "2026-01-01T00:00:00Z");
  const active = entry("human_review", "in_review", "Human Review");
  const c = buildIssueStatusCatalog([active, archived]);

  it("keeps name and category for an issue left on an archived status", () => {
    expect(c.labelOf("gate_approved")).toBe("Gate Approved");
    expect(c.categoryOf("gate_approved")).toBe("done");
    expect(c.entryOf("gate_approved")?.color).toBe("#123456");
  });

  it("excludes archived from the assignable set", () => {
    expect(c.activeStatuses.map((e) => e.key)).toEqual(["human_review"]);
    expect(c.statuses.map((e) => e.key)).toEqual(["human_review", "gate_approved"]);
  });

  it("excludes archived from a category's pickable list", () => {
    expect(c.inCategory("done")).toEqual([]);
    expect(c.inCategory("started").map((e) => e.key)).toEqual(["human_review"]);
  });
});

describe("compareIssueStatusEntries", () => {
  function at(key: string, category: string, position: number): IssueStatusEntry {
    return { ...entry(key, category), position };
  }

  // Mirrors ListIssueStatusEntries in issue_status.sql. An optimistic reorder
  // re-sorts the cached array with this, so a drift from the server's ORDER BY
  // would show one order until the refetch lands and a different one after.
  it("orders by category rank before position", () => {
    const sorted = [at("qa", "done", 1), at("review", "in_review", 9)].sort(
      compareIssueStatusEntries,
    );
    expect(sorted.map((e) => e.key)).toEqual(["review", "qa"]);
  });

  it("orders by position within a category", () => {
    const sorted = [at("b", "in_review", 2), at("a", "in_review", 1)].sort(
      compareIssueStatusEntries,
    );
    expect(sorted.map((e) => e.key)).toEqual(["a", "b"]);
  });

  // Positions collide while a reorder is mid-flight; without the key tiebreak
  // the list order would depend on the sort's stability.
  it("falls back to key when positions tie", () => {
    const sorted = [at("zeta", "todo", 1), at("alpha", "todo", 1)].sort(
      compareIssueStatusEntries,
    );
    expect(sorted.map((e) => e.key)).toEqual(["alpha", "zeta"]);
  });

  it("preserves the initial seeded order", () => {
    const builtIn = { ...at("in_review", "in_review", 0), is_system: true };
    const sorted = [at("qa", "in_review", 1), builtIn].sort(compareIssueStatusEntries);
    expect(sorted.map((e) => e.key)).toEqual(["in_review", "qa"]);
  });
  it("honors saved positions before built-in rank", () => {
    const sorted = [
      { ...at("in_progress", "started", 3), is_system: true },
      { ...at("in_review", "started", 1), is_system: true },
      at("qa", "started", 2),
    ].sort(compareIssueStatusEntries);
    expect(sorted.map((e) => e.key)).toEqual(["in_review", "qa", "in_progress"]);
  });
});

describe("status parking helpers", () => {
  it("falls back to legacy backlog parking when parks_agent is absent or catalog unloaded", () => {
    const unloaded = buildIssueStatusCatalog(undefined);
    expect(unloaded.isParked("backlog")).toBe(true);
    expect(unloaded.isParked("todo")).toBe(false);
    expect(unloaded.isParked("done")).toBe(false);

    const legacyEntry = { ...entry("backlog", "unstarted", "Backlog"), is_system: true };
    expect(isIssueStatusEntryParked("backlog", legacyEntry)).toBe(true);
    expect(buildIssueStatusCatalog([legacyEntry]).isParked("backlog")).toBe(true);
  });

  it("honors explicit parks_agent for backlog and custom non-terminal statuses", () => {
    const c = buildIssueStatusCatalog([
      { ...entry("backlog", "unstarted", "Backlog"), is_system: true, parks_agent: false },
      { ...entry("todo", "unstarted", "Todo"), is_system: true, parks_agent: false },
      { ...entry("triage_wait", "unstarted", "Triage"), parks_agent: true },
      { ...entry("waiting_design", "started", "Waiting Design"), parks_agent: true },
      { ...entry("shipped", "done", "Shipped"), parks_agent: true },
      { ...entry("wontfix", "closed", "Won't Fix"), parks_agent: true },
    ]);
    expect(c.isParked("backlog")).toBe(false);
    expect(c.isParked("todo")).toBe(false);
    expect(c.isParked("triage_wait")).toBe(true);
    expect(c.isParked("waiting_design")).toBe(true);
    // Terminal categories never park (they never start runs at all).
    expect(c.isParked("shipped")).toBe(false);
    expect(c.isParked("wontfix")).toBe(false);
  });

  it("canConfigureStatusParking allows backlog and custom non-terminal statuses only", () => {
    expect(canConfigureStatusParking({ ...entry("backlog", "unstarted"), is_system: true })).toBe(true);
    expect(canConfigureStatusParking({ ...entry("todo", "unstarted"), is_system: true })).toBe(false);
    expect(canConfigureStatusParking({ ...entry("in_progress", "started"), is_system: true })).toBe(false);
    expect(canConfigureStatusParking({ ...entry("done", "done"), is_system: true })).toBe(false);
    expect(canConfigureStatusParking({ ...entry("triage_wait", "unstarted"), is_system: false })).toBe(true);
    expect(canConfigureStatusParking({ ...entry("waiting_design", "started"), is_system: false })).toBe(true);
    expect(canConfigureStatusParking({ ...entry("shipped", "done"), is_system: false })).toBe(false);
    expect(canConfigureStatusParking({ ...entry("wontfix", "closed"), is_system: false })).toBe(false);
  });
});
