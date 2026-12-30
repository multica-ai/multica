import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../test/i18n";
import {
  RunErrorCard,
  shouldDefaultExpandRunError,
  splitRunErrorSections,
} from "./run-error-card";

const copyTextMock = vi.fn<(text: string) => Promise<boolean>>();
const toastErrorMock = vi.fn();

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: (text: string) => copyTextMock(text),
}));

vi.mock("sonner", () => ({
  toast: {
    error: (...args: unknown[]) => toastErrorMock(...args),
  },
}));

describe("splitRunErrorSections", () => {
  it("splits daemon withAgentStderr format (`; <label> stderr: `)", () => {
    const raw =
      "codex stopped making progress on the first turn after 1m0s; codex stderr: 2026-12-30T18:14:28Z WARN multi_agent is deprecated\n2026-12-30T18:14:38Z ERROR statsig timed out";
    expect(splitRunErrorSections(raw)).toEqual({
      summary: "codex stopped making progress on the first turn after 1m0s",
      stderr:
        "2026-12-30T18:14:28Z WARN multi_agent is deprecated\n2026-12-30T18:14:38Z ERROR statsig timed out",
      stderrSource: "codex",
    });
  });

  it("splits newline-prefixed generic stderr", () => {
    const raw = "process exited with code 1\nstderr: fatal: repository not found";
    expect(splitRunErrorSections(raw)).toEqual({
      summary: "process exited with code 1",
      stderr: "fatal: repository not found",
      stderrSource: null,
    });
  });

  it("does not split parenthesized stderr clauses", () => {
    const raw = "openclaw exec: timeout (process: killed; stderr: broken pipe)";
    expect(splitRunErrorSections(raw)).toEqual({
      summary: raw,
      stderr: null,
      stderrSource: null,
    });
  });

  it("keeps plain single-section errors intact", () => {
    const raw = "Invalid API key · Please run /login";
    expect(splitRunErrorSections(raw)).toEqual({
      summary: raw,
      stderr: null,
      stderrSource: null,
    });
  });
});

describe("shouldDefaultExpandRunError", () => {
  it("defaults to collapsed for known self-explanatory failure reasons", () => {
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "codex_semantic_inactivity",
      }),
    ).toBe(false);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "timeout",
      }),
    ).toBe(false);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "agent_error.provider_capacity_or_rate_limit",
      }),
    ).toBe(false);
  });

  it("defaults to expanded for unknown, generic, or action-required reasons", () => {
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "agent_error.unknown",
      }),
    ).toBe(true);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "agent_error.process_failure",
      }),
    ).toBe(true);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "agent_error.provider_auth_or_access",
      }),
    ).toBe(true);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: null,
      }),
    ).toBe(true);
    expect(
      shouldDefaultExpandRunError({
        status: "failed",
        failure_reason: "brand_new_server_reason",
      }),
    ).toBe(true);
  });
});

