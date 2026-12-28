import { useState } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { useDialogReturnFocus } from "./use-dialog-return-focus";

function makeNav(pathname: string): NavigationAdapter {
  return {
    push: () => {},
    replace: () => {},
    back: () => {},
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => p,
  };
}

function Inner({ suppress }: { suppress: boolean }) {
  const [open, setOpen] = useState(false);
  const finalFocus = useDialogReturnFocus(open, { suppress: () => suppress });

  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Open modal
      </button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent finalFocus={finalFocus}>
          <DialogTitle>Modal title</DialogTitle>
          <input aria-label="Dialog input" autoFocus />
          <button type="button" onClick={() => setOpen(false)}>
            Close modal
          </button>
        </DialogContent>
      </Dialog>
    </>
  );
}

function Harness({
  pathname = "/acme/issues",
  suppress = false,
}: {
  pathname?: string;
  suppress?: boolean;
}) {
  return (
    <NavigationProvider value={makeNav(pathname)}>
      <Inner suppress={suppress} />
    </NavigationProvider>
  );
}

describe("useDialogReturnFocus", () => {
  it("restores focus to the previously focused element when closed in place", async () => {
    render(<Harness />);
    const trigger = screen.getByRole("button", { name: "Open modal" });
    trigger.focus();
    expect(document.activeElement).toBe(trigger);

    fireEvent.click(trigger);
    await waitFor(() => expect(screen.getByLabelText("Dialog input")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "Close modal" }));
    await waitFor(() => expect(document.activeElement).toBe(trigger));
  });

  it("skips focus restoration when route navigation occurred while open", async () => {
    const { rerender } = render(<Harness pathname="/acme/issues" />);
    const trigger = screen.getByRole("button", { name: "Open modal" });
    trigger.focus();
    fireEvent.click(trigger);
    const dialogInput = await screen.findByLabelText("Dialog input");
    dialogInput.focus();
    expect(document.activeElement).toBe(dialogInput);

    rerender(<Harness pathname="/acme/issues/MUL-1" />);
    fireEvent.click(screen.getByRole("button", { name: "Close modal" }));
    await waitFor(() => expect(screen.queryByLabelText("Dialog input")).not.toBeInTheDocument());
    expect(document.activeElement).not.toBe(trigger);
  });

  it("skips focus restoration when suppressed", async () => {
    render(<Harness suppress />);
    const trigger = screen.getByRole("button", { name: "Open modal" });
    trigger.focus();
    fireEvent.click(trigger);
    const dialogInput = await screen.findByLabelText("Dialog input");
    dialogInput.focus();
    expect(document.activeElement).toBe(dialogInput);

    fireEvent.click(screen.getByRole("button", { name: "Close modal" }));
    await waitFor(() => expect(screen.queryByLabelText("Dialog input")).not.toBeInTheDocument());
    expect(document.activeElement).not.toBe(trigger);
  });
});
