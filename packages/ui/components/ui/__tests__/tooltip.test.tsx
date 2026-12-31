import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { Tooltip, TooltipContent, TooltipTrigger } from "../tooltip";

afterEach(cleanup);

// jsdom runs no CSS animations, so these check the popup's classes. In a
// browser, a closing tooltip that turns instant mid-exit stayed on screen when
// the instant rule removed the exit animation (MUL-9998).
describe("TooltipContent", () => {
  function popupClasses() {
    render(
      <Tooltip open>
        <TooltipTrigger>Trigger</TooltipTrigger>
        <TooltipContent>Tip</TooltipContent>
      </Tooltip>,
    );
    const popup = screen.getByText("Tip").closest("[data-slot='tooltip-content']");
    return (popup?.getAttribute("class") ?? "").split(/\s+/);
  }

  it("zeroes transition duration on instant tooltips instead of removing transitions", () => {
    const classes = popupClasses();
    expect(classes).toContain("data-[instant]:duration-0!");
    expect(classes.filter((c) => c.startsWith("data-[instant]:transition-"))).toEqual([]);
    expect(classes.filter((c) => c.startsWith("data-[instant]:animate-"))).toEqual([]);
  });

  it("uses interruptible scoped starting/ending transitions without stray property transitions", () => {
    const classes = popupClasses();
    expect(classes).toContain("transition-[opacity,scale,translate]");
    expect(classes).toContain("duration-100");
    expect(classes).toContain("ease-ui-out");
    expect(classes).toContain("data-starting-style:opacity-0");
    expect(classes).toContain("data-starting-style:scale-95");
    expect(classes).toContain("data-ending-style:opacity-0");
    expect(classes).toContain("data-ending-style:scale-95");
    expect(classes).toContain("motion-reduce:transition-none");
    expect(classes).not.toContain("animate-in");
    expect(classes).not.toContain("animate-out");
  });

  it("disables hoverable popup by default so dense vertical triggers stay reachable", () => {
    render(
      <Tooltip open>
        <TooltipTrigger>Trigger</TooltipTrigger>
        <TooltipContent>Tip</TooltipContent>
      </Tooltip>,
    );
    const popup = screen.getByText("Tip").closest("[data-slot='tooltip-content']");
    expect(popup?.parentElement).toHaveStyle({ pointerEvents: "none" });
  });

  it("allows callers to opt back into a hoverable popup", () => {
    render(
      <Tooltip open disableHoverablePopup={false}>
        <TooltipTrigger>Trigger</TooltipTrigger>
        <TooltipContent>Tip</TooltipContent>
      </Tooltip>,
    );
    const popup = screen.getByText("Tip").closest("[data-slot='tooltip-content']");
    expect(popup?.parentElement).not.toHaveStyle({ pointerEvents: "none" });
  });

  it("wraps long unbroken tokens inside the bubble without letting flex children overflow", () => {
    const classes = popupClasses();
    expect(classes).toContain("wrap-anywhere");
    expect(classes).not.toContain("break-words");
  });
});
