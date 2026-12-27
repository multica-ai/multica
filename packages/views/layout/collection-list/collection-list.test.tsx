import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  ScrollRestorationProvider,
  type ScrollRestorationAdapter,
} from "../../platform";
import { renderWithI18n } from "../../test/i18n";
import { CollectionList, type CollectionColumn, type CollectionGroup } from "./collection-list";

type Row = { id: string; name: string };

const columns: CollectionColumn<Row>[] = [
  { key: "name", header: "Name", cell: (row) => row.name },
];

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/agents",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => path,
};

function renderList({
  rowCount,
  adapter,
  scrollKey,
}: {
  rowCount: number;
  adapter: ScrollRestorationAdapter;
  scrollKey?: string;
}) {
  const rows = Array.from({ length: rowCount }, (_, i) => ({
    id: `row-${i}`,
    name: `Agent ${i}`,
  }));
  return renderWithI18n(
    <NavigationProvider value={navigation}>
      <ScrollRestorationProvider adapter={adapter}>
        <CollectionList
          label="Agents"
          columns={columns}
          rows={rows}
          getRowId={(row) => row.id}
          scrollKey={scrollKey}
        />
      </ScrollRestorationProvider>
    </NavigationProvider>,
  );
}

describe("CollectionList scroll restoration", () => {
  // jsdom has no Element.scrollTo, which the list's virtualizer calls on the
  // scroller when it attaches; without it that call would silently vanish.
  beforeEach(() => {
    HTMLElement.prototype.scrollTo = function (this: HTMLElement, options?: ScrollToOptions | number) {
      if (typeof options === "object" && options.top !== undefined) this.scrollTop = options.top;
    } as HTMLElement["scrollTo"];
  });
  afterEach(() => {
    delete (HTMLElement.prototype as Partial<HTMLElement>).scrollTo;
  });

  it("brings the list back to where it was scrolled when it mounts again", () => {
    const get = vi.fn((key: string) =>
      key === "collection" ? { top: 640, height: 2000 } : undefined,
    );
    renderList({ rowCount: 3, adapter: { get } });

    const grid = screen.getByRole("grid", { name: "Agents" });
    const scroller = grid.parentElement!;
    // Marked so the tab coordinator captures it on the way out …
    expect(scroller.getAttribute("data-tab-scroll-root")).toBe("collection");
    // … and given the saved offset back when it attaches.
    expect(scroller.scrollTop).toBe(640);
  });

  it("keys the offset by scrollKey when a route swaps between lists", () => {
    const get = vi.fn((key: string) =>
      key === "wakeups" ? { top: 320, height: 2000 } : undefined,
    );
    renderList({ rowCount: 3, adapter: { get }, scrollKey: "wakeups" });

    const scroller = screen.getByRole("grid", { name: "Agents" }).parentElement!;
    expect(scroller.getAttribute("data-tab-scroll-root")).toBe("wakeups");
    expect(scroller.scrollTop).toBe(320);
  });

  // Long lists virtualize, and the saved offset is assigned before the
  // virtualizer has measured the viewport (jsdom never gives it one). The rows
  // it has not windowed yet must already take up their height, or the browser
  // clamps the restored offset back to the top.
  it("spans every row of a long list before the viewport is measured", () => {
    renderList({ rowCount: 200, adapter: { get: () => undefined } });

    const grid = screen.getByRole("grid", { name: "Agents" });
    const spacers = grid.querySelectorAll<HTMLElement>(":scope > [aria-hidden]");
    const height = [...spacers].reduce(
      (sum, el) => sum + Number.parseFloat(el.style.height || "0"),
      0,
    );
    expect(height).toBe(200 * 36);
  });
});

const groupedItems: readonly CollectionGroup<Row>[] = [
  {
    key: "machines",
    label: "Machines",
    count: 2,
    rows: [
      { id: "m1", name: "MacBook Pro" },
      { id: "m2", name: "Linux Box" },
    ],
  },
  {
    key: "cloud",
    label: "Cloud services",
    count: 1,
    rows: [{ id: "c1", name: "Qoder Cloud Agents" }],
  },
];

