import { describe, expect, it } from "vitest";
import type { Label } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { LabelChip } from "./label-chip";

const label = (color: string) =>
  ({ id: "label-1", name: "Design", color, workspace_id: "ws-1" }) as Label;

const chip = (container: HTMLElement) => container.querySelector<HTMLElement>('[data-mc="label-chip"]')!;

describe("LabelChip", () => {
  it("paints from --label-color, not an inline background, so themes can restyle it", () => {
    const el = chip(renderWithI18n(<LabelChip label={label("#8b5cf6")} />).container);

    expect(el.style.getPropertyValue("--label-color")).toBe("var(--palette-purple, #8b5cf6)");
    expect(el.style.backgroundColor).toBe("");
    expect(el.className).toContain("bg-(--label-color)");
    expect(el).toHaveAttribute("data-color", "#8b5cf6");
  });

  it("keeps the colour to a dot in the outline variant", () => {
    const el = chip(renderWithI18n(<LabelChip label={label("#8b5cf6")} variant="outline" />).container);

    expect(el).toHaveAttribute("data-variant", "outline");
    expect(el.className).not.toContain("bg-(--label-color)");
    expect(el.querySelector('[aria-hidden="true"]')!.className).toContain("bg-(--label-color)");
    expect(el).toHaveTextContent("Design");
  });

  it("paints through its colour slot, falling back to the colour as picked", () => {
    const el = chip(renderWithI18n(<LabelChip label={label("#ef4444")} />).container);

    expect(el).toHaveAttribute("data-palette", "red");
    expect(el.style.getPropertyValue("--label-color")).toBe("var(--palette-red, #ef4444)");
  });

  it("sets a readable text colour as --label-foreground, which --label-chip-color overrides", () => {
    const dark = chip(renderWithI18n(<LabelChip label={label("#1e3a8a")} />).container);
    const light = chip(renderWithI18n(<LabelChip label={label("#fde68a")} />).container);

    expect(dark.style.getPropertyValue("--label-foreground")).toBe("var(--label-chip-color, #f9fafb)");
    expect(light.style.getPropertyValue("--label-foreground")).toBe("var(--label-chip-color, #111827)");
    expect(light).toHaveAttribute("data-palette", "yellow");
    expect(dark.style.color).toBe("");
    expect(dark.className).toContain("text-(--label-foreground)");
  });
});
