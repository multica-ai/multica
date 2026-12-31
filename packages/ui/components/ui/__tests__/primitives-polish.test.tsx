import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "../alert-dialog";
import { buttonVariants } from "../button";
import {
  Command,
  CommandDialog,
  CommandInput,
  CommandItem,
  CommandList,
} from "../command";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSub,
  ContextMenuSubTrigger,
} from "../context-menu";
import { Dialog, DialogContent, DialogFooter, DialogTitle } from "../dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubTrigger,
} from "../dropdown-menu";
import { HoverCard, HoverCardContent } from "../hover-card";
import { Input } from "../input";
import { Kbd } from "../kbd";
import { Popover, PopoverContent } from "../popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "../select";
import { Sheet, SheetContent, SheetTitle } from "../sheet";
import { Tabs, TabsList, TabsTrigger } from "../tabs";
import { Textarea } from "../textarea";

beforeAll(() => {
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = vi.fn();
  }
});

afterEach(cleanup);

function slotClasses(slot: string): string[] {
  const el = document.querySelector(`[data-slot='${slot}']`);
  expect(el, `missing [data-slot='${slot}']`).not.toBeNull();
  return (el?.getAttribute("class") ?? "").split(/\s+/);
}

describe("UI primitive micro-interactions", () => {
  it("gives default button universal hover and active states on all interactive variants", () => {
    const def = buttonVariants({ variant: "default" }).split(/\s+/);
    expect(def).toContain("hover:bg-primary/90");
    expect(def).toContain("active:bg-primary/80");
    expect(def).not.toContain("[a]:hover:bg-primary/80");

    for (const variant of [
      "default",
      "outline",
      "secondary",
      "ghost",
      "destructive",
      "brand",
      "brandSubtle",
    ] as const) {
      const classes = buttonVariants({ variant }).split(/\s+/);
      expect(
        classes.some((c) => /(^|:)hover:/.test(c)),
        `variant="${variant}" missing hover state`,
      ).toBe(true);
      expect(
        classes.some((c) => /(^|:)active:/.test(c)),
        `variant="${variant}" missing active state`,
      ).toBe(true);
    }
  });

  it("gives Input, Textarea, and SelectTrigger light and dark hover feedback", () => {
    render(
      <>
        <Input aria-label="Name" />
        <Textarea aria-label="Notes" />
        <Select items={{ a: "Alpha" }} value="a">
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
        </Select>
      </>,
    );

    expect(slotClasses("input")).toContain("hover:border-ring/70");
    expect(slotClasses("textarea")).toContain("hover:border-ring/70");
    const trigger = slotClasses("select-trigger");
    expect(trigger).toContain("hover:bg-muted/50");
    expect(trigger).toContain("hover:border-ring/70");
    expect(trigger).toContain("dark:hover:bg-input/50");
  });

  it("gives DropdownMenu, ContextMenu, and Select items color transitions, press states, and unified SubTrigger tokens", () => {
    render(
      <>
        <DropdownMenu open>
          <DropdownMenuContent>
            <DropdownMenuItem>Edit</DropdownMenuItem>
            <DropdownMenuSub>
              <DropdownMenuSubTrigger>More</DropdownMenuSubTrigger>
            </DropdownMenuSub>
          </DropdownMenuContent>
        </DropdownMenu>
        <ContextMenu open>
          <ContextMenuContent>
            <ContextMenuItem>Copy</ContextMenuItem>
            <ContextMenuSub>
              <ContextMenuSubTrigger>Share</ContextMenuSubTrigger>
            </ContextMenuSub>
          </ContextMenuContent>
        </ContextMenu>
        <Select open items={{ a: "Alpha" }} value="a">
          <SelectContent>
            <SelectItem value="a">Alpha</SelectItem>
          </SelectContent>
        </Select>
      </>,
    );

    for (const slot of [
      "dropdown-menu-item",
      "context-menu-item",
      "select-item",
    ]) {
      const cls = slotClasses(slot);
      expect(cls).toContain("transition-colors");
      expect(cls).toContain("active:bg-surface-selected");
    }

    for (const slot of ["dropdown-menu-content", "context-menu-content"]) {
      expect(slotClasses(slot)).toContain("max-w-[calc(100vw-1rem)]");
    }

    for (const slot of [
      "dropdown-menu-sub-trigger",
      "context-menu-sub-trigger",
    ]) {
      const cls = slotClasses(slot);
      expect(cls).toContain("transition-colors");
      expect(cls).toContain("data-open:bg-menu-item-hover");
      expect(cls).toContain("data-popup-open:bg-menu-item-hover");
      expect(cls).not.toContain("data-open:bg-accent");
      expect(cls).not.toContain("data-popup-open:bg-accent");
    }
  });
});

