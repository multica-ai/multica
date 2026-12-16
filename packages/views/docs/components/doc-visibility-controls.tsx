"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { BookOpen, Check, Folder, Globe, Lock } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { cn } from "@multica/ui/lib/utils";
import {
  docTreeOptions,
  sortDocNodes,
  useMoveDoc,
  useMoveDocFolder,
} from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import type { DocFolder, DocVisibility } from "@multica/core/types";
import { useT } from "../../i18n";

function flattenWorkspaceFolders(
  folders: readonly DocFolder[],
): { folder: DocFolder; depth: number }[] {
  const wsFolders = folders.filter((f) => f.visibility !== "private");
  const ids = new Set(wsFolders.map((f) => f.id));
  const byParent = new Map<string | null, DocFolder[]>();
  for (const f of wsFolders) {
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

/**
 * Header control shown on private docs: confirms the doc is private and lets
 * the owner publish it directly into the workspace (top level or any workspace
 * folder) while keeping its URL and version history intact.
 */
export function DocVisibilityPopover({ docId }: { docId: string }) {
  const { t } = useT("docs");
  const wsId = useWorkspaceId();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const moveDoc = useMoveDoc();
  const [open, setOpen] = useState(false);
  const [selectedFolderId, setSelectedFolderId] = useState<string | null>(null);

  const workspaceFolders = useMemo(
    () => flattenWorkspaceFolders(tree?.folders ?? []),
    [tree?.folders],
  );
  const selectedFolder = selectedFolderId
    ? workspaceFolders.find((r) => r.folder.id === selectedFolderId)?.folder
    : undefined;

  const publish = async () => {
    try {
      await moveDoc.mutateAsync({
        id: docId,
        folderId: selectedFolderId,
        visibility: "workspace",
      });
      setOpen(false);
      toast.success(t(($) => $.visibility.published_toast));
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.errors.move),
      );
    }
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (next) setSelectedFolderId(null);
      }}
    >
      <PopoverTrigger
        render={
          <Button
            size="sm"
            variant="outline"
            className="h-7 gap-1.5 px-2.5 text-label font-medium shadow-surface"
          />
        }
      >
        <Lock className="size-3.5 text-muted-foreground" />
        <span>{t(($) => $.visibility.private)}</span>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 p-3.5">
        <div className="flex items-start gap-2.5 border-b border-surface-border pb-3">
          <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-hover text-foreground">
            <Lock className="size-4" />
          </div>
          <div className="min-w-0">
            <p className="text-body font-semibold leading-5 text-foreground">
              {t(($) => $.visibility.private_title)}
            </p>
            <p className="mt-0.5 text-caption leading-4 text-muted-foreground">
              {t(($) => $.visibility.private_description)}
            </p>
          </div>
        </div>

        <p className="mt-3 mb-1.5 text-caption font-medium text-muted-foreground">
          {t(($) => $.visibility.publish_destination)}
        </p>
        <div
          role="listbox"
          aria-label={t(($) => $.visibility.publish_destination)}
          className="max-h-48 overflow-y-auto rounded-lg border border-surface-border bg-page-canvas p-1"
        >
          <button
            type="button"
            role="option"
            aria-selected={selectedFolderId === null}
            onClick={() => setSelectedFolderId(null)}
            className={cn(
              "flex h-7.5 w-full cursor-pointer items-center gap-2 rounded-md px-2 text-left text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              selectedFolderId === null
                ? "bg-surface-selected font-medium text-surface-selected-foreground"
                : "text-foreground hover:bg-surface-hover",
            )}
          >
            <BookOpen className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">
              {t(($) => $.move.workspace_root)}
            </span>
            {selectedFolderId === null && (
              <Check className="size-3.5 shrink-0 text-foreground" />
            )}
          </button>
          {workspaceFolders.map(({ folder, depth }) => {
            const active = selectedFolderId === folder.id;
            return (
              <button
                key={folder.id}
                type="button"
                role="option"
                aria-selected={active}
                onClick={() => setSelectedFolderId(folder.id)}
                style={{ paddingLeft: 8 + (depth + 1) * 14 }}
                className={cn(
                  "flex h-7.5 w-full cursor-pointer items-center gap-2 rounded-md pr-2 text-left text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  active
                    ? "bg-surface-selected font-medium text-surface-selected-foreground"
                    : "text-foreground hover:bg-surface-hover",
                )}
              >
                <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{folder.title}</span>
                {active && (
                  <Check className="size-3.5 shrink-0 text-foreground" />
                )}
              </button>
            );
          })}
        </div>

        <p className="mt-2.5 text-caption leading-4 text-muted-foreground">
          {t(($) => $.visibility.publish_note)}
        </p>

        <div className="mt-3 flex justify-end gap-1.5">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={moveDoc.isPending}
            onClick={() => setOpen(false)}
          >
            {t(($) => $.actions.cancel)}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={moveDoc.isPending}
            onClick={() => void publish()}
          >
            <Globe className="size-3.5" />
            <span className="max-w-44 truncate">
              {selectedFolder
                ? t(($) => $.visibility.publish_confirm_into, {
                    folder: selectedFolder.title,
                  })
                : t(($) => $.visibility.publish_confirm_button)}
            </span>
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

