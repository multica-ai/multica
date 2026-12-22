"use client";

import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { DocTree } from "../docs/components/doc-tree";
import { useNavigation } from "../navigation";
import { useAppShell } from "./app-shell-context";
import { ListColumn } from "./list-column";
import { isPathWithin } from "./panel-nav";

/**
 * True when the Multica 1.0 shell is showing the docked Docs tree column
 * beside the current Docs page (`> 900px`, non-guest, on `/docs*`).
 */
export function useV1DocsTreeVisible(): boolean {
  const shell = useAppShell();
  const { isCompact } = useSidebar();
  const p = useWorkspacePaths();
  const { pathname } = useNavigation();
  const guest = useIsGuest(useCurrentWorkspace()?.id);
  return Boolean(shell?.v1Enabled && !guest && !isCompact && isPathWithin(pathname, p.docs()));
}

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
      width="nav"
      onToggle={null}
      className="hidden min-[901px]:flex"
    >
      <DocTree />
    </ListColumn>
  );
}
