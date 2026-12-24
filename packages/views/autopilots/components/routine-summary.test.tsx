import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import type { Autopilot, CheckinQuietHours } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { quietHoursException, useScheduleSummary } from "./routine-summary";

vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "Asia/Shanghai" }));

const quiet = (start: string, end: string, enabled = true): CheckinQuietHours => ({
  enabled,
  start,
  end,
  timezone: "Asia/Shanghai",
});
const nights = quiet("23:00", "08:00");

describe("quietHoursException", () => {
  it("stays silent for a routine that inherits or repeats the workspace default", () => {
    expect(quietHoursException(null, nights)).toBeNull();
    expect(quietHoursException(undefined, nights)).toBeNull();
    expect(quietHoursException({ ...nights }, nights)).toBeNull();
    // Always on changes nothing when the workspace has no quiet hours either.
    expect(quietHoursException(quiet("23:00", "08:00", false), null)).toBeNull();
    expect(quietHoursException(quiet("23:00", "08:00", false), { ...nights, enabled: false })).toBeNull();
  });

  it("names a window of its own and an opt-out", () => {
    const own = quiet("22:00", "07:00");
    expect(quietHoursException(own, nights)).toBe(own);
    expect(quietHoursException(own, null)).toBe(own);
    expect(quietHoursException({ ...nights, timezone: "UTC" }, nights)).toMatchObject({ timezone: "UTC" });
    const off = quiet("23:00", "08:00", false);
    expect(quietHoursException(off, nights)).toBe(off);
  });
});

function Summary({ autopilot, workspace }: { autopilot: Partial<Autopilot>; workspace: CheckinQuietHours | null }) {
  const { schedule, deferral } = useScheduleSummary()(
    { status: "active", trigger_kinds: ["schedule"], ...autopilot } as Autopilot,
    workspace,
  );
  return <output>{`${schedule} | ${deferral}`}</output>;
}

function summary(autopilot: Partial<Autopilot>, workspace: CheckinQuietHours | null = null) {
  const { unmount } = renderWithI18n(<Summary autopilot={autopilot} workspace={workspace} />);
  const text = screen.getByRole("status").textContent;
  unmount();
  return text;
}

describe("useScheduleSummary", () => {
  const at2 = [{ cron_expression: "0 2 * * *", timezone: "Asia/Shanghai" }];

  it("says when quiet hours moved the next run, and whose they are", () => {
    // 08:00 in Shanghai: the end of the workspace's window.
    expect(summary({ schedules: at2, next_run_at: "2026-12-24T00:00:00Z" }, nights)).toBe(
      "Every day at 02:00 | quiet hours move it to 08:00",
    );
    expect(
      summary({ schedules: at2, next_run_at: "2026-12-23T23:00:00Z", quiet_hours: quiet("22:00", "07:00") }, nights),
    ).toBe("Every day at 02:00 | own quiet hours move it to 07:00");
  });

  it("does not claim a move the server did not make", () => {
    expect(summary({ schedules: at2, next_run_at: "2026-12-23T18:00:00Z" }, nights)).toBe("Every day at 02:00 | null");
    // The schedule itself names the time the window ends.
    const at8 = [{ cron_expression: "0 8 * * *", timezone: "Asia/Shanghai" }];
    expect(summary({ schedules: at8, next_run_at: "2026-12-24T00:00:00Z" }, nights)).toBe("Every day at 08:00 | null");
    expect(summary({ status: "paused", schedules: at2, next_run_at: "2026-12-24T00:00:00Z" }, nights)).toBe(
      "Every day at 02:00 | null",
    );
  });

  it("counts further schedules and names a foreign timezone", () => {
    expect(summary({ schedules: [...at2, { cron_expression: "0 9 * * 1", timezone: "Asia/Shanghai" }] })).toBe(
      "Every day at 02:00 +1 | null",
    );
    expect(summary({ schedules: [{ cron_expression: "0 2 * * *", timezone: "UTC" }] })).toBe(
      "Every day at 02:00 · UTC | null",
    );
  });

  it("shows an expression it cannot put into words without its zone prefix", () => {
    expect(
      summary({ schedules: [{ cron_expression: "TZ=Asia/Shanghai 0 9 1-3 2 *", timezone: "Asia/Shanghai" }] }),
    ).toBe("0 9 1-3 2 * | null");
    expect(
      summary({ schedules: [{ cron_expression: "TZ=Asia/Shanghai 0 2 * * *", timezone: "Asia/Shanghai" }] }),
    ).toBe("Every day at 02:00 | null");
  });

  it("reads a list from an older server, which has no schedules", () => {
    expect(summary({ schedules: undefined })).toBe("Schedule | null");
    expect(summary({ schedules: undefined, trigger_kinds: ["webhook"] })).toBe("null | null");
  });
});
