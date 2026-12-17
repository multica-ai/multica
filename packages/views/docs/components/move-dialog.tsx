"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { BookOpen, Folder, Lock } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { cn } from "@multica/ui/lib/utils";
import {
  canMoveFolder,
  docTreeOptions,
  sortDocNodes,
  useMoveDoc,
  useMoveDocFolder,
} from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import type { DocFolder, DocVisibility } from "@multica/core/types";
import { useT } from "../../i18n";
import { useCanReclaimDoc } from "./use-can-delete-doc";

export type MoveTarget =
  | { kind: "doc"; id: string; title: string }
  | { kind: "folder"; id: string; title: string };

interface Destination {
  folderId: string | null;
  visibility: DocVisibility;
}

/** Folders in tree order with their depth, for a flat indented picker. */
function flattenFolders(
  folders: readonly DocFolder[],
): { folder: DocFolder; depth: number }[] {
  const ids = new Set(folders.map((f) => f.id));
  const byParent = new Map<string | null, DocFolder[]>();
  for (const f of folders) {
    const parent = f.parentId && ids.has(f.parentId) ? f.parentId : null;
    byParent.set(parent, [...(byParent.get(parent) ?? []), f]);
  }
  const out: { folder: DocFolder; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (parent: string | null, depth: number) => {
    const kids = sortDocNodes(byParent.get(parent) ?? [], "manual");
    for (const f of kids) {
      if (seen.has(f.id)) continue;
      seen.add(f.id);
      out.push({ folder: f, depth });
      walk(f.id, depth + 1);
    }
  };
  walk(null, 0);
  return out;
}

function sameDestination(a: Destination, b: Destination): boolean {
  return a.folderId === b.folderId && a.visibility === b.visibility;
}

export function MoveDialog({
  target,
  onOpenChange,
}: {
  target: MoveTarget | null;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("docs");
  const wsId = useWorkspaceId();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const moveDoc = useMoveDoc();
  const moveFolder = useMoveDocFolder();
  const canReclaim = useCanReclaimDoc();
  const [selected, setSelected] = useState<Destination | undefined>(undefined);

  const folders = useMemo(() => tree?.folders ?? [], [tree]);
  const workspaceRows = useMemo(
    () => flattenFolders(folders.filter((f) => f.visibility !== "private")),
    [folders],
  );
  const privateRows = useMemo(
    () => flattenFolders(folders.filter((f) => f.visibility === "private")),
    [folders],
  );

  const currentItem = useMemo(() => {
    if (!target || !tree) return null;
    return target.kind === "doc"
      ? (tree.docs.find((d) => d.id === target.id) ?? null)
      : (tree.folders.find((f) => f.id === target.id) ?? null);
  }, [target, tree]);

  const current: Destination = useMemo(() => {
    if (!currentItem || !target) {
      return { folderId: null, visibility: "workspace" };
    }
    const vis: DocVisibility =
      currentItem.visibility === "private" ? "private" : "workspace";
    const parentId =
      target.kind === "doc"
        ? (currentItem as { folderId: string | null }).folderId
        : (currentItem as { parentId: string | null }).parentId;
    return { folderId: parentId, visibility: vis };
  }, [currentItem, target]);

  const canMoveToPrivate =
    current.visibility === "private" ||
    (currentItem ? canReclaim(currentItem) : false);

  const allowed = (dest: Destination) => {
    if (!target) return true;
    if (dest.visibility === "private" && !canMoveToPrivate) return false;
    if (target.kind === "doc") return true;
    return (
      dest.folderId !== target.id &&
      canMoveFolder(folders, target.id, dest.folderId)
    );
  };

  const close = () => {
    setSelected(undefined);
    onOpenChange(false);
  };

  const choice = selected ?? current;
  const unchanged = selected === undefined || sameDestination(selected, current);
  const visibilityChanges = choice.visibility !== current.visibility;

  const submit = () => {
    if (!target || unchanged) return close();
    const moveFailedMessage = t(($) => $.errors.move);
    const onError = (error: unknown) =>
      toast.error(
        error instanceof Error && error.message ? error.message : moveFailedMessage,
      );
    const visibility = visibilityChanges ? choice.visibility : undefined;
    const request =
      target.kind === "doc"
        ? moveDoc.mutateAsync({
            id: target.id,
            folderId: choice.folderId,
            visibility,
          })
        : moveFolder.mutateAsync({
            id: target.id,
            parentId: choice.folderId,
            visibility,
          });
    close();
    void request.catch(onError);
  };

  const option = (
    dest: Destination,
    label: string,
    icon: React.ReactNode,
    depth = 0,
  ) => {
    const disabled = !allowed(dest);
    const isCurrent = sameDestination(dest, current);
    const isSelected = sameDestination(dest, choice);
    return (
      <button
        key={`${dest.visibility}:${dest.folderId ?? "root"}`}
        type="button"
        role="option"
        aria-selected={isSelected}
        disabled={disabled}
        onClick={() => setSelected(dest)}
        style={{ paddingLeft: 8 + depth * 16 }}
        className={cn(
          "flex h-8 w-full items-center gap-2 rounded-md pr-2 text-left text-body outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-40",
          isSelected
            ? "bg-surface-selected text-surface-selected-foreground"
            : "hover:bg-surface-hover",
        )}
      >
        <span className="shrink-0 text-muted-foreground [&_svg]:size-4">{icon}</span>
        <span className="min-w-0 flex-1 truncate">{label}</span>
        {isCurrent && (
          <span className="shrink-0 text-caption text-faint-foreground">
            {t(($) => $.move.current)}
          </span>
        )}
      </button>
    );
  };

  const confirmLabel = !visibilityChanges
    ? t(($) => $.move.confirm)
    : choice.visibility === "workspace"
      ? t(($) => $.move.confirm_publish)
      : t(($) => $.move.confirm_private);

  return (
    <Dialog
      open={!!target}
      onOpenChange={(open) => (open ? onOpenChange(true) : close())}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader className="min-w-0 pr-8">
          <DialogTitle className="min-w-0 truncate">
            {t(($) => $.move.title, { title: target?.title || t(($) => $.untitled) })}
          </DialogTitle>
        </DialogHeader>
        <div
          role="listbox"
          aria-label={t(($) => $.move.destination)}
          className="max-h-80 min-w-0 overflow-y-auto"
        >
          <p className="px-2 pt-1 pb-1 text-caption font-medium text-muted-foreground">
            {t(($) => $.tree.section_workspace)}
          </p>
          {option(
            { folderId: null, visibility: "workspace" },
            t(($) => $.move.workspace_root),
            <BookOpen />,
          )}
          {workspaceRows.map(({ folder, depth }) =>
            option(
              { folderId: folder.id, visibility: "workspace" },
              folder.title,
              <Folder />,
              depth + 1,
            ),
          )}

          {canMoveToPrivate && (
            <>
              <p className="mt-3 flex items-center gap-1 px-2 pt-1 pb-1 text-caption font-medium text-muted-foreground">
                <Lock className="size-3 text-faint-foreground" />
                <span>{t(($) => $.tree.section_private)}</span>
              </p>
              {option(
                { folderId: null, visibility: "private" },
                t(($) => $.move.private_root),
                <Lock />,
              )}
              {privateRows.map(({ folder, depth }) =>
                option(
                  { folderId: folder.id, visibility: "private" },
                  folder.title,
                  <Folder />,
                  depth + 1,
                ),
              )}
            </>
          )}
        </div>
        {visibilityChanges && (
          <p className="text-caption text-muted-foreground">
            {choice.visibility === "workspace"
              ? t(($) => $.move.hint_publish)
              : t(($) => $.move.hint_private)}
          </p>
        )}
        <DialogFooter>
          <Button variant="ghost" onClick={close}>
            {t(($) => $.actions.cancel)}
          </Button>
          <Button
            onClick={submit}
            disabled={unchanged || moveDoc.isPending || moveFolder.isPending}
          >
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
