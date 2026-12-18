// @vitest-environment node
import { describe, it, expect } from "vitest";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses";
import type { IssueStatusEntry } from "@multica/core/types";
import { runConfirmIntent, resolveStatusCategory, type GateIssue } from "./run-confirm-gate";

// The canonical matrix for "does this write need confirming" (MUL-6463). The
// hook and table suites only prove they route on this answer.
function entry(
  key: string,
  category: string,
  overrides: Partial<IssueStatusEntry> = {},
): IssueStatusEntry {
  return {
    id: key,
    workspace_id: "ws-1",
    key,
    name: key,
    description: "",
    category: category as IssueStatusEntry["category"],
    color: "#ff0000",
    is_system: false,
    position: 0,
    archived_at: null,
    created_at: "",
    updated_at: "",
    ...overrides,
  };
}

// `later` is an unstarted custom status that auto-starts, `icebox` is a custom
// parked status, while `rework` and `qa` start work.
const CATALOG = buildIssueStatusCatalog([
  entry("later", "backlog"),
  entry("icebox", "unstarted", { parks_agent: true }),
  entry("rework", "unstarted"),
  entry("qa", "started"),
  entry("shipped", "done"),
  entry("wont_fix", "closed"),
]);
const AUTO_START_BACKLOG_CATALOG = buildIssueStatusCatalog([
  entry("backlog", "unstarted", { is_system: true, parks_agent: false }),
  entry("todo", "unstarted", { is_system: true, parks_agent: false }),
]);
// A catalog that has not loaded: every custom key is unresolvable.
const COLD = buildIssueStatusCatalog(undefined);

function issue(overrides: Partial<GateIssue> = {}): GateIssue {
  return {
    id: "issue-1",
    status: "backlog",
    assignee_type: "agent",
    assignee_id: "agent-1",
    ...overrides,
  };
}

describe("resolveStatusCategory", () => {
  it("prefers the category the payload carries", () => {
    expect(resolveStatusCategory("qa", "started", COLD)).toBe("started");
  });

  it("resolves a built-in key without a catalog", () => {
    expect(resolveStatusCategory("backlog", undefined, COLD)).toBe("unstarted");
  });

  it("resolves a custom key through the catalog", () => {
    expect(resolveStatusCategory("later", undefined, CATALOG)).toBe("unstarted");
  });

  it("answers null — never a guess — for a custom key nothing can resolve", () => {
    // catalog.categoryOf would say `unstarted` here, which is the guess this gate
    // exists to avoid: it decides whether a write may start an agent.
    expect(CATALOG.categoryOf("unknown")).toBe("unstarted");
    expect(resolveStatusCategory("unknown", undefined, CATALOG)).toBeNull();
    expect(resolveStatusCategory("later", undefined, COLD)).toBeNull();
  });
});

describe("runConfirmIntent — assign", () => {
  it("confirms when the issue is not parked", () => {
    expect(
      runConfirmIntent(issue({ status: "todo" }), { assignee_type: "agent", assignee_id: "a-2" }, CATALOG),
    ).toEqual({ issueIds: ["issue-1"], mode: "assign", assigneeType: "agent", assigneeId: "a-2" });
  });

  it.each([
    ["built-in parked backlog", "backlog", undefined],
    ["custom parked status", "icebox", undefined],
  ])("opens assign-parked confirmation for a parked issue (%s)", (_label, status, carried) => {
    expect(
      runConfirmIntent(
        issue({ status, status_category: carried }),
        { assignee_type: "agent", assignee_id: "a-2" },
        CATALOG,
      ),
    ).toEqual({
      issueIds: ["issue-1"],
      mode: "assign-parked",
      status,
      assigneeType: "agent",
      assigneeId: "a-2",
    });
  });

  it("uses normal assign confirmation when backlog has auto-start enabled", () => {
    expect(
      runConfirmIntent(
        issue({ status: "backlog" }),
        { assignee_type: "agent", assignee_id: "a-2" },
        AUTO_START_BACKLOG_CATALOG,
      ),
    ).toEqual({
      issueIds: ["issue-1"],
      mode: "assign",
      assigneeType: "agent",
      assigneeId: "a-2",
    });
  });

  it("confirms when the issue's own category is unresolvable", () => {
    // Fails toward the dialog: a dismissed dialog costs a click, a silent
    // start costs an agent run.
    expect(
      runConfirmIntent(issue({ status: "later" }), { assignee_type: "agent", assignee_id: "a-2" }, COLD),
    ).not.toBeNull();
  });

  it("applies directly for a member assignee", () => {
    expect(
      runConfirmIntent(issue({ status: "todo" }), { assignee_type: "member", assignee_id: "u-1" }, CATALOG),
    ).toBeNull();
  });

  it.each([
    ["built-in done", "done"],
    ["built-in cancelled", "cancelled"],
    ["custom done", "shipped"],
    ["custom closed", "wont_fix"],
  ])("applies directly without confirming on terminal status (%s)", (_label, status) => {
    expect(
      runConfirmIntent(issue({ status }), { assignee_type: "agent", assignee_id: "a-2" }, CATALOG),
    ).toBeNull();
    expect(
      runConfirmIntent(issue({ status }), { assignee_type: "squad", assignee_id: "s-1" }, CATALOG),
    ).toBeNull();
  });
});

