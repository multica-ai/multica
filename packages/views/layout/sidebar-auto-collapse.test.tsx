import { useLayoutEffect, useRef } from "react";
import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../test/i18n";

// A width-driven `matchMedia`: the provider watches the `md`–`lg` band and
// `useIsCompact` watches `max-width: 767px`, so both have to answer against
// the same viewport and both have to be notified when it changes.
type Listener = (e: MediaQueryListEvent) => void;

let width = 1440;
const queries = new Set<{ query: string; listeners: Set<Listener> }>();
const realMatchMedia = window.matchMedia;

function evaluate(query: string, viewport: number) {
  const min = /min-width:\s*(\d+)px/.exec(query);
  const max = /max-width:\s*(\d+)px/.exec(query);
  if (min && viewport < Number(min[1])) return false;
  if (max && viewport > Number(max[1])) return false;
  return true;
}

function setWidth(next: number) {
  width = next;
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    value: next,
    writable: true,
  });
  act(() => {
    for (const entry of queries) {
      const event = { matches: evaluate(entry.query, next) } as MediaQueryListEvent;
      for (const listener of entry.listeners) listener(event);
    }
  });
}

function Probe() {
  const { state, isCompact, toggleSidebar } = useSidebar();
  return (
    <button type="button" data-testid="state" data-compact={isCompact} onClick={toggleSidebar}>
      {state}
    </button>
  );
}

function state() {
  return screen.getByTestId("state").textContent;
}

describe("sidebar auto-collapse between md and lg", () => {
  beforeEach(() => {
    queries.clear();
    window.matchMedia = ((query: string) => {
      const entry = { query, listeners: new Set<Listener>() };
      queries.add(entry);
      return {
        get matches() {
          return evaluate(query, width);
        },
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: (_: string, listener: Listener) =>
          entry.listeners.add(listener),
        removeEventListener: (_: string, listener: Listener) =>
          entry.listeners.delete(listener),
        dispatchEvent: () => false,
      } as unknown as MediaQueryList;
    }) as typeof window.matchMedia;
    setWidth(1440);
  });

  afterEach(() => {
    window.matchMedia = realMatchMedia;
  });

  it.each([
    [390, "expanded", true],
    [960, "collapsed", false],
    [1280, "expanded", false],
  ] as const)("uses the viewport and saved widths on the first commit at %i", (size, initial, compact) => {
    setWidth(size);
    const saved = { sidebar_width: "212", list_column_width: "420", docs_tree_width: "335", chat_list_width: "400" };
    for (const [key, value] of Object.entries(saved)) localStorage.setItem(key, value);
    const commits: unknown[] = [];
    function FirstPaint() {
      const { state, isCompact } = useSidebar();
      const ref = useRef<HTMLDivElement>(null);
      useLayoutEffect(() => {
        const wrapper = ref.current!.closest<HTMLElement>('[data-slot="sidebar-wrapper"]')!;
        const widths = Object.keys(saved).map((key) => wrapper.style.getPropertyValue(`--${key.replaceAll("_", "-")}`));
        commits.push([state, isCompact, ...widths]);
      });
      return <div ref={ref} />;
    }
    try {
      renderWithI18n(<SidebarProvider><FirstPaint /><Probe /></SidebarProvider>);
      expect(commits[0]).toEqual([initial, compact, "212px", "420px", "335px", "400px"]);
      setWidth(1440);
      expect(state()).toBe("expanded");
    } finally {
      for (const key of Object.keys(saved)) localStorage.removeItem(key);
    }
  });

  it("leaves the nav alone at desktop widths", () => {
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    expect(state()).toBe("expanded");
  });

  it("keeps the nav open in a laptop-sized window", () => {
    // The rail stays on screen beside the panel, so a window just under the
    // desktop default of 1280 has room for both.
    setWidth(1100);
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    expect(state()).toBe("expanded");
  });

  it("starts collapsed when the page opens inside the band", () => {
    setWidth(900);
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    expect(state()).toBe("collapsed");
  });

  it("collapses on the way in and restores on the way out", () => {
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    setWidth(900);
    expect(state()).toBe("collapsed");

    setWidth(1440);
    expect(state()).toBe("expanded");
  });

  it("keeps a manual re-open until the next crossing", () => {
    // Automating the crossings must not mean fighting the user inside the
    // band: once they bring the nav back it stays until the width changes
    // bands again.
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    setWidth(900);
    fireEvent.click(screen.getByTestId("state"));
    expect(state()).toBe("expanded");

    setWidth(1000);
    expect(state()).toBe("expanded");
  });

  it("docks the nav on a foldable's inner screen held sideways", () => {
    // 951px, iPhone Duo's inner screen in landscape: the nav is a column in
    // the page rather than a sheet, starts collapsed, and the trigger docks it.
    setWidth(951);
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    expect(screen.getByTestId("state")).toHaveAttribute("data-compact", "false");
    expect(state()).toBe("collapsed");

    fireEvent.click(screen.getByTestId("state"));
    expect(state()).toBe("expanded");
  });

  it("does not touch the collapsed state below the band", () => {
    // Under 768 the nav is a sheet, which has its own open state — the
    // in-flow state must be left where the user last put it.
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    setWidth(669);

    expect(screen.getByTestId("state")).toHaveAttribute("data-compact", "true");
    expect(state()).toBe("expanded");
  });

  it("never persists the open state, however it changed", () => {
    // The guard for the trap upstream shadcn sets: it writes a `sidebar_state`
    // cookie in `setOpen` and seeds `defaultOpen` from it server-side. Because
    // the auto-collapse above drives `setOpen(false)` from the viewport rather
    // than from the user, wiring that pair back up would carry a collapse
    // nobody asked for out of this band and into the next session on a wider
    // display. Asserted for both paths — a real toggle and a crossing — since
    // it is the crossing that makes persistence wrong here.
    renderWithI18n(
      <SidebarProvider>
        <Probe />
      </SidebarProvider>,
    );

    fireEvent.click(screen.getByTestId("state"));
    expect(document.cookie).not.toContain("sidebar_state");

    setWidth(900);
    expect(state()).toBe("collapsed");
    expect(document.cookie).not.toContain("sidebar_state");
  });
});
