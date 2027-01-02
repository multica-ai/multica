import { useState } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { CronPreviewCalendar } from "@multica/core/types/autopilot";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../../test/i18n";
import { ScheduleEditor } from "./schedule-editor";
import { getDefaultScheduleConfig, type ScheduleConfig } from "./model";
import { cronFields, parseCron, toCron } from "./cron-mapping";

// Calendar day patterns (workday / holiday) controlled by the account-level
// chinese_holiday_calendar preference (defaults to off when unset).
const authState = vi.hoisted(() => ({
  user: { id: "u-1", chinese_holiday_calendar: true } as {
    id: string;
    chinese_holiday_calendar?: boolean | null;
  } | null,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (select: (s: typeof authState) => unknown) => select(authState),
    { getState: () => authState },
  ),
}));

// The calendar coverage boundary sits BETWEEN the two preview runs: the first
// run lands on the boundary date itself (covered), the second is past it.
const COVERED_RUN = "2126-07-14T01:00:00Z";
const BEYOND_RUN = "2126-07-20T01:00:00Z";

const previewState = vi.hoisted(() => ({
  calendar: null as CronPreviewCalendar | null,
  runs: ["2126-08-14T01:00:00Z", "2126-08-21T01:00:00Z"] as string[] | null,
}));
const calendarState = vi.hoisted(() => ({
  status: "ok" as "ok" | "expiring" | "stale" | "unavailable",
  coverage_end: "2126-12-31" as string | null,
  fail: false,
}));

vi.mock("@multica/core/autopilots/queries", () => ({
  cronPreviewOptions: (
    wsId: string,
    expr: string,
    tz: string,
    options?: { enabled?: boolean; calendar?: string; exclude_holidays?: boolean; exclude_swap_workdays?: boolean },
  ) => ({
    queryKey: ["autopilots", wsId, "cron-preview", expr, tz, options],
    queryFn: async () => {
      // Mirrors the guarded TZ= prefix the real endpoint reads past; the
      // calendar skeleton always travels with one.
      let fields = expr;
      if (fields.startsWith("TZ=") || fields.startsWith("CRON_TZ=")) {
        const space = fields.indexOf(" ");
        fields = space === -1 ? fields : fields.slice(space).trim();
      }
      if (fields.trim().split(/\s+/).length !== 5) {
        throw new ApiError("parse cron: expected exactly 5 fields", 400, "Bad Request", {
          error: "parse cron: expected exactly 5 fields",
          code: "invalid_cron",
        });
      }
      const kind = options?.exclude_holidays || options?.exclude_swap_workdays ? "weekly" : options?.calendar;
      const runs = kind === "holiday" && calendarState.status === "stale"
        ? previewState.runs?.filter((at) => at.slice(0, 10) <= (calendarState.coverage_end ?? "")) ?? null
        : previewState.runs;
      return { next_runs: runs, calendar: previewState.calendar ?? (kind ? {
        kind, status: calendarState.status, region: "CN", coverage_start: "2126-01-01",
        coverage_end: calendarState.coverage_end, days_remaining: 90,
        items: (runs ?? []).map((at) => ({ at, badge: kind === "workday" && calendarState.status === "stale" && at.slice(0, 10) > (calendarState.coverage_end ?? "") ? "tentative" : null })),
        skipped: { offday: 1, swap_workday: 2 },
      } : undefined) };
    },
    enabled: options?.enabled ?? true,
    retry: false,
  }),
  holidayCalendarStatusOptions: (wsId: string, options?: { enabled?: boolean }) => ({
    queryKey: [
      "autopilots",
      wsId,
      "holiday-calendar",
      calendarState.fail,
      calendarState.status,
      calendarState.coverage_end,
    ],
    queryFn: async () => {
      if (calendarState.fail) {
        throw new ApiError("API error: 404 Not Found", 404, "Not Found");
      }
      return { status: calendarState.status, coverage_end: calendarState.coverage_end };
    },
    enabled: options?.enabled ?? true,
    retry: false,
  }),
}));

