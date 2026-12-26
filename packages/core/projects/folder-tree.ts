import { NO_PROJECT_ORDER_ID } from "../issues/sidebar-list";
import type { SidebarProjectSettings } from "../issues/stores/sidebar-tree-store";
import type { Project } from "../types";

/**
 * A project folder as the sidebar draws it. Folders come from an extension
 * (packages/ee); without one the sidebar has none.
 */
export interface SidebarFolder {
  id: string;
  name: string;
  /** The folder this one sits in; null at the top level. */
  parent_id: string | null;
}

/** A folder's key in the sidebar tree's expanded set, apart from list sources. */
export const projectFolderTreeKey = (folderId: string) => `folder:${folderId}`;

export type SidebarProjectItemRow<P extends Pick<Project, "id">> = { kind: "project"; id: string; project: P };

export interface SidebarFolderRow<P extends Pick<Project, "id">> {
  kind: "folder";
  id: string;
  folder: SidebarFolder;
  /** Subfolders and projects, in display order. */
  children: SidebarFolderChild<P>[];
}

export type SidebarFolderChild<P extends Pick<Project, "id">> = SidebarProjectItemRow<P> | SidebarFolderRow<P>;

export type SidebarProjectRow<P extends Pick<Project, "id">> = SidebarFolderChild<P> | { kind: "no_project"; id: string };

/**
 * Each folder's parent, null at the top level. A parent that is gone counts
 * as the top level, as does a folder on a cycle, so the tree always ends.
 */
export function folderParents(folders: readonly SidebarFolder[]): Map<string, string | null> {
  const raw = new Map(folders.map((folder) => [folder.id, folder.parent_id]));
  const known = (id: string | null | undefined): id is string => !!id && raw.has(id);
  const parents = new Map<string, string | null>();
  for (const folder of folders) {
    let cur = folder.parent_id;
    let cycle = false;
    for (let steps = 0; known(cur) && steps <= folders.length; steps++) {
      if (cur === folder.id) {
        cycle = true;
        break;
      }
      cur = raw.get(cur) ?? null;
    }
    parents.set(folder.id, !cycle && known(folder.parent_id) ? folder.parent_id : null);
  }
  return parents;
}

/** How deep each folder sits: 0 at the top level. */
export function folderDepths(folders: readonly SidebarFolder[]): Map<string, number> {
  const parents = folderParents(folders);
  const depths = new Map<string, number>();
  const depthOf = (id: string): number => {
    const known = depths.get(id);
    if (known !== undefined) return known;
    const parent = parents.get(id);
    const depth = parent ? depthOf(parent) + 1 : 0;
    depths.set(id, depth);
    return depth;
  };
  for (const folder of folders) depthOf(folder.id);
  return depths;
}

/** The folder and every folder inside it, at any depth. */
export function folderSubtree(folderId: string, folders: readonly SidebarFolder[]): Set<string> {
  const parents = folderParents(folders);
  const subtree = new Set([folderId]);
  for (const folder of folders) {
    const path: string[] = [];
    let cur: string | null = folder.id;
    while (cur && !subtree.has(cur)) {
      path.push(cur);
      cur = parents.get(cur) ?? null;
    }
    if (cur) for (const id of path) subtree.add(id);
  }
  return subtree;
}

/** The names from the top-level folder down to the folder, as "Year 1 / Math". */
export function folderPathName(folderId: string, folders: readonly SidebarFolder[]): string {
  const parents = folderParents(folders);
  const byId = new Map(folders.map((folder) => [folder.id, folder]));
  const names: string[] = [];
  for (let cur: string | null = folderId; cur && byId.has(cur); cur = parents.get(cur) ?? null) {
    names.unshift(byId.get(cur)!.name);
  }
  return names.join(" / ");
}

/**
 * Sorts one level of rows: by `manualOrder` when the order is manual, where a
 * row not in it yet goes first, unless it is a project, which goes after the
 * rows it lists. Otherwise the rows keep their order.
 */
function orderLevel<R extends { kind: string; id: string }>(
  rows: R[],
  settings: Pick<SidebarProjectSettings, "ordering">,
  manualOrder: readonly string[],
): R[] {
  if (settings.ordering !== "manual") return rows;
  const rank = new Map(manualOrder.map((id, i) => [id, i]));
  return rows
    .map((row, i) => ({
      row,
      key: rank.get(row.id) ?? (row.kind === "project" ? manualOrder.length + i : i - rows.length),
    }))
    .sort((a, b) => a.key - b.key)
    .map(({ row }) => row);
}

