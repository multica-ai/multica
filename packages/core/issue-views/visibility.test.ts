// @vitest-environment node
import { describe, expect, it } from "vitest";
import { canChangeIssueViewVisibility, canManageIssueView } from "./queries";

const OWNER = "user-owner";
const ADMIN = "user-admin";
const OTHER = "user-other";

describe("canChangeIssueViewVisibility", () => {
  it("allows the owner only, not a workspace admin managing a shared view", () => {
    const shared = { owner_id: OWNER, visibility: "workspace" };
    expect(canManageIssueView(shared, ADMIN, "admin")).toBe(true);
    expect(canChangeIssueViewVisibility(shared, ADMIN, "admin")).toBe(false);
    expect(canChangeIssueViewVisibility(shared, OWNER, "member")).toBe(true);
    expect(canChangeIssueViewVisibility(shared, OTHER, "member")).toBe(false);
    expect(canChangeIssueViewVisibility(shared, null, "owner")).toBe(false);
    expect(canChangeIssueViewVisibility(shared, OWNER, "guest")).toBe(false);
  });
});