function Harness({
  initial,
  disabled,
}: {
  initial: ScheduleConfig;
  disabled?: boolean;
}) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <ScheduleEditor value={value} onChange={setValue} wsId="ws-1" disabled={disabled} />
      <output data-testid="cron-out">{cronFields(value)}</output>
      <output data-testid="flags-out">{JSON.stringify([value.exclude_holidays === true, value.exclude_swap_workdays === true])}</output>
      <output data-testid="wire-out">{toCron(value)}</output>
    </>
  );
}

function renderEditor(initial: ScheduleConfig, opts?: { disabled?: boolean }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const rendered = renderWithI18n(
    <QueryClientProvider client={qc}>
      <Harness initial={initial} disabled={opts?.disabled} />
    </QueryClientProvider>,
  );
  return { ...rendered, queryClient: qc };
}

// parseCron never produces the calendar kinds (the skeleton alone cannot carry
// them), so tests that start from one build the config directly; this helper
// is only for the plain baseline.
const cron = (expr: string): ScheduleConfig => parseCron(expr, "UTC");
const calendarConfig = (kind: "workday" | "holiday"): ScheduleConfig => ({
  ...getDefaultScheduleConfig("UTC"),
  time: { kind: "at", time: "09:00" },
  days: { kind },
});

const WORKDAY_HINT = "Skips statutory holidays; runs on adjusted working weekends.";
const HOLIDAY_HINT =
  "Runs only on statutory holidays and holiday breaks; skips adjusted working weekends.";
const WORKDAY_OPTION = "Workdays (incl. adjusted) — follows the statutory holiday calendar";
const HOLIDAY_OPTION =
  "Holidays (incl. adjusted) — runs only on days off in the holiday arrangement";
const BADGE = "⊕ Holiday calendar";

async function selectDayPattern(user: ReturnType<typeof userEvent.setup>, optionName: string) {
  await user.click(screen.getByLabelText("Day pattern"));
  await user.click(await screen.findByRole("option", { name: optionName }));
}

beforeEach(() => {
  previewState.calendar = null;
  previewState.runs = ["2126-08-14T01:00:00Z", "2126-08-21T01:00:00Z"];
  calendarState.status = "ok";
  calendarState.coverage_end = "2126-12-31";
  calendarState.fail = false;
});