const byName = (a: SidebarFolder, b: SidebarFolder) => a.name.localeCompare(b.name);

function groupByParent<F extends SidebarFolder>(folders: readonly F[], parents: ReadonlyMap<string, string | null>) {
  const children = new Map<string | null, F[]>();
  for (const folder of folders) {
    const parent = parents.get(folder.id) ?? null;
    children.set(parent, [...(children.get(parent) ?? []), folder]);
  }
  return children;
}

/**
 * The sidebar's Projects tree: folders, with their subfolders and projects
 * under them, projects outside any folder, and "No project" when shown.
 * `shown` is already filtered and ordered by the section's settings, and each
 * level keeps its projects in that order. A folder none of the shown projects
 * sit in, at any depth, is left out, unless no project at all sits in it, so
 * a new folder can still be filled.
 *
 * On each level folders go first, by name, and "No project" before them at
 * the top, unless the order is manual: then every row takes its place in
 * `manualOrder` among its siblings, and a row not in it yet goes first,
 * before the projects it does not list.
 */
export function sidebarProjectRows<P extends Pick<Project, "id">>(
  shown: readonly P[],
  folders: readonly SidebarFolder[],
  folderOf: ReadonlyMap<string, string>,
  settings: Pick<SidebarProjectSettings, "ordering" | "showNoProject">,
  manualOrder: readonly string[],
): SidebarProjectRow<P>[] {
  const parents = folderParents(folders);
  const subfolders = groupByParent(folders, parents);
  const projectsIn = new Map<string | null, P[]>();
  for (const project of shown) {
    const folderId = folderOf.get(project.id);
    const key = folderId && parents.has(folderId) ? folderId : null;
    projectsIn.set(key, [...(projectsIn.get(key) ?? []), project]);
  }
  // A folder holds what its subfolders hold.
  const withAncestors = (ids: Iterable<string>) => {
    const out = new Set<string>();
    for (const id of ids) {
      for (let cur: string | null = id; cur && parents.has(cur) && !out.has(cur); cur = parents.get(cur) ?? null) {
        out.add(cur);
      }
    }
    return out;
  };
  const filled = withAncestors(folderOf.values());
  const holdsShown = withAncestors([...projectsIn.keys()].filter((id): id is string => id !== null));

  const level = (parent: string | null): SidebarFolderChild<P>[] => {
    const folderRows: SidebarFolderChild<P>[] = (subfolders.get(parent) ?? [])
      .filter((folder) => holdsShown.has(folder.id) || !filled.has(folder.id))
      .sort(byName)
      .map((folder) => ({ kind: "folder", id: folder.id, folder, children: level(folder.id) }));
    const projectRows = (projectsIn.get(parent) ?? []).map(
      (project): SidebarFolderChild<P> => ({ kind: "project", id: project.id, project }),
    );
    return parent === null ? [...folderRows, ...projectRows] : orderLevel([...folderRows, ...projectRows], settings, manualOrder);
  };

  return orderLevel<SidebarProjectRow<P>>(
    [...(settings.showNoProject ? [{ kind: "no_project" as const, id: NO_PROJECT_ORDER_ID }] : []), ...level(null)],
    settings,
    manualOrder,
  );
}

/**
 * Folders in the order `sidebarProjectRows` lists them, whichever projects
 * are shown, each followed by its subfolders, so a folder picker reads like
 * the sidebar.
 */
export function sidebarFolderOrder<F extends SidebarFolder>(
  folders: readonly F[],
  settings: Pick<SidebarProjectSettings, "ordering">,
  manualOrder: readonly string[],
): F[] {
  const subfolders = groupByParent(folders, folderParents(folders));
  const walk = (parent: string | null): F[] =>
    orderLevel(
      [...(subfolders.get(parent) ?? [])].sort(byName).map((folder) => ({ kind: "folder", id: folder.id, folder })),
      settings,
      manualOrder,
    ).flatMap(({ folder }) => [folder, ...walk(folder.id)]);
  return walk(null);
}

/** The rows' ids in display order, each folder followed by what it holds: the manual order to save. */
export function sidebarProjectRowIds(rows: readonly SidebarProjectRow<Pick<Project, "id">>[]): string[] {
  return rows.flatMap((row) => (row.kind === "folder" ? [row.id, ...sidebarProjectRowIds(row.children)] : [row.id]));
}
