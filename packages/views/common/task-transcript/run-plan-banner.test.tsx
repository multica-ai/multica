import { describe, expect, it } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../test/i18n";
import { RunPlanBanner, RunPlanEmptyHint } from "./run-plan-banner";
import type { RunPlan } from "./task-plan";

const activePlan: RunPlan = {
  steps: [
    { id: "1", text: "Inspect codebase", status: "completed" },
    { id: "2", text: "Implement progress banner", status: "completed" },
    { id: "3", text: "Run tests and verify", status: "in_progress" },
    { id: "4", text: "Push and deliver", status: "pending" },
  ],
  completed: 2,
  total: 4,
  current: { id: "3", text: "Run tests and verify", status: "in_progress" },
};

const completedPlan: RunPlan = {
  steps: [
    { id: "1", text: "Inspect codebase", status: "completed" },
    { id: "2", text: "Push and deliver", status: "completed" },
  ],
  completed: 2,
  total: 2,
};

const singleStepPlan: RunPlan = {
  steps: [{ id: "1", text: "Deploy hotfix", status: "in_progress" }],
  completed: 0,
  total: 1,
  current: { id: "1", text: "Deploy hotfix", status: "in_progress" },
};

const singleStepDonePlan: RunPlan = {
  steps: [{ id: "1", text: "Deploy hotfix", status: "completed" }],
  completed: 1,
  total: 1,
};

