import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem } from "../dropdown-menu";
import { MenuHighlight } from "../menu-highlight";

afterEach(cleanup);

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
