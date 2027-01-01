import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { Sheet, SheetContent, SheetTitle } from "../sheet";

beforeAll(() => {
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = vi.fn();
  }
});

afterEach(cleanup);

function slotClasses(slot: string): string[] {
  const el = document.querySelector(`[data-slot='${slot}']`);
  expect(el, `missing [data-slot='${slot}']`).not.toBeNull();
  return (el?.getAttribute("class") ?? "").split(/\s+/);
}

describe("UI primitive token consistency and scrim hierarchy", () => {
  // Windows desktop draws its native caption buttons over the top-right corner
  // of the window; the host publishes their height (unset, so 0, elsewhere).
  it.each(["right", "top"] as const)("starts a %s sheet below the host's window controls", (side) => {
    render(
      <Sheet open>
        <SheetContent side={side}>
          <SheetTitle>Details</SheetTitle>
        </SheetContent>
      </Sheet>,
    );
    expect(slotClasses("sheet-content")).toContain(
      `data-[side=${side}]:top-[max(env(safe-area-inset-top),var(--window-controls-inset-top,0px))]`,
    );
  });

  describe("superellipse rule in the cascade", () => {
    const baseCss = readFileSync(resolve(__dirname, "../../../styles/base.css"), "utf8");
    const selector = /:where\(\s*\[class\*="rounded-"\][^{}]*/.exec(baseCss)?.[0].trim() ?? "";
    let style: HTMLStyleElement;

    const cornerShape = (className: string, themeCss = "") => {
      style.textContent = `${selector} { corner-shape: superellipse(1.5); }\n${themeCss}`;
      const { container } = render(
        <div className="theme-dark">
          <div className={className} data-mc="comment" data-author-type="agent" />
        </div>,
      );
      return getComputedStyle(container.querySelector("[data-mc]")!).getPropertyValue("corner-shape");
    };

    beforeEach(() => {
      style = document.head.appendChild(document.createElement("style"));
    });
    afterEach(() => style.remove());

    it("skips the window-sized page frame", () => {
      expect(cornerShape("overflow-hidden rounded-card")).toBe("superellipse(1.5)");
      expect(cornerShape("overflow-hidden rounded-page")).toBe("");
      expect(cornerShape("overflow-hidden md:rounded-page")).toBe("");
    });

    it("lets a theme override a surface at the specificity docs/theming.md describes", () => {
      const themeCss = '.theme-dark [data-mc="comment"][data-author-type="agent"] { corner-shape: round; }';
      expect(cornerShape("overflow-hidden rounded-card", themeCss)).toBe("round");
    });
  });
});
