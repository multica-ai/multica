// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isIssueSession } from "./issue-session";

describe("isIssueSession", () => {
  it("distinguishes task-bound sessions from manually created ones", () => {
    expect(isIssueSession({ issue_id: "issue-1" })).toBe(true);
    expect(isIssueSession({ issue_id: null })).toBe(false);
    expect(isIssueSession({})).toBe(false);
    expect(isIssueSession(null)).toBe(false);
    expect(isIssueSession(undefined)).toBe(false);
  });
});
