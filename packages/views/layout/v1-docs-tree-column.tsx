"use client";

import { DocTree } from "../docs/components/doc-tree";
import { useV1DocsTreeVisible } from "./app-shell-context";
import { ListColumn } from "./list-column";
import { CollapsedNavTrigger } from "./page-header";

export { useV1DocsTreeVisible };

/**
 * Restores the existing `DocTree` (drag-and-drop reordering, folder CRUD,
 * private/workspace sections, sort controls) as an in-page column on `/docs*`
 * routes while `multica_v1` replaces `SpacePanel`.
 */
export function V1DocsTreeColumn() {
  const visible = useV1DocsTreeVisible();
  if (!visible) return null;
  return (
    <ListColumn
      width="docs"
      onToggle={null}
      className="hidden min-[901px]:flex"
    >
      <DocTree leading={<CollapsedNavTrigger />} />
    </ListColumn>
  );
}
