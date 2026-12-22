// @vitest-environment node
import { describe, expect, it } from "vitest";
import { GRAB_REPORT_PREFIX } from "./grab-script";
import { parseGrabReport } from "./parse-grab-report";

function line(value: unknown): string {
  return GRAB_REPORT_PREFIX + JSON.stringify(value);
}

describe("parseGrabReport", () => {
  it("reads a selection report and keeps its payload untouched", () => {
    const payload = { target: { selector: "button" } };
    expect(parseGrabReport(line({ type: "selected", payload }))).toEqual({
      type: "selected",
      payload,
    });
  });

  it("reads an exit report", () => {
    expect(parseGrabReport(line({ type: "exited" }))).toEqual({ type: "exited" });
  });

  it("ignores ordinary console output from the page", () => {
    expect(parseGrabReport("hello")).toBeNull();
    expect(parseGrabReport("__multica_grab__:")).toBeNull();
    expect(parseGrabReport(`${GRAB_REPORT_PREFIX}not json`)).toBeNull();
  });

  it("drops a line whose type is not a known report", () => {
    expect(parseGrabReport(line({ type: "pwned", payload: {} }))).toBeNull();
    expect(parseGrabReport(line(null))).toBeNull();
    expect(parseGrabReport(line(["selected"]))).toBeNull();
  });
});