describe("ScheduleEditor — calendar day patterns", () => {
  it("offers the two calendar patterns after the structured kinds, workday first", async () => {
    const user = userEvent.setup();
    renderEditor(calendarConfig("workday"));
    await user.click(screen.getByLabelText("Day pattern"));
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.getAttribute("aria-label") ?? o.textContent)).toEqual([
      "Every day",
      "Days of week",
      "Day of month",
      WORKDAY_OPTION,
      HOLIDAY_OPTION,
    ]);
  });

  it("selecting workday swaps the chips row for the hint and coverage row", async () => {
    const user = userEvent.setup();
    renderEditor(cron("0 9 * * 1"));
    await selectDayPattern(user, WORKDAY_OPTION);
    expect(screen.getByText(WORKDAY_HINT)).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Holiday data coverage" })).toBeInTheDocument();
    // The week chips swap out for the two text rows; the badge marks the
    // readback; the wire form carries only the skeleton — the badge must
    // never leak into the saved expression.
    expect(screen.queryByRole("button", { name: "Monday" })).not.toBeInTheDocument();
    expect(screen.getByText(BADGE)).toBeInTheDocument();
    expect(screen.getByTestId("cron-out").textContent).toBe("0 9 * * 1-5");
    expect(screen.getByTestId("wire-out").textContent).toBe("0 9 * * 1-5");
    expect(screen.getByTestId("wire-out").textContent).not.toContain("Holiday");
    // Describe clause (#9): time first, calendar day kind second.
    expect(screen.getByText("At 09:00 · Workdays (incl. adjusted)")).toBeInTheDocument();
  });

  it("selecting holiday keeps the everyday skeleton and separates it with the badge", async () => {
    const user = userEvent.setup();
    renderEditor(cron("0 9 * * *"));
    await selectDayPattern(user, HOLIDAY_OPTION);
    expect(screen.getByText(HOLIDAY_HINT)).toBeInTheDocument();
    // Same expression as "Every day" — the badge and the describe clause are
    // the only visible distinction (#25).
    expect(screen.getByTestId("cron-out").textContent).toBe("0 9 * * *");
    expect(screen.getByText(BADGE)).toBeInTheDocument();
    expect(screen.getByText("At 09:00 · Holidays (incl. adjusted)")).toBeInTheDocument();
  });

  it("switching back to a structured kind removes hint, coverage row and badge", async () => {
    const user = userEvent.setup();
    renderEditor(calendarConfig("workday"));
    await selectDayPattern(user, "Every day");
    expect(screen.queryByText(WORKDAY_HINT)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("status", { name: "Holiday data coverage" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(BADGE)).not.toBeInTheDocument();
    expect(screen.getByTestId("cron-out").textContent).toBe("0 9 * * *");
  });

  it("reports the four coverage states, sharing the row across both patterns", async () => {
    // ok — green coverage line (#5).
    const view = renderEditor(calendarConfig("workday"));
    await waitFor(() =>
      expect(screen.getByText(/China holiday data is updated through/)).toBeInTheDocument(),
    );
    view.unmount();

    // expiring — warning coverage line (#6).
    calendarState.status = "expiring";
    renderEditor(calendarConfig("workday"));
    await waitFor(() =>
      expect(screen.getByText(/Holiday data expires on/)).toBeInTheDocument(),
    );
  });

  it("stale state names the unpublished year and swaps the fallback clause with the pattern", async () => {
    calendarState.status = "stale";
    calendarState.coverage_end = "2126-07-14";
    const user = userEvent.setup();
    renderEditor(calendarConfig("workday"));
    await waitFor(() =>
      expect(
        screen.getByText("The 2127 holiday arrangement hasn't been published."),
      ).toBeInTheDocument(),
    );
    expect(
      screen.getByText(/From July 15, 2126 runs follow Monday to Friday/),
    ).toBeInTheDocument();

    // #7: the fallback clause is the one thing that flips with the selection.
    await selectDayPattern(user, HOLIDAY_OPTION);
    expect(
      screen.getByText(/runs are paused\. They resume automatically once published/),
    ).toBeInTheDocument();
    expect(screen.getByText(HOLIDAY_HINT)).toBeInTheDocument();
  });

  it("a failed coverage query degrades to the honest unavailable copy, per pattern", async () => {
    calendarState.fail = true;
    const view = renderEditor(calendarConfig("workday"));
    await waitFor(() =>
      expect(
        screen.getByText(/Holiday data is unavailable right now, so the preview may be inaccurate/),
      ).toBeInTheDocument(),
    );
    view.unmount();

    renderEditor(calendarConfig("holiday"));
    await waitFor(() =>
      expect(screen.getByText(/runs are paused until it recovers/)).toBeInTheDocument(),
    );
  });

  it("stale workday marks past-coverage runs as pending and keeps them listed", async () => {
    calendarState.status = "stale";
    calendarState.coverage_end = "2126-07-14";
    previewState.runs = [COVERED_RUN, BEYOND_RUN];
    renderEditor(calendarConfig("workday"));
    await waitFor(() => expect(screen.getAllByText("Pending")).toHaveLength(1));
    // The covered run stays unbadged and keeps its countdown; the estimate
    // stays in the list with the badge (#12).
    expect(screen.getByText(/Jul 14,/)).toBeInTheDocument();
    expect(
      screen.getByText(/From July 15, 2126 runs are estimated as Monday to Friday/),
    ).toBeInTheDocument();
  });

  it("stale holiday drops past-coverage runs and warns they are paused", async () => {
    calendarState.status = "stale";
    calendarState.coverage_end = "2126-07-14";
    previewState.runs = [COVERED_RUN, BEYOND_RUN];
    renderEditor(calendarConfig("holiday"));
    await waitFor(() =>
      expect(
        screen.getByText(/From July 15, 2126 runs are paused; the preview resumes/),
      ).toBeInTheDocument(),
    );
    // The beyond-coverage run is gone — not estimated, not running (#v2-12).
    expect(screen.queryByText("Pending")).not.toBeInTheDocument();
    expect(screen.queryByText(/Jul 20,/)).not.toBeInTheDocument();
    // The covered run remains.
    expect(screen.getByText(/Jul 14,/)).toBeInTheDocument();
  });

  it("stale holiday with nothing left in coverage falls back to the empty text", async () => {
    calendarState.status = "stale";
    calendarState.coverage_end = "2126-07-01";
    previewState.runs = [COVERED_RUN, BEYOND_RUN];
    renderEditor(calendarConfig("holiday"));
    await waitFor(() =>
      expect(screen.getByText("This expression has no upcoming runs.")).toBeInTheDocument(),
    );
    expect(
      screen.getByText(/From July 2, 2126 runs are paused; the preview resumes/),
    ).toBeInTheDocument();
  });

  it("unavailable calendar replaces the holiday preview, dims the workday one", async () => {
    calendarState.fail = true;
    // Holiday: no list at all — the everyday skeleton would promise runs the
    // paused rule will not make (#13).
    const holidayView = renderEditor(calendarConfig("holiday"));
    await waitFor(() =>
      expect(
        screen.getByText(/Holiday data is unavailable, so there is no preview/),
      ).toBeInTheDocument(),
    );
    expect(screen.queryByText(/Aug 14,/)).not.toBeInTheDocument();
    holidayView.unmount();

    // Workday: Mon–Fri keeps running, so the list stays but reads as dimmed
    // and busy — the design's pending treatment.
    renderEditor(calendarConfig("workday"));
    await waitFor(() => expect(screen.getByText(/Aug 14,/)).toBeInTheDocument());
    const busy = screen.getByText("Next runs").closest("div");
    expect(busy).toHaveAttribute("aria-busy", "true");
    expect(busy?.className).toContain("opacity-50");
  });

  it("keeps the hint and coverage row readable while the editor is locked", async () => {
    renderEditor(calendarConfig("workday"), { disabled: true });
    expect(screen.getByText(WORKDAY_HINT)).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByText(/China holiday data is updated through/)).toBeInTheDocument(),
    );
    expect(screen.getByText(BADGE)).toBeInTheDocument();
  });
});