export interface VisibilityChangeTarget {
  kind: "doc" | "folder";
  id: string;
  title: string;
  targetFolderId: string | null;
  targetVisibility: DocVisibility;
}

/**
 * Confirmation dialog for cross-scope visibility changes (publishing a private
 * doc/folder to workspace via drag/menu, or reclaiming a workspace doc/folder
 * back to private).
 */
export function ConfirmVisibilityChangeDialog({
  target,
  onOpenChange,
  onConfirmed,
}: {
  target: VisibilityChangeTarget | null;
  onOpenChange: (open: boolean) => void;
  onConfirmed?: () => void;
}) {
  const { t } = useT("docs");
  const moveDoc = useMoveDoc();
  const moveFolder = useMoveDocFolder();
  const pending = moveDoc.isPending || moveFolder.isPending;

  const isPublishing = target?.targetVisibility === "workspace";
  const displayTitle = target?.title || t(($) => $.untitled);

  const confirm = async () => {
    if (!target) return;
    try {
      if (target.kind === "doc") {
        await moveDoc.mutateAsync({
          id: target.id,
          folderId: target.targetFolderId,
          visibility: target.targetVisibility,
        });
      } else {
        await moveFolder.mutateAsync({
          id: target.id,
          parentId: target.targetFolderId,
          visibility: target.targetVisibility,
        });
      }
      onOpenChange(false);
      onConfirmed?.();
      toast.success(
        isPublishing
          ? t(($) => $.visibility.published_toast)
          : t(($) => $.visibility.made_private_toast),
      );
    } catch (error) {
      toast.error(
        error instanceof Error && error.message
          ? error.message
          : t(($) => $.errors.move),
      );
    }
  };

  const title = !target
    ? ""
    : isPublishing
      ? target.kind === "folder"
        ? t(($) => $.visibility.publish_folder_dialog_title, { title: displayTitle })
        : t(($) => $.visibility.publish_dialog_title, { title: displayTitle })
      : target.kind === "folder"
        ? t(($) => $.visibility.make_private_folder_title, { title: displayTitle })
        : t(($) => $.visibility.make_private_title, { title: displayTitle });

  const description = !target
    ? ""
    : isPublishing
      ? target.kind === "folder"
        ? t(($) => $.visibility.publish_folder_note)
        : t(($) => $.visibility.publish_note)
      : target.kind === "folder"
        ? t(($) => $.visibility.make_private_folder_description)
        : t(($) => $.visibility.make_private_description);

  return (
    <AlertDialog
      open={!!target}
      onOpenChange={(open) => {
        if (!pending) onOpenChange(open);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>
            {t(($) => $.actions.cancel)}
          </AlertDialogCancel>
          <Button disabled={pending} onClick={() => void confirm()}>
            {isPublishing
              ? t(($) => $.visibility.publish_confirm_button)
              : t(($) => $.visibility.make_private_confirm)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
