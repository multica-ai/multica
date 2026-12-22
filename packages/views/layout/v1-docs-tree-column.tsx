"use client";

import { paths, useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { DocTree } from "../docs/components/doc-tree";
import { useNavigation } from "../navigation";
import { useAppShell } from "./app-shell-context";
import { ListColumn } from "./list-column";
import { CollapsedNavTrigger } from "./page-header";
import { isPathWithin } from "./panel-nav";

/**
 * True when the Multica 1.0 shell is showing the docked Docs tree column
 * beside the current Docs page (`> 900px`, non-guest, on `/docs*`).
 * Reads the nullable workspace slug so it never throws while a desktop
 * window boots or after the last workspace is deleted.
 */
export function useV1DocsTreeVisible(): boolean {
  const shell = useAppShell();
  const { isCompact } = useSidebar();
  const slug = useWorkspaceSlug();
  const { pathname } = useNavigation();
  const guest = useIsGuest(useCurrentWorkspace()?.id);
  if (!shell?.v1Enabled || guest || isCompact || !slug) return false;
  return isPathWithin(pathname, paths.workspace(slug).docs());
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
      width="docs"
      onToggle={null}
      className="hidden min-[901px]:flex"
    >
      <DocTree leading={<CollapsedNavTrigger />} />
    </ListColumn>
  );
}
