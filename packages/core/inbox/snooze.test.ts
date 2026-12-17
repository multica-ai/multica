// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  inboxRowTime,
  inboxSnoozeOptions,
  inboxSnoozeReturnedAt,
  inboxSnoozePickedTime,
  isInboxItemSnoozed,
} from "./snooze";

// Local-time constructors on purpose: the choices are in the viewer's zone.
const at = (y: number, m: number, d: number, h: number, min = 0) => new Date(y, m - 1, d, h, min);

describe("inboxSnoozeOptions", () => {
  it("offers two relative hour options and two 9:00 calendar anchors", () => {
    // Monday afternoon.
    expect(inboxSnoozeOptions(at(2026, 11, 16, 14, 20))).toEqual([
      { preset: "hours_1", group: "relative", until: at(2026, 11, 16, 15, 20) },
      { preset: "hours_3", group: "relative", until: at(2026, 11, 16, 17, 20) },
      { preset: "tomorrow", group: "calendar", until: at(2026, 11, 17, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 11, 23, 9) },
    ]);

    // Tuesday evening: tomorrow is Wed 9:00, next week is Mon 9:00.
    expect(inboxSnoozeOptions(at(2026, 12, 15, 19, 15))).toEqual([
      { preset: "hours_1", group: "relative", until: at(2026, 12, 15, 20, 15) },
      { preset: "hours_3", group: "relative", until: at(2026, 12, 15, 22, 15) },
      { preset: "tomorrow", group: "calendar", until: at(2026, 12, 16, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 12, 21, 9) },
    ]);
  });

  it("maps late-night hours (00:00-05:59) to today at 9:00 and switches at 06:00", () => {
    // Monday 23:40 -> tomorrow is Tue 9:00, next week is Mon 9:00.
    expect(inboxSnoozeOptions(at(2026, 11, 16, 23, 40))).toEqual([
      { preset: "hours_1", group: "relative", until: at(2026, 11, 17, 0, 40) },
      { preset: "hours_3", group: "relative", until: at(2026, 11, 17, 2, 40) },
      { preset: "tomorrow", group: "calendar", until: at(2026, 11, 17, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 11, 23, 9) },
    ]);

    // Tuesday 01:30 -> today is Tue 9:00, next week is Mon 9:00.
    expect(inboxSnoozeOptions(at(2026, 11, 17, 1, 30))).toEqual([
      { preset: "hours_1", group: "relative", until: at(2026, 11, 17, 2, 30) },
      { preset: "hours_3", group: "relative", until: at(2026, 11, 17, 4, 30) },
      { preset: "today", group: "calendar", until: at(2026, 11, 17, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 11, 23, 9) },
    ]);

    // Boundary: 05:59 targets today 9:00; 06:00 targets tomorrow 9:00.
    expect(inboxSnoozeOptions(at(2026, 11, 17, 5, 59))[2]).toEqual({
      preset: "today",
      group: "calendar",
      until: at(2026, 11, 17, 9),
    });
    expect(inboxSnoozeOptions(at(2026, 11, 17, 6, 0))[2]).toEqual({
      preset: "tomorrow",
      group: "calendar",
      until: at(2026, 11, 18, 9),
    });
  });

  it("shifts next_week to the following Monday on Sundays so it never collides with tomorrow", () => {
    // Sunday Dec 20, 14:00: tomorrow is Mon Dec 21, next_week is Mon Dec 28.
    expect(inboxSnoozeOptions(at(2026, 12, 20, 14, 0)).slice(2)).toEqual([
      { preset: "tomorrow", group: "calendar", until: at(2026, 12, 21, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 12, 28, 9) },
    ]);

    // Sunday Dec 20, 01:30: today is Sun Dec 20 9:00, next_week is Mon Dec 21 9:00.
    expect(inboxSnoozeOptions(at(2026, 12, 20, 1, 30)).slice(2)).toEqual([
      { preset: "today", group: "calendar", until: at(2026, 12, 20, 9) },
      { preset: "next_week", group: "calendar", until: at(2026, 12, 21, 9) },
    ]);
  });

  it("returns 4 strictly increasing options across all 168 hours of the week", () => {
    for (let dayOffset = 0; dayOffset < 7; dayOffset++) {
      for (let h = 0; h < 24; h++) {
        const options = inboxSnoozeOptions(at(2026, 12, 14 + dayOffset, h, 30));
        expect(options).toHaveLength(4);
        expect(options.map((o) => o.group)).toEqual(["relative", "relative", "calendar", "calendar"]);
        for (let i = 1; i < options.length; i++) {
          expect(options[i]!.until.getTime()).toBeGreaterThan(options[i - 1]!.until.getTime());
        }
      }
    }
  });

  it("keeps 9:00 local time across the end of daylight saving", () => {
    // Saturday Oct 31, 2026 -> next Monday is Nov 2, 2026 at 9:00 local.
    expect(inboxSnoozeOptions(at(2026, 10, 31, 9, 30))[3]?.until).toEqual(at(2026, 11, 2, 9, 0));
  });
});

describe("inboxSnoozePickedTime", () => {
  const now = at(2026, 11, 16, 14, 20);

  it("joins the picked day and time", () => {
    expect(inboxSnoozePickedTime(at(2026, 11, 20, 0), "09:00", now)).toEqual(at(2026, 11, 20, 9));
    expect(inboxSnoozePickedTime(at(2026, 11, 16, 0), "16:45", now)).toEqual(at(2026, 11, 16, 16, 45));
  });

  it("refuses a time that is not in the future", () => {
    expect(inboxSnoozePickedTime(at(2026, 11, 16, 0), "14:20", now)).toBeNull();
    expect(inboxSnoozePickedTime(at(2026, 11, 16, 0), "09:00", now)).toBeNull();
  });

  it("refuses a time past the server's limit, and a time it cannot read", () => {
    expect(inboxSnoozePickedTime(at(2027, 12, 1, 0), "09:00", now)).toBeNull();
    expect(inboxSnoozePickedTime(at(2026, 11, 20, 0), "", now)).toBeNull();
  });
});

describe("snooze state of a row", () => {
  const now = at(2026, 6, 17, 9, 2).getTime();
  const row = (created: Date, snoozedUntil: Date | null) => ({
    created_at: created.toISOString(),
    snoozed_until: snoozedUntil ? snoozedUntil.toISOString() : null,
  });

  it("is snoozed only until its time", () => {
    expect(isInboxItemSnoozed(row(at(2026, 6, 16, 10), at(2026, 6, 17, 10)), now)).toBe(true);
    expect(isInboxItemSnoozed(row(at(2026, 6, 16, 10), at(2026, 6, 17, 9)), now)).toBe(false);
    expect(isInboxItemSnoozed(row(at(2026, 6, 16, 10), null), now)).toBe(false);
  });

  it("sorts a row back from a snooze by when it came back", () => {
    const back = row(at(2026, 6, 16, 10), at(2026, 6, 17, 9));
    expect(inboxSnoozeReturnedAt(back, now)).toBe(at(2026, 6, 17, 9).getTime());
    expect(inboxRowTime(back, now)).toBe(at(2026, 6, 17, 9).getTime());
  });

  it("reads a row written after the snooze ran out as itself", () => {
    const later = row(at(2026, 6, 17, 9, 1), at(2026, 6, 17, 9));
    expect(inboxSnoozeReturnedAt(later, now)).toBeNull();
    expect(inboxRowTime(later, now)).toBe(at(2026, 6, 17, 9, 1).getTime());
  });
});
