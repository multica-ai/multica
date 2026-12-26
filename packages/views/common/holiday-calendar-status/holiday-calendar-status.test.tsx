import { describe, expect, it } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { HolidayDataStatusRow } from "./holiday-calendar-status";
import type { CalendarCoverage } from "./calendar-coverage";

// The shared holiday-calendar coverage row's own contract. Its four states are also
// exercised through the schedule editor (schedule-editor.calendar.test.tsx)
// and the wakeup dialog (wakeup-create.test.tsx); this file pins the row
// itself — copy per state, the stale two-line shape, and the non-interactive
// role="status" region both consumers rely on.
describe("HolidayDataStatusRow", () => {
  const renderRow = (coverage: CalendarCoverage, kind: "workday" | "holiday" = "workday") =>
    renderWithI18n(<HolidayDataStatusRow coverage={coverage} kind={kind} locale="en-US" />);

  it("renders nothing while loading — data, not a skeleton", () => {
    const { container } = renderRow({ state: "loading" });
    expect(container).toBeEmptyDOMElement();
  });

  it("names the coverage boundary when the data is healthy", () => {
    renderRow({ state: "ok", coverageEnd: "2026-12-31" });
    expect(screen.getByRole("status", { name: "Holiday data coverage" })).toHaveTextContent(
      "China holiday data is updated through December 31, 2026.",
    );
  });

  it("warns about an expiring boundary", () => {
    renderRow({ state: "expiring", coverageEnd: "2026-12-31" });
    expect(screen.getByRole("status")).toHaveTextContent(/Holiday data expires on December 31, 2026/);
  });

  it("splits the stale state into the unpublished year and the fallback clause", () => {
    renderRow({ state: "stale", coverageEnd: "2026-12-31" });
    const status = screen.getByRole("status", { name: "Holiday data coverage" });
    expect(status).toHaveTextContent("The 2027 holiday arrangement hasn't been published.");
    // The workday fallback keeps running Mon–Fri…
    expect(status).toHaveTextContent(/From January 1, 2027 runs follow Monday to Friday/);
  });

  it("swaps the stale fallback clause with the pattern — holiday pauses instead", () => {
    renderRow({ state: "stale", coverageEnd: "2026-12-31" }, "holiday");
    expect(screen.getByRole("status")).toHaveTextContent(/From January 1, 2027 runs are paused/);
  });

  it("degrades to the honest unavailable copy, per pattern", () => {
    const workday = renderRow({ state: "unavailable" });
    expect(screen.getByRole("status")).toHaveTextContent(
      "Holiday data is unavailable right now, so the preview may be inaccurate.",
    );
    workday.unmount();
    renderRow({ state: "unavailable" }, "holiday");
    expect(screen.getByRole("status")).toHaveTextContent(/runs are paused until it recovers/);
  });
});
