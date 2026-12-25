// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ProjectSchema } from "./schemas";

const project = {
  id: "project", workspace_id: "workspace", title: "Project", description: null,
  icon: null, status: "planned", priority: "none", lead_type: null, lead_id: null,
  created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
};

describe("project creator response compatibility", () => {
  it.each([{}, { creator_type: null, creator_id: null }, { creator_type: 42, creator_id: {} }])("defaults missing or malformed metadata: %j", (creator) => {
    const parsed = ProjectSchema.parse({ ...project, ...creator });
    expect(parsed.id).toBe("project");
    expect(parsed.creator_type).toBeNull();
    expect(parsed.creator_id).toBeNull();
  });
  it("preserves creators and unknown future types without granting rights", () => {
    for (const type of ["member", "agent", "future"]) {
      const parsed = ProjectSchema.parse({ ...project, creator_type: type, creator_id: "creator" });
      expect(parsed.creator_type).toBe(type);
      expect(parsed.creator_id).toBe("creator");
    }
  });
});

it("keeps the daily check-in time optional for legacy and malformed projects", () => {
  const daily = { time: "10:00", timezone: "Asia/Shanghai" };
  expect(ProjectSchema.parse({ ...project, checkin_daily_time: daily }).checkin_daily_time).toEqual(daily);
  for (const value of [null, undefined, "10:00", { time: "10:00" }, { ...daily, time: "24:00" }]) {
    expect(ProjectSchema.parse({ ...project, checkin_daily_time: value }).checkin_daily_time).toBeUndefined();
  }
});

it("keeps quiet hours optional for legacy and malformed projects", () => {
  const hours = { enabled: true, start: "23:00", end: "08:00", timezone: "Asia/Shanghai" };
  expect(ProjectSchema.parse({ ...project, checkin_quiet_hours: hours }).checkin_quiet_hours).toEqual(hours);
  for (const value of [null, undefined, "night", { ...hours, start: "25:30" }]) {
    expect(ProjectSchema.parse({ ...project, checkin_quiet_hours: value }).checkin_quiet_hours).toBeUndefined();
  }
});
