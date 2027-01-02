// @vitest-environment node
import { describe, expect, it } from "vitest";
import { deriveRequireIssueProject } from "./settings";

describe("deriveRequireIssueProject", () => {
  it("is off unless the setting is exactly true", () => {
    expect(deriveRequireIssueProject(null)).toBe(false);
    expect(deriveRequireIssueProject({ settings: {} })).toBe(false);
    expect(deriveRequireIssueProject({ settings: { require_issue_project: false } })).toBe(false);
    expect(deriveRequireIssueProject({ settings: { require_issue_project: "true" } })).toBe(false);
    expect(deriveRequireIssueProject({ settings: { require_issue_project: true } })).toBe(true);
  });
});