describe("CollectionList collapsibleGroups", () => {
  afterEach(() => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
  });

  it("keeps group headers non-interactive when collapsibleGroups is omitted", () => {
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    expect(screen.getByText("Machines")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Machines/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Cloud services/ })).not.toBeInTheDocument();
  });

  it("starts expanded and toggles only the clicked group", async () => {
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          collapsibleGroups
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    const machinesBtn = screen.getByRole("button", { name: /Machines/ });
    const cloudBtn = screen.getByRole("button", { name: /Cloud services/ });
    expect(machinesBtn).toHaveAttribute("aria-expanded", "true");
    expect(cloudBtn).toHaveAttribute("aria-expanded", "true");
    expect(machinesBtn.getAttribute("aria-controls")).toMatch(/-group-machines$/);
    expect(machinesBtn.querySelector("svg")?.getAttribute("class")).toContain("rotate-90");
    expect(screen.getByText("MacBook Pro")).toBeInTheDocument();
    expect(screen.getByText("Qoder Cloud Agents")).toBeInTheDocument();

    fireEvent.click(machinesBtn);
    expect(machinesBtn).toHaveAttribute("aria-expanded", "false");
    expect(machinesBtn).not.toHaveAttribute("aria-controls");
    expect(machinesBtn.querySelector("svg")?.getAttribute("class")).not.toContain("rotate-90");
    await waitFor(() => expect(screen.queryByText("MacBook Pro")).not.toBeInTheDocument());
    expect(screen.queryByText("Linux Box")).not.toBeInTheDocument();
    expect(cloudBtn).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Qoder Cloud Agents")).toBeInTheDocument();

    fireEvent.click(machinesBtn);
    expect(machinesBtn).toHaveAttribute("aria-expanded", "true");
    expect(machinesBtn.getAttribute("aria-controls")).toMatch(/-group-machines$/);
    expect(await screen.findByText("MacBook Pro")).toBeInTheDocument();
    expect(screen.getByText("Linux Box")).toBeInTheDocument();
  });

  it("unmounts collapsed rows synchronously when reduced motion is enabled", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          collapsibleGroups
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    const machinesBtn = screen.getByRole("button", { name: /Machines/ });
    fireEvent.click(machinesBtn);
    expect(machinesBtn).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("MacBook Pro")).not.toBeInTheDocument();
    expect(screen.getByText("Qoder Cloud Agents")).toBeInTheDocument();
  });

  it("skips rows in collapsed groups during keyboard navigation", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          collapsibleGroups
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: /Machines/ }));
    const grid = screen.getByRole("grid", { name: "Grouped list" });
    fireEvent.keyDown(grid, { key: "ArrowDown" });
    const qoderRow = screen.getByText("Qoder Cloud Agents").closest("[role='row']");
    expect(qoderRow).toHaveAttribute("data-active", "true");
  });

  it("clears aria-activedescendant when collapsing the group containing the active row", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          collapsibleGroups
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    const grid = screen.getByRole("grid", { name: "Grouped list" });
    const machinesBtn = screen.getByRole("button", { name: /Machines/ });

    fireEvent.keyDown(grid, { key: "ArrowDown" });
    expect(grid.getAttribute("aria-activedescendant")).toMatch(/-row-m1$/);
    expect(screen.getByText("MacBook Pro").closest("[role='row']")).toHaveAttribute(
      "data-active",
      "true",
    );

    fireEvent.click(machinesBtn);
    expect(grid).not.toHaveAttribute("aria-activedescendant");

    fireEvent.keyDown(grid, { key: "ArrowDown" });
    const qoderRow = screen.getByText("Qoder Cloud Agents").closest("[role='row']");
    expect(qoderRow).toHaveAttribute("data-active", "true");
    expect(grid.getAttribute("aria-activedescendant")).toMatch(/-row-c1$/);

    // Focusing a toggle button clears the active row highlight so re-expanding
    // does not leave a stale active descendant while the button holds focus.
    fireEvent.focus(machinesBtn);
    expect(grid).not.toHaveAttribute("aria-activedescendant");
    fireEvent.click(machinesBtn);
    expect(grid).not.toHaveAttribute("aria-activedescendant");
  });

  it.each(["{ArrowDown}", "j"])(
    "moves focus from a group toggle to the grid on %s so Enter opens the row",
    async (key) => {
      const user = userEvent.setup();
      const onRowOpen = vi.fn();
      renderWithI18n(
        <NavigationProvider value={navigation}>
          <CollectionList
            label="Grouped list"
            columns={columns}
            groups={groupedItems}
            collapsibleGroups
            getRowId={(row) => row.id}
            onRowOpen={onRowOpen}
          />
        </NavigationProvider>,
      );

      const grid = screen.getByRole("grid", { name: "Grouped list" });
      const machinesBtn = screen.getByRole("button", { name: /Machines/ });
      await user.tab();
      await user.tab();
      expect(machinesBtn).toHaveFocus();

      await user.keyboard(key);
      expect(grid).toHaveFocus();
      expect(grid.getAttribute("aria-activedescendant")).toMatch(/-row-m1$/);

      await user.keyboard("{Enter}");
      expect(onRowOpen).toHaveBeenCalledExactlyOnceWith(groupedItems[0]!.rows[0]);
      expect(machinesBtn).toHaveAttribute("aria-expanded", "true");
    },
  );

  it("keeps focus on the group toggle when there is no visible row to move to", async () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    const user = userEvent.setup();
    renderWithI18n(
      <NavigationProvider value={navigation}>
        <CollectionList
          label="Grouped list"
          columns={columns}
          groups={groupedItems}
          collapsibleGroups
          getRowId={(row) => row.id}
        />
      </NavigationProvider>,
    );

    await user.click(screen.getByRole("button", { name: /Cloud services/ }));
    const machinesBtn = screen.getByRole("button", { name: /Machines/ });
    await user.click(machinesBtn);
    await user.keyboard("{ArrowDown}");
    expect(machinesBtn).toHaveFocus();

    await user.keyboard("{Enter}");
    expect(machinesBtn).toHaveAttribute("aria-expanded", "true");
    await user.keyboard(" ");
    expect(machinesBtn).toHaveAttribute("aria-expanded", "false");
  });
});
