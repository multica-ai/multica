import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { CircleDashed } from "@multica/ui/icons";
import { Spinner } from "./spinner";

describe("Spinner", () => {
  // Chromium keeps transform animations on SVG elements off the compositor,
  // so the rotation must live on the HTML wrapper.
  it("spins its HTML wrapper, not the svg", () => {
    const { container } = render(<Spinner className="size-3 motion-reduce:animate-none" />);
    const wrapper = container.firstElementChild!;
    const svg = wrapper.querySelector("svg")!;

    expect(wrapper.tagName).toBe("SPAN");
    expect(wrapper).toHaveClass("animate-spin", "size-3", "motion-reduce:animate-none");
    expect(svg.getAttribute("class")).not.toContain("animate");
  });

  it("renders a custom glyph", () => {
    const { container } = render(<Spinner icon={CircleDashed} aria-hidden />);

    expect(container.querySelector("svg")).toHaveClass("icon-circle-dashed");
  });
});
