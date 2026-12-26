// Keyboard focus and activation regression tests for non-searchable
// PropertyPicker surfaces (e.g. PriorityPicker). Uses the REAL PropertyPicker
// and Base UI Popover so Tab focus, Arrow navigation, and native button Enter
// activation stay synchronized with the gliding highlight.
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../../../locales/en/issues.json";
import { PriorityPicker } from "./priority-picker";

afterEach(cleanup);

function renderPriorityPicker(onUpdate: () => void) {
  return render(
    <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>
      <PriorityPicker
        priority="none"
        onUpdate={onUpdate}
        open
        onOpenChange={() => {}}
      />
    </I18nProvider>,
  );
}

describe("PriorityPicker keyboard focus & Enter activation", () => {
  it("submits Urgent when Tab focuses it directly and Enter is pressed", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPriorityPicker(onUpdate);

    const popup = (await screen.findByRole("dialog")) as HTMLElement;
    const noPriorityBtn = within(popup).getByRole("button", { name: "No priority" });
    const urgentBtn = within(popup).getByRole("button", { name: "Urgent" });
    await waitFor(() => expect(noPriorityBtn).toHaveFocus());
    expect(noPriorityBtn).toHaveAttribute("data-highlighted");

    await user.tab();
    expect(urgentBtn).toHaveFocus();
    expect(urgentBtn).toHaveAttribute("data-highlighted");

    await user.keyboard("{Enter}");

    expect(onUpdate).toHaveBeenCalledTimes(1);
    expect(onUpdate).toHaveBeenCalledWith({ priority: "urgent" });
  });

  it("keeps Tab focus and highlight aligned after ArrowDown so Enter commits the focused option", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPriorityPicker(onUpdate);

    const popup = (await screen.findByRole("dialog")) as HTMLElement;
    const noPriorityBtn = within(popup).getByRole("button", { name: "No priority" });
    const urgentBtn = within(popup).getByRole("button", { name: "Urgent" });
    const highBtn = within(popup).getByRole("button", { name: "High" });
    await waitFor(() => expect(noPriorityBtn).toHaveFocus());

    await user.keyboard("{ArrowDown}");
    expect(urgentBtn).toHaveFocus();
    expect(urgentBtn).toHaveAttribute("data-highlighted");
    expect(noPriorityBtn).not.toHaveAttribute("data-highlighted");

    await user.tab();
    expect(highBtn).toHaveFocus();
    expect(highBtn).toHaveAttribute("data-highlighted");
    expect(urgentBtn).not.toHaveAttribute("data-highlighted");

    await user.keyboard("{Enter}");

    expect(onUpdate).toHaveBeenCalledTimes(1);
    expect(onUpdate).toHaveBeenCalledWith({ priority: "high" });
  });
});
