// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isAdminWrittenStatusDescription } from "./status-description";

describe("isAdminWrittenStatusDescription", () => {
  it("ignores a built-in status that still holds its seeded description", () => {
    expect(isAdminWrittenStatusDescription({
      key: "todo",
      is_system: true,
      description: "Queued for work. Moving an issue here starts the assigned agent.",
    })).toBe(false);
    for (const description of [
      "Parked. Assigning an issue here never starts an agent run.",
      "Unstarted. Assigning an agent or squad here starts work right away.",
    ]) {
      expect(isAdminWrittenStatusDescription({ key: "backlog", is_system: true, description })).toBe(false);
    }
  });

  it("accepts a built-in status description an admin changed", () => {
    expect(isAdminWrittenStatusDescription({
      key: "todo",
      is_system: true,
      description: "Ready when the acceptance criteria are written.",
    })).toBe(true);
  });

  it("accepts a custom status whose description matches a built-in seed", () => {
    expect(isAdminWrittenStatusDescription({ key: "todo", is_system: false, description: "Completed." })).toBe(true);
  });

  it("rejects empty and blank descriptions", () => {
    expect(isAdminWrittenStatusDescription({ key: "qa", is_system: false, description: "" })).toBe(false);
    expect(isAdminWrittenStatusDescription({ key: "qa", is_system: false, description: " \n " })).toBe(false);
    expect(isAdminWrittenStatusDescription({ key: "done", is_system: true, description: "" })).toBe(false);
  });
});
