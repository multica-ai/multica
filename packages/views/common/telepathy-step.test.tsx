import { describe, expect, it } from "vitest";
import { screen } from "@testing-library/react";
import { detectTelepathyToolCall } from "@multica/core/telepathy";
import { renderWithI18n } from "../test/i18n";
import { TelepathyMarkerChip, TelepathyStepContent } from "./telepathy-step";
import { TelepathyRichContent } from "./telepathy-marked-content";

describe("TelepathyStepContent", () => {
  it("draws a send with Telepathy's icon, accent, live label, kind and message", () => {
    const step = detectTelepathyToolCall("mcp__multica-telepathy__telepathy_send", {
      message: "Which staging account?",
    })!;
    renderWithI18n(<TelepathyStepContent step={step} live />);
    const el = screen.getByTestId("telepathy-step");
    expect(el.getAttribute("data-telepathy-action")).toBe("send");
    expect(el.getAttribute("data-telepathy-kind")).toBe("ask");
    expect(el.textContent).toContain("Telepathy · live run");
    expect(el.textContent).toContain("Question");
    expect(el.textContent).toContain("Which staging account?");
    expect(el.querySelector("svg")?.getAttribute("class")).toContain("text-pr-merged");
    expect(el.textContent).not.toContain("Waiting for the reply");
  });

  it("labels a share FYI and an ended run as ended", () => {
    const step = detectTelepathyToolCall("Bash", { command: "multica telepathy send --kind share 'Tests pass'" })!;
    renderWithI18n(<TelepathyStepContent step={step} live={false} />);
    const el = screen.getByTestId("telepathy-step");
    expect(el.getAttribute("data-telepathy-kind")).toBe("share");
    expect(el.textContent).toContain("Telepathy · run ended");
    expect(el.textContent).toContain("FYI");
  });

  it("shows the wait tool as Waiting for the reply", () => {
    const step = detectTelepathyToolCall("mcp__multica-telepathy__telepathy_wait", { id: "tp-1" })!;
    renderWithI18n(<TelepathyStepContent step={step} live />);
    const el = screen.getByTestId("telepathy-step");
    expect(el.getAttribute("data-telepathy-action")).toBe("wait");
    expect(el.textContent).toContain("Waiting for the reply");
    expect(el.textContent).not.toContain("Question");
  });

  it("says a send --wait is waiting only while it holds", () => {
    const step = detectTelepathyToolCall("Bash", { command: 'multica telepathy send --wait "Ready?"' })!;
    const { unmount } = renderWithI18n(<TelepathyStepContent step={step} live waiting />);
    expect(screen.getByTestId("telepathy-step").textContent).toContain("Waiting for the reply");
    unmount();
    renderWithI18n(<TelepathyStepContent step={step} live waiting={false} />);
    expect(screen.getByTestId("telepathy-step").textContent).not.toContain("Waiting for the reply");
  });
});

describe("TelepathyMarkerChip", () => {
  it("is a labelled note with the icon, accent, kind and message", () => {
    renderWithI18n(<TelepathyMarkerChip kind="share" message="Deploy is out" />);
    const chip = screen.getByRole("note", { name: "Telepathy FYI" });
    expect(chip.getAttribute("data-testid")).toBe("telepathy-marker-chip");
    expect(chip.getAttribute("data-telepathy-kind")).toBe("share");
    expect(chip.className).toContain("border-pr-merged/30");
    expect(chip.textContent).toContain("Telepathy");
    expect(chip.textContent).toContain("FYI");
    expect(chip.textContent).toContain("Deploy is out");
  });
});

describe("TelepathyRichContent", () => {
  it("draws marker lines as chips and keeps the Markdown around them", () => {
    renderWithI18n(
      <TelepathyRichContent
        content={"Checked the logs.\n\n⟪telepathy⟫ Which region should I deploy to?\n\nThen **continue**."}
        density="compact"
      />,
    );
    const chips = screen.getAllByTestId("telepathy-marker-chip");
    expect(chips).toHaveLength(1);
    expect(chips[0]!.getAttribute("data-telepathy-kind")).toBe("ask");
    expect(chips[0]!.textContent).toContain("Which region should I deploy to?");
    expect(screen.getByText("Checked the logs.")).toBeTruthy();
    expect(screen.getByText("continue").tagName).toBe("STRONG");
    expect(document.body.textContent).not.toContain("⟪telepathy⟫");
  });

  it("leaves a marker inside a code block, or mid-line, as written", () => {
    renderWithI18n(
      <TelepathyRichContent
        content={"Use it like this: <<telepathy>> not a marker\n\n```\n⟪telepathy⟫ an example\n```"}
        density="compact"
      />,
    );
    expect(screen.queryByTestId("telepathy-marker-chip")).toBeNull();
    expect(document.body.textContent).toContain("⟪telepathy⟫ an example");
  });
});
