import { createRef } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import {
  Accordion,
  AccordionHeader,
  AccordionItem,
  AccordionPanel,
  AccordionTrigger,
} from "../accordion";

afterEach(() => {
  cleanup();
  delete (Element.prototype as { getAnimations?: unknown }).getAnimations;
  delete (HTMLElement.prototype as { scrollHeight?: unknown }).scrollHeight;
});

const TRANSITION = { transitionDuration: "180ms", animationName: "none" };

function stubScrollHeight() {
  Object.defineProperty(HTMLElement.prototype, "scrollHeight", {
    configurable: true,
    get: () => 64,
  });
}

function holdTransitions() {
  let endTransition: () => void = () => {};
  const finished = new Promise<void>((resolve) => {
    endTransition = resolve;
  });
  Element.prototype.getAnimations = () =>
    [{ finished, pending: false, playState: "running" }] as unknown as Animation[];
  return endTransition;
}

async function frames(count = 4) {
  for (let i = 0; i < count; i++) {
    await act(async () => {
      flushRaf();
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

describe("AccordionPanel", () => {
  it("marks the panel settled only while its height is auto", async () => {
    render(
      <Accordion defaultValue={["a"]}>
        <AccordionItem value="a">
          <AccordionHeader>
            <AccordionTrigger>Section</AccordionTrigger>
          </AccordionHeader>
          <AccordionPanel>Row</AccordionPanel>
        </AccordionItem>
      </Accordion>,
    );
    const panel = screen.getByText("Row");
    expect(panel).toHaveAttribute("data-slot", "accordion-panel");
    expect(panel).toHaveAttribute("data-settled");

    panel.style.setProperty("--accordion-panel-height", "40px");
    await waitFor(() => expect(panel).not.toHaveAttribute("data-settled"));

    panel.style.setProperty("--accordion-panel-height", "auto");
    await waitFor(() => expect(panel).toHaveAttribute("data-settled"));
  });

  it("forwards its ref to the panel", () => {
    const ref = createRef<HTMLDivElement>();
    render(
      <Accordion defaultValue={["a"]}>
        <AccordionItem value="a">
          <AccordionPanel ref={ref}>Row</AccordionPanel>
        </AccordionItem>
      </Accordion>,
    );
    expect(ref.current).toBe(screen.getByText("Row"));
  });

  it("leaves rows unreachable while it closes", async () => {
    stubScrollHeight();
    render(
      <Accordion defaultValue={["a"]}>
        <AccordionItem value="a">
          <AccordionHeader>
            <AccordionTrigger>Toggle</AccordionTrigger>
          </AccordionHeader>
          <AccordionPanel data-testid="panel" style={TRANSITION}>
            <button type="button">Row</button>
          </AccordionPanel>
        </AccordionItem>
      </Accordion>,
    );
    await frames();
    const panel = screen.getByTestId("panel");
    expect(panel).not.toHaveAttribute("inert");

    const endTransition = holdTransitions();
    fireEvent.click(screen.getByRole("button", { name: "Toggle" }));
    await frames();
    expect(panel).toHaveAttribute("data-ending-style");
    expect(panel).not.toHaveAttribute("data-settled");
    expect(panel).toHaveAttribute("inert");

    endTransition();
    await frames();
    expect(screen.queryByTestId("panel")).toBeNull();
  });

  it("skips height transition classes when animated is false (reduced motion)", () => {
    render(
      <Accordion defaultValue={["a"]}>
        <AccordionItem value="a">
          <AccordionPanel animated={false} data-testid="panel">
            Virtual rows
          </AccordionPanel>
        </AccordionItem>
      </Accordion>,
    );
    const panel = screen.getByTestId("panel");
    expect(panel.className).not.toContain("overflow-hidden");
    expect(panel.className).not.toContain("transition-[height,opacity]");
  });

  it("caps transitioning height when maxTransitionHeight is provided while releasing to auto at rest", () => {
    render(
      <Accordion defaultValue={["a"]}>
        <AccordionItem value="a">
          <AccordionPanel maxTransitionHeight="720px" data-testid="panel">
            Virtual rows
          </AccordionPanel>
        </AccordionItem>
      </Accordion>,
    );
    const panel = screen.getByTestId("panel");
    expect(panel.style.getPropertyValue("--accordion-panel-max-height")).toBe("720px");
    expect(panel.className).toContain("transition-[height,opacity]");
    expect(panel.className).toContain(
      "h-[min(var(--accordion-panel-height),var(--accordion-panel-max-height))]",
    );
    expect(panel.className).toContain("data-settled:h-auto");
  });
});