describe("UI primitive token consistency and scrim hierarchy", () => {
  it("uses design tokens across Command, HoverCard, Dialog, AlertDialog, and Sheet", () => {
    render(
      <>
        <CommandDialog open>
          <Command>
            <CommandInput placeholder="Search" />
            <CommandList>
              <CommandItem>Run</CommandItem>
            </CommandList>
          </Command>
        </CommandDialog>
        <HoverCard open>
          <HoverCardContent>Preview</HoverCardContent>
        </HoverCard>
      </>,
    );

    const command = slotClasses("command");
    expect(command).toContain("rounded-dialog");
    expect(command).toContain("bg-surface-raised");
    expect(command).toContain("in-data-[slot=dialog-content]:bg-transparent");
    expect(command).toContain("in-data-[slot=popover-content]:rounded-[inherit]");
    expect(command).not.toContain("p-1");
    expect(command).not.toContain("rounded-xl!");
    expect(command).not.toContain("bg-popover");

    const commandInputWrapper = slotClasses("command-input-wrapper");
    expect(commandInputWrapper).toContain("border-b");
    expect(commandInputWrapper).toContain("px-4");
    expect(commandInputWrapper).not.toContain("p-1");
    expect(document.querySelector("[data-slot='command-input-wrapper'] [data-slot='input-group']")).toBeNull();

    const searchIcon = document.querySelector("[data-slot='command-input-wrapper'] svg");
    const searchIconClasses = (searchIcon?.getAttribute("class") ?? "").split(/\s+/);
    expect(searchIconClasses).toContain("text-faint-foreground");
    expect(searchIconClasses).not.toContain("opacity-50");

    const commandList = slotClasses("command-list");
    expect(commandList).toContain("p-1");

    const commandItem = slotClasses("command-item");
    expect(commandItem).toContain("rounded-menu-item");
    expect(commandItem).toContain("min-h-9");
    expect(commandItem).toContain("data-selected:bg-menu-item-hover");
    expect(commandItem).toContain("data-selected:[&_svg_.icon-body]:fill-current");
    expect(commandItem).not.toContain("data-selected:bg-muted");
    expect(commandItem).not.toContain("in-data-[slot=dialog-content]:rounded-lg!");

    const hoverCard = slotClasses("hover-card-content");
    expect(hoverCard).toContain("rounded-popover");
    expect(hoverCard).toContain("bg-surface-raised");
    expect(hoverCard).toContain("shadow-menu");
    expect(hoverCard).toContain("ring-floating-border");
    expect(hoverCard).not.toContain("shadow-md");
    expect(hoverCard).not.toContain("bg-popover");
  });

  // Windows desktop draws its native caption buttons over the top-right corner
  // of the window; the host publishes their height (unset, so 0, elsewhere).
  it.each(["right", "top"] as const)("starts a %s sheet below the host's window controls", (side) => {
    render(
      <Sheet open>
        <SheetContent side={side}>
          <SheetTitle>Details</SheetTitle>
        </SheetContent>
      </Sheet>,
    );
    expect(slotClasses("sheet-content")).toContain(
      `data-[side=${side}]:top-[max(env(safe-area-inset-top),var(--window-controls-inset-top,0px))]`,
    );
  });

  it("uses semantic backdrop scrim and rounded-b-dialog footers on modal primitives", () => {
    render(
      <>
        <Dialog open>
          <DialogContent>
            <DialogTitle>Settings</DialogTitle>
            <DialogFooter>Done</DialogFooter>
          </DialogContent>
        </Dialog>
        <AlertDialog open>
          <AlertDialogContent>
            <AlertDialogTitle>Delete</AlertDialogTitle>
            <AlertDialogFooter>Confirm</AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
        <Sheet open>
          <SheetContent>
            <SheetTitle>Details</SheetTitle>
          </SheetContent>
        </Sheet>
      </>,
    );

    for (const slot of ["dialog-overlay", "alert-dialog-overlay", "sheet-overlay"]) {
      const cls = slotClasses(slot);
      expect(cls).toContain("bg-backdrop-scrim");
      expect(cls).not.toContain("bg-black/10");
      expect(cls).not.toContain("supports-backdrop-filter:backdrop-blur-xs");
    }

    for (const slot of ["dialog-footer", "alert-dialog-footer"]) {
      const cls = slotClasses(slot);
      expect(cls).toContain("rounded-b-dialog");
      expect(cls).not.toContain("rounded-b-xl");
    }
  });

  it("keeps Kbd tooltip and default-button overrides layered without !important so themes can style keycaps", () => {
    render(<Kbd>K</Kbd>);
    const cls = slotClasses("kbd");
    expect(cls.some((token) => token.endsWith("!"))).toBe(false);
    expect(cls).toContain("in-data-[slot=tooltip-content]:bg-white/10");
    expect(cls).toContain("dark:in-data-[slot=tooltip-content]:shadow-none");
    expect(cls).toContain("in-[[data-slot=button][data-variant=default]]:text-current");
    expect(cls).toContain("dark:in-[[data-slot=button][data-variant=default]]:shadow-none");
  });

  it("enforces concentric geometry, 4px container padding, and progressive continuous corners", () => {
    render(
      <>
        <DropdownMenu open>
          <DropdownMenuContent>
            <DropdownMenuItem>Edit</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Popover open>
          <PopoverContent>Body</PopoverContent>
        </Popover>
        <Tabs defaultValue="a">
          <TabsList>
            <TabsTrigger value="a">All</TabsTrigger>
          </TabsList>
        </Tabs>
      </>,
    );

    expect(slotClasses("dropdown-menu-content")).toContain("p-1");
    expect(slotClasses("dropdown-menu-content")).toContain("max-w-[calc(100vw-1rem)]");
    expect(slotClasses("popover-content")).toContain("p-3");
    expect(slotClasses("popover-content")).toContain("gap-2");
    expect(slotClasses("tabs-list")).toContain("p-0.5");
    expect(slotClasses("tabs-trigger")).toContain("rounded-[max(min(4px,var(--radius)),calc(var(--radius)-2px))]");

    const baseCss = readFileSync(resolve(__dirname, "../../../styles/base.css"), "utf8");
    expect(baseCss).toContain("@supports (corner-shape: superellipse(1.5))");
    expect(baseCss).toContain("--surface-corner-shape: superellipse(1.5);");
    expect(baseCss).toContain(':not([class*="rounded-full"])');
    expect(baseCss).not.toContain("calc(var(--radius) * 1.25)");
  });

  it("bends ::before and ::after overlays like the surface they trace", () => {
    // `corner-shape` does not inherit: an overlay border left out of this rule
    // keeps a circular arc and splits from its card at every corner. Nesting
    // the pseudo-elements also keeps them out on avatars, pills and circles.
    const baseCss = readFileSync(resolve(__dirname, "../../../styles/base.css"), "utf8");
    const rule = /\[class\*="rounded-"\][^{}]*:not\(\[class\*="rounded-full"\]\):not\(\[class\*="rounded-avatar"\]\):not\(\[class\*="rounded-label"\], \[class\*="rounded-page"\]\)\s*\{([^{}]*)\{([^{}]*)\}/.exec(baseCss);
    expect(rule?.[1]?.split(",").map((selector) => selector.trim())).toEqual(["&", "&::before", "&::after"]);
    expect(rule?.[2]?.trim()).toBe("corner-shape: var(--surface-corner-shape);");
  });

  describe("superellipse rule in the cascade", () => {
    const baseCss = readFileSync(resolve(__dirname, "../../../styles/base.css"), "utf8");
    const selector = /:where\(\s*\[class\*="rounded-"\][^{}]*/.exec(baseCss)?.[0].trim() ?? "";
    let style: HTMLStyleElement;

    const cornerShape = (className: string, themeCss = "") => {
      style.textContent = `${selector} { corner-shape: superellipse(1.5); }\n${themeCss}`;
      const { container } = render(
        <div className="theme-dark">
          <div className={className} data-mc="comment" data-author-type="agent" />
        </div>,
      );
      return getComputedStyle(container.querySelector("[data-mc]")!).getPropertyValue("corner-shape");
    };

    beforeEach(() => {
      style = document.head.appendChild(document.createElement("style"));
    });
    afterEach(() => style.remove());

    it("skips the window-sized page frame", () => {
      expect(cornerShape("overflow-hidden rounded-card")).toBe("superellipse(1.5)");
      expect(cornerShape("overflow-hidden rounded-page")).toBe("");
      expect(cornerShape("overflow-hidden md:rounded-page")).toBe("");
    });

    it("lets a theme override a surface at the specificity docs/theming.md describes", () => {
      const themeCss = '.theme-dark [data-mc="comment"][data-author-type="agent"] { corner-shape: round; }';
      expect(cornerShape("overflow-hidden rounded-card", themeCss)).toBe("round");
    });
  });
});
