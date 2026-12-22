import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { BellToggleIcon, PinToggleIcon, VisibilityToggleIcon } from "../toggle-icons";

afterEach(cleanup);

describe("PinToggleIcon", () => {
  it("rotates upright and fills solid when pinned with reduced-motion guard", () => {
    const { container, rerender } = render(<PinToggleIcon pinned={false} />);
    const svg = container.querySelector('[data-slot="pin-toggle-icon"]');
    expect(svg).not.toBeNull();
    expect(svg).toHaveAttribute("data-pinned", "false");
    expect(svg!.querySelector("g")!.getAttribute("class")).toContain("rotate-[32deg]");
    expect(svg!.querySelector("g")!.getAttribute("class")).toContain("motion-reduce:transition-none");
    expect(svg!.querySelector("path[fill='currentColor']")).toHaveAttribute("fill-opacity", "0");

    rerender(<PinToggleIcon pinned />);
    expect(svg).toHaveAttribute("data-pinned", "true");
    expect(svg!.querySelector("g")!.getAttribute("class")).toContain("rotate-0");
    expect(svg!.querySelector("path[fill='currentColor']")).toHaveAttribute("fill-opacity", "1");
  });
});

describe("VisibilityToggleIcon", () => {
  it("draws the masked diagonal slash when hidden and retracts it when visible", () => {
    const { container, rerender } = render(<VisibilityToggleIcon visible />);
    const svg = container.querySelector('[data-slot="visibility-toggle-icon"]');
    expect(svg).not.toBeNull();
    expect(svg).toHaveAttribute("data-visible", "true");
    const pupil = svg!.querySelector("circle");
    expect(pupil).toHaveAttribute("fill-opacity", "1");
    const slashLines = svg!.querySelectorAll("line");
    expect(slashLines).toHaveLength(2);
    for (const line of slashLines) {
      expect(line).toHaveAttribute("stroke-dashoffset", "1");
      expect(line.getAttribute("class")).toContain("motion-reduce:transition-none");
    }

    rerender(<VisibilityToggleIcon visible={false} />);
    expect(svg).toHaveAttribute("data-visible", "false");
    expect(pupil).toHaveAttribute("fill-opacity", "0");
    for (const line of slashLines) {
      expect(line).toHaveAttribute("stroke-dashoffset", "0");
    }
  });
});

describe("BellToggleIcon", () => {
  it("fills the bell body with waves when active and draws the masked slash when muted", () => {
    const { container, rerender } = render(<BellToggleIcon active={false} />);
    const svg = container.querySelector('[data-slot="bell-toggle-icon"]');
    expect(svg).not.toBeNull();
    expect(svg).toHaveAttribute("data-active", "false");
    const body = svg!.querySelector("path[fill='currentColor']");
    expect(body).toHaveAttribute("fill-opacity", "0");
    const slashLines = svg!.querySelectorAll("line");
    expect(slashLines).toHaveLength(2);
    for (const line of slashLines) {
      expect(line).toHaveAttribute("stroke-dashoffset", "0");
      expect(line.getAttribute("class")).toContain("motion-reduce:transition-none");
    }

    rerender(<BellToggleIcon active />);
    expect(svg).toHaveAttribute("data-active", "true");
    expect(body).toHaveAttribute("fill-opacity", "1");
    for (const line of slashLines) {
      expect(line).toHaveAttribute("stroke-dashoffset", "1");
    }
  });
});
