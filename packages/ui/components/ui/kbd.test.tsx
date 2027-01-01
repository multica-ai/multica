import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { KbdGlyph, KBD_GLYPHS, type KbdGlyphName } from "./kbd";

describe("Kbd", () => {
  it("renders every optical glyph with proportional em width and shared 16-unit height", () => {
    for (const name of Object.keys(KBD_GLYPHS) as KbdGlyphName[]) {
      const { container, unmount } = render(<KbdGlyph name={name} />);
      const svg = container.querySelector(`[data-kbd-glyph="${name}"]`) as SVGElement;
      expect(svg).not.toBeNull();
      expect(svg.getAttribute("viewBox")).toBe(`0 0 ${KBD_GLYPHS[name].width} 16`);
      expect(svg.getAttribute("aria-hidden")).toBe("true");
      expect(svg.style.height).toBe("1.18em");
      expect(svg.style.width).toMatch(/em$/);
      unmount();
    }
  });
});
