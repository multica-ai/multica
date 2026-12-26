// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isNaturalTimePrefix, parseNaturalDateOnly, parseNaturalDateTime } from "./natural";

const at = (y: number, m: number, d: number, h = 0, min = 0) =>
  new Date(y, m - 1, d, h, min, 0, 0);

describe("parseNaturalDateTime", () => {
  // Sunday, Dec 20, 2026, 2:18 AM (exact screenshot timestamp from MUL-11609)
  const sundayEarly = at(2026, 12, 20, 2, 18);
  // Saturday, Dec 19, 2026, 14:20
  const saturdayAfternoon = at(2026, 12, 19, 14, 20);

  it("parses weekdays including bare monday on Sunday -> tomorrow Mon 9:00 AM", () => {
    expect(parseNaturalDateTime("monday", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 9, 0) }],
    });
    expect(parseNaturalDateTime("mon", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 9, 0) }],
    });
    expect(parseNaturalDateTime("周一", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 9, 0) }],
    });
    expect(parseNaturalDateTime("fri 3pm", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 15, 0) }],
    });
    expect(parseNaturalDateTime("friday at 10:30", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 10, 30) }],
    });
  });

  it("disambiguates Sunday 'next monday' / '下周一' into tomorrow and following Monday", () => {
    expect(parseNaturalDateTime("next monday", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [
        { date: at(2026, 12, 21, 9, 0), disambiguation: "tomorrow_monday" },
        { date: at(2026, 12, 28, 9, 0), disambiguation: "following_monday" },
      ],
    });
    expect(parseNaturalDateTime("下周一", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [
        { date: at(2026, 12, 21, 9, 0), disambiguation: "tomorrow_monday" },
        { date: at(2026, 12, 28, 9, 0), disambiguation: "following_monday" },
      ],
    });
    // On a Wednesday, "next monday" is unambiguous (single candidate: coming Monday)
    const wednesday = at(2026, 12, 23, 10, 0);
    expect(parseNaturalDateTime("next monday", wednesday, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 28, 9, 0) }],
    });
  });

  it("parses Chinese colloquial combinations, relative days, and numerals", () => {
    expect(parseNaturalDateTime("下周三下午3点", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 23, 15, 0) }],
    });
    expect(parseNaturalDateTime("明天上午10点半", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 10, 30) }],
    });
    expect(parseNaturalDateTime("明早", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 9, 0) }],
    });
    expect(parseNaturalDateTime("今晚", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 18, 0) }],
    });
    expect(parseNaturalDateTime("后天", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 9, 0) }],
    });
    expect(parseNaturalDateTime("半小时后", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 14, 50) }],
    });
    expect(parseNaturalDateTime("两周后", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 2, 14, 20) }],
    });
    expect(parseNaturalDateTime("12月25日 14:00", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 14, 0) }],
    });
    expect(parseNaturalDateTime("下月1号", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 1, 9, 0) }],
    });
    expect(parseNaturalDateTime("下午4点", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 16, 0) }],
    });
    expect(parseNaturalDateTime("4点半", at(2026, 12, 19, 2, 0), { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 4, 30) }],
    });
  });

  it("parses English durations, period anchors, dates, and combinations", () => {
    expect(parseNaturalDateTime("1.5h", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 15, 50) }],
    });
    expect(parseNaturalDateTime("half an hour", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 14, 50) }],
    });
    expect(parseNaturalDateTime("in 2 days at 10am", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 10, 0) }],
    });
    expect(parseNaturalDateTime("dec 25", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 9, 0) }],
    });
    expect(parseNaturalDateTime("25 dec 2pm", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 14, 0) }],
    });
    expect(parseNaturalDateTime("2027-01-05", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 5, 9, 0) }],
    });
    expect(parseNaturalDateTime("next month", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 19, 9, 0) }],
    });
    expect(parseNaturalDateTime("eod", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 18, 0) }],
    });
    expect(parseNaturalDateTime("eom", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 31, 9, 0) }],
    });
    expect(parseNaturalDateTime("tomorrow afternoon", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 14, 0) }],
    });
  });

  it("snaps late-night day+ durations to 9:00 AM while keeping daytime clock times", () => {
    expect(parseNaturalDateTime("2 days", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 22, 9, 0) }],
    });
    expect(parseNaturalDateTime("2 days", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 21, 14, 20) }],
    });
  });

  it("supports additional chrono-node locales while applying 9:00 AM default", () => {
    expect(
      parseNaturalDateTime("demain", saturdayAfternoon, { locale: "fr", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 20, 9, 0) }],
    });
    expect(
      parseNaturalDateTime("demain à 15h", saturdayAfternoon, { locale: "fr", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 20, 15, 0) }],
    });
    expect(
      parseNaturalDateTime("mañana", saturdayAfternoon, { locale: "es", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 20, 9, 0) }],
    });
    expect(
      parseNaturalDateTime("明日", saturdayAfternoon, { locale: "ja", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 20, 9, 0) }],
    });
    expect(
      parseNaturalDateTime("завтра", saturdayAfternoon, { locale: "ru", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 20, 9, 0) }],
    });
  });

  it("classifies past, too_far, and unrecognized errors strictly", () => {
    expect(parseNaturalDateTime("yesterday", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "past",
    });
    expect(parseNaturalDateTime("2 days ago", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "past",
    });
    expect(parseNaturalDateTime("2026-12-01", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "past",
    });
    expect(parseNaturalDateTime("2028-01-01", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "too_far",
    });
    expect(parseNaturalDateTime("53w", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "too_far",
    });
    // Reject partial garbage and malformed clock strings
    for (const bad of ["hello monday", "monday xyz", "4", "24:00", "12:60", "0pm", "14 pm", "asdfgh"]) {
      expect(parseNaturalDateTime(bad, saturdayAfternoon, { maxDays: 366 })).toEqual({
        candidates: [],
        error: "unrecognized",
      });
    }
  });
});

