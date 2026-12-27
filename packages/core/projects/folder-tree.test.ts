import { describe, expect, it } from "vitest";
import { NO_PROJECT_ORDER_ID } from "../issues/sidebar-list";
import {
  folderDepths,
  folderParents,
  folderPathName,
  folderSubtree,
  sidebarFolderOrder,
  sidebarProjectRowIds,
  sidebarProjectRows,
  type SidebarFolder,
  type SidebarProjectRow,
} from "./folder-tree";

const folder = (id: string, name: string, parent_id: string | null = null): SidebarFolder => ({ id, name, parent_id });
const project = (id: string, folder_id: string | null = null) => ({ id, folder_id });
/** Where `projects` are filed, as an extension reports it. */
const filedIn = (projects: readonly { id: string; folder_id: string | null }[]) =>
  new Map(projects.flatMap((p) => (p.folder_id ? [[p.id, p.folder_id] as const] : [])));

const billing = folder("f-billing", "Billing");
const growth = folder("f-growth", "Growth");
const byName = { ordering: "name", showNoProject: false } as const;
const manual = { ordering: "manual", showNoProject: false } as const;

type Shape = string | [string, Shape[]];
const shape = (rows: readonly SidebarProjectRow<{ id: string }>[]): Shape[] =>
  rows.map((row) => (row.kind === "folder" ? [row.id, shape(row.children)] : row.id));

describe("sidebarProjectRows", () => {
  it("files shown projects under their folders, folders first by name", () => {
    const shown = [project("a"), project("b", "f-growth"), project("c", "f-billing"), project("d", "f-growth")];
    const rows = sidebarProjectRows(shown, [growth, billing], filedIn(shown), byName, []);
    expect(shape(rows)).toEqual([
      ["f-billing", ["c"]],
      ["f-growth", ["b", "d"]],
      "a",
    ]);
  });

  it("hides a folder the settings filter empties, but keeps one nothing is filed in", () => {
    const all = [project("a"), project("hidden", "f-billing")];
    const rows = sidebarProjectRows([project("a")], [billing, growth], filedIn(all), byName, []);
    expect(shape(rows)).toEqual([["f-growth", []], "a"]);
  });

  it("treats a project whose folder is gone as outside any folder", () => {
    const shown = [project("a", "deleted-folder")];
    expect(shape(sidebarProjectRows(shown, [], filedIn(shown), byName, []))).toEqual(["a"]);
  });

  it("puts No project first unless the manual order places it", () => {
    const shown = [project("a"), project("b", "f-billing")];
    const settings = { ordering: "name", showNoProject: true } as const;
    expect(shape(sidebarProjectRows(shown, [billing], filedIn(shown), settings, []))).toEqual([
      NO_PROJECT_ORDER_ID,
      ["f-billing", ["b"]],
      "a",
    ]);
    const placed = sidebarProjectRows(shown, [billing], filedIn(shown), { ...settings, ordering: "manual" }, [
      "a",
      "f-billing",
      "b",
      NO_PROJECT_ORDER_ID,
    ]);
    expect(shape(placed)).toEqual(["a", ["f-billing", ["b"]], NO_PROJECT_ORDER_ID]);
  });

  it("orders folders among projects by the manual order, new folders first", () => {
    const shown = [project("a"), project("b"), project("c", "f-billing")];
    const rows = sidebarProjectRows(shown, [billing, growth], filedIn(shown), manual, ["a", "f-billing", "c", "b"]);
    expect(shape(rows)).toEqual([["f-growth", []], "a", ["f-billing", ["c"]], "b"]);
  });
});

