import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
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
import { MenuHighlight } from "../menu-highlight";
import { Popover, PopoverContent } from "../popover";
import { Select, SelectContent, SelectItem } from "../select";

afterEach(cleanup);

function slotClasses(slot: string): string[] {
  const el = document.querySelector(`[data-slot='${slot}']`);
  expect(el, `missing [data-slot='${slot}']`).not.toBeNull();
  return (el?.getAttribute("class") ?? "").split(/\s+/);
}

function expectInterruptibleDialogTransition(classes: string[], enterDuration = "duration-150") {
  expect(classes).toContain(enterDuration);
  expect(classes).toContain("ease-ui-out");
  expect(classes).toContain("data-ending-style:duration-100");
  expect(classes).toContain("data-ending-style:ease-ui-in");
  expect(classes).toContain("data-starting-style:opacity-0");
  expect(classes).toContain("data-ending-style:opacity-0");
  expect(classes).toContain("motion-reduce:transition-none");
  expect(classes).not.toContain("data-open:animate-in");
  expect(classes).not.toContain("data-closed:animate-out");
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

describe("Shared UI motion tokens", () => {
  it("defines the 4-tier duration ladder and 3 easing curves in tokens.css", () => {
    const css = readFileSync(resolve(__dirname, "../../../styles/tokens.css"), "utf8");
    expect(css).toContain("--duration-ui-micro: 100ms;");
    expect(css).toContain("--duration-ui-fast: 150ms;");
    expect(css).toContain("--duration-ui-standard: 200ms;");
    expect(css).toContain("--duration-ui-narrative: 260ms;");
    expect(css).toContain("--ease-ui-out: cubic-bezier(0.23, 1, 0.32, 1);");
    expect(css).toContain("--ease-ui-in: cubic-bezier(0.4, 0, 1, 1);");
    expect(css).toContain("--ease-ui-spring: cubic-bezier(0.34, 1.56, 0.64, 1);");
  });
});

describe("Base UI interruptible dialog transitions", () => {
  it("uses starting/ending-style CSS transitions on Dialog overlay and content", () => {
    render(
      <Dialog open>
        <DialogContent>
          <DialogTitle>Title</DialogTitle>
        </DialogContent>
      </Dialog>,
    );
    const overlay = slotClasses("dialog-overlay");
    expectInterruptibleDialogTransition(overlay);
    expect(overlay).toContain("transition-opacity");

    const content = slotClasses("dialog-content");
    expectInterruptibleDialogTransition(content);
    expect(content).toContain("transition-[opacity,scale]");
    expect(content).toContain("data-starting-style:scale-95");
    expect(content).toContain("data-ending-style:scale-95");
  });

  it("supports smooth size transitions via animateSize without sacrificing interruptibility", () => {
    render(
      <Dialog open>
        <DialogContent animateSize>
          <DialogTitle>Create issue</DialogTitle>
        </DialogContent>
      </Dialog>,
    );
    const classes = slotClasses("dialog-content");
    expectInterruptibleDialogTransition(classes, "duration-200");
    expect(classes).toContain("transition-[opacity,scale,width,max-width,height]");
    expect(classes).toContain("[interpolate-size:allow-keywords]");
  });

  it("uses starting/ending-style CSS transitions on AlertDialog overlay and content", () => {
    render(
      <AlertDialog open>
        <AlertDialogContent>
          <AlertDialogTitle>Confirm</AlertDialogTitle>
        </AlertDialogContent>
      </AlertDialog>,
    );
    const overlay = slotClasses("alert-dialog-overlay");
    expectInterruptibleDialogTransition(overlay);
    expect(overlay).toContain("transition-opacity");

    const content = slotClasses("alert-dialog-content");
    expectInterruptibleDialogTransition(content);
    expect(content).toContain("transition-[opacity,scale]");
    expect(content).toContain("data-starting-style:scale-95");
    expect(content).toContain("data-ending-style:scale-95");
  });
});

describe("Gliding menu highlight", () => {
  it("tracks [data-highlighted] across menu items and glides only after first reveal", async () => {
    render(
      <DropdownMenu open>
        <DropdownMenuContent>
          <DropdownMenuItem data-testid="item-1">Edit</DropdownMenuItem>
          <DropdownMenuItem data-testid="item-2" variant="destructive">
            Delete
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>,
    );
    const popup = document.querySelector<HTMLElement>("[data-slot='dropdown-menu-content']")!;
    const item1 = document.querySelector<HTMLElement>("[data-testid='item-1']")!;
    const item2 = document.querySelector<HTMLElement>("[data-testid='item-2']")!;

    const makeRect = (left: number, top: number, width: number, height: number): DOMRect =>
      ({
        left,
        top,
        width,
        height,
        right: left + width,
        bottom: top + height,
        x: left,
        y: top,
        toJSON: () => ({}),
      }) as DOMRect;

    popup.getBoundingClientRect = () => makeRect(0, 0, 180, 90);
    Object.defineProperty(popup, "offsetWidth", { configurable: true, value: 180 });
    Object.defineProperty(popup, "offsetHeight", { configurable: true, value: 90 });
    item1.getBoundingClientRect = () => makeRect(6, 6, 168, 32);
    item2.getBoundingClientRect = () => makeRect(6, 40, 168, 32);

    // Drain Base UI's initial open frame before driving highlight transitions.
    act(() => flushRaf());

    // First highlight snaps without gliding so the pill never flies from (0,0).
    await act(async () => {
      item1.setAttribute("data-highlighted", "");
    });
    await waitFor(() => {
      expect(document.querySelector("[data-slot='menu-highlight']")).toHaveAttribute("data-visible");
    });
    let pill = document.querySelector<HTMLElement>("[data-slot='menu-highlight']");
    expect(pill).not.toHaveAttribute("data-gliding");
    expect(pill).toHaveAttribute("data-variant", "default");
    expect(popup).toHaveAttribute("data-menu-gliding");

    // Advance one animation frame to arm gliding transitions, then move to item 2.
    act(() => flushRaf());
    await waitFor(() => {
      expect(document.querySelector("[data-slot='menu-highlight']")).toHaveAttribute("data-gliding");
    });
    await act(async () => {
      item1.removeAttribute("data-highlighted");
      item2.setAttribute("data-highlighted", "");
    });
    await waitFor(() => {
      expect(document.querySelector("[data-slot='menu-highlight']")).toHaveAttribute("data-variant", "destructive");
    });
    pill = document.querySelector<HTMLElement>("[data-slot='menu-highlight']");
    expect(pill?.style.translate).toBe("6px 40px");
    expect(pill).toHaveClass("-z-10");
    expect(popup).toHaveClass("isolate");
    expect(popup).toHaveAttribute("data-menu-highlight-host");
  });

  it("remeasures the highlighted row when it resizes without a highlight change, and snaps instead of gliding", async () => {
    render(
      <div data-testid="host" className="relative isolate">
        <MenuHighlight />
        <div data-testid="row-1">Last used</div>
        <div data-testid="row-2">Agent</div>
      </div>,
    );
    const host = document.querySelector<HTMLElement>("[data-testid='host']")!;
    const row1 = document.querySelector<HTMLElement>("[data-testid='row-1']")!;
    const row2 = document.querySelector<HTMLElement>("[data-testid='row-2']")!;
    const pill = host.querySelector<HTMLElement>("[data-slot='menu-highlight']")!;

    let hostWidth = 144;
    Object.defineProperty(host, "offsetWidth", { configurable: true, get: () => hostWidth });
    Object.defineProperty(host, "offsetHeight", { configurable: true, value: 72 });
    host.getBoundingClientRect = () => new DOMRect(0, 0, hostWidth, 72);
    row1.getBoundingClientRect = () => new DOMRect(4, 4, hostWidth - 8, 32);
    row2.getBoundingClientRect = () => new DOMRect(4, 36, hostWidth - 8, 32);

    await act(async () => {
      row1.setAttribute("data-highlighted", "");
    });
    act(() => flushRaf());
    expect(pill.style.width).toBe("136px");
    expect(pill).toHaveAttribute("data-gliding");

    // The popup settles to its anchor width; the highlighted row stays the same.
    hostWidth = 176;
    act(() => triggerResizeObservers());
    expect(pill.style.width).toBe("168px");
    expect(pill).not.toHaveAttribute("data-gliding");

    // A longer option arrives and widens the popup: the child list change is
    // delivered before the resize, and must snap as well.
    act(() => flushRaf());
    expect(pill).toHaveAttribute("data-gliding");
    await act(async () => {
      hostWidth = 240;
      host.append(document.createElement("div"));
    });
    expect(pill.style.width).toBe("232px");
    expect(pill).not.toHaveAttribute("data-gliding");
    act(() => triggerResizeObservers());
    expect(pill.style.width).toBe("232px");

    // Moving to another row glides again, and the observer's initial delivery
    // for that newly observed row must not cut the glide short.
    act(() => flushRaf());
    await act(async () => {
      row1.removeAttribute("data-highlighted");
      row2.setAttribute("data-highlighted", "");
    });
    act(() => triggerResizeObservers());
    expect(pill.style.translate).toBe("4px 36px");
    expect(pill).toHaveAttribute("data-gliding");
  });

  it("isolates nested MenuHighlight hosts so an outer submenu does not double-highlight inner picker rows", async () => {
    render(
      <DropdownMenu open>
        <DropdownMenuContent>
          <div data-testid="inner-host" className="relative isolate">
            <MenuHighlight />
            <button type="button" data-testid="inner-item">
              Inner row
            </button>
          </div>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const outer = document.querySelector<HTMLElement>("[data-slot='dropdown-menu-content']")!;
    const inner = document.querySelector<HTMLElement>("[data-testid='inner-host']")!;
    const innerItem = document.querySelector<HTMLElement>("[data-testid='inner-item']")!;

    const makeRect = (left: number, top: number, width: number, height: number): DOMRect =>
      ({
        left,
        top,
        width,
        height,
        right: left + width,
        bottom: top + height,
        x: left,
        y: top,
        toJSON: () => ({}),
      }) as DOMRect;

    outer.getBoundingClientRect = () => makeRect(0, 0, 220, 120);
    Object.defineProperty(outer, "offsetWidth", { configurable: true, value: 220 });
    Object.defineProperty(outer, "offsetHeight", { configurable: true, value: 120 });
    inner.getBoundingClientRect = () => makeRect(0, 32, 220, 88);
    Object.defineProperty(inner, "offsetWidth", { configurable: true, value: 220 });
    Object.defineProperty(inner, "offsetHeight", { configurable: true, value: 88 });
    innerItem.getBoundingClientRect = () => makeRect(4, 36, 212, 32);

    act(() => flushRaf());

    await act(async () => {
      innerItem.setAttribute("data-highlighted", "");
    });

    const outerPill = outer.querySelector<HTMLElement>(":scope > [data-slot='menu-highlight']")!;
    const innerPill = inner.querySelector<HTMLElement>(":scope > [data-slot='menu-highlight']")!;

    await waitFor(() => {
      expect(innerPill).toHaveAttribute("data-visible");
    });
    expect(inner).toHaveAttribute("data-menu-gliding");
    expect(outerPill).not.toHaveAttribute("data-visible");
    expect(outer).not.toHaveAttribute("data-menu-gliding");
  });

  it("omits gliding highlight under ReducedMotionProvider", async () => {
    render(
      <ReducedMotionProvider value>
        <DropdownMenu open>
          <DropdownMenuContent>
            <DropdownMenuItem data-testid="item-rm">Action</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </ReducedMotionProvider>,
    );
    const item = document.querySelector<HTMLElement>("[data-testid='item-rm']")!;
    item.getBoundingClientRect = () => new DOMRect(6, 6, 168, 32);
    await act(async () => {
      item.setAttribute("data-highlighted", "");
      await Promise.resolve();
    });
    expect(document.querySelector("[data-slot='menu-highlight']")).toBeNull();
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
