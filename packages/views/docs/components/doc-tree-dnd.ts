import type { DocFolder, DocSummary, DocVisibility } from "@multica/core/types";

export type DocTreeItem =
  | { kind: "doc"; item: DocSummary }
  | { kind: "folder"; item: DocFolder };

export type DocDropIntent =
  | { kind: "into"; folderId: string | null; targetVisibility: DocVisibility }
  | {
      kind: "before";
      targetKind: "folder" | "doc";
      targetId: string;
      parentId: string | null;
      targetVisibility: DocVisibility;
    }
  | {
      kind: "after";
      targetKind: "folder" | "doc";
      targetId: string;
      parentId: string | null;
      targetVisibility: DocVisibility;
    };

export const DOC_WORKSPACE_ROOT_DROP_ID = "doc-tree:root:workspace";
export const DOC_PRIVATE_ROOT_DROP_ID = "doc-tree:root:private";
/** Alias kept for callers/tests targeting the workspace root drop zone. */
export const DOC_ROOT_DROP_ID = DOC_WORKSPACE_ROOT_DROP_ID;

export function docTreeItemId(item: DocTreeItem): string {
  return `${item.kind}:${item.item.id}`;
}

export function itemVisibility(item: Pick<DocSummary | DocFolder, "visibility">): DocVisibility {
  return item.visibility === "private" ? "private" : "workspace";
}

/** Folders a folder cannot move into: itself and everything beneath it. */
export function folderAndDescendants(
  folders: readonly Pick<DocFolder, "id" | "parentId">[],
  id: string,
): Set<string> {
  const blocked = new Set([id]);
  let grew = true;
  while (grew) {
    grew = false;
    for (const f of folders) {
      if (f.parentId && blocked.has(f.parentId) && !blocked.has(f.id)) {
        blocked.add(f.id);
        grew = true;
      }
    }
  }
  return blocked;
}

/** Where a dragged item may land as a child: a folder id, or `null` for the top level. */
export function canDropInto(
  dragged: DocTreeItem,
  destination: string | null,
  folders: readonly Pick<DocFolder, "id" | "parentId">[],
  targetVisibility?: DocVisibility,
): boolean {
  const sameScope =
    targetVisibility === undefined ||
    itemVisibility(dragged.item) === targetVisibility;
  if (dragged.kind === "doc") {
    return dragged.item.folderId !== destination || !sameScope;
  }
  if (dragged.item.parentId === destination && sameScope) return false;
  return destination === null || !folderAndDescendants(folders, dragged.item.id).has(destination);
}

/** Whether a dragged folder is allowed to sit as a sibling inside `parentId`. */
export function canPlaceInParent(
  dragged: DocTreeItem,
  parentId: string | null,
  folders: readonly Pick<DocFolder, "id" | "parentId">[],
): boolean {
  if (dragged.kind === "doc") return true;
  return parentId === null || !folderAndDescendants(folders, dragged.item.id).has(parentId);
}

/**
 * Resolves a pointer hover over a tree row (or a scope root drop zone) into a concrete drop intent:
 * - Cross-scope drops always resolve to `into` (folder or section root) so they go through
 *   the explicit visibility confirmation dialog rather than silent reordering.
 * - Same-scope folder over folder: top 25% → before, bottom 25% (when collapsed) → after, middle → into.
 * - Same-scope doc over folder: into that folder (unless already directly inside it).
 * - Same-scope doc over doc: top 50% → before, bottom 50% → after (within target doc's folder).
 * - Same-scope folder over doc: moves folder into target doc's folder.
 */
