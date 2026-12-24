// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  canMoveFolder,
  computeFolderStats,
  folderAncestry,
  sortDocNodes,
} from "./tree";
import type { DocFolder, DocSummary } from "../types";

const folder = (
  id: string,
  parentId: string | null,
  extra: Partial<DocFolder> = {},
): DocFolder => ({
  id,
  parentId,
  title: id,
  position: null,
  workspaceId: "ws",
  visibility: "workspace",
  ownerId: null,
  createdByType: "member",
  createdById: "m",
  createdAt: "2026-01-01T00:00:00Z",
  updatedAt: "2026-01-01T00:00:00Z",
  ...extra,
});

const doc = (
  id: string,
  folderId: string | null,
  extra: Partial<DocSummary> = {},
): DocSummary => ({
  id,
  folderId,
  title: id,
  position: null,
  workspaceId: "ws",
  revision: 1,
  versionCount: 1,
  visibility: "workspace",
  ownerId: null,
  createdByType: "member",
  createdById: "m",
  updatedByType: "member",
  updatedById: "m",
  createdAt: "2026-01-01T00:00:00Z",
  updatedAt: "2026-01-01T00:00:00Z",
  ...extra,
});

describe("doc folder moves", () => {
  const folders = [folder("a", null), folder("b", "a"), folder("c", "b")];
  it("rejects self and descendants, permits root and ancestors", () => {
    expect(canMoveFolder(folders, "a", "a")).toBe(false);
    expect(canMoveFolder(folders, "a", "c")).toBe(false);
    expect(canMoveFolder(folders, "c", "a")).toBe(true);
    expect(canMoveFolder(folders, "b", null)).toBe(true);
    expect(folderAncestry(folders, "c").map((f) => f.id)).toEqual([
      "a",
      "b",
      "c",
    ]);
  });
});

describe("sortDocNodes", () => {
  const items = [
    folder("n10", null, { title: "Guide 10", position: null, createdAt: "2026-01-03T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z" }),
    folder("n2", null, { title: "Guide 2", position: null, createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-05T00:00:00Z" }),
    folder("p1", null, { title: "Zeta", position: 1, createdAt: "2026-01-02T00:00:00Z", updatedAt: "2026-01-02T00:00:00Z" }),
    folder("p0", null, { title: "Omega", position: 0, createdAt: "2026-01-04T00:00:00Z", updatedAt: "2026-01-04T00:00:00Z" }),
  ];

  it("manual places positioned items first, then natural title order", () => {
    expect(sortDocNodes(items, "manual").map((i) => i.id)).toEqual([
      "p0",
      "p1",
      "n2",
      "n10",
    ]);
  });

  it("name sorts naturally regardless of position", () => {
    expect(sortDocNodes(items, "name").map((i) => i.id)).toEqual([
      "n2",
      "n10",
      "p0",
      "p1",
    ]);
  });

  it("updated sorts newest first and honors override map", () => {
    const override = new Map([["n10", "2026-02-01T00:00:00Z"]]);
    expect(sortDocNodes(items, "updated", override).map((i) => i.id)).toEqual([
      "n10",
      "n2",
      "p0",
      "p1",
    ]);
  });

  it("created sorts newest first", () => {
    expect(sortDocNodes(items, "created").map((i) => i.id)).toEqual([
      "p0",
      "n10",
      "p1",
      "n2",
    ]);
  });
});

describe("computeFolderStats", () => {
  it("rolls up recursive doc counts and latest updated timestamps safely", () => {
    const folders = [
      folder("root", null, { updatedAt: "2026-01-01T00:00:00Z" }),
      folder("sub", "root", { updatedAt: "2026-01-02T00:00:00Z" }),
      folder("empty", null, { updatedAt: "2026-01-03T00:00:00Z" }),
    ];
    const docs = [
      doc("d1", "root", { updatedAt: "2026-01-04T00:00:00Z" }),
      doc("d2", "sub", { updatedAt: "2026-01-09T00:00:00Z" }),
      doc("d3", "sub", { updatedAt: "2026-01-05T00:00:00Z" }),
    ];
    const { docCounts, latestUpdated } = computeFolderStats(folders, docs);
    expect(docCounts.get("root")).toBe(3);
    expect(docCounts.get("sub")).toBe(2);
    expect(docCounts.get("empty")).toBe(0);
    expect(latestUpdated.get("root")).toBe("2026-01-09T00:00:00Z");
    expect(latestUpdated.get("sub")).toBe("2026-01-09T00:00:00Z");
  });
});
