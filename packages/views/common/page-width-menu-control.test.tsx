import { beforeEach, describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import enSettings from "../locales/en/settings.json";
import { PageWidthMenuControl } from "./page-width-menu-control";

const TEST_RESOURCES = { en: { settings: enSettings } };

function renderControl() {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <PageWidthMenuControl />
    </I18nProvider>,
  );
}

describe("PageWidthMenuControl", () => {
  beforeEach(() => {
    localStorage.clear();
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
  });

  it("reflects and updates the device-wide contentWidth preference", async () => {
    const user = userEvent.setup();
    renderControl();

    const standard = screen.getByRole("button", { name: "Standard" });
    const wide = screen.getByRole("button", { name: "Wide" });
    const full = screen.getByRole("button", { name: "Full" });

    expect(standard).toHaveAttribute("aria-pressed", "true");
    expect(wide).toHaveAttribute("aria-pressed", "false");
    expect(full).toHaveAttribute("aria-pressed", "false");

    await user.click(wide);
    expect(useAppearanceStore.getState().contentWidth).toBe("wide");
    expect(wide).toHaveAttribute("aria-pressed", "true");

    await user.click(full);
    expect(useAppearanceStore.getState().contentWidth).toBe("full");
    expect(full).toHaveAttribute("aria-pressed", "true");

    await user.click(standard);
    expect(useAppearanceStore.getState().contentWidth).toBe("standard");
    expect(standard).toHaveAttribute("aria-pressed", "true");
  });
});
