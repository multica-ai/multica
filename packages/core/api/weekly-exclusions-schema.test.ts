// @vitest-environment node
import { describe, expect, it } from "vitest";
import { AutopilotTriggerSchema } from "./schemas";

const trigger = { id: "t", autopilot_id: "a", kind: "schedule", enabled: true, created_at: "", updated_at: "" };
describe("weekly exclusion wire flags", () => {
  it("defaults old servers to false", () => {
    expect(AutopilotTriggerSchema.parse(trigger)).toMatchObject({ exclude_holidays: false, exclude_swap_workdays: false });
  });
  it("preserves independent flags and protects malformed data", () => {
    expect(AutopilotTriggerSchema.parse({ ...trigger, exclude_holidays: true, exclude_swap_workdays: false })).toMatchObject({ exclude_holidays: true, exclude_swap_workdays: false });
    expect(AutopilotTriggerSchema.parse({ ...trigger, exclude_holidays: "false", exclude_swap_workdays: null })).toMatchObject({ exclude_holidays: true, exclude_swap_workdays: true });
  });
});

import { autopilotKeys, cronPreviewOptions } from "../autopilots/queries";
it("isolates all four preview filter combinations", () => {
  const keys = [false, true].flatMap((holiday) => [false, true].map((swap) =>
    JSON.stringify(autopilotKeys.cronPreview("ws", "0 9 * * 0", "UTC", "none", holiday, swap)),
  ));
  expect(new Set(keys).size).toBe(4);
  expect(cronPreviewOptions("ws", "0 9 * * 0", "UTC", { calendar: "none", exclude_holidays: true }).queryKey)
    .toEqual(autopilotKeys.cronPreview("ws", "0 9 * * 0", "UTC", "none", true, false));
});