describe("runConfirmIntent — promote", () => {
  it.each([
    ["built-in todo", "backlog", "todo"],
    ["custom Todo-category status", "backlog", "rework"],
    ["custom unstarted target is not parked", "backlog", "later"],
    ["a non-todo target that still starts a run", "backlog", "in_progress"],
    ["a custom in_review target", "backlog", "qa"],
  ])("confirms the promotion (%s)", (_label, from, to) => {
    expect(runConfirmIntent(issue({ status: from }), { status: to }, CATALOG)).toEqual({
      issueIds: ["issue-1"],
      mode: "promote",
      status: to,
      assigneeType: "agent",
      assigneeId: "agent-1",
    });
  });

  it.each([
    ["unresolvable origin", COLD, { status: "later" }, "todo"],
    ["custom origin with carried category but unloaded parks_agent", COLD, { status: "icebox", status_category: "unstarted" as const }, "todo"],
    ["custom origin moving to backlog while catalog is unloaded (backlog may auto-start)", COLD, { status: "icebox", status_category: "unstarted" as const }, "backlog"],
    ["unresolvable target", CATALOG, { status: "backlog" }, "unknown"],
  ])("confirms when %s leaves it unknown whether a run starts", (_label, catalog, from, to) => {
    expect(runConfirmIntent(issue(from), { status: to }, catalog)).not.toBeNull();
  });

  it.each([
    ["no owner", { status: "backlog", assignee_type: null, assignee_id: null }, "todo"],
    ["member owner", { status: "backlog", assignee_type: "member" as const, assignee_id: "u-1" }, "todo"],
    ["already active", { status: "todo" }, "in_progress"],
    ["closing the issue", { status: "backlog" }, "done"],
    ["cancelling the issue", { status: "backlog" }, "cancelled"],
    ["moving between parked statuses", { status: "backlog" }, "icebox"],
    ["custom unstarted origin has no promotion trigger", { status: "later" }, "rework"],
    ["the same status again", { status: "backlog" }, "backlog"],
  ])("applies directly when no run starts (%s)", (_label, from, to) => {
    expect(runConfirmIntent(issue(from as Partial<GateIssue>), { status: to }, CATALOG)).toBeNull();
  });

  it("confirms promotion out of a custom parked status", () => {
    expect(runConfirmIntent(issue({ status: "icebox" }), { status: "todo" }, CATALOG)).toEqual({
      issueIds: ["issue-1"],
      mode: "promote",
      status: "todo",
      assigneeType: "agent",
      assigneeId: "agent-1",
    });
  });

  it("does not treat moving out of auto-start backlog as a promotion", () => {
    expect(
      runConfirmIntent(issue({ status: "backlog" }), { status: "todo" }, AUTO_START_BACKLOG_CATALOG),
    ).toBeNull();
  });
});
