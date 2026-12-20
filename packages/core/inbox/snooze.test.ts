// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  inboxRowTime,
  inboxSnoozeOptions,
  inboxSnoozeReturnedAt,
  inboxSnoozePickedTime,
  isInboxItemSnoozed,
  parseInboxSnoozeTime,
} from "./snooze";

// Local-time constructors on purpose: the choices are in the viewer's zone.
const at = (y: number, m: number, d: number, h: number, min = 0) => new Date(y, m - 1, d, h, min);

describe("inboxSnoozeOptions", () => {
  it("keeps tomorrow available alongside morning and evening, even after midnight", () => {
    expect(inboxSnoozeOptions(at(2026, 12, 19, 0, 41))).toEqual([
      { preset: "hours_1", until: at(2026, 12, 19, 1, 41) },
      { preset: "hours_3", until: at(2026, 12, 19, 3, 41) },
      { preset: "today", until: at(2026, 12, 19, 9) },
      { preset: "evening", until: at(2026, 12, 19, 18) },
      { preset: "tomorrow", until: at(2026, 12, 20, 9) },
      { preset: "next_week", until: at(2026, 12, 21, 9) },
      { preset: "next_month", until: at(2027, 1, 19, 9) },
    ]);
  });

  it("drops elapsed choices and keeps elapsed hours across midnight", () => {
    expect(inboxSnoozeOptions(at(2026, 11, 16, 23, 40))).toEqual([
      { preset: "hours_1", until: at(2026, 11, 17, 0, 40) },
      { preset: "hours_3", until: at(2026, 11, 17, 2, 40) },
      { preset: "tomorrow", until: at(2026, 11, 17, 9) },
      { preset: "next_week", until: at(2026, 11, 23, 9) },
      { preset: "next_month", until: at(2026, 12, 16, 9) },
    ]);
  });

  it("skips the first Monday on Sundays and clamps the day in shorter months", () => {
    const month = (date: Date) => inboxSnoozeOptions(date).find((o) => o.preset === "next_month")?.until;
    for (const hour of [1, 14]) {
      expect(inboxSnoozeOptions(at(2026, 12, 20, hour)).slice(-3, -1)).toEqual([
        { preset: "tomorrow", until: at(2026, 12, 21, 9) },
        { preset: "next_week", until: at(2026, 12, 28, 9) },
      ]);
    }
    expect(month(at(2027, 1, 31, 12))).toEqual(at(2027, 2, 28, 9));
    expect(month(at(2028, 1, 31, 12))).toEqual(at(2028, 2, 29, 9));
    expect(month(at(2026, 5, 31, 12))).toEqual(at(2026, 6, 30, 9));
  });

  it("offers only distinct future minutes, soonest first, throughout the week", () => {
    for (let day = 14; day < 21; day++) {
      for (let hour = 0; hour < 24; hour++) {
        for (const minute of [0, 30]) {
          const now = at(2026, 12, day, hour, minute);
          now.setSeconds(42);
          const options = inboxSnoozeOptions(now);
          expect(options.map((o) => o.preset)).toEqual(expect.arrayContaining([
            "hours_1", "hours_3", "tomorrow", "next_week", "next_month",
          ]));
          let previous = Math.floor(now.getTime() / 60_000);
          for (const { until } of options) {
            const current = Math.floor(until.getTime() / 60_000);
            expect(current).toBeGreaterThan(previous);
            previous = current;
          }
        }
      }
    }
  });

  it("keeps 9:00 local time across the end of daylight saving", () => {
    const options = inboxSnoozeOptions(at(2026, 10, 31, 9, 30));
    expect(options.find((o) => o.preset === "next_week")?.until).toEqual(at(2026, 11, 2, 9));
  });
});

describe("parseInboxSnoozeTime", () => {
  const now = at(2026, 12, 19, 14, 20);
  it.each([
    ["4 pm", at(2026, 12, 19, 16)],
    [" 4:30PM ", at(2026, 12, 19, 16, 30)],
    ["12 am", at(2026, 12, 20, 0)],
    ["12pm", at(2026, 12, 20, 12)],
    ["14:20", at(2026, 12, 20, 14, 20)],
    ["１６：３０", at(2026, 12, 19, 16, 30)],
    ["30m", at(2026, 12, 19, 14, 50)],
    ["in 3 hours", at(2026, 12, 19, 17, 20)],
    ["2 days", at(2026, 12, 21, 14, 20)],
    ["2 天后", at(2026, 12, 21, 14, 20)],
    ["in 5 weeks", at(2027, 1, 23, 14, 20)],
    ["5 週後", at(2027, 1, 23, 14, 20)],
    ["5w", at(2027, 1, 23, 14, 20)],
    ["1.5h", at(2026, 12, 19, 15, 50)],
    ["monday", at(2026, 12, 21, 9, 0)],
    ["fri 3pm", at(2026, 12, 25, 15, 0)],
    ["下周三下午3点", at(2026, 12, 23, 15, 0)],
    ["dec 25", at(2026, 12, 25, 9, 0)],
    ["527040m", at(2027, 12, 20, 14, 20)],
  ])("reads %s in local time", (text, expected) => {
    expect(parseInboxSnoozeTime(text, now)).toEqual(expected);
  });

  it("rejects incomplete, ambiguous, invalid and out-of-range input", () => {
    for (const input of ["", "4", "24:00", "12:60", "0pm", "14 pm", "0d", "-1h", "2 days ago", "hello monday", "53w", "527041m"]) {
      expect(parseInboxSnoozeTime(input, now)).toBeNull();
    }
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
    for (const time of ["", "15:", "24:00", "13:60", "12:15:00"]) {
      expect(inboxSnoozePickedTime(at(2026, 11, 20, 0), time, now)).toBeNull();
    }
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
