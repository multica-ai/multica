// @vitest-environment node
import { describe, expect, it } from "vitest";
import { buildIssueStatusCatalog } from "../issue-statuses";
import type { IssueStatusEntry } from "../types";
import { orderStatusesForList, statusColumnKeys, visibleStatusKeys } from "./status-category";

const catalog = buildIssueStatusCatalog([
  { key: "awaiting_response", category: "started", name: "Awaiting Response", position: 1, is_system: false },
  { key: "old_review", category: "started", name: "Old Review", position: 2, is_system: false, archived_at: "2026-01-01" },
] as IssueStatusEntry[]);

describe("concrete status columns", () => {
  it("uses saved positions for built-in and custom columns alike", () => {
    const ordered = buildIssueStatusCatalog([
      { key: "in_review", category: "started", position: 1, is_system: true },
      { key: "qa", category: "started", position: 2, is_system: false },
      { key: "blocked", category: "started", position: 3, is_system: true },
      { key: "in_progress", category: "started", position: 4, is_system: true },
    ] as IssueStatusEntry[]);
    expect(statusColumnKeys(ordered)).toEqual([
      "backlog", "todo", "in_review", "qa", "blocked", "in_progress", "done", "cancelled",
    ]);
  });
  it("keeps active keys independent and removes archived columns", () => {
    expect(statusColumnKeys(catalog)).toEqual([
      "backlog", "todo", "in_progress", "in_review", "blocked",
      "awaiting_response", "done", "cancelled",
    ]);
  });
  it("allows explicitly inspecting historical archived work without restoring the column by default", () => {
    expect(visibleStatusKeys(["old_review"], [], catalog)).toEqual(["old_review"]);
    expect(visibleStatusKeys([], [], catalog)).not.toContain("old_review");
    expect(catalog.entryOf("old_review")?.name).toBe("Old Review");
  });
  it("hiding or selecting one status does not affect category siblings", () => {
    expect(visibleStatusKeys([], ["backlog", "in_review"], catalog)).toContain("todo");
    expect(visibleStatusKeys([], ["backlog", "in_review"], catalog)).toContain("awaiting_response");
    expect(visibleStatusKeys(["awaiting_response"], [], catalog)).toEqual(["awaiting_response"]);
    expect(visibleStatusKeys(["backlog"], ["backlog"], catalog)).toEqual(["backlog"]);
  });
  it("'status is not' keeps the everyday board minus the excluded keys", () => {
    expect(visibleStatusKeys(["done", "cancelled"], ["backlog"], catalog, true)).toEqual([
      "todo", "in_progress", "in_review", "blocked", "awaiting_response",
    ]);
    // Excluding a key never brings back an archived column.
    expect(visibleStatusKeys(["done"], [], catalog, true)).not.toContain("old_review");
  });
});

describe("orderStatusesForList", () => {
  it("places started and unstarted groups in reverse progression while keeping done and closed forward at the bottom", () => {
    const withCustom = buildIssueStatusCatalog([
      { key: "backlog", category: "unstarted", position: 1, is_system: true },
      { key: "todo", category: "unstarted", position: 2, is_system: true },
      { key: "in_progress", category: "started", position: 1, is_system: true },
      { key: "in_review", category: "started", position: 2, is_system: true },
      { key: "blocked", category: "started", position: 3, is_system: true },
      { key: "awaiting_decision", category: "started", position: 4, is_system: false },
      { key: "done", category: "done", position: 1, is_system: true },
      { key: "shipped", category: "done", position: 2, is_system: false },
      { key: "cancelled", category: "closed", position: 1, is_system: true },
      { key: "duplicate", category: "closed", position: 2, is_system: false },
    ] as IssueStatusEntry[]);

    const boardOrder = statusColumnKeys(withCustom);
    expect(boardOrder).toEqual([
      "backlog",
      "todo",
      "in_progress",
      "in_review",
      "blocked",
      "awaiting_decision",
      "done",
      "shipped",
      "cancelled",
      "duplicate",
    ]);

    expect(orderStatusesForList(boardOrder, withCustom.categoryOf)).toEqual([
      "awaiting_decision",
      "blocked",
      "in_review",
      "in_progress",
      "todo",
      "backlog",
      "done",
      "shipped",
      "cancelled",
      "duplicate",
    ]);
  });

  it("respects custom workflow step order within each lifecycle category", () => {
    const customCatalog = buildIssueStatusCatalog([
      { key: "triage", category: "unstarted", position: 1, is_system: false },
      { key: "backlog", category: "unstarted", position: 2, is_system: true },
      { key: "todo", category: "unstarted", position: 3, is_system: true },
      { key: "in_progress", category: "started", position: 1, is_system: true },
      { key: "qa", category: "started", position: 2, is_system: false },
      { key: "in_review", category: "started", position: 3, is_system: true },
      { key: "done", category: "done", position: 1, is_system: true },
    ] as IssueStatusEntry[]);

    expect(
      orderStatusesForList(
        ["triage", "backlog", "todo", "in_progress", "qa", "in_review", "done"],
        customCatalog.categoryOf,
      ),
    ).toEqual([
      "in_review",
      "qa",
      "in_progress",
      "todo",
      "backlog",
      "triage",
      "done",
    ]);
  });
});