describe("sidebarProjectRows with subfolders", () => {
  const year1 = folder("y1", "Year 1");
  const math = folder("y1-math", "Math", "y1");
  const art = folder("y1-art", "Art", "y1");
  const ch1 = folder("y1-math-ch1", "Chapter 1", "y1-math");
  const nested = [ch1, math, year1, art];

  it("nests subfolders under their parent, before its projects", () => {
    const shown = [project("a"), project("b", "y1"), project("c", "y1-math-ch1"), project("d", "y1-math")];
    const rows = sidebarProjectRows(shown, nested, filedIn(shown), byName, []);
    expect(shape(rows)).toEqual([
      [
        "y1",
        [
          ["y1-art", []],
          ["y1-math", [["y1-math-ch1", ["c"]], "d"]],
          "b",
        ],
      ],
      "a",
    ]);
  });

  it("keeps a folder whose subfolder holds a shown project, and hides one the filter empties", () => {
    const all = [project("c", "y1-math-ch1"), project("hidden", "y1-art")];
    const rows = sidebarProjectRows([project("c", "y1-math-ch1")], nested, filedIn(all), byName, []);
    expect(shape(rows)).toEqual([["y1", [["y1-math", [["y1-math-ch1", ["c"]]]]]]]);
  });

  it("puts a folder whose parent is gone, or that sits on a cycle, at the top level", () => {
    const loopA = folder("loop-a", "Loop A", "loop-b");
    const loopB = folder("loop-b", "Loop B", "loop-a");
    const stray = folder("stray", "Stray", "deleted");
    const rows = sidebarProjectRows([], [loopA, loopB, stray], new Map(), byName, []);
    expect(shape(rows)).toEqual([
      ["loop-a", []],
      ["loop-b", []],
      ["stray", []],
    ]);
  });

  it("orders each level by the manual order", () => {
    const shown = [project("b", "y1"), project("d", "y1-math")];
    const rows = sidebarProjectRows(shown, nested, filedIn(shown), manual, ["y1", "b", "y1-math", "d", "y1-art"]);
    expect(shape(rows)).toEqual([["y1", ["b", ["y1-math", [["y1-math-ch1", []], "d"]], ["y1-art", []]]]]);
    expect(sidebarProjectRowIds(rows)).toEqual(["y1", "b", "y1-math", "y1-math-ch1", "d", "y1-art"]);
  });
});

describe("folder helpers", () => {
  const a = folder("a", "A");
  const b = folder("b", "B", "a");
  const c = folder("c", "C", "b");
  const d = folder("d", "D", "a");
  const folders = [c, d, a, b];

  it("resolves parents and depths", () => {
    expect(Object.fromEntries(folderParents(folders))).toEqual({ a: null, b: "a", c: "b", d: "a" });
    expect(Object.fromEntries(folderDepths(folders))).toEqual({ a: 0, b: 1, c: 2, d: 1 });
  });

  it("collects a folder's subtree", () => {
    expect([...folderSubtree("b", folders)].sort()).toEqual(["b", "c"]);
    expect([...folderSubtree("a", folders)].sort()).toEqual(["a", "b", "c", "d"]);
  });

  it("names a folder by its path", () => {
    expect(folderPathName("c", folders)).toBe("A / B / C");
    expect(folderPathName("a", folders)).toBe("A");
  });
});

describe("sidebarProjectRowIds", () => {
  it("lists each folder's projects right after it", () => {
    const shown = [project("a"), project("b", "f-billing"), project("c", "f-billing")];
    const rows = sidebarProjectRows(shown, [billing], filedIn(shown), manual, ["a", "f-billing"]);
    expect(sidebarProjectRowIds(rows)).toEqual(["a", "f-billing", "b", "c"]);
  });
});

describe("sidebarFolderOrder", () => {
  const sales = folder("f-sales", "Sales");

  it("lists folders in the sidebar's order", () => {
    const folders = [sales, growth, billing];
    const order = ["a", "f-sales", "b", "f-billing"];
    for (const settings of [byName, manual]) {
      const rows = sidebarProjectRows([], folders, new Map(), settings, order);
      expect(sidebarFolderOrder(folders, settings, order).map((f) => f.id)).toEqual(rows.map((row) => row.id));
    }
    expect(sidebarFolderOrder(folders, manual, order).map((f) => f.id)).toEqual(["f-growth", "f-sales", "f-billing"]);
  });

  it("lists each folder's subfolders right after it", () => {
    const folders = [folder("b2", "Inner", "b"), sales, folder("b1", "Another", "b"), folder("b", "Billing")];
    expect(sidebarFolderOrder(folders, byName, []).map((f) => f.id)).toEqual(["b", "b1", "b2", "f-sales"]);
  });
});
