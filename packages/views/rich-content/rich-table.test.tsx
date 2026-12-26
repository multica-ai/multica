import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const copyText = vi.hoisted(() => vi.fn(async () => true));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText }));

vi.mock("../issues/hooks", () => ({
  useResolveIssueIdentifier: () => null,
}));

vi.mock("../i18n", async () => {
  const editor: Record<string, Record<string, unknown>> = (await import("../locales/en/editor.json")).default;
  // Records the selected key path so plural keys resolve the way i18next does.
  const t = (select: (bundle: unknown) => unknown, values: Record<string, unknown> = {}) => {
    const path: string[] = [];
    const recorder: unknown = new Proxy({}, { get: (_, key: string) => (path.push(key), recorder) });
    select(recorder);
    const [section = "", key = ""] = path;
    const strings = editor[section] ?? {};
    const plural = values.count === 1 ? `${key}_one` : `${key}_other`;
    const template = String(strings[key] ?? strings[plural] ?? "");
    return template.replace(/\{\{(\w+)\}\}/g, (_, name: string) => String(values[name] ?? ""));
  };
  return { useT: () => ({ t }), useTimeAgo: () => "just now" };
});

vi.mock("@multica/core/api", () => ({
  api: { getAttachmentTextContent: vi.fn() },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
  useWorkspaceSlug: () => "acme",
}));