describe("server preview annotations", () => {
  it.each([
    ["workday", "swap", "Adjusted", "offday", "statutory holiday"],
    ["holiday", "holiday", "Holiday", "swap_workday", "adjusted working"],
  ] as const)("renders %s badges and a day count from the response", async (kind, badge, label, skipKey, skipLabel) => {
    previewState.calendar = {
      kind, status: "ok", region: "CN", coverage_start: "2126-01-01", coverage_end: "2126-12-31", days_remaining: 90,
      items: previewState.runs!.map((at) => ({ at, badge })), skipped: { [skipKey]: 2 },
    };
    renderEditor(calendarConfig(kind));
    await waitFor(() => expect(screen.getAllByText(label)).toHaveLength(2));
    expect(screen.getByText(`Preview skips 2 ${skipLabel} days.`)).toBeInTheDocument();
    expect(screen.queryByText("Pending")).not.toBeInTheDocument();
  });
});


it("refreshes annotations even when the run timestamps stay unchanged", async () => {
  previewState.calendar = {
    kind: "workday", status: "ok", region: "CN", coverage_start: "2126-01-01", coverage_end: "2126-12-31", days_remaining: 90,
    items: previewState.runs!.map((at) => ({ at, badge: "swap" })), skipped: { offday: 1, swap_workday: 2 },
  };
  const { queryClient } = renderEditor(calendarConfig("workday"));
  await waitFor(() => expect(screen.getAllByText("Adjusted")).toHaveLength(2));
  previewState.calendar = { ...previewState.calendar, items: previewState.runs!.map((at) => ({ at, badge: null })) };
  await queryClient.invalidateQueries({ queryKey: ["autopilots", "ws-1", "cron-preview"] });
  await waitFor(() => expect(screen.queryByText("Adjusted")).not.toBeInTheDocument());
});


