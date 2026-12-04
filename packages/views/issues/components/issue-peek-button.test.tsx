import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import {
  IssuePeekActionsContext,
  IssuePeekIdContext,
  type IssuePeekActions,
} from "../surface/peek-context";
import { IssuePeekButton } from "./issue-peek-button";

function peekActions(): IssuePeekActions {
  return { open: vi.fn(), toggle: vi.fn(), close: vi.fn(), publishColumns: vi.fn() };
}

describe("IssuePeekButton", () => {
  it("renders nothing outside a peek host", () => {
    renderWithI18n(<IssuePeekButton issueId="issue-1" />);

    expect(screen.queryByRole("button", { name: "Preview" })).not.toBeInTheDocument();
  });

  it("toggles the peek without following the enclosing link", async () => {
    const peek = peekActions();
    const onLinkClick = vi.fn();
    const user = userEvent.setup();
    renderWithI18n(
      <IssuePeekActionsContext.Provider value={peek}>
        <a href="/issues/MUL-1" onClick={onLinkClick}>
          <IssuePeekButton issueId="issue-1" />
        </a>
      </IssuePeekActionsContext.Provider>,
    );

    await user.click(screen.getByRole("button", { name: "Preview" }));

    expect(peek.toggle).toHaveBeenCalledWith("issue-1");
    expect(onLinkClick).not.toHaveBeenCalled();
  });

  it("reads as pressed while its issue is the peeked one", () => {
    renderWithI18n(
      <IssuePeekActionsContext.Provider value={peekActions()}>
        <IssuePeekIdContext.Provider value="issue-1">
          <IssuePeekButton issueId="issue-1" />
        </IssuePeekIdContext.Provider>
      </IssuePeekActionsContext.Provider>,
    );

    expect(screen.getByRole("button", { name: "Preview" })).toHaveAttribute("aria-pressed", "true");
  });
});