vi.mock("../editor/link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

import { RichContent } from "./rich-content";
import { RichTableFrame } from "./rich-table";
import type { RichTableModel } from "./rich-table-model";

const TABLE = [
  "Intro paragraph.",
  "",
  "| GitHub | Relation | Count |",
  "| --- | --- | --- |",
  "| #7738 harness switch | MUL-12 tracks it | 10 |",
  "| #4753 agent registry | see ==hot== | 9 |",
  "| #9250 PATH key | none | 100 |",
].join("\n");

// jsdom never lays out, so its observers never report. This one reports when
// told to, to every observer at once, as a browser does after layout.
const observers: [ResizeObserverCallback, Element[]][] = [];
class ReportingResizeObserver {
  targets: Element[] = [];
  constructor(callback: ResizeObserverCallback) {
    observers.push([callback, this.targets]);
  }
  observe(target: Element) {
    this.targets.push(target);
  }
  unobserve(target: Element) {
    this.targets.splice(this.targets.indexOf(target), 1);
  }
  disconnect() {
    this.targets.length = 0;
  }
}
function reportSizes() {
  act(() =>
    observers.forEach(([notify, targets]) =>
      notify(
        targets.map((target) => ({ target }) as ResizeObserverEntry),
        {} as ResizeObserver,
      ),
    ),
  );
}

// Renders, then lets the observers report the first layout.
function renderContent(content: string) {
  const view = render(<RichContent content={content} />);
  reportSizes();
  return view;
}

function renderTable() {
  const view = renderContent(TABLE);
  const table = view.container.querySelector("table");
  if (!table) throw new Error("table not rendered");
  return { ...view, table };
}

beforeEach(() => {
  observers.length = 0;
  vi.stubGlobal("ResizeObserver", ReportingResizeObserver);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.localStorage.clear();
  copyText.mockClear();
});

describe("RichTable", () => {
  it("keeps the browser's layout until a column is resized", () => {
    const { table } = renderTable();
    expect(table.closest(".tableWrapper")).not.toBeNull();
    expect(table).not.toHaveAttribute("data-column-widths");
    expect(table.querySelectorAll("colgroup col")).toHaveLength(0);
    expect(screen.queryByRole("button", { name: "Reset widths" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Row actions/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Column actions/ })).toBeNull();
  });

  it("skips max-content measurements when minimum column widths fit", () => {
    const measurements: string[] = [];
    const rect = vi
      .spyOn(HTMLTableCellElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLTableCellElement) {
        measurements.push(this.closest("table")?.style.width ?? "");
        return new DOMRect(0, 0, 100, 20);
      });
    const clientWidth = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(560);
    try {
      const { table } = renderTable();
      expect(measurements).toContain("min-content");
      expect(measurements).not.toContain("max-content");
      expect(table).not.toHaveAttribute("data-column-widths");
    } finally {
      rect.mockRestore();
      clientWidth.mockRestore();
    }
  });

  it("gives an overflowing table capped content widths without saving them", () => {
    const natural = { "max-content": [500, 260, 90], "min-content": [200, 330, 64] } as const;
    const rect = vi
      .spyOn(HTMLTableCellElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLTableCellElement) {
        const widths = natural[this.closest("table")?.style.width as keyof typeof natural];
        return { width: widths?.[this.cellIndex] ?? 0 } as DOMRect;
      });
    const clientWidth = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(560);
    try {
      const { table } = renderTable();
      const cols = Array.from(table.querySelectorAll<HTMLElement>("colgroup col"), (col) => col.style.width);
      // Content width up to 320px, never below a column's minimum.
      expect(cols).toEqual(["320px", "330px", "90px"]);
      expect(table).toHaveAttribute("data-column-widths");
      expect(table.closest(".rich-table")).not.toHaveAttribute("data-resized");
      expect(screen.queryByRole("button", { name: "Reset widths" })).toBeNull();
      expect(window.localStorage.getItem("multica:rich-table-widths")).toBeNull();
    } finally {
      rect.mockRestore();
      clientWidth.mockRestore();
    }
  });

  describe("on a width change", () => {
    const natural = { "max-content": [500, 260, 90], "min-content": [200, 330, 64] };
    let available = 800;
    let measured: string[][] = [];
    const restores: (() => void)[] = [];

    beforeEach(() => {
      available = 800;
      measured = [];
      natural["min-content"] = [200, 330, 64];
      // Records, at each measurement, how every table on the page is sized.
      const rect = vi
        .spyOn(HTMLTableCellElement.prototype, "getBoundingClientRect")
        .mockImplementation(function (this: HTMLTableCellElement) {
          const size = this.closest("table")?.style.width as keyof typeof natural;
          if (size in natural && this.cellIndex === 0) {
            measured.push(Array.from(document.querySelectorAll("table"), (table) => table.style.width));
          }
          return { width: natural[size]?.[this.cellIndex] ?? 0 } as DOMRect;
        });
      const clientWidth = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(() => available);
      restores.push(rect.mockRestore, clientWidth.mockRestore);
    });

    afterEach(() => {
      cleanup();
      restores.splice(0).forEach((restore) => restore());
    });

    const resizeTo = (width: number) => {
      available = width;
      reportSizes();
    };
    const cols = (table: HTMLTableElement) =>
      Array.from(table.querySelectorAll<HTMLElement>("colgroup col"), (col) => col.style.width);

    it("fits from the first measurement, without laying out again", () => {
      const { table } = renderTable();
      expect(measured).toEqual([["min-content"]]);
      expect(cols(table)).toEqual([]);

      // The columns stop fitting: content widths are read once, then kept.
      resizeTo(560);
      expect(measured).toEqual([["min-content"], ["max-content"]]);
      expect(cols(table)).toEqual(["320px", "330px", "90px"]);

      resizeTo(500);
      resizeTo(900);
      expect(cols(table)).toEqual([]);
      resizeTo(560);
      expect(cols(table)).toEqual(["320px", "330px", "90px"]);
      expect(measured).toHaveLength(2);
    });

    it("reads no layout while tables mount, then fits them in one pass", () => {
      available = 560;
      const reads = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect");
      restores.push(reads.mockRestore);
      const { container } = render(<RichContent content={[TABLE, TABLE.replace("Intro", "Outro")].join("\n\n")} />);
      // Mounting measured neither the columns nor the resize handles' edges.
      expect(measured).toEqual([]);
      expect(reads).not.toHaveBeenCalled();

      reportSizes();
      // Each content size is read with both tables already lifted to it.
      expect(measured).toEqual([
        ["min-content", "min-content"],
        ["min-content", "min-content"],
        ["max-content", "max-content"],
        ["max-content", "max-content"],
      ]);
      for (const table of container.querySelectorAll("table")) expect(cols(table)).toEqual(["320px", "330px", "90px"]);
      expect(reads).toHaveBeenCalled();
    });

    it("measures every table that starts to overflow in one pass", () => {
      const { container } = renderContent([TABLE, TABLE.replace("Intro", "Outro")].join("\n\n"));
      const tables = Array.from(container.querySelectorAll("table"));
      expect(tables).toHaveLength(2);
      measured = [];

      resizeTo(560);
      // Both tables were at max-content when the first one was read.
      expect(measured).toEqual([
        ["max-content", "max-content"],
        ["max-content", "max-content"],
      ]);
      for (const table of tables) expect(cols(table)).toEqual(["320px", "330px", "90px"]);
    });

    it("measures again once the cells' font changes", () => {
      available = 560;
      const { table } = renderTable();
      expect(cols(table)).toEqual(["320px", "330px", "90px"]);

      // A smaller font: the columns fit in the same space again.
      natural["min-content"] = [150, 250, 64];
      table.rows[0]!.cells[0]!.style.fontSize = "12px";
      resizeTo(500);
      expect(cols(table)).toEqual([]);
    });

    it("batches initial mounts in a microtask before ResizeObserver runs", async () => {
      available = 560;
      const reads = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect");
      restores.push(reads.mockRestore);
      const { container } = render(<RichContent content={[TABLE, TABLE.replace("Intro", "Outro")].join("\n\n")} />);
      expect(measured).toEqual([]);
      expect(reads).not.toHaveBeenCalled();

      await act(async () => {
        await Promise.resolve();
      });
      expect(measured).toEqual([
        ["min-content", "min-content"],
        ["min-content", "min-content"],
        ["max-content", "max-content"],
        ["max-content", "max-content"],
      ]);
      for (const table of container.querySelectorAll("table")) {
        expect(cols(table)).toEqual(["320px", "330px", "90px"]);
      }

      const measureCountBeforeObserver = measured.length;
      reportSizes();
      expect(measured).toHaveLength(measureCountBeforeObserver);
    });

    it("re-measures cleanly on remount when content metrics change", async () => {
      available = 560;
      const first = render(<RichContent content={TABLE} />);
      await act(async () => {
        await Promise.resolve();
      });
      const firstTable = first.container.querySelector("table")!;
      expect(cols(firstTable)).toEqual(["320px", "330px", "90px"]);
      first.unmount();

      // Simulate a narrower inline font (e.g. --font-mono switch) where the
      // table now fits within 560 px even though cell padding/size basis matches.
      natural["min-content"] = [120, 180, 64];
      measured = [];
      const remounted = render(<RichContent content={TABLE} />);
      await act(async () => {
        await Promise.resolve();
      });
      const remountedTable = remounted.container.querySelector("table")!;
      expect(measured).toEqual([["min-content"]]);
      expect(cols(remountedTable)).toEqual([]);
    });

    it("skips disconnected and empty tables during initial microtask and observer fits", async () => {
      available = 560;
      const disconnected = render(<RichContent content={TABLE} />);
      disconnected.unmount();
      await act(async () => {
        await Promise.resolve();
      });
      expect(measured).toEqual([]);

      const emptyModel: RichTableModel = {
        header: ["A", "B", "C"],
        rows: [],
        headerText: ["A", "B", "C"],
        rowText: [],
      };
      const frame = render(<RichTableFrame model={emptyModel} getMarkdown={() => ""} />);
      await act(async () => {
        await Promise.resolve();
      });
      reportSizes();
      const table = frame.container.querySelector("table")!;
      expect(measured).toEqual([]);
      expect(cols(table)).toEqual([]);

      frame.rerender(
        <RichTableFrame model={emptyModel} getMarkdown={() => ""}>
          <thead>
            <tr>
              <th>A</th>
              <th>B</th>
              <th>C</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>1</td>
              <td>2</td>
              <td>3</td>
            </tr>
          </tbody>
        </RichTableFrame>,
      );
      reportSizes();
      expect(measured).toEqual([["min-content"], ["max-content"]]);
      expect(cols(table)).toEqual(["320px", "330px", "90px"]);
    });
  });

  it("measures again for web fonts only while they are still loading", async () => {
    const rect = vi.spyOn(HTMLTableCellElement.prototype, "getBoundingClientRect").mockReturnValue({ width: 100 } as DOMRect);
    const clientWidth = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(560);
    const measures = async (status: FontFaceSet["status"]) => {
      let fontsLoaded!: () => void;
      const ready = new Promise<void>((resolve) => (fontsLoaded = resolve));
      Object.defineProperty(document, "fonts", { configurable: true, value: { status, ready } });
      rect.mockClear();
      const view = renderTable();
      const first = rect.mock.calls.length;
      fontsLoaded();
      await ready;
      await Promise.resolve();
      const total = rect.mock.calls.length;
      view.unmount();
      return { first, total };
    };
    try {
      const loaded = await measures("loaded");
      expect(loaded.first).toBeGreaterThan(0);
      expect(loaded.total).toBe(loaded.first);
      const loading = await measures("loading");
      expect(loading.total).toBeGreaterThan(loading.first);
    } finally {
      delete (document as { fonts?: unknown }).fonts;
      rect.mockRestore();
      clientWidth.mockRestore();
    }
  });

  it("persists layout widths when dragging in a zoomed preview", () => {
    const { table } = renderTable();
    const cols = (table: HTMLTableElement) => Array.from(table.querySelectorAll("col"), (col) => col.style.width);
    table.style.setProperty("--preview-doc-zoom", "2");
    const rect = vi.spyOn(HTMLTableCellElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 200, 60));
    try {
      const handle = screen.getByRole("separator", { name: "Resize Relation column" });
      fireEvent.pointerDown(handle, { clientX: 100, pointerId: 1 });
      fireEvent.pointerMove(window, { clientX: 148, pointerId: 1 });
      fireEvent.pointerUp(window, { pointerId: 1 });
      expect(cols(table)).toEqual(["100px", "124px", "100px"]);
      fireEvent.doubleClick(handle);
      expect(cols(table)).toEqual(["100px", "100px", "100px"]);
    } finally {
      rect.mockRestore();
    }
  });

  it.each([0.5, 1, 2, 3])("positions table actions in layout pixels at %sx", (zoom) => {
    const model = { header: ["Station"], headerText: ["Station"], rows: [], rowText: [] };
    const { container } = render(
      <RichTableFrame
        model={model}
        getMarkdown={() => ""}
        rowAction={() => <button>Row</button>}
        columnAction={() => <button>Column</button>}
      >
        <thead><tr><th>Station</th></tr></thead>
      </RichTableFrame>,
    );
    const table = container.querySelector("table")!;
    table.style.setProperty("--preview-doc-zoom", String(zoom));
    const cell = table.rows[0]!.cells[0]!;
    const rect = (x: number, y: number, w: number, h: number) =>
      new DOMRect(50 + x * zoom, 100 + y * zoom, w * zoom, h * zoom);
    table.closest(".rich-table")!.getBoundingClientRect = () => rect(0, 0, 200, 80);
    table.closest(".tableWrapper")!.getBoundingClientRect = () => rect(40, 10, 160, 70);
    table.rows[0]!.getBoundingClientRect = () => rect(40, 10, 180, 40);
    cell.getBoundingClientRect = () => rect(40, 10, 180, 40);
    fireEvent.pointerMove(cell);
    expect(screen.getByText("Row").parentElement).toHaveStyle({ left: "12px", top: "30px" });
    expect(screen.getByText("Column").parentElement).toHaveStyle({ left: "172px", top: "14px" });
  });

  it("resizes a column from the keyboard, persists it, and resets", async () => {
    const { table, unmount } = renderTable();
    const handle = screen.getByRole("separator", { name: "Resize Relation column" });

    fireEvent.keyDown(handle, { key: "ArrowRight", shiftKey: true });

    expect(table).toHaveAttribute("data-column-widths");
    expect(table.querySelectorAll("colgroup col")).toHaveLength(3);
    expect(window.localStorage.getItem("multica:rich-table-widths")).toContain("widths");

    // Widths belong to the table's content, so a fresh mount restores them.
    unmount();
    const remounted = renderTable();
    expect(remounted.table).toHaveAttribute("data-column-widths");

    await userEvent.click(screen.getByRole("button", { name: "Reset widths" }));
    expect(remounted.table).not.toHaveAttribute("data-column-widths");
    expect(remounted.table.querySelectorAll("colgroup col")).toHaveLength(0);
    expect(window.localStorage.getItem("multica:rich-table-widths")).toBe("{}");
  });

  it("keeps a handle's height after a click, so a double-click lands", () => {
    renderTable();
    const handle = screen.getByRole("separator", { name: "Resize Relation column" });
    handle.style.height = "38px";
    fireEvent.pointerDown(handle, { clientX: 100, pointerId: 1 });
    fireEvent.pointerUp(window, { clientX: 100, pointerId: 1 });
    expect(handle.style.height).toBe("38px");
  });

  it("copies the table as the author wrote it", async () => {
    renderTable();
    await userEvent.click(screen.getByRole("button", { name: "Copy as Markdown" }));
    expect(copyText).toHaveBeenCalledWith(
      [
        "| GitHub | Relation | Count |",
        "| --- | --- | --- |",
        "| #7738 harness switch | MUL-12 tracks it | 10 |",
        "| #4753 agent registry | see ==hot== | 9 |",
        "| #9250 PATH key | none | 100 |",
      ].join("\n"),
    );
  });

  it("clears copy feedback timers on repeated copies and unmount", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const { unmount } = renderTable();
      const button = screen.getByRole("button", { name: "Copy as Markdown" });
      const copy = () => act(async () => { fireEvent.click(button); });
      await copy();
      await copy();
      expect(vi.getTimerCount()).toBe(1);
      unmount();
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not start a copy feedback timer when copying finishes after unmount", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const { promise: pendingCopy, resolve: resolveCopy } = Promise.withResolvers<boolean>();
      copyText.mockReturnValueOnce(pendingCopy);
      const { unmount } = renderTable();
      fireEvent.click(screen.getByRole("button", { name: "Copy as Markdown" }));
      unmount();

      await act(async () => {
        resolveCopy(true);
        await pendingCopy;
      });

      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps copy feedback visible for two seconds after the latest copy", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      renderTable();
      const button = screen.getByRole("button", { name: "Copy as Markdown" });
      const icon = button.querySelector("[data-slot='copy-check-icon']");
      const copy = () => act(async () => { fireEvent.click(button); });

      await copy();
      act(() => vi.advanceTimersByTime(1000));
      await copy();
      act(() => vi.advanceTimersByTime(1000));
      expect(icon).toHaveAttribute("data-copied");

      act(() => vi.advanceTimersByTime(1000));
      expect(icon).not.toHaveAttribute("data-copied");
    } finally {
      vi.useRealTimers();
    }
  });

  it("copies code, explicit links and quoted tables unchanged", async () => {
    const table = [
      "| Code | Link |",
      "| --- | --- |",
      "| `<mark>hello</mark>` and `[a](b)` | [https://x.com](https://x.com) |",
    ];
    render(<RichContent content={["Quoted:", "", ...table.map((line) => `> ${line}`)].join("\n")} />);
    await userEvent.click(screen.getByRole("button", { name: "Copy as Markdown" }));
    expect(copyText).toHaveBeenCalledWith(table.join("\n"));
  });

  it("expands into a sortable, filterable view of the same cells", async () => {
    renderTable();
    await userEvent.click(screen.getByRole("button", { name: "Expand table" }));

    const dialog = await screen.findByRole("dialog");
    const bodyRows = () =>
      within(dialog)
        .getAllByRole("row")
        .slice(1)
        .map((row) => within(row).getAllByRole("cell").map((cell) => cell.textContent));

    expect(bodyRows()).toEqual([
      ["1", "#7738 harness switch", "MUL-12 tracks it", "10"],
      ["2", "#4753 agent registry", "see hot", "9"],
      ["3", "#9250 PATH key", "none", "100"],
    ]);
    // Inline Markdown keeps its renderer inside the dialog.
    expect(within(dialog).getByText("hot").tagName).toBe("MARK");

    // Numbers sort as numbers; row numbers keep the source position.
    await userEvent.click(within(dialog).getByRole("button", { name: "Count" }));
    expect(bodyRows().map((row) => row[0])).toEqual(["2", "1", "3"]);

    await userEvent.type(within(dialog).getByRole("searchbox", { name: "Filter rows" }), "path");
    expect(bodyRows()).toEqual([["3", "#9250 PATH key", "none", "100"]]);

    await userEvent.click(within(dialog).getByRole("button", { name: "Copy as CSV" }));
    expect(copyText).toHaveBeenCalledWith(
      "GitHub,Relation,Count\n#7738 harness switch,MUL-12 tracks it,10\n#4753 agent registry,see hot,9\n#9250 PATH key,none,100",
    );

    await userEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});
