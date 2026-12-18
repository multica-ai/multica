import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { AlertDialog, AlertDialogContent, AlertDialogTitle } from "../alert-dialog";
import { ContextMenu, ContextMenuContent, ContextMenuItem } from "../context-menu";
import { Dialog, DialogContent, DialogTitle } from "../dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
} from "../dropdown-menu";
import { HoverCard, HoverCardContent } from "../hover-card";
import { Popover, PopoverContent } from "../popover";
import { Select, SelectContent, SelectItem } from "../select";

afterEach(cleanup);

function slotClasses(slot: string): string[] {
  const el = document.querySelector(`[data-slot='${slot}']`);
  expect(el, `missing [data-slot='${slot}']`).not.toBeNull();
  return (el?.getAttribute("class") ?? "").split(/\s+/);
}

function expectAnimationOnlyDuration(classes: string[], expected: string[]) {
  for (const token of expected) {
    expect(classes).toContain(token);
  }
  // `duration-*` emits `transition-duration` against default `transition-property: all`;
  // `animation-duration-*` scopes timing strictly to keyframe animations without adding
  // `transition-none` (which would override caller-supplied arbitrary geometry transitions).
  expect(classes.filter((c) => /(^|:)duration-/.test(c))).toEqual([]);
  expect(classes).not.toContain("transition-none");
}

function expectInterruptiblePopupTransition(classes: string[]) {
  expect(classes).toContain("transition-[opacity,scale,translate]");
  expect(classes).toContain("duration-150");
  expect(classes).toContain("ease-ui-out");
  expect(classes).toContain("data-ending-style:duration-100");
  expect(classes).toContain("data-ending-style:ease-ui-in");
  expect(classes).toContain("motion-reduce:transition-none");
  expect(classes).toContain("data-starting-style:opacity-0");
  expect(classes).toContain("data-starting-style:scale-95");
  expect(classes).toContain("data-ending-style:opacity-0");
  expect(classes).toContain("data-ending-style:scale-95");
  expect(classes).not.toContain("data-open:animate-in");
  expect(classes).not.toContain("data-closed:animate-out");
}

describe("Dialog motion tokens", () => {
  it("keeps dialog exit shorter than enter and uses UI_EASE_IN on exit", () => {
    const css = readFileSync(resolve(__dirname, "../../../styles/tokens.css"), "utf8");
    const enterMs = Number(css.match(/--dialog-enter-duration:\s*(\d+)ms/)?.[1]);
    const exitMs = Number(css.match(/--dialog-exit-duration:\s*(\d+)ms/)?.[1]);
    expect(enterMs).toBe(150);
    expect(exitMs).toBe(100);
    expect(exitMs).toBeLessThan(enterMs);
    expect(css).toContain("--dialog-enter-easing: cubic-bezier(0.23, 1, 0.32, 1);");
    expect(css).toContain("--dialog-exit-easing: cubic-bezier(0.4, 0, 1, 1);");
    expect(css).toContain("--ease-ui-out: cubic-bezier(0.23, 1, 0.32, 1);");
    expect(css).toContain("--ease-ui-in: cubic-bezier(0.4, 0, 1, 1);");
  });
});

describe("keyframe-animated Base UI dialogs", () => {
  it("uses animation-duration tokens on Dialog overlay and content", () => {
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>Title</DialogTitle>
        </DialogContent>
      </Dialog>,
    );
    const expected = [
      "data-open:animation-duration-[var(--dialog-enter-duration)]",
      "data-closed:animation-duration-[var(--dialog-exit-duration)]",
    ];
    expectAnimationOnlyDuration(slotClasses("dialog-overlay"), expected);
    expectAnimationOnlyDuration(slotClasses("dialog-content"), expected);
  });

  it("preserves caller arbitrary geometry transitions on DialogContent", () => {
    render(
      <Dialog open>
        <DialogContent className="[transition-property:width,max-width,height] [transition-duration:200ms]">
          <DialogTitle>Create issue</DialogTitle>
        </DialogContent>
      </Dialog>,
    );
    const classes = slotClasses("dialog-content");
    expect(classes).toContain("[transition-property:width,max-width,height]");
    expect(classes).toContain("[transition-duration:200ms]");
    expect(classes).not.toContain("transition-none");
  });

  it("uses animation-duration tokens on AlertDialog overlay and content", () => {
    render(
      <AlertDialog open>
        <AlertDialogContent>
          <AlertDialogTitle>Confirm</AlertDialogTitle>
        </AlertDialogContent>
      </AlertDialog>,
    );
    const expected = [
      "data-open:animation-duration-[var(--dialog-enter-duration)]",
      "data-closed:animation-duration-[var(--dialog-exit-duration)]",
    ];
    expectAnimationOnlyDuration(slotClasses("alert-dialog-overlay"), expected);
    expectAnimationOnlyDuration(slotClasses("alert-dialog-content"), expected);
  });
});

describe("Base UI interruptible popup transitions", () => {
  it("uses starting/ending-style CSS transitions on Popover content", () => {
    render(
      <Popover open>
        <PopoverContent>Body</PopoverContent>
      </Popover>,
    );
    expectInterruptiblePopupTransition(slotClasses("popover-content"));
  });

  it("uses starting/ending-style CSS transitions on DropdownMenu content and sub-content", () => {
    render(
      <DropdownMenu open>
        <DropdownMenuContent>
          <DropdownMenuItem>One</DropdownMenuItem>
          <DropdownMenuSub open>
            <DropdownMenuSubContent>
              <DropdownMenuItem>Sub</DropdownMenuItem>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    expectInterruptiblePopupTransition(slotClasses("dropdown-menu-content"));
    expectInterruptiblePopupTransition(slotClasses("dropdown-menu-sub-content"));
  });

  it("uses starting/ending-style CSS transitions on ContextMenu content", () => {
    render(
      <ContextMenu open>
        <ContextMenuContent>
          <ContextMenuItem>Copy</ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>,
    );
    expectInterruptiblePopupTransition(slotClasses("context-menu-content"));
  });

  it("uses starting/ending-style CSS transitions on Select content and keeps aligned trigger instant", () => {
    render(
      <Select open items={{ a: "Alpha" }} value="a">
        <SelectContent>
          <SelectItem value="a">Alpha</SelectItem>
        </SelectContent>
      </Select>,
    );
    const classes = slotClasses("select-content");
    expectInterruptiblePopupTransition(classes);
    expect(classes).toContain("data-[align-trigger=true]:transition-none");
  });

  it("uses starting/ending-style CSS transitions on HoverCard content and lets callers override exit duration", () => {
    render(
      <HoverCard open>
        <HoverCardContent>Preview</HoverCardContent>
      </HoverCard>,
    );
    expectInterruptiblePopupTransition(slotClasses("hover-card-content"));
    cleanup();

    render(
      <HoverCard open>
        <HoverCardContent className="data-ending-style:duration-0">Preview</HoverCardContent>
      </HoverCard>,
    );
    const classes = slotClasses("hover-card-content");
    expect(classes).toContain("transition-[opacity,scale,translate]");
    expect(classes).toContain("duration-150");
    expect(classes).toContain("data-ending-style:duration-0");
    expect(classes).not.toContain("data-ending-style:duration-100");
  });
});