describe("RunPlanBanner", () => {
  it("starts expanded in dialog mode and toggles cleanly on click", async () => {
    const user = userEvent.setup();
    renderWithI18n(<RunPlanBanner plan={activePlan} live variant="dialog" />);

    const toggle = screen.getByRole("button", { name: "Hide plan steps" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toHaveAccessibleDescription("2/4 · Run tests and verify");
    expect(toggle).toHaveTextContent("Progress");
    expect(toggle).toHaveTextContent("2/4");
    expect(toggle).toHaveTextContent("50%");
    expect(toggle).toHaveTextContent("Run tests and verify");

    const bar = screen.getByRole("progressbar", { name: "Progress" });
    expect(bar).toHaveAttribute("aria-valuenow", "2");
    expect(bar).toHaveAttribute("aria-valuemax", "4");
    expect(bar).toHaveAttribute("aria-valuetext", "2/4 (50%)");

    expect(screen.getByText("Inspect codebase")).toBeInTheDocument();
    expect(screen.getByText("Push and deliver")).toBeInTheDocument();
    expect(screen.getByText("In progress")).toBeInTheDocument();

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveAccessibleName("Show all plan steps");
    expect(toggle).toHaveTextContent("All 4 steps");
    await waitFor(() => {
      expect(screen.queryByText("Push and deliver")).not.toBeInTheDocument();
    });

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Push and deliver")).toBeInTheDocument();
  });

  it("stays expanded in dialog mode when a live run finishes", () => {
    const { rerender } = renderWithI18n(<RunPlanBanner plan={activePlan} live variant="dialog" />);

    expect(screen.getByRole("button", { name: "Hide plan steps" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );

    rerender(<RunPlanBanner plan={completedPlan} live={false} variant="dialog" />);
    const toggle = screen.getByRole("button", { name: "Hide plan steps" });
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toHaveTextContent("2/2");
    expect(toggle).toHaveTextContent("100%");
    expect(toggle).toHaveTextContent("All 2 steps done");
    expect(screen.getByText("Push and deliver")).toBeInTheDocument();
  });

  it("starts collapsed in inline mode and auto-collapses when a live run finishes", async () => {
    const user = userEvent.setup();
    const { rerender } = renderWithI18n(<RunPlanBanner plan={activePlan} live variant="inline" />);

    const toggle = screen.getByRole("button", { name: /Show all plan steps/i });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Push and deliver")).not.toBeInTheDocument();

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Push and deliver")).toBeInTheDocument();

    rerender(<RunPlanBanner plan={completedPlan} live={false} variant="inline" />);
    await waitFor(() => {
      expect(screen.queryByText("Push and deliver")).not.toBeInTheDocument();
    });
    const collapsed = screen.getByRole("button", { name: /Show all plan steps/i });
    expect(collapsed).toHaveAttribute("aria-expanded", "false");
    expect(collapsed).toHaveTextContent("All 2 steps done");
  });

  it("uses singular English copy for a 1-step plan", () => {
    const { rerender } = renderWithI18n(<RunPlanBanner plan={singleStepPlan} live variant="inline" />);
    const toggle = screen.getByRole("button", { name: /Show all plan steps/i });
    expect(toggle).toHaveTextContent("All 1 step");
    expect(toggle).not.toHaveTextContent("All 1 steps");

    rerender(<RunPlanBanner plan={singleStepDonePlan} live={false} variant="inline" />);
    expect(screen.getByRole("button", { name: /Show all plan steps/i })).toHaveTextContent("1 step done");
  });

  it("redacts secrets in summary text, title attribute, aria-describedby, and expanded checklist", async () => {
    const user = userEvent.setup();
    const syntheticToken = `ghp_${"A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"}`;
    const secretPlan: RunPlan = {
      steps: [
        { id: "1", text: `Authenticate with ${syntheticToken}`, status: "in_progress" },
        { id: "2", text: `Upload artifact using ${syntheticToken}`, status: "pending" },
      ],
      completed: 0,
      total: 2,
      current: { id: "1", text: `Authenticate with ${syntheticToken}`, status: "in_progress" },
    };

    const { container } = renderWithI18n(<RunPlanBanner plan={secretPlan} live variant="inline" />);
    const toggle = screen.getByRole("button", { name: "Show all plan steps" });
    expect(toggle.textContent).not.toContain(syntheticToken);
    expect(toggle).toHaveAccessibleDescription(/\[REDACTED GITHUB TOKEN\]/);

    await user.click(toggle);
    const list = container.querySelector("ol");
    expect(list?.textContent).not.toContain(syntheticToken);
    expect(list?.textContent).toContain("[REDACTED GITHUB TOKEN]");
  });

  it("renders skipped and failed step states and skipped-only summary cleanly", () => {
    const mixedPlan: RunPlan = {
      steps: [
        { id: "1", text: "Inspect codebase", status: "completed" },
        { id: "2", text: "Optional docs", status: "skipped" },
        { id: "3", text: "Run build", status: "failed" },
        { id: "4", text: "Push branch", status: "pending" },
      ],
      completed: 1,
      total: 4,
      current: { id: "3", text: "Run build", status: "failed" },
    };

    const { container, rerender } = renderWithI18n(
      <RunPlanBanner plan={mixedPlan} live={false} variant="dialog" />,
    );
    expect(container.querySelector("[data-plan-state]")).toHaveAttribute("data-plan-state", "failed");
    expect(screen.getByText("Skipped")).toBeInTheDocument();
    expect(screen.getByText("Failed")).toBeInTheDocument();

    const doneAndSkipped: RunPlan = {
      steps: [
        { id: "1", text: "Inspect codebase", status: "completed" },
        { id: "2", text: "Optional docs", status: "skipped" },
      ],
      completed: 1,
      total: 2,
    };
    rerender(<RunPlanBanner plan={doneAndSkipped} live={false} variant="inline" />);
    const toggle = screen.getByRole("button");
    expect(toggle).toHaveTextContent("1/2");
    expect(toggle).toHaveTextContent("1 step skipped");
    expect(toggle).toHaveAccessibleDescription("1/2 · 1 step skipped");
  });
});

describe("RunPlanEmptyHint", () => {
  it("explains unsupported runtimes with provider name and supported list", () => {
    const { container } = renderWithI18n(
      <RunPlanEmptyHint live runtimeProvider="hermes" providerLabel="Hermes" />,
    );

    const root = container.querySelector("[data-run-plan-empty]");
    expect(root).toHaveAttribute("data-run-plan-empty", "unsupported");
    expect(root).toHaveTextContent("Progress");
    expect(root).toHaveTextContent(
      "Hermes does not report step progress yet (currently supported: Claude Code / Codex / Antigravity)",
    );
    expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
  });

  it("explains live supported runs and completed runs without a plan", () => {
    const { container, rerender } = renderWithI18n(
      <RunPlanEmptyHint live runtimeProvider="antigravity" providerLabel="Antigravity" />,
    );
    expect(container.querySelector("[data-run-plan-empty]")).toHaveAttribute(
      "data-run-plan-empty",
      "live",
    );

    rerender(<RunPlanEmptyHint live={false} runtimeProvider="claude-code" providerLabel="Claude Code" />);
    expect(container.querySelector("[data-run-plan-empty]")).toHaveAttribute(
      "data-run-plan-empty",
      "completed",
    );
  });
});
