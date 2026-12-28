import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { isQuietMoment } from "./quiet-moment";

describe("isQuietMoment", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("returns false while a real @multica/ui Dialog is open even with a custom data-slot and focused button, and true once closed", () => {
    const { rerender } = render(
      <Dialog open>
        <DialogContent data-slot="trial-ended">
          <DialogTitle>Trial ended</DialogTitle>
          <DialogDescription>Choose how to continue</DialogDescription>
          <button type="button">Continue with Free</button>
        </DialogContent>
      </Dialog>,
    );

    const actionButton = screen.getByRole("button", { name: "Continue with Free" });
    actionButton.focus();
    expect(document.activeElement).toBe(actionButton);
    expect(isQuietMoment()).toBe(false);

    rerender(
      <Dialog open={false}>
        <DialogContent data-slot="trial-ended">
          <DialogTitle>Trial ended</DialogTitle>
          <DialogDescription>Choose how to continue</DialogDescription>
          <button type="button">Continue with Free</button>
        </DialogContent>
      </Dialog>,
    );

    expect(isQuietMoment()).toBe(true);
  });

  it("returns false while a real @multica/ui Sheet with a custom data-slot is open, and true once closed", () => {
    const { rerender } = render(
      <Sheet open>
        <SheetContent data-slot="compact-nav-sheet">
          <SheetTitle>Navigation</SheetTitle>
          <SheetDescription>Compact rail drawer</SheetDescription>
        </SheetContent>
      </Sheet>,
    );

    expect(isQuietMoment()).toBe(false);

    rerender(
      <Sheet open={false}>
        <SheetContent data-slot="compact-nav-sheet">
          <SheetTitle>Navigation</SheetTitle>
          <SheetDescription>Compact rail drawer</SheetDescription>
        </SheetContent>
      </Sheet>,
    );

    expect(isQuietMoment()).toBe(true);
  });
});