describe("parseNaturalDateOnly", () => {
  const now = at(2026, 12, 20, 2, 18);

  it("parses natural expressions into YYYY-MM-DD local calendar days", () => {
    expect(parseNaturalDateOnly("fri", now).candidates[0]?.dateOnly).toBe("2026-12-25");
    expect(parseNaturalDateOnly("next fri", now).candidates[0]?.dateOnly).toBe("2026-12-25");
    expect(parseNaturalDateOnly("in 2 weeks", now).candidates[0]?.dateOnly).toBe("2027-01-03");
    expect(parseNaturalDateOnly("dec 25", now).candidates[0]?.dateOnly).toBe("2026-12-25");
    expect(parseNaturalDateOnly("下周五", now).candidates[0]?.dateOnly).toBe("2026-12-25");
    expect(parseNaturalDateOnly("月底", now).candidates[0]?.dateOnly).toBe("2026-12-31");
    expect(parseNaturalDateOnly("2027-01-15", now).candidates[0]?.dateOnly).toBe("2027-01-15");
    expect(parseNaturalDateOnly("yesterday", now).candidates[0]?.dateOnly).toBe("2026-12-19");
  });

  it("rejects bare clock times and pure durations under a day in date-only mode", () => {
    expect(parseNaturalDateOnly("4 pm", now).candidates).toEqual([]);
    expect(parseNaturalDateOnly("30m", now).candidates).toEqual([]);
    expect(parseNaturalDateOnly("2h", now).candidates).toEqual([]);
  });

  it("rolls yearless month/day and unqualified non-EN weekdays forward while keeping explicit past dates", () => {
    expect(parseNaturalDateOnly("jan 5", now).candidates[0]?.dateOnly).toBe("2027-01-05");
    expect(parseNaturalDateOnly("1/5", now).candidates[0]?.dateOnly).toBe("2027-01-05");
    expect(parseNaturalDateOnly("1月5日", now).candidates[0]?.dateOnly).toBe("2027-01-05");
    expect(parseNaturalDateOnly("vendredi", now, { locale: "fr" }).candidates[0]?.dateOnly).toBe("2026-12-25");
    expect(parseNaturalDateOnly("金曜日", now, { locale: "ja" }).candidates[0]?.dateOnly).toBe("2026-12-25");
    // Explicit past dates remain supported
    expect(parseNaturalDateOnly("2026-01-05", now).candidates[0]?.dateOnly).toBe("2026-01-05");
    expect(parseNaturalDateOnly("jan 5 2026", now).candidates[0]?.dateOnly).toBe("2026-01-05");
    expect(parseNaturalDateOnly("last friday", now).candidates[0]?.dateOnly).toBe("2026-12-18");
  });
});

