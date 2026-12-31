import { cleanup, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { PaletteFooter } from "./footer";

afterEach(cleanup);

describe("PaletteFooter", () => {
  it("wraps whole hint groups without clipping and keeps every hint single-line in root mode", () => {
    const { container } = renderWithI18n(<PaletteFooter mode="root" />);
    const root = container.firstElementChild;
    expect(root?.getAttribute("class")).toContain("flex-wrap");
    expect(root?.getAttribute("class")).not.toContain("overflow-hidden");

    for (const label of [
      "Navigate",
      "Select",
      "Open in new tab",
      "Commands",
      "Issues",
      "People & agents",
    ]) {
      const hint = screen.getByText(label).parentElement;
      expect(hint?.getAttribute("class")).toContain("whitespace-nowrap");
      expect(hint?.getAttribute("class")).toContain("shrink-0");
    }
  });

  it("keeps Back hint single-line in page mode", () => {
    renderWithI18n(<PaletteFooter mode="page" />);
    const backHint = screen.getByText("Back").parentElement;
    expect(backHint?.getAttribute("class")).toContain("whitespace-nowrap");
    expect(backHint?.getAttribute("class")).toContain("shrink-0");
  });
});
