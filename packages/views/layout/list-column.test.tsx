import { act, fireEvent, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../test/i18n";
import { AppShellProvider, useAppShell } from "./app-shell-context";
import { ListColumn } from "./list-column";

vi.mock("../navigation", () => ({
  useNavigation: () => ({ pathname: "/acme/chat" }),
}));

let shell: ReturnType<typeof useAppShell> = null;
function Reader() {
  shell = useAppShell();
  return null;
}

/** No stored width: the theme's, or 280px when it sets none. */
const UNSTORED_SIDEBAR_WIDTH = "clamp(200px, var(--sidebar-panel-width, 280px), 320px)";

describe("ListColumn", () => {
  it("collapses the list column from its edge, like the space panel", () => {
    const { container } = renderWithI18n(
      <SidebarProvider>
        <AppShellProvider>
          <Reader />
          <ListColumn>list</ListColumn>
        </AppShellProvider>
      </SidebarProvider>,
    );

    expect(container.querySelector("[data-slot='list-column']")).toHaveClass(
      "w-(--sidebar-width)",
      "bg-sidebar",
    );
    expect(container.querySelector("[data-slot='list-column']")).toHaveAttribute(
      "data-mc",
      "sidebar",
    );
    expect(container.querySelector("[data-slot='list-column']")?.firstElementChild).not.toHaveClass(
      "bg-sidebar",
    );
    fireEvent.click(container.querySelector("[data-slot='space-panel-resize']")!);
    expect(shell?.listCollapsed).toBe(true);
  });

  it("sizes a list column by its own width and commits drags there", () => {
    localStorage.clear();
    const { container } = renderWithI18n(
      <SidebarProvider>
        <AppShellProvider>
          <ListColumn width="list">list</ListColumn>
        </AppShellProvider>
      </SidebarProvider>,
    );
    const wrapper = container.querySelector<HTMLElement>("[data-slot='sidebar-wrapper']")!;
    const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
    expect(column).toHaveClass("w-[min(var(--list-column-width),40vw)]");
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("320px");

    const handle = container.querySelector<HTMLElement>("[data-slot='space-panel-resize']")!;
    vi.spyOn(column, "getBoundingClientRect").mockReturnValue({ width: 320 } as DOMRect);
    fireEvent.pointerDown(handle, { button: 0, isPrimary: true, pointerId: 1, clientX: 320 });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 1, clientX: 700 }));
    });
    expect(column.style.getPropertyValue("--list-column-width")).toBe("480px");
    act(() => {
      document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 1, clientX: 700 }));
    });

    expect(localStorage.getItem("list_column_width")).toBe("480");
    expect(localStorage.getItem("sidebar_width")).toBeNull();
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("480px");
    expect(wrapper.style.getPropertyValue("--sidebar-width")).toBe(UNSTORED_SIDEBAR_WIDTH);
  });

  it("isolates docs tree and chat list resize state from the outer sidebar and inbox list widths", () => {
    localStorage.clear();
    const { container } = renderWithI18n(
      <SidebarProvider>
        <AppShellProvider>
          <ListColumn width="docs" onToggle={null}>docs</ListColumn>
          <ListColumn width="chat" onToggle={null}>chat</ListColumn>
        </AppShellProvider>
      </SidebarProvider>,
    );
    const wrapper = container.querySelector<HTMLElement>("[data-slot='sidebar-wrapper']")!;
    const [docsCol, chatCol] = Array.from(container.querySelectorAll<HTMLElement>("[data-slot='list-column']"));
    const [docsHandle, chatHandle] = Array.from(container.querySelectorAll<HTMLElement>("[data-slot='space-panel-resize']"));

    vi.spyOn(docsCol!, "getBoundingClientRect").mockReturnValue({ width: 248 } as DOMRect);
    fireEvent.pointerDown(docsHandle!, { button: 0, isPrimary: true, pointerId: 2, clientX: 248 });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 2, clientX: 340 }));
    });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 2, clientX: 340 }));
    });
    expect(localStorage.getItem("docs_tree_width")).toBe("340");
    expect(localStorage.getItem("sidebar_width")).toBeNull();
    expect(localStorage.getItem("list_column_width")).toBeNull();
    expect(wrapper.style.getPropertyValue("--docs-tree-width")).toBe("340px");
    expect(wrapper.style.getPropertyValue("--sidebar-width")).toBe(UNSTORED_SIDEBAR_WIDTH);

    vi.spyOn(chatCol!, "getBoundingClientRect").mockReturnValue({ width: 320 } as DOMRect);
    fireEvent.pointerDown(chatHandle!, { button: 0, isPrimary: true, pointerId: 3, clientX: 320 });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 3, clientX: 410 }));
    });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 3, clientX: 410 }));
    });
    expect(localStorage.getItem("chat_list_width")).toBe("410");
    expect(localStorage.getItem("list_column_width")).toBeNull();
    expect(localStorage.getItem("docs_tree_width")).toBe("340");
    expect(wrapper.style.getPropertyValue("--chat-list-width")).toBe("410px");
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("320px");
    localStorage.clear();
  });

  it("restores a stored list width within its bounds", () => {
    localStorage.setItem("list_column_width", "900");
    const { container } = renderWithI18n(
      <SidebarProvider>
        <ListColumn width="list">list</ListColumn>
      </SidebarProvider>,
    );
    const wrapper = container.querySelector<HTMLElement>("[data-slot='sidebar-wrapper']")!;
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("480px");
    localStorage.clear();
  });

  it("renders without a resize edge outside the shell", () => {
    const { container } = renderWithI18n(<ListColumn>list</ListColumn>);
    expect(container.querySelector("[data-slot='space-panel-resize']")).toBeNull();
  });

  // Collapsing animates the width rather than unmounting, like the space panel.
  it("stays mounted and inert while collapsed", () => {
    const { container } = renderWithI18n(<ListColumn collapsed>list</ListColumn>);
    const column = container.querySelector("[data-slot='list-column']");
    expect(column).toHaveAttribute("data-state", "collapsed");
    expect(column).toHaveAttribute("inert");
    expect(column).toHaveClass("w-0", "transition-[width]");
    expect(column).toHaveTextContent("list");
  });

  it("floats over the page while its rail item is hovered, then tucks back", () => {
    vi.useFakeTimers();
    try {
      const { container } = renderWithI18n(
        <SidebarProvider>
          <AppShellProvider>
            <Reader />
            <ListColumn collapsed>list</ListColumn>
          </AppShellProvider>
        </SidebarProvider>,
      );
      const column = container.querySelector("[data-slot='list-column']");
      act(() => shell!.requestPeek("chat"));
      act(() => vi.advanceTimersByTime(200));
      expect(column).not.toHaveAttribute("inert");
      expect(column).toHaveClass("w-0");
      expect(container.querySelector("[data-slot='list-column-peek']")).toHaveTextContent("list");

      act(() => shell!.closePeek());
      expect(column).toHaveAttribute("inert");
      expect(container.querySelector("[data-slot='list-column-peek']")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps the list visible while it collapses, so the edge clips it instead of a fade", async () => {
    const { container, rerender } = renderWithI18n(<ListColumn>list</ListColumn>);
    rerender(<ListColumn collapsed>list</ListColumn>);
    const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
    const inner = column.firstElementChild as HTMLElement;
    expect(column).toHaveClass("w-0", "overflow-hidden");
    // Motion applies instant transitions on its next frame.
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    expect(inner.style.opacity).toBe("1");
    expect(inner).not.toHaveClass("pointer-events-none");
  });

  it("keeps floating through the peek exit, then tucks back once it has slid out", async () => {
    // Real timers: Motion's frame loop has to run for the exit to finish.
    const { container } = renderWithI18n(
      <SidebarProvider>
        <AppShellProvider>
          <Reader />
          <ListColumn collapsed>list</ListColumn>
        </AppShellProvider>
      </SidebarProvider>,
    );
    const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
    const inner = column.firstElementChild as HTMLElement;
    act(() => shell!.requestPeek("chat"));
    await waitFor(() => expect(column).not.toHaveClass("overflow-hidden"));

    act(() => shell!.closePeek());
    // The same commit that ends the peek still floats the column.
    expect(column).not.toHaveClass("overflow-hidden");
    expect(inner).toHaveClass("pointer-events-none");

    await waitFor(() => expect(column).toHaveClass("overflow-hidden"));
    expect(inner).not.toHaveClass("pointer-events-none");
    await waitFor(() => expect(inner.style.opacity).toBe("1"));
  });

  it("tucks back at once under reduced motion", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    vi.useFakeTimers();
    try {
      const { container } = renderWithI18n(
        <SidebarProvider>
          <AppShellProvider>
            <Reader />
            <ListColumn collapsed>list</ListColumn>
          </AppShellProvider>
        </SidebarProvider>,
      );
      const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
      act(() => shell!.requestPeek("chat"));
      act(() => vi.advanceTimersByTime(200));
      act(() => shell!.closePeek());
      expect(column).toHaveClass("overflow-hidden");
      expect(column.firstElementChild).not.toHaveClass("pointer-events-none");
    } finally {
      vi.useRealTimers();
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
    }
  });
});