describe("regression tests from Phase 3 review", () => {
  const sundayEarly = at(2026, 12, 20, 2, 18);
  const saturdayAfternoon = at(2026, 12, 19, 14, 20);
  const fridayEvening = at(2026, 12, 18, 19, 20);

  it("parses Chinese minute durations (simplified and traditional) at any hour", () => {
    expect(parseNaturalDateTime("30分钟后", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 2, 48) }],
    });
    expect(parseNaturalDateTime("30分鐘後", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 2, 48) }],
    });
    expect(parseNaturalDateTime("30分钟后", saturdayAfternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 19, 14, 50) }],
    });
  });

  it("reads 'this <part of day>' as the same part of today", () => {
    const morning = at(2026, 12, 19, 8, 30);
    const noonish = at(2026, 12, 19, 10, 30);
    const cases: Array<[string, Date, Date | undefined]> = [
      ["this evening", morning, at(2026, 12, 19, 18, 0)],
      ["this evening", noonish, at(2026, 12, 19, 18, 0)],
      ["this afternoon", noonish, at(2026, 12, 19, 14, 0)],
      ["this night", noonish, at(2026, 12, 19, 20, 0)],
      ["this morning", morning, at(2026, 12, 19, 9, 0)],
      // Already over: an error, not tomorrow and not a 9:00 AM default.
      ["this morning", noonish, undefined],
    ];
    for (const [input, now, expected] of cases) {
      const result = parseNaturalDateTime(input, now);
      expect(result.candidates.map((c) => c.date), `${input} at ${now.toISOString()}`).toEqual(
        expected ? [expected] : [],
      );
      if (!expected) expect(result.error).toBe("past");
    }
    expect(parseNaturalDateOnly("this evening", noonish).candidates.map((c) => c.dateOnly)).toEqual([
      "2026-12-19",
    ]);
  });

  it("interprets 今晚/tonight + bare hour as evening PM", () => {
    expect(parseNaturalDateTime("今晚8点", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 20, 0) }],
    });
    expect(parseNaturalDateTime("今晚8点半", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 20, 30) }],
    });
    expect(parseNaturalDateTime("tonight 8", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 20, 0) }],
    });
    expect(parseNaturalDateTime("tonight 8:30", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 20, 20, 30) }],
    });
  });

  it("checks eow with explicit tail against now rather than hardcoded 18:00", () => {
    expect(parseNaturalDateTime("eow 9pm", fridayEvening, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 18, 21, 0) }],
    });
    expect(parseNaturalDateTime("eow", fridayEvening, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2026, 12, 25, 18, 0) }],
    });
  });

  it("never returns an Invalid Date for huge overflow durations", () => {
    for (const huge of ["9999999999h", "999999999999m", "999999999d"]) {
      expect(parseNaturalDateTime(huge, sundayEarly, { maxDays: 366 })).toEqual({
        candidates: [],
        error: "too_far",
      });
      expect(parseNaturalDateTime(huge, sundayEarly)).toEqual({
        candidates: [],
        error: "too_far",
      });
    }
  });

  it("detects in-progress prefixes without swallowing complete invalid input", () => {
    for (const prefix of ["mond", "tomo", "next ", "in 2", "fri at", "2027-", "2027年", "12月", "下周"]) {
      expect(isNaturalTimePrefix(prefix)).toBe(true);
    }
    for (const complete of ["60 周后", "yesterday", "2028-01-01", "asdfgh", "hello monday"]) {
      expect(isNaturalTimePrefix(complete)).toBe(false);
    }
  });

  it("rejects explicit past weekdays as past in future_datetime while keeping them in date_only", () => {
    expect(parseNaturalDateTime("last friday", sundayEarly, { maxDays: 366 })).toEqual({
      candidates: [],
      error: "past",
    });
    expect(
      parseNaturalDateTime("vendredi dernier", sundayEarly, { locale: "fr", maxDays: 366 }),
    ).toEqual({
      candidates: [],
      error: "past",
    });
    expect(parseNaturalDateOnly("last friday", sundayEarly)).toEqual({
      candidates: [{ dateOnly: "2026-12-18", date: at(2026, 12, 18, 0, 0) }],
    });
    expect(parseNaturalDateOnly("vendredi dernier", sundayEarly, { locale: "fr" })).toEqual({
      candidates: [{ dateOnly: "2026-12-18", date: at(2026, 12, 18, 0, 0) }],
    });
    // Unqualified French weekday matching today after 09:00 still rolls +7 days.
    expect(
      parseNaturalDateTime("vendredi", fridayEvening, { locale: "fr", maxDays: 366 }),
    ).toEqual({
      candidates: [{ date: at(2026, 12, 25, 9, 0) }],
    });
  });

  it("treats bare Chinese month/year prefixes like '12月' and '2027年' as incomplete dates, not durations", () => {
    const dec23 = at(2026, 12, 23, 10, 0);
    expect(parseNaturalDateOnly("12月", dec23, { locale: "zh-Hans" })).toEqual({
      candidates: [],
      error: "unrecognized",
    });
    expect(parseNaturalDateTime("12月", dec23, { locale: "zh-Hans" })).toEqual({
      candidates: [],
      error: "unrecognized",
    });
    expect(parseNaturalDateOnly("2027年", dec23, { locale: "zh-Hans" })).toEqual({
      candidates: [],
      error: "unrecognized",
    });
    expect(parseNaturalDateOnly("12个月后", dec23, { locale: "zh-Hans" })).toEqual({
      candidates: [{ dateOnly: "2027-12-23", date: at(2027, 12, 23, 0, 0) }],
    });
    expect(parseNaturalDateOnly("12个月", dec23, { locale: "zh-Hans" })).toEqual({
      candidates: [{ dateOnly: "2027-12-23", date: at(2027, 12, 23, 0, 0) }],
    });
  });

  it("rolls eom and next month cleanly across December -> January year boundary", () => {
    const dec31Afternoon = at(2026, 12, 31, 14, 20);
    expect(parseNaturalDateTime("eom", dec31Afternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 31, 9, 0) }],
    });
    expect(parseNaturalDateTime("next month", dec31Afternoon, { maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 31, 9, 0) }],
    });
    expect(parseNaturalDateTime("下月初", dec31Afternoon, { locale: "zh-Hans", maxDays: 366 })).toEqual({
      candidates: [{ date: at(2027, 1, 1, 9, 0) }],
    });
  });

  it("rejects DST-skipped local wall times produced by next month / explicit date", () => {
    const probe = new Date(2027, 2, 14, 2, 30, 0, 0);
    if (probe.getHours() !== 2 || probe.getMinutes() !== 30) {
      // Running in a timezone with a spring-forward gap on 2027-03-14 02:30 (e.g. America/New_York).
      const feb14 = at(2027, 2, 14, 10, 0);
      expect(parseNaturalDateTime("next month 02:30", feb14)).toEqual({
        candidates: [],
        error: "unrecognized",
      });
      expect(parseNaturalDateTime("2027-03-14 02:30", feb14)).toEqual({
        candidates: [],
        error: "unrecognized",
      });
    }
  });
});