export function resolveDocDropIntent({
  dragged,
  overItem,
  overIsRoot,
  overRootVisibility = "workspace",
  pointerRatioY,
  overFolderExpanded,
  folders,
}: {
  dragged: DocTreeItem;
  overItem: DocTreeItem | null;
  overIsRoot: boolean;
  overRootVisibility?: DocVisibility;
  pointerRatioY: number;
  overFolderExpanded: boolean;
  folders: readonly Pick<DocFolder, "id" | "parentId">[];
}): DocDropIntent | null {
  if (overIsRoot) {
    return canDropInto(dragged, null, folders, overRootVisibility)
      ? { kind: "into", folderId: null, targetVisibility: overRootVisibility }
      : null;
  }
  if (!overItem) return null;
  if (overItem.kind === dragged.kind && overItem.item.id === dragged.item.id) return null;

  const draggedVis = itemVisibility(dragged.item);
  const targetVis = itemVisibility(overItem.item);
  const crossScope = draggedVis !== targetVis;

  if (overItem.kind === "folder") {
    const targetFolder = overItem.item;
    if (crossScope) {
      return canDropInto(dragged, targetFolder.id, folders, targetVis)
        ? { kind: "into", folderId: targetFolder.id, targetVisibility: targetVis }
        : null;
    }
    if (dragged.kind === "folder") {
      const blocked = folderAndDescendants(folders, dragged.item.id);
      if (blocked.has(targetFolder.id)) return null;
      if (pointerRatioY < 0.25 && canPlaceInParent(dragged, targetFolder.parentId, folders)) {
        return {
          kind: "before",
          targetKind: "folder",
          targetId: targetFolder.id,
          parentId: targetFolder.parentId,
          targetVisibility: targetVis,
        };
      }
      if (pointerRatioY > 0.75 && !overFolderExpanded && canPlaceInParent(dragged, targetFolder.parentId, folders)) {
        return {
          kind: "after",
          targetKind: "folder",
          targetId: targetFolder.id,
          parentId: targetFolder.parentId,
          targetVisibility: targetVis,
        };
      }
      if (canDropInto(dragged, targetFolder.id, folders, targetVis)) {
        return { kind: "into", folderId: targetFolder.id, targetVisibility: targetVis };
      }
      return null;
    }
    // Dragging a doc over a folder row always files into that folder.
    return canDropInto(dragged, targetFolder.id, folders, targetVis)
      ? { kind: "into", folderId: targetFolder.id, targetVisibility: targetVis }
      : null;
  }

  // overItem.kind === "doc"
  const targetDoc = overItem.item;
  if (crossScope) {
    return canDropInto(dragged, targetDoc.folderId, folders, targetVis)
      ? { kind: "into", folderId: targetDoc.folderId, targetVisibility: targetVis }
      : null;
  }
  if (dragged.kind === "doc") {
    return {
      kind: pointerRatioY < 0.5 ? "before" : "after",
      targetKind: "doc",
      targetId: targetDoc.id,
      parentId: targetDoc.folderId,
      targetVisibility: targetVis,
    };
  }
  // Dragging a folder onto a doc moves the folder into that doc's parent folder.
  return canDropInto(dragged, targetDoc.folderId, folders, targetVis)
    ? { kind: "into", folderId: targetDoc.folderId, targetVisibility: targetVis }
    : null;
}

/**
 * Computes the new ordered sibling IDs when inserting `draggedId` before or after `targetId`.
 * Returns `null` if the resulting order is identical to the current same-parent order.
 */
export function computeReorderedIds({
  currentSiblingIds,
  draggedId,
  sameParent,
  targetId,
  placement,
}: {
  currentSiblingIds: readonly string[];
  draggedId: string;
  sameParent: boolean;
  targetId: string;
  placement: "before" | "after";
}): string[] | null {
  const withoutDragged = currentSiblingIds.filter((id) => id !== draggedId);
  const targetIndex = withoutDragged.indexOf(targetId);
  if (targetIndex === -1) return null;
  const insertAt = placement === "before" ? targetIndex : targetIndex + 1;
  const next = [
    ...withoutDragged.slice(0, insertAt),
    draggedId,
    ...withoutDragged.slice(insertAt),
  ];
  if (
    sameParent &&
    next.length === currentSiblingIds.length &&
    next.every((id, i) => id === currentSiblingIds[i])
  ) {
    return null;
  }
  return next;
}
