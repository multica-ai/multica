import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { isQuietMoment } from "./quiet-moment";

describe("isQuietMoment", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("returns false while a real @multica/ui Dialog is open even when a button inside has focus, and true once closed", () => {
    const { rerender } = render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>Confirm action</DialogTitle>
          <DialogDescription>Dialog body</DialogDescription>
          <button type="button">Primary action</button>
        </DialogContent>
      </Dialog>,
    );

    const actionButton = screen.getByRole("button", { name: "Primary action" });
    actionButton.focus();
    expect(document.activeElement).toBe(actionButton);
    expect(isQuietMoment()).toBe(false);

    rerender(
      <Dialog open={false}>
        <DialogContent>
          <DialogTitle>Confirm action</DialogTitle>
          <DialogDescription>Dialog body</DialogDescription>
          <button type="button">Primary action</button>
        </DialogContent>
      </Dialog>,
    );

    expect(isQuietMoment()).toBe(true);
  });
});
