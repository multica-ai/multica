import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import type { Project } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ProjectInsights } from "./project-insights";

vi.mock("./project-activity", () => ({
  ProjectActivityFeed: () => <p>activity rows</p>,
}));

const project = {
  id: "project-1",
  title: "Mobile 2.0",
  issue_count: 3,
  done_count: 1,
  progress: { unit: "issues", scope: 3, completed: 1, started: 1, unstarted: 1, cancelled: 0, percent: 33 },
} as Project;

describe("ProjectInsights", () => {
  it("renders recent activity without progress or breakdown sections", () => {
    renderWithI18n(<ProjectInsights project={project} onShowActivity={vi.fn()} />);
    expect(screen.getByText("activity rows")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Progress" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Breakdown" })).not.toBeInTheDocument();
  });
});
