import { afterEach, describe, expect, it } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { contextMenuOriginRef } from "@multica/ui/lib/context-menu-origin";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";

let menu: HTMLElement;

/**
 * A context menu portaled to the body. It exists before the popover opens:
 * Base UI ignores presses on elements injected after it.
 */
function openContextMenu(origin: Element) {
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
  menu.remove();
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

  it("stays open when focus moves into a nested DropdownMenu after the insideReactTree tick clears", async () => {
    render(
      <Popover defaultOpen>
        <PopoverTrigger>Open</PopoverTrigger>
        <PopoverContent>
          <input aria-label="Inside field" />
          <DropdownMenu>
            <DropdownMenuTrigger render={<button type="button">Preset</button>} />
            <DropdownMenuContent>
              <DropdownMenuItem>1 hour</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </PopoverContent>
      </Popover>,
    );

    const field = screen.getByRole("textbox", { name: "Inside field" });
    field.focus();
    fireEvent.click(screen.getByRole("button", { name: "Preset" }));
    const item = await screen.findByRole("menuitem", { name: "1 hour" });

    // Wait past Base UI's 0ms clearInsideReactTree timer, then move focus
    // from the popover field into the portaled nested menu item.
    await new Promise((resolve) => setTimeout(resolve, 10));
    field.focus();
    item.focus();
    await new Promise((resolve) => setTimeout(resolve, 10));

    expect(field.isConnected).toBe(true);
  });
});
