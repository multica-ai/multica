import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { contextMenuOriginRef } from "@multica/ui/lib/context-menu-origin";
import {
  ContextMenuOwnerProvider,
  useContextMenuOwner,
  useContextMenuOwnerRef,
} from "@multica/ui/hooks/use-context-menu-owner";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";

let menu: HTMLElement | null = null;

/**
 * A context menu portaled to the body. It exists before the popover opens:
 * Base UI ignores presses on elements injected after it.
 */
function openContextMenu(origin: Element) {
  if (!menu) throw new Error("context menu not initialized");
  contextMenuOriginRef(origin)(menu);
  return menu.firstElementChild as HTMLElement;
}

function renderPopover() {
  menu = document.body.appendChild(document.createElement("div"));
  menu.setAttribute("role", "menu");
  const item = menu.appendChild(document.createElement("div"));
  item.setAttribute("role", "menuitem");
  item.tabIndex = -1;
  render(
    <>
      <Popover defaultOpen>
        <PopoverTrigger>Open</PopoverTrigger>
        <PopoverContent>
          <input aria-label="Search" />
        </PopoverContent>
      </Popover>
      <input aria-label="Elsewhere" />
    </>,
  );
  return screen.getByRole("textbox", { name: "Search" });
}

afterEach(() => {
  menu?.remove();
  menu = null;
});

