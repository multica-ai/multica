import type { DocFolder, DocSummary } from "../types";

export type DocTreeSort = "manual" | "name" | "updated" | "created";

/** Natural, case-insensitive title comparator shared across sidebar, home, and move picker. */
export function compareDocTitles(a: string, b: string): number {
  return a.localeCompare(b, undefined, {
    sensitivity: "base",
    numeric: true,
  });
}

interface SortableDocNode {
  id: string;
  title: string;
  position?: number | null;
  createdAt?: string;
  updatedAt?: string;
}

function compareTimestampDesc(a: string | undefined, b: string | undefined): number {
  const ta = a ? Date.parse(a) : Number.NaN;
  const tb = b ? Date.parse(b) : Number.NaN;
  const va = Number.isFinite(ta) ? ta : 0;
  const vb = Number.isFinite(tb) ? tb : 0;
  return vb - va;
}

function compareManualPosition(a: SortableDocNode, b: SortableDocNode): number {
  const pa = a.position ?? null;
  const pb = b.position ?? null;
  if (pa !== null && pb !== null) {
    if (pa !== pb) return pa - pb;
  } else if (pa !== null) {
    return -1;
  } else if (pb !== null) {
    return 1;
  }
  const byTitle = compareDocTitles(a.title, b.title);
  if (byTitle !== 0) return byTitle;
  return (a.createdAt ?? "").localeCompare(b.createdAt ?? "");
}

/**
 * Sorts sibling folders or docs under one parent.
 * - `manual`: team-shared server `position` ascending (unpositioned rows follow in natural title order).
 * - `name`: natural case-insensitive title order.
 * - `updated`: newest activity first (uses `updatedAtById` override when provided, e.g. latest descendant edit for a folder).
 * - `created`: newest created first.
 */
export function sortDocNodes<T extends SortableDocNode>(
  items: readonly T[],
  sort: DocTreeSort = "manual",
  updatedAtById?: ReadonlyMap<string, string>,
): T[] {
  return [...items].sort((a, b) => {
    if (sort === "manual") return compareManualPosition(a, b);
    if (sort === "name") {
      const byTitle = compareDocTitles(a.title, b.title);
      return byTitle !== 0 ? byTitle : (a.createdAt ?? "").localeCompare(b.createdAt ?? "");
    }
    if (sort === "updated") {
      const diff = compareTimestampDesc(
        updatedAtById?.get(a.id) ?? a.updatedAt,
        updatedAtById?.get(b.id) ?? b.updatedAt,
      );
      return diff !== 0 ? diff : compareDocTitles(a.title, b.title);
    }
    const diff = compareTimestampDesc(a.createdAt, b.createdAt);
    return diff !== 0 ? diff : compareDocTitles(a.title, b.title);
  });
}

/**
 * Computes recursive doc counts and latest updated timestamps for every folder,
 * resilient to cyclic parent chains.
 */
export function computeFolderStats(
  folders: readonly Pick<DocFolder, "id" | "parentId" | "updatedAt">[],
  docs: readonly Pick<DocSummary, "folderId" | "updatedAt">[],
): { docCounts: Map<string, number>; latestUpdated: Map<string, string> } {
  const childFolders = new Map<string, string[]>();
  const latestUpdated = new Map<string, string>();
  const directCounts = new Map<string, number>();

  for (const f of folders) {
    if (f.parentId) {
      const list = childFolders.get(f.parentId);
      if (list) list.push(f.id);
      else childFolders.set(f.parentId, [f.id]);
    }
    if (f.updatedAt) latestUpdated.set(f.id, f.updatedAt);
  }
  for (const d of docs) {
    if (!d.folderId) continue;
    directCounts.set(d.folderId, (directCounts.get(d.folderId) ?? 0) + 1);
    const prev = latestUpdated.get(d.folderId);
    if (d.updatedAt && (!prev || Date.parse(d.updatedAt) > Date.parse(prev))) {
      latestUpdated.set(d.folderId, d.updatedAt);
    }
  }

  const docCounts = new Map<string, number>();
  const resolvedUpdated = new Map<string, string>();

  const visit = (id: string, visiting: Set<string>): { count: number; updated: string } => {
    const cached = docCounts.get(id);
    if (cached !== undefined) {
      return { count: cached, updated: resolvedUpdated.get(id) ?? "" };
    }
    if (visiting.has(id)) return { count: 0, updated: "" };
    visiting.add(id);
    let count = directCounts.get(id) ?? 0;
    let updated = latestUpdated.get(id) ?? "";
    for (const childId of childFolders.get(id) ?? []) {
      const child = visit(childId, visiting);
      count += child.count;
      if (child.updated && (!updated || Date.parse(child.updated) > Date.parse(updated))) {
        updated = child.updated;
      }
    }
    visiting.delete(id);
    docCounts.set(id, count);
    if (updated) resolvedUpdated.set(id, updated);
    return { count, updated };
  };

  for (const f of folders) {
    visit(f.id, new Set());
  }

  return { docCounts, latestUpdated: resolvedUpdated };
}

/** Folders from the root down to `folderId` (inclusive). */
export function folderAncestry(
  folders: readonly DocFolder[],
  folderId: string | null,
): DocFolder[] {
  const byId = new Map(folders.map((f) => [f.id, f]));
  const chain: DocFolder[] = [];
  let cur = folderId ? byId.get(folderId) : undefined;
  while (cur && chain.length <= folders.length) {
    chain.unshift(cur);
    cur = cur.parentId ? byId.get(cur.parentId) : undefined;
  }
  return chain;
}

/** Whether `folderId` may move under `parentId` without becoming its own ancestor. */
export function canMoveFolder(
  folders: readonly DocFolder[],
  folderId: string,
  parentId: string | null,
): boolean {
  if (parentId === null) return true;
  return !folderAncestry(folders, parentId).some((f) => f.id === folderId);
}
