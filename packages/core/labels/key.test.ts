// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Label } from "../types";
import { addDraftLabel, addIssueLabel, groupIssueLabels, issueLabelKey, matchesIssueLabel } from "./key";

function label(name: string): Label {
  return { id: name, name, workspace_id: "ws", color: "#123456", created_at: "", updated_at: "" };
}

describe("issue label keys", () => {
  it("leaves plain and malformed historical names ungrouped", () => {
    for (const name of ["area", "area::", "::ui", "a::b::c", "a:::b", "a:: b", "a,b::x", "a b::c", "a::\u3000b"]) {
      expect(issueLabelKey(name)).toBe("");
    }
    expect(issueLabelKey("Area::web app")).toBe("area::");
    expect(issueLabelKey("領域::web")).toBe("領域::");
  });

  it("groups case variants and replaces only the explicitly selected key", () => {
    const a = label("area::api");
    const b = label("Area::web");
    const c = label("area::docs");
    const plain = label("area");
    const other = label("type::bug");
    const all = [a, other, b, plain];
    expect(groupIssueLabels(all)).toEqual([["", [plain]], ["area::", [a, b]], ["type::", [other]]]);
    expect(addIssueLabel(all, c)).toEqual([other, plain, c]);
    expect(addDraftLabel(["unknown", a.id, other.id, b.id], all, c)).toEqual(["unknown", other.id, c.id]);
    expect(matchesIssueLabel(b, ["area::"])).toBe(true);
    expect(matchesIssueLabel(plain, ["area::"])).toBe(false);
    expect(matchesIssueLabel(a, [b.id])).toBe(false);
  });
});