describe("Popover with a context menu", () => {
  it("stays open when focus and a press move into the menu of a field inside it", async () => {
    const field = renderPopover();
    field.focus();
    const item = openContextMenu(field);

    item.focus();
    fireEvent.pointerDown(item);
    fireEvent.mouseDown(item);
    fireEvent.click(item);

    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(field.isConnected).toBe(true);
  });

  it("closes for a context menu opened outside it", async () => {
    const field = renderPopover();
    const item = openContextMenu(screen.getByRole("textbox", { name: "Elsewhere" }));

    fireEvent.pointerDown(item);
    fireEvent.mouseDown(item);
    fireEvent.click(item);

    await waitFor(() => expect(field.isConnected).toBe(false));
  });

  it("cancels focus-out and outside-press into a nested popup without blocking keyboard focus-out on self", () => {
    type Details = { reason: string; event: Event; cancel: () => void };
    const parentOnOpenChange = vi.fn();
    let triggerParentClose!: (details: Details) => void;
    let triggerChildClose!: (details: Details) => void;

    function ChildPopup() {
      const childOwner = useContextMenuOwner<Details>(vi.fn());
      triggerChildClose = (details) => childOwner.onOpenChange(false, details);
      return (
        <ContextMenuOwnerProvider value={childOwner.register}>
          <ChildContent />
        </ContextMenuOwnerProvider>
      );
    }

    function ChildContent() {
      const ref = useContextMenuOwnerRef();
      return (
        <div ref={ref} data-testid="nested-popup">
          <button type="button" data-testid="nested-item">
            1 hour
          </button>
        </div>
      );
    }

    function ParentPopup() {
      const parentOwner = useContextMenuOwner<Details>(parentOnOpenChange);
      triggerParentClose = (details) => parentOwner.onOpenChange(false, details);
      return (
        <ContextMenuOwnerProvider value={parentOwner.register}>
          <ParentContent />
        </ContextMenuOwnerProvider>
      );
    }

    function ParentContent() {
      const ref = useContextMenuOwnerRef();
      return (
        <div ref={ref} data-testid="parent-popup">
          <button type="button" data-testid="parent-item">
            Rename
          </button>
          <ChildPopup />
        </div>
      );
    }

    render(<ParentPopup />);
    const parentItem = screen.getByTestId("parent-item");
    const nestedItem = screen.getByTestId("nested-item");
    const outside = document.body.appendChild(document.createElement("button"));

    try {
      // 1. FocusEvent moving into a strictly nested popup cancels parent dismissal.
      const cancelNestedFocus = vi.fn();
      triggerParentClose({
        reason: "focus-out",
        event: new FocusEvent("focusout", { relatedTarget: nestedItem }),
        cancel: cancelNestedFocus,
      });
      expect(cancelNestedFocus).toHaveBeenCalledTimes(1);
      expect(parentOnOpenChange).not.toHaveBeenCalled();

      // 2. outside-press targeting a strictly nested popup cancels parent dismissal.
      const cancelNestedPress = vi.fn();
      const nestedClick = new MouseEvent("click");
      Object.defineProperty(nestedClick, "target", { value: nestedItem });
      triggerParentClose({
        reason: "outside-press",
        event: nestedClick,
        cancel: cancelNestedPress,
      });
      expect(cancelNestedPress).toHaveBeenCalledTimes(1);
      expect(parentOnOpenChange).not.toHaveBeenCalled();

      // 3. KeyboardEvent focus-out (Base UI Shift+Tab) whose target is inside the
      //    popup itself must NEVER be cancelled.
      const cancelSelfShiftTab = vi.fn();
      const shiftTab = new KeyboardEvent("keydown", { key: "Tab", shiftKey: true });
      Object.defineProperty(shiftTab, "target", { value: parentItem });
      triggerParentClose({
        reason: "focus-out",
        event: shiftTab,
        cancel: cancelSelfShiftTab,
      });
      expect(cancelSelfShiftTab).not.toHaveBeenCalled();
      expect(parentOnOpenChange).toHaveBeenCalledTimes(1);

      // Same for the child popup itself on Shift+Tab.
      const cancelChildShiftTab = vi.fn();
      const childShiftTab = new KeyboardEvent("keydown", { key: "Tab", shiftKey: true });
      Object.defineProperty(childShiftTab, "target", { value: nestedItem });
      triggerChildClose({
        reason: "focus-out",
        event: childShiftTab,
        cancel: cancelChildShiftTab,
      });
      expect(cancelChildShiftTab).not.toHaveBeenCalled();

      // 4. FocusEvent moving outside both popups closes parent normally.
      const cancelOutsideFocus = vi.fn();
      triggerParentClose({
        reason: "focus-out",
        event: new FocusEvent("focusout", { relatedTarget: outside }),
        cancel: cancelOutsideFocus,
      });
      expect(cancelOutsideFocus).not.toHaveBeenCalled();
      expect(parentOnOpenChange).toHaveBeenCalledTimes(2);
    } finally {
      outside.remove();
    }
  });

  it("keeps a Popover open when switching presets in a nested DropdownMenu", async () => {
    render(
      <Popover>
        <PopoverTrigger>Open</PopoverTrigger>
        <PopoverContent>
          <input aria-label="Inside field" />
          <DropdownMenu>
            <DropdownMenuTrigger render={<button type="button">Preset</button>} />
            <DropdownMenuContent>
              <DropdownMenuRadioGroup value="1h">
                <DropdownMenuRadioItem value="1h">1 hour</DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="custom">Custom</DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </PopoverContent>
      </Popover>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Open" }));
    const field = await screen.findByRole("textbox", { name: "Inside field" });
    fireEvent.click(screen.getByRole("button", { name: "Preset" }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "Custom" }));

    await waitFor(() =>
      expect(screen.queryByRole("menuitemradio", { name: "Custom" })).toBeNull(),
    );
    expect(field.isConnected).toBe(true);
  });

  it("closes a DropdownMenu and its submenu on Shift+Tab instead of cancelling keyboard focus-out", async () => {
    render(
      <DropdownMenu>
        <DropdownMenuTrigger render={<button type="button">Actions</button>} />
        <DropdownMenuContent>
          <DropdownMenuItem>Rename</DropdownMenuItem>
          <DropdownMenuSub>
            <DropdownMenuSubTrigger>More</DropdownMenuSubTrigger>
            <DropdownMenuSubContent>
              <DropdownMenuItem>Child action</DropdownMenuItem>
            </DropdownMenuSubContent>
          </DropdownMenuSub>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const trigger = screen.getByRole("button", { name: "Actions" });
    fireEvent.click(trigger);
    const rename = await screen.findByRole("menuitem", { name: "Rename" });
    rename.focus();

    fireEvent.keyDown(rename, { key: "Tab", shiftKey: true });
    await waitFor(() => expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull());
    expect(trigger).toHaveFocus();

    // Reopen and expand submenu, then press Shift+Tab inside the submenu.
    fireEvent.click(trigger);
    const subTrigger = await screen.findByRole("menuitem", { name: "More" });
    fireEvent.click(subTrigger);
    const child = await screen.findByRole("menuitem", { name: "Child action" });
    child.focus();

    fireEvent.keyDown(child, { key: "Tab", shiftKey: true });
    await waitFor(() => expect(screen.queryByRole("menuitem", { name: "Child action" })).toBeNull());
    expect(subTrigger).toHaveFocus();

    fireEvent.keyDown(subTrigger, { key: "Tab", shiftKey: true });
    await waitFor(() => expect(screen.queryByRole("menuitem", { name: "More" })).toBeNull());
    expect(trigger).toHaveFocus();
  });
});
