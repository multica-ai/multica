// @vitest-environment node

import { describe, expect, it } from "vitest";
import { clockInTimeZone, formatAutomationTime } from "./automation-time";

const now = Date.parse("2026-12-23T12:00:00Z"); // Wed 20:00 in Shanghai
const shanghai = (iso: string, locale = "en") =>
  formatAutomationTime(iso, { locale, timeZone: "Asia/Shanghai", now });

describe("formatAutomationTime", () => {
  it.each([
    ["2026-12-23T13:00:00Z", "Today 21:00"],
    // Still the 23rd in UTC, already the next day for the viewer.
    ["2026-12-23T16:30:00Z", "Tomorrow 00:30"],
    ["2026-12-28T01:30:00Z", "Mon 09:30"],
    ["2026-12-30T01:00:00Z", "Dec 30 09:00"],
    ["2027-01-05T01:00:00Z", "Jan 5, 2027 09:00"],
  ])("shortens %s to %s", (iso, text) => {
    expect(shanghai(iso)).toBe(text);
  });

  it("follows the viewer's language", () => {
    expect(shanghai("2026-12-24T00:00:00Z", "zh-Hans")).toBe("明天 08:00");
    expect(shanghai("2026-12-28T01:30:00Z", "zh-Hans")).toBe("周一 09:30");
  });

  it("has nothing to say about a missing or broken time", () => {
    expect(formatAutomationTime(null, { locale: "en", now })).toBe("");
    expect(formatAutomationTime("soon", { locale: "en", now })).toBe("");
    expect(clockInTimeZone("soon", "UTC")).toBe("");
  });

  it("falls back to local time for a zone the browser does not know", () => {
    expect(clockInTimeZone("2026-12-24T00:00:00Z", "Mars/Olympus")).toMatch(/^\d{2}:\d{2}$/);
  });
});
