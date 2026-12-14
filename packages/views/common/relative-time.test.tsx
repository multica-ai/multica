/**
 * @vitest-environment jsdom
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../test/i18n";

const timezoneRef = vi.hoisted(() => ({ current: "UTC" }));
vi.mock("./use-viewing-timezone", () => ({
  useViewingTimezone: () => timezoneRef.current,
}));
vi.mock("./timezone-select", () => ({
  browserTimezone: () => "America/Los_Angeles",
}));

import {
  RelativeTime,
  formatExactTime,
  formatRelativeTime,
  formattableTimeZone,
} from "./relative-time";

const labels = {
  justNow: () => "just now",
  minutesAgo: (n: number) => `${n}m ago`,
  hoursAgo: (n: number) => `${n}h ago`,
  daysAgo: (n: number) => `${n}d ago`,
};
const NOW = Date.parse("2026-12-14T12:00:00Z");
const ago = (ms: number) => new Date(NOW - ms).toISOString();
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const label = (iso: string, now = NOW, timeZone = "UTC") =>
  formatRelativeTime(iso, now, "en", timeZone, labels);

describe("formatRelativeTime", () => {
  it("steps from relative units to a date at each threshold", () => {
    expect(label(ago(59_999))).toBe("just now");
    expect(label(ago(MIN))).toBe("1m ago");
    expect(label(ago(59 * MIN))).toBe("59m ago");
    expect(label(ago(HOUR))).toBe("1h ago");
    expect(label(ago(DAY - 1))).toBe("23h ago");
    expect(label(ago(DAY))).toBe("1d ago");
    expect(label(ago(7 * DAY - 1))).toBe("6d ago");
    expect(label(ago(7 * DAY))).toBe("Dec 7");
  });

  it("adds the year only for earlier years", () => {
    expect(label("2026-01-02T12:00:00Z")).toBe("Jan 2");
    expect(label("2025-12-12T12:00:00Z")).toBe("Dec 12, 2025");
  });

  it("reads a future instant (clock skew) as just now", () => {
    expect(label(new Date(NOW + 5 * MIN).toISOString())).toBe("just now");
  });

  it("judges the day and year on the viewing timezone", () => {
    // 20:00 UTC on Dec 31 is already Jan 1 in Shanghai.
    const at = "2026-12-31T20:00:00Z";
    const now = Date.parse("2027-01-08T20:00:00Z");
    expect(label(at, now, "UTC")).toBe("Dec 31, 2026");
    expect(label(at, now, "Asia/Shanghai")).toBe("Jan 1");
  });

  it("returns a non-date string unchanged", () => {
    expect(label("not-a-date")).toBe("not-a-date");
    expect(formatExactTime("not-a-date", "en", "UTC")).toBe("not-a-date");
  });
});

describe("formatExactTime", () => {
  it("prints date and time on the viewing timezone", () => {
    const at = "2026-12-12T01:39:00Z";
    expect(formatExactTime(at, "en", "UTC")).toBe("Dec 12, 2026, 1:39 AM");
    expect(formatExactTime(at, "en", "America/Los_Angeles")).toBe("Dec 11, 2026, 5:39 PM");
  });
});

describe("formattableTimeZone", () => {
  it("keeps a zone Intl knows and falls back to the browser's otherwise", () => {
    expect(formattableTimeZone("Asia/Tokyo")).toBe("Asia/Tokyo");
    // Go's time.LoadLocation accepts "Local"; Intl throws a RangeError on it.
    expect(formattableTimeZone("Local")).toBe("America/Los_Angeles");
    expect(formattableTimeZone("Not/AZone")).toBe("America/Los_Angeles");
  });
});

describe("RelativeTime", () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    timezoneRef.current = "UTC";
  });

  it("ages on its own and shows the exact time on hover", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    timezoneRef.current = "Asia/Tokyo";
    renderWithI18n(<RelativeTime value={new Date(NOW).toISOString()} />);
    const time = screen.getByText("just now");
    expect(time.tagName).toBe("TIME");

    act(() => {
      vi.advanceTimersByTime(2 * MIN);
    });
    expect(screen.getByText("2m ago")).toBe(time);

    fireEvent.pointerEnter(time);
    act(() => {
      vi.advanceTimersByTime(1_000);
    });
    expect(screen.getByText("Dec 14, 2026, 9:00 PM")).toBeTruthy();
  });

  it("uses the UI language for labels", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    renderWithI18n(<RelativeTime value={ago(3 * HOUR)} />, { locale: "zh-Hans" });
    expect(screen.getByText("3 小时前")).toBeTruthy();
  });

  it("falls back to the browser zone for a zone Intl cannot format", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    timezoneRef.current = "Local";
    renderWithI18n(
      <>
        <RelativeTime value={ago(5 * MIN)} />
        {/* Older than a week, so the year check formats in the zone too. */}
        <RelativeTime value="2025-12-12T01:39:00Z" />
      </>,
    );
    expect(screen.getByText("5m ago")).toBeTruthy();
    // 01:39 UTC on Dec 12 is still Dec 11 in Los Angeles.
    const date = screen.getByText("Dec 11, 2025");
    fireEvent.pointerEnter(date);
    act(() => {
      vi.advanceTimersByTime(1_000);
    });
    expect(screen.getByText("Dec 11, 2025, 5:39 PM")).toBeTruthy();
  });

  it("reads the clock fresh when it remounts after a short gap", () => {
    vi.useFakeTimers();
    vi.setSystemTime(NOW);
    const value = ago(30_000);
    const first = renderWithI18n(<RelativeTime value={value} />);
    expect(screen.getByText("just now")).toBeTruthy();

    // The last subscriber leaves before the first tick, so nothing ticks.
    act(() => {
      vi.advanceTimersByTime(50_000);
    });
    first.unmount();
    act(() => {
      vi.advanceTimersByTime(5_000);
    });

    // 85s after the update: the reused snapshot would still say "just now".
    renderWithI18n(<RelativeTime value={value} />);
    expect(screen.getByText("1m ago")).toBeTruthy();
  });
});