describe("RunErrorCard", () => {
  beforeEach(() => {
    copyTextMock.mockReset();
    toastErrorMock.mockReset();
    copyTextMock.mockResolvedValue(true);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("collapses known self-explanatory failures by default, supports one-click copy, and expands with split stderr", async () => {
    const rawError =
      "codex stopped making progress on the first turn after 1m0s; codex stderr: WARN multi_agent deprecated\nERROR statsig timeout";
    renderWithI18n(
      <RunErrorCard
        task={{
          id: "t-known",
          status: "failed",
          failure_reason: "codex_semantic_inactivity",
        }}
        rawError={rawError}
      />,
    );

    const card = document.querySelector("[data-run-raw-error]");
    expect(card).toHaveAttribute("data-run-error-state", "collapsed");
    expect(screen.getByRole("button", { name: "View error details" })).toBeInTheDocument();
    expect(screen.queryByText(/WARN multi_agent deprecated/)).not.toBeInTheDocument();

    // One-click copy works even while collapsed and copies the full rawError.
    await userEvent.click(screen.getByRole("button", { name: "Copy full error details" }));
    expect(copyTextMock).toHaveBeenCalledWith(rawError);
    expect(await screen.findByText("Copied")).toBeInTheDocument();

    // Expanding shows primary summary and separated process stderr.
    await userEvent.click(screen.getByRole("button", { name: "View error details" }));
    expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
      "data-run-error-state",
      "expanded",
    );
    expect(document.querySelector("[data-run-error-summary]")).toHaveTextContent(
      "codex stopped making progress on the first turn after 1m0s",
    );
    expect(document.querySelector("[data-run-error-stderr]")).toHaveTextContent(
      "Process stderr (codex)",
    );
    expect(document.querySelector("[data-run-error-stderr]")).toHaveTextContent(
      "WARN multi_agent deprecated",
    );

    // Collapsing returns to the 1-line bar.
    await userEvent.click(screen.getByRole("button", { name: "Collapse" }));
    expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
      "data-run-error-state",
      "collapsed",
    );
  });

  it("opens unknown failures in preview mode without half-line vertical padding on line-clamp and expands stderr on click", async () => {
    const rawError =
      "codex exited with status 1: unexpected EOF; codex stderr: panic: runtime error";
    renderWithI18n(
      <RunErrorCard
        task={{
          id: "t-unknown",
          status: "failed",
          failure_reason: "agent_error.process_failure",
        }}
        rawError={rawError}
      />,
    );

    expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
      "data-run-error-state",
      "preview",
    );
    const summaryEl = document.querySelector("[data-run-error-summary]");
    expect(summaryEl).toHaveTextContent("codex exited with status 1: unexpected EOF");
    expect(summaryEl?.className).toContain("line-clamp-3");
    expect(summaryEl?.className).not.toMatch(/\bpy-\d/);
    expect(document.querySelector("[data-run-error-stderr]")).toBeNull();
    expect(document.querySelector("[data-run-error-stderr-hint]")).toHaveTextContent(
      "Includes process stderr (codex) — click to expand",
    );

    await userEvent.click(document.querySelector("[data-run-error-stderr-hint]") as HTMLElement);
    expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
      "data-run-error-state",
      "expanded",
    );
    expect(document.querySelector("[data-run-error-stderr]")).toHaveTextContent(
      "panic: runtime error",
    );
  });

  it("hides expand toggle for short single-line action-required errors and shows error toast if copy fails", async () => {
    copyTextMock.mockResolvedValueOnce(false);
    renderWithI18n(
      <RunErrorCard
        task={{
          id: "t-auth",
          status: "failed",
          failure_reason: "agent_error.provider_auth_or_access",
        }}
        rawError="Invalid API key · Please run /login"
      />,
    );

    expect(screen.getByText("Configuration required")).toBeInTheDocument();
    expect(screen.getByText("Invalid API key · Please run /login")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Expand" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Copy full error details" }));
    await waitFor(() => {
      expect(toastErrorMock).toHaveBeenCalledWith("Could not copy error details");
    });
  });

  it("keeps Collapse available after expanding a narrow-container clamped short error and restores preview", async () => {
    const scrollHeightDesc = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "scrollHeight",
    );
    const clientHeightDesc = Object.getOwnPropertyDescriptor(
      HTMLElement.prototype,
      "clientHeight",
    );
    Object.defineProperty(HTMLElement.prototype, "scrollHeight", {
      configurable: true,
      get() {
        return this.hasAttribute("data-run-error-summary") ? 100 : 0;
      },
    });
    Object.defineProperty(HTMLElement.prototype, "clientHeight", {
      configurable: true,
      get() {
        return this.hasAttribute("data-run-error-summary") ? 60 : 0;
      },
    });

    try {
      const shortWrappedError = "unexpected runner exit on narrow viewport ".repeat(2);
      renderWithI18n(
        <RunErrorCard
          task={{
            id: "t-narrow",
            status: "failed",
            failure_reason: "agent_error.unknown",
          }}
          rawError={shortWrappedError}
        />,
      );

      expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
        "data-run-error-state",
        "preview",
      );
      await userEvent.click(screen.getByRole("button", { name: "Expand" }));
      expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
        "data-run-error-state",
        "expanded",
      );

      const collapseBtn = screen.getByRole("button", { name: "Collapse" });
      expect(collapseBtn).toBeInTheDocument();

      await userEvent.click(collapseBtn);
      expect(document.querySelector("[data-run-raw-error]")).toHaveAttribute(
        "data-run-error-state",
        "preview",
      );
      expect(screen.getByRole("button", { name: "Expand" })).toBeInTheDocument();
    } finally {
      if (scrollHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "scrollHeight", scrollHeightDesc);
      } else {
        delete (HTMLElement.prototype as { scrollHeight?: number }).scrollHeight;
      }
      if (clientHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "clientHeight", clientHeightDesc);
      } else {
        delete (HTMLElement.prototype as { clientHeight?: number }).clientHeight;
      }
    }
  });
});