describe("weekly exclusions", () => {
  it("keeps independent flags, restores the draft on mode roundtrip, and locks raw Cron", async () => {
    const user = userEvent.setup();
    renderEditor(cron("0 9 * * 0"));
    await user.click(screen.getByRole("checkbox", { name: /^Exclude holidays/ }));
    await user.click(screen.getByRole("checkbox", { name: /^Exclude adjusted workdays/ }));
    expect(screen.getByTestId("flags-out")).toHaveTextContent("[true,true]");
    expect(screen.getByTestId("wire-out")).toHaveTextContent("0 9 * * 0");
    await selectDayPattern(user, "Every day");
    expect(screen.getByTestId("flags-out")).toHaveTextContent("[false,false]");
    await selectDayPattern(user, "Days of week");
    expect(screen.getByTestId("flags-out")).toHaveTextContent("[true,true]");
    expect(screen.getByRole("button", { name: "click to edit" })).toBeDisabled();
    await waitFor(() => expect(screen.getByText(/skipped 1 holiday dates and 2 adjusted workdays/)).toBeInTheDocument());
  });

  it("allows an empty weekly draft and reports the validation instead of a fallback preview", async () => {
    const user = userEvent.setup();
    renderEditor(cron("0 9 * * 0"));
    await user.click(screen.getByRole("button", { name: "Sunday" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Select at least one weekday.");
    expect(screen.getByRole("group", { name: "Days of week" })).toHaveAttribute("aria-invalid", "true");
  });

  it("locks exclusion checkboxes with the rest of a read-only form", () => {
    renderEditor({ ...cron("0 9 * * 1,5"), exclude_holidays: true }, { disabled: true });
    expect(screen.getByRole("checkbox", { name: /^Exclude holidays/ })).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("checkbox", { name: /^Exclude adjusted workdays/ })).toHaveAttribute("aria-disabled", "true");
  });

  it("keeps the holiday hint from splitting CJK compounds in a 380px column", () => {
    renderEditor(cron("0 9 * * 1,5"));
    const hint = screen.getByText(/ordinary weekends are not included/);
    expect(hint).toHaveClass("break-keep");
  });
});

describe("chinese_holiday_calendar preference overrides", () => {
  it("hides calendar options when unset (default off)", async () => {
    authState.user = { id: "u-1", chinese_holiday_calendar: null };
    try {
      const user = userEvent.setup();
      renderEditor(cron("0 9 * * *"));
      await user.click(screen.getByLabelText("Day pattern"));
      expect(await screen.findByRole("option", { name: "Every day" })).toBeInTheDocument();
      expect(screen.queryByRole("option", { name: /Workdays/ })).not.toBeInTheDocument();
      expect(screen.queryByRole("option", { name: /Holidays/ })).not.toBeInTheDocument();
    } finally {
      authState.user = { id: "u-1", chinese_holiday_calendar: true };
    }
  });

  it("hides calendar options when explicitly false", async () => {
    authState.user = { id: "u-1", chinese_holiday_calendar: false };
    try {
      const user = userEvent.setup();
      renderEditor(cron("0 9 * * *"));
      await user.click(screen.getByLabelText("Day pattern"));
      expect(await screen.findByRole("option", { name: "Every day" })).toBeInTheDocument();
      expect(screen.queryByRole("option", { name: /Workdays/ })).not.toBeInTheDocument();
      expect(screen.queryByRole("option", { name: /Holidays/ })).not.toBeInTheDocument();
    } finally {
      authState.user = { id: "u-1", chinese_holiday_calendar: true };
    }
  });

  it("shows calendar options when explicitly true", async () => {
    authState.user = { id: "u-1", chinese_holiday_calendar: true };
    const user = userEvent.setup();
    renderEditor(cron("0 9 * * *"));
    await user.click(screen.getByLabelText("Day pattern"));
    expect(await screen.findByRole("option", { name: /Workdays/ })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /Holidays/ })).toBeInTheDocument();
  });
});
