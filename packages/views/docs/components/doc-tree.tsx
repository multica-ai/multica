"use client";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { useQuery } from "@tanstack/react-query";
import {
  DndContext,
  DragOverlay,
  PointerSensor,
  pointerWithin,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
  type CollisionDetection,
  type DragEndEvent,
  type DragMoveEvent,
  type DragOverEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import { toast } from "sonner";
import {
  AppWindow,
  ArrowUpDown,
  Check,
  ChevronRight,
  Copy,
  ExternalLink,
  FileText,
  Folder,
  FolderInput,
  FolderOpen,
  FolderPlus,
  Globe,
  Link as LinkIcon,
  ListChevronsDownUp,
  ListChevronsUpDown,
  Lock,
  Monitor,
  MoreHorizontal,
  Pencil,
  Plus,
  SlidersHorizontal,
  Trash2,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@multica/ui/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
} from "@multica/ui/components/ui/alert-dialog";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  computeFolderStats,
  docTreeOptions,
  folderAncestry,
  removeDocDraft,
  sortDocNodes,
  useCreateDoc,
  useCreateDocFolder,
  useDeleteDoc,
  useDeleteDocFolder,
  useDocSidebarStore,
  useMoveDoc,
  useMoveDocFolder,
  useRenameDocFolder,
  useReorderDocTree,
  useUpdateDoc,
  type DocTreeSort,
} from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { isImeComposing } from "@multica/core/utils";
import type { DocFolder, DocSummary, DocVisibility } from "@multica/core/types";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import {
  PANEL_ROW_CLASS,
  PanelBody,
  PanelCount,
  PanelDisclosure,
  PanelHeader,
  PanelList,
  PanelSection,
  isPathWithin,
  panelRowAnchor,
  panelRowStateClass,
} from "../../layout/panel-nav";
import { TREE_ROW_BUTTON_CLASS } from "../../layout/panels/sidebar-tree";
import { useDragClickGuard } from "../../layout/use-drag-click-guard";
import {
  createIssueDropAnimation,
  ISSUE_DRAG_OVERLAY_CLASS,
} from "../../issues/components/drag-drop-animation";
import { shouldOpenRowMenu, useRowMenu } from "../../common/point-menu";
import { useSaveOnLeave } from "../../common/use-save-on-leave";
import { MoveDialog, type MoveTarget } from "./move-dialog";
import {
  ConfirmVisibilityChangeDialog,
  type VisibilityChangeTarget,
} from "./doc-visibility-controls";
import { useCanDeleteDoc, useCanReclaimDoc } from "./use-can-delete-doc";
import { useDuplicateDoc } from "./use-duplicate-doc";
import { usePrefetchDoc, useWarmDocPage } from "./use-prefetch-doc";
import {
  DOC_PRIVATE_ROOT_DROP_ID,
  DOC_WORKSPACE_ROOT_DROP_ID,
  canDropInto,
  computeReorderedIds,
  docTreeItemId,
  folderAndDescendants,
  itemVisibility,
  resolveDocDropIntent,
  type DocDropIntent,
  type DocTreeItem,
} from "./doc-tree-dnd";

export { canDropInto, folderAndDescendants };

type Item = DocTreeItem;

/** A new folder under `parentId`, or a rename of `target`. */
export type DocNameForm = {
  kind: "doc" | "folder";
  parentId: string | null;
  visibility?: DocVisibility;
  target?: Item;
};

type InlineEditState =
  | { mode: "create-folder"; parentId: string | null; visibility: DocVisibility }
  | { mode: "rename"; target: Item };

type RowMenu = ReturnType<typeof useRowMenu>;

const SPRING_EXPAND_DELAY_MS = 500;

const ROW_ACTION_CLASS = cn(
  TREE_ROW_BUTTON_CLASS,
  "text-muted-foreground data-popup-open:bg-surface-selected data-popup-open:text-foreground disabled:pointer-events-none",
);

/** A row's actions show on hover, keyboard focus or while their menu is open.
 *  At rest they take no space, so the title runs to the row's end. */
const ROW_ACTIONS_CLASS =
  "hidden shrink-0 items-center gap-0.5 group-hover/row:flex group-has-[:focus-visible]/row:flex group-data-menu-open/row:flex [@media(pointer:coarse)]:flex";

/** Marks the row a right-click menu is open on. */
const ROW_MENU_OPEN_CLASS =
  "data-menu-open:bg-nav-item-hover data-menu-open:text-nav-item-hover-foreground";

/** Matches Work panel's `TREE_ROW_LOCATED_CLASS`: marks a collapsed ancestor of the open doc. */
const FOLDER_LOCATED_CLASS =
  "data-located:font-medium data-located:text-foreground";

const DRAG_OVERLAY_CLASS =
  "flex min-h-8 max-w-64 items-center gap-2 rounded-lg bg-surface-raised px-3 py-1.5 text-body text-foreground ring-1 ring-surface-border";

const DOC_SORTS: {
  value: DocTreeSort;
  labelKey: "sort_manual" | "sort_name" | "sort_updated" | "sort_created";
}[] = [
  { value: "manual", labelKey: "sort_manual" },
  { value: "name", labelKey: "sort_name" },
  { value: "updated", labelKey: "sort_updated" },
  { value: "created", labelKey: "sort_created" },
];

/** Prefer row targets over the fallback root drop zones so a nested row never leaks to root. */
const docTreeCollisionDetection: CollisionDetection = (args) => {
  const hits = pointerWithin(args);
  const nonRoot = hits.filter(
    (hit) =>
      hit.id !== DOC_WORKSPACE_ROOT_DROP_ID &&
      hit.id !== DOC_PRIVATE_ROOT_DROP_ID,
  );
  if (nonRoot.length > 0) return nonRoot;
  return hits;
};

export function DeleteDocDialog({
  target,
  onOpenChange,
  onDeleted,
}: {
  target: Item | null;
  onOpenChange: (open: boolean) => void;
  onDeleted?: () => void;
}) {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const { pathname, push } = useNavigation();
  const docDelete = useDeleteDoc();
  const folderDelete = useDeleteDocFolder();
  const pending = docDelete.isPending || folderDelete.isPending;
  const confirm = async () => {
    if (!target) return;
    try {
      if (target.kind === "doc") {
        await docDelete.mutateAsync(target.item.id);
        removeDocDraft(`${wsId}:${target.item.id}`);
      } else await folderDelete.mutateAsync(target.item.id);
      onOpenChange(false);
      if (
        pathname === p.docFolder(target.item.id) ||
        pathname.startsWith(p.docDetail(target.item.id))
      ) {
        if (onDeleted) onDeleted();
        else push(p.docs());
      }
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t(($) => $.errors.delete),
      );
    }
  };
  return (
    <AlertDialog
      open={!!target}
      onOpenChange={(open) => {
        if (!pending) onOpenChange(open);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {target?.kind === "folder"
              ? t(($) => $.delete.folder_title)
              : t(($) => $.delete.title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {target?.kind === "folder"
              ? t(($) => $.delete.folder_description, {
                  title: target?.item.title ?? "",
                })
              : t(($) => $.delete.description, {
                  title: target?.item.title ?? "",
                })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>
            {t(($) => $.actions.cancel)}
          </AlertDialogCancel>
          <Button
            variant="destructive"
            disabled={pending}
            onClick={() => void confirm()}
          >
            {t(($) => $.delete.confirm)}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// A new doc opens straight away, untitled; its page puts the caret in the
// title, so naming it is just typing.
export function useNewDoc() {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const createDoc = useCreateDoc();
  const newDoc = async (folderId: string | null, visibility?: DocVisibility) => {
    try {
      const doc = await createDoc.mutateAsync({
        title: "",
        folderId,
        ...(visibility ? { visibility } : {}),
      });
      push(p.docDetail(doc.id));
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t(($) => $.errors.save),
      );
    }
  };
  return { newDoc, pending: createDoc.isPending };
}

export function DocNameDialog({
  form,
  onClose,
}: {
  form: DocNameForm | null;
  onClose: () => void;
}) {
  const { t } = useT("docs");
  const createFolder = useCreateDocFolder();
  const renameFolder = useRenameDocFolder();
  const updateDoc = useUpdateDoc();
  const [name, setName] = useState("");
  const [openedFor, setOpenedFor] = useState(form);
  if (form !== openedFor) {
    setOpenedFor(form);
    if (form) setName(form.target?.item.title ?? "");
  }
  const pending =
    createFolder.isPending || renameFolder.isPending || updateDoc.isPending;
  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!form || !name.trim()) return;
    try {
      if (form.target?.kind === "doc")
        await updateDoc.mutateAsync({
          id: form.target.item.id,
          title: name.trim(),
          baseRevision: form.target.item.revision,
        });
      else if (form.target?.kind === "folder")
        await renameFolder.mutateAsync({
          id: form.target.item.id,
          title: name.trim(),
        });
      else
        await createFolder.mutateAsync({
          title: name.trim(),
          parentId: form.parentId,
          ...(form.visibility ? { visibility: form.visibility } : {}),
        });
      onClose();
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t(($) => $.errors.save),
      );
    }
  };
  return (
    <Dialog
      open={!!form}
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DialogContent>
        <form onSubmit={submit}>
          <DialogHeader>
            <DialogTitle>
              {form?.target
                ? t(($) => $.actions.rename)
                : form?.kind === "folder"
                  ? t(($) => $.actions.new_folder)
                  : t(($) => $.actions.new_doc)}
            </DialogTitle>
          </DialogHeader>
          <label className="my-4 block text-body">
            {t(($) => $.editor.title_label)}
            <Input
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value)}
              maxLength={form?.kind === "folder" ? 200 : 300}
            />
          </label>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={pending}
              onClick={onClose}
            >
              {t(($) => $.actions.cancel)}
            </Button>
            <Button type="submit" disabled={pending || !name.trim()}>
              {form?.target
                ? t(($) => $.actions.rename)
                : t(($) => $.actions.new)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DropInsertionLine({ position }: { position: "before" | "after" }) {
  return (
    <div
      aria-hidden="true"
      data-drop-line={position}
      className={cn(
        "pointer-events-none absolute right-2.5 left-3 z-20 h-0.5 rounded-full bg-brand",
        position === "before" ? "-top-px" : "-bottom-px",
      )}
    >
      <span className="absolute -top-[2.5px] -left-[3px] size-[7px] rounded-full bg-brand" />
    </div>
  );
}

function InlineNameInput({
  initialValue,
  placeholder,
  maxLength,
  ariaLabel,
  creating = false,
  onCommit,
  onCancel,
}: {
  initialValue: string;
  placeholder?: string;
  maxLength: number;
  ariaLabel: string;
  /** Names something that does not exist yet, so leaving the page drops it. */
  creating?: boolean;
  onCommit: (value: string) => void | Promise<void>;
  onCancel: () => void;
}) {
  const [value, setValue] = useState(initialValue);
  const inputRef = useRef<HTMLInputElement>(null);
  const finishedRef = useRef(false);
  const readyForBlurRef = useRef(false);
  useSaveOnLeave(() => {
    if (!creating) inputRef.current?.blur();
  });

  useEffect(() => {
    const focusInput = () => {
      const el = inputRef.current;
      if (!el) return;
      el.focus();
      if (initialValue) el.select();
    };
    focusInput();
    // Base UI DropdownMenu restores focus to its trigger after closing; re-assert
    // focus on the next frame so opening inline edit from a menu never blurs away.
    const raf = requestAnimationFrame(() => {
      focusInput();
      readyForBlurRef.current = true;
    });
    return () => cancelAnimationFrame(raf);
  }, [initialValue]);

  const finish = (commit: boolean) => {
    if (finishedRef.current) return;
    finishedRef.current = true;
    const trimmed = value.trim();
    if (commit && trimmed && trimmed !== initialValue.trim()) {
      void onCommit(trimmed);
    } else {
      onCancel();
    }
  };

  return (
    <input
      ref={inputRef}
      type="text"
      aria-label={ariaLabel}
      value={value}
      maxLength={maxLength}
      placeholder={placeholder}
      onChange={(e) => setValue(e.target.value)}
      onPointerDown={(e) => e.stopPropagation()}
      onClick={(e) => e.stopPropagation()}
      onBlur={() => {
        if (!readyForBlurRef.current) return;
        finish(true);
      }}
      onKeyDown={(e) => {
        if (isImeComposing(e.nativeEvent)) return;
        if (e.key === "Enter") {
          e.preventDefault();
          finish(true);
        } else if (e.key === "Escape") {
          e.preventDefault();
          finish(false);
        }
      }}
      className="relative z-10 h-6 min-w-0 flex-1 rounded-md border border-ring bg-surface px-1.5 text-body text-foreground outline-none ring-2 ring-ring/25"
    />
  );
}

function DocTreeSettingsPopover({
  folderIds,
  expandedCount,
}: {
  folderIds: readonly string[];
  expandedCount: number;
}) {
  const { t } = useT("docs");
  const sort = useDocSidebarStore((s) => s.sort);
  const showCount = useDocSidebarStore((s) => s.showCount);
  const setSort = useDocSidebarStore((s) => s.setSort);
  const setShowCount = useDocSidebarStore((s) => s.setShowCount);
  const collapseAll = useDocSidebarStore((s) => s.collapseAllFolders);
  const expandAll = useDocSidebarStore((s) => s.expandAllFolders);
  const hasFolders = folderIds.length > 0;
  const allExpanded = hasFolders && expandedCount >= folderIds.length;

  return (
    <Popover>
      <PopoverTrigger
        render={
          <IconButton
            label={t(($) => $.tree.settings)}
            tooltipSide="bottom"
            className="text-muted-foreground data-popup-open:bg-surface-selected data-popup-open:text-foreground"
          >
            <SlidersHorizontal className="size-4" />
          </IconButton>
        }
      />
      <PopoverContent align="end" sideOffset={6} className="w-56 gap-0 p-1.5">
        <div className="px-2 py-1 text-caption font-medium text-muted-foreground">
          {t(($) => $.tree.sort_label)}
        </div>
        <div role="radiogroup" aria-label={t(($) => $.tree.sort_label)} className="space-y-0.5">
          {DOC_SORTS.map((option) => {
            const selected = sort === option.value;
            return (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setSort(option.value)}
                className={cn(
                  "flex h-7 w-full cursor-pointer items-center gap-2 rounded-md px-2 text-left text-label outline-none transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  selected ? "text-foreground" : "text-muted-foreground",
                )}
              >
                <span className="flex size-3.5 shrink-0 items-center justify-center">
                  {option.value === "manual" ? <ArrowUpDown className="size-3.5" /> : null}
                </span>
                <span className="min-w-0 flex-1 truncate">
                  {t(($) => $.tree[option.labelKey])}
                </span>
                {selected && <Check className="size-3.5 shrink-0 text-foreground" />}
              </button>
            );
          })}
        </div>
        <div className="my-1.5 h-px bg-border" />
        <label className="flex h-7 cursor-pointer items-center justify-between gap-2 rounded-md px-2 text-label text-foreground hover:bg-accent">
          <span className="truncate">{t(($) => $.tree.show_count)}</span>
          <Switch size="sm" checked={showCount} onCheckedChange={setShowCount} />
        </label>
        <div className="my-1.5 h-px bg-border" />
        <div className="space-y-0.5">
          <button
            type="button"
            disabled={expandedCount === 0}
            onClick={collapseAll}
            className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-md px-2 text-left text-label text-foreground outline-none transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40"
          >
            <ListChevronsDownUp className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.tree.collapse_all)}</span>
          </button>
          <button
            type="button"
            disabled={!hasFolders || allExpanded}
            onClick={() => expandAll(folderIds)}
            className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-md px-2 text-left text-label text-foreground outline-none transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-40"
          >
            <ListChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.tree.expand_all)}</span>
          </button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

export function DocTree({ leading }: { leading?: ReactNode } = {}) {
  const { t } = useT("docs");
  const { t: tCommon } = useT("common");
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const navigation = useNavigation();
  const { pathname, push } = navigation;
  const tree = useQuery(docTreeOptions(wsId));
  const prefetchDoc = usePrefetchDoc();
  useWarmDocPage(tree.data?.docs[0]?.id);
  const { newDoc, pending: creatingDoc } = useNewDoc();
  const createFolder = useCreateDocFolder();
  const renameFolder = useRenameDocFolder();
  const updateDoc = useUpdateDoc();
  const moveDoc = useMoveDoc();
  const moveFolder = useMoveDocFolder();
  const reorderTree = useReorderDocTree();

  const expandedFolderIds = useDocSidebarStore((s) => s.expandedFolderIds);
  const sort = useDocSidebarStore((s) => s.sort);
  const showCount = useDocSidebarStore((s) => s.showCount);
  const workspaceCollapsed = useDocSidebarStore((s) => s.workspaceCollapsed);
  const privateCollapsed = useDocSidebarStore((s) => s.privateCollapsed);
  const setFolderExpanded = useDocSidebarStore((s) => s.setFolderExpanded);
  const revealTarget = useDocSidebarStore((s) => s.revealTarget);
  const setSort = useDocSidebarStore((s) => s.setSort);
  const setWorkspaceCollapsed = useDocSidebarStore((s) => s.setWorkspaceCollapsed);
  const setPrivateCollapsed = useDocSidebarStore((s) => s.setPrivateCollapsed);

  const folders = useMemo(() => tree.data?.folders ?? [], [tree.data]);
  const docs = useMemo(() => tree.data?.docs ?? [], [tree.data]);
  const expandedSet = useMemo(() => new Set(expandedFolderIds), [expandedFolderIds]);
  const allFolderIds = useMemo(() => folders.map((f) => f.id), [folders]);
  const expandedExistingCount = useMemo(
    () => allFolderIds.filter((id) => expandedSet.has(id)).length,
    [allFolderIds, expandedSet],
  );

  const { docCounts, latestUpdated } = useMemo(
    () => computeFolderStats(folders, docs),
    [folders, docs],
  );

  const activeDoc = useMemo(
    () => docs.find((d) => isPathWithin(pathname, p.docDetail(d.id))) ?? null,
    [docs, pathname, p],
  );
  const activeFolder = useMemo(
    () => folders.find((f) => pathname === p.docFolder(f.id)) ?? null,
    [folders, pathname, p],
  );
  const activeAncestorIds = useMemo(() => {
    if (activeDoc?.folderId) {
      return new Set(folderAncestry(folders, activeDoc.folderId).map((f) => f.id));
    }
    if (activeFolder?.parentId) {
      return new Set(folderAncestry(folders, activeFolder.parentId).map((f) => f.id));
    }
    return new Set<string>();
  }, [activeDoc, activeFolder, folders]);

  // Reveal the active doc's ancestor chain once per navigation (persisted in
  // the store so space switches and page reloads respect manual collapses).
  const activeTargetKey = activeDoc
    ? `doc:${activeDoc.id}`
    : activeFolder
      ? `folder:${activeFolder.id}`
      : null;
  useEffect(() => {
    if (!tree.data || !activeTargetKey) return;
    revealTarget(activeTargetKey, Array.from(activeAncestorIds));
  }, [tree.data, activeTargetKey, activeAncestorIds, revealTarget]);

  const scopeParentKey = (parentId: string | null, vis: DocVisibility) =>
    parentId ?? `root:${vis}`;

  // Pre-sorted siblings per (parent, scope) so rendering and DnD reorder see identical order.
  const foldersByParent = useMemo(() => {
    const grouped = new Map<string, DocFolder[]>();
    for (const f of folders) {
      const key = f.parentId ?? `root:${itemVisibility(f)}`;
      const list = grouped.get(key);
      if (list) list.push(f);
      else grouped.set(key, [f]);
    }
    for (const [key, list] of grouped) {
      grouped.set(key, sortDocNodes(list, sort, latestUpdated));
    }
    return grouped;
  }, [folders, sort, latestUpdated]);

  const docsByParent = useMemo(() => {
    const grouped = new Map<string, DocSummary[]>();
    for (const d of docs) {
      const key = d.folderId ?? `root:${itemVisibility(d)}`;
      const list = grouped.get(key);
      if (list) list.push(d);
      else grouped.set(key, [d]);
    }
    for (const [key, list] of grouped) {
      grouped.set(key, sortDocNodes(list, sort));
    }
    return grouped;
  }, [docs, sort]);

  const hasWorkspaceItems = useMemo(
    () =>
      (foldersByParent.get("root:workspace")?.length ?? 0) > 0 ||
      (docsByParent.get("root:workspace")?.length ?? 0) > 0,
    [foldersByParent, docsByParent],
  );
  const hasPrivateItems = useMemo(
    () =>
      (foldersByParent.get("root:private")?.length ?? 0) > 0 ||
      (docsByParent.get("root:private")?.length ?? 0) > 0,
    [foldersByParent, docsByParent],
  );

  const [inlineEdit, setInlineEdit] = useState<InlineEditState | null>(null);
  const [moving, setMoving] = useState<MoveTarget | null>(null);
  const [deleting, setDeleting] = useState<Item | null>(null);
  const [visibilityTarget, setVisibilityTarget] =
    useState<VisibilityChangeTarget | null>(null);
  const canDelete = useCanDeleteDoc();
  const canReclaim = useCanReclaimDoc();

  // --- Drag & drop (@dnd-kit) ---
  const [dragged, setDragged] = useState<Item | null>(null);
  const [dropIntent, setDropIntent] = useState<DocDropIntent | null>(null);
  const dragStartPointerYRef = useRef<number | null>(null);
  const springExpandTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const springExpandTargetRef = useRef<string | null>(null);
  const { arm: armClickGuard, release: releaseClickGuard } = useDragClickGuard();
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );

  const clearSpringExpand = useCallback(() => {
    if (springExpandTimerRef.current) clearTimeout(springExpandTimerRef.current);
    springExpandTimerRef.current = null;
    springExpandTargetRef.current = null;
  }, []);

  useEffect(() => clearSpringExpand, [clearSpringExpand]);

  const updateSpringExpand = useCallback(
    (intent: DocDropIntent | null) => {
      const folderId =
        intent?.kind === "into" && intent.folderId && !expandedSet.has(intent.folderId)
          ? intent.folderId
          : null;
      if (folderId === springExpandTargetRef.current) return;
      clearSpringExpand();
      if (!folderId) return;
      springExpandTargetRef.current = folderId;
      springExpandTimerRef.current = setTimeout(() => {
        setFolderExpanded(folderId, true);
        clearSpringExpand();
      }, SPRING_EXPAND_DELAY_MS);
    },
    [expandedSet, clearSpringExpand, setFolderExpanded],
  );

  const computeIntentFromEvent = useCallback(
    (event: DragOverEvent | DragMoveEvent | DragEndEvent, activeItem: Item | null): DocDropIntent | null => {
      if (!activeItem || !event.over) return null;
      const overId = String(event.over.id);
      if (overId === DOC_WORKSPACE_ROOT_DROP_ID || overId === DOC_PRIVATE_ROOT_DROP_ID) {
        const overRootVisibility: DocVisibility =
          overId === DOC_PRIVATE_ROOT_DROP_ID ? "private" : "workspace";
        return resolveDocDropIntent({
          dragged: activeItem,
          overItem: null,
          overIsRoot: true,
          overRootVisibility,
          pointerRatioY: 0.5,
          overFolderExpanded: false,
          folders,
        });
      }
      const overItem = (event.over.data.current as { item?: Item } | undefined)?.item ?? null;
      if (!overItem) return null;
      const rect = event.over.rect;
      const activeRect = event.active.rect.current.translated ?? event.active.rect.current.initial;
      const pointerY =
        dragStartPointerYRef.current !== null
          ? dragStartPointerYRef.current + event.delta.y
          : activeRect
            ? activeRect.top + activeRect.height / 2
            : rect.top + rect.height / 2;
      const ratio = rect.height > 0 ? Math.min(1, Math.max(0, (pointerY - rect.top) / rect.height)) : 0.5;
      return resolveDocDropIntent({
        dragged: activeItem,
        overItem,
        overIsRoot: false,
        pointerRatioY: ratio,
        overFolderExpanded: overItem.kind === "folder" && expandedSet.has(overItem.item.id),
        folders,
      });
    },
    [folders, expandedSet],
  );

  const skipDropAnimationRef = useRef(false);
  const dropAnimation = useMemo(
    () => createIssueDropAnimation(skipDropAnimationRef),
    [],
  );

  const onDragStart = useCallback(
    (event: DragStartEvent) => {
      const item = (event.active.data.current as { item?: Item } | undefined)?.item ?? null;
      if (!item) return;
      skipDropAnimationRef.current = false;
      armClickGuard();
      const startEvent = event.activatorEvent;
      if (startEvent && "clientY" in startEvent && typeof startEvent.clientY === "number") {
        dragStartPointerYRef.current = startEvent.clientY;
      } else {
        dragStartPointerYRef.current = null;
      }
      setDragged(item);
      setDropIntent(null);
    },
    [armClickGuard],
  );

  const onDragMoveOrOver = useCallback(
    (event: DragMoveEvent | DragOverEvent) => {
      const activeItem =
        dragged ?? (event.active.data.current as { item?: Item } | undefined)?.item ?? null;
      const intent = computeIntentFromEvent(event, activeItem);
      setDropIntent(intent);
      updateSpringExpand(intent);
    },
    [computeIntentFromEvent, dragged, updateSpringExpand],
  );

  const onDragCancel = useCallback(() => {
    skipDropAnimationRef.current = true;
    releaseClickGuard();
    clearSpringExpand();
    dragStartPointerYRef.current = null;
    setDragged(null);
    setDropIntent(null);
  }, [releaseClickGuard, clearSpringExpand]);

  const onDragEnd = useCallback(
    (event: DragEndEvent) => {
      releaseClickGuard();
      clearSpringExpand();
      const activeItem = dragged ?? (event.active.data.current as { item?: Item } | undefined)?.item ?? null;
      const intent = computeIntentFromEvent(event, activeItem) ?? dropIntent;
      dragStartPointerYRef.current = null;
      setDragged(null);
      setDropIntent(null);
      if (!activeItem || !intent) {
        skipDropAnimationRef.current = true;
        return;
      }

      const onError = (error: unknown) => {
        toast.error(error instanceof Error ? error.message : t(($) => $.errors.move));
      };

      const sourceVis = itemVisibility(activeItem.item);
      const targetVis = intent.targetVisibility;

      if (intent.kind === "into") {
        if (sourceVis !== targetVis) {
          skipDropAnimationRef.current = true;
          if (targetVis === "private" && !canReclaim(activeItem.item)) {
            toast.error(t(($) => $.errors.move));
            return;
          }
          setVisibilityTarget({
            kind: activeItem.kind,
            id: activeItem.item.id,
            title: activeItem.item.title,
            targetFolderId: intent.folderId,
            targetVisibility: targetVis,
          });
          return;
        }
        if (intent.folderId) setFolderExpanded(intent.folderId, true);
        const move =
          activeItem.kind === "doc"
            ? moveDoc.mutateAsync({ id: activeItem.item.id, folderId: intent.folderId })
            : moveFolder.mutateAsync({ id: activeItem.item.id, parentId: intent.folderId });
        move.catch(onError);
        return;
      }

      const targetParentId = intent.parentId;
      const siblingKey = scopeParentKey(targetParentId, targetVis);
      const currentSiblings =
        activeItem.kind === "folder"
          ? (foldersByParent.get(siblingKey) ?? []).map((f) => f.id)
          : (docsByParent.get(siblingKey) ?? []).map((d) => d.id);
      const currentParentId =
        activeItem.kind === "folder" ? activeItem.item.parentId : activeItem.item.folderId;
      const orderedIds = computeReorderedIds({
        currentSiblingIds: currentSiblings,
        draggedId: activeItem.item.id,
        sameParent: currentParentId === targetParentId,
        targetId: intent.targetId,
        placement: intent.kind,
      });
      if (!orderedIds) {
        skipDropAnimationRef.current = true;
        return;
      }
      if (targetParentId) setFolderExpanded(targetParentId, true);
      if (sort !== "manual") setSort("manual");
      reorderTree
        .mutateAsync({
          kind: activeItem.kind,
          parentId: targetParentId,
          visibility: targetVis,
          orderedIds,
        })
        .catch(onError);
    },
    [
      releaseClickGuard,
      clearSpringExpand,
      dragged,
      dropIntent,
      computeIntentFromEvent,
      foldersByParent,
      docsByParent,
      moveDoc,
      moveFolder,
      reorderTree,
      setFolderExpanded,
      sort,
      setSort,
      canReclaim,
      t,
    ],
  );

  // --- Inline create & rename ---
  const startNewFolder = (parentId: string | null, visibility: DocVisibility) => {
    if (parentId) {
      setFolderExpanded(parentId, true);
    } else if (visibility === "private") {
      setPrivateCollapsed(false);
    } else {
      setWorkspaceCollapsed(false);
    }
    setInlineEdit({ mode: "create-folder", parentId, visibility });
  };

  const handleNewDocInFolder = (
    folderId: string | null,
    visibility: DocVisibility = "workspace",
  ) => {
    if (folderId) {
      setFolderExpanded(folderId, true);
    } else if (visibility === "private") {
      setPrivateCollapsed(false);
    } else {
      setWorkspaceCollapsed(false);
    }
    void newDoc(folderId, folderId ? undefined : visibility);
  };

  const commitInlineCreateFolder = async (
    parentId: string | null,
    visibility: DocVisibility,
    title: string,
  ) => {
    setInlineEdit(null);
    try {
      await createFolder.mutateAsync({
        title,
        parentId,
        ...(parentId ? {} : { visibility }),
      });
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t(($) => $.errors.save));
    }
  };

  const commitInlineRename = async (target: Item, title: string) => {
    setInlineEdit(null);
    try {
      if (target.kind === "doc") {
        await updateDoc.mutateAsync({
          id: target.item.id,
          title,
          baseRevision: target.item.revision,
        });
      } else {
        await renameFolder.mutateAsync({
          id: target.item.id,
          title,
        });
      }
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t(($) => $.errors.save));
    }
  };

  const duplicateDoc = useDuplicateDoc();
  const openDocInNewTab = (doc: DocSummary) => {
    const path = p.docDetail(doc.id);
    const title = doc.title || t(($) => $.untitled);
    if (navigation.openInNewTab) {
      navigation.openInNewTab(path, title, {
        activate: true,
        allowDuplicate: true,
      });
      return;
    }
    const url =
      typeof navigation.getShareableUrl === "function"
        ? navigation.getShareableUrl(path)
        : path;
    window.open(url, "_blank", "noopener");
  };

  const openDocInNewWindow = navigation.openDocInNewWindow
    ? (doc: DocSummary) => {
        navigation.openDocInNewWindow?.(
          p.docDetail(doc.id),
          doc.title || t(($) => $.untitled),
        );
      }
    : undefined;
  const openDocInDesktop = navigation.openInDesktop
    ? (doc: DocSummary) => {
        navigation.openInDesktop?.(p.docDetail(doc.id));
      }
    : undefined;

  const copyItemLink = (href: string) => {
    const shareable =
      typeof navigation.getShareableUrl === "function"
        ? navigation.getShareableUrl(href)
        : href;
    void copyText(shareable).then((ok) => {
      if (ok) toast.success(t(($) => $.link_copied));
    });
  };

  // Right-click opens the same menu at the cursor.
  const menu = (target: Item, rowMenu: RowMenu) => {
    const targetVis = itemVisibility(target.item);
    return (
      <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
        <DropdownMenuTrigger
          render={
            <button
              type="button"
              aria-label={t(($) => $.tree.more, { title: target.item.title })}
              onPointerDown={(e) => e.stopPropagation()}
              className={ROW_ACTION_CLASS}
            />
          }
        >
          <MoreHorizontal className="size-3.5" />
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align={rowMenu.menu.point ? "start" : "end"}
          anchor={rowMenu.anchor}
        >
          {target.kind === "doc" && (
            <>
              <DropdownMenuItem onClick={() => openDocInNewTab(target.item)}>
                <ExternalLink />
                {t(($) => $.actions.open_in_new_tab)}
              </DropdownMenuItem>
              {openDocInNewWindow && (
                <DropdownMenuItem onClick={() => openDocInNewWindow(target.item)}>
                  <AppWindow />
                  {t(($) => $.actions.open_in_new_window)}
                </DropdownMenuItem>
              )}
              {openDocInDesktop && (
                <DropdownMenuItem onClick={() => openDocInDesktop(target.item)}>
                  <Monitor />
                  {tCommon(($) => $.navigation.open_in_desktop)}
                </DropdownMenuItem>
              )}
              <DropdownMenuSeparator />
            </>
          )}
          {target.kind === "folder" && (
            <>
              <DropdownMenuItem
                onClick={() => handleNewDocInFolder(target.item.id, targetVis)}
              >
                <Plus />
                {t(($) => $.actions.new_doc)}
              </DropdownMenuItem>
              <DropdownMenuItem
                onClick={() => startNewFolder(target.item.id, targetVis)}
              >
                <FolderPlus />
                {t(($) => $.actions.new_folder)}
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => push(p.docFolder(target.item.id))}>
                <ExternalLink />
                {t(($) => $.actions.open_folder)}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuItem onClick={() => setInlineEdit({ mode: "rename", target })}>
            <Pencil />
            {t(($) => $.actions.rename)}
          </DropdownMenuItem>
          <DropdownMenuItem
            onClick={() =>
              copyItemLink(
                target.kind === "folder"
                  ? p.docFolder(target.item.id)
                  : p.docDetail(target.item.id),
              )
            }
          >
            <LinkIcon />
            {t(($) => $.actions.copy_link)}
          </DropdownMenuItem>
          {target.kind === "doc" && (
            <DropdownMenuItem onClick={() => void duplicateDoc(target.item)}>
              <Copy />
              {t(($) => $.actions.duplicate)}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem
            onClick={() =>
              setMoving({
                kind: target.kind,
                id: target.item.id,
                title: target.item.title,
              })
            }
          >
            <FolderInput />
            {t(($) => $.actions.move)}
          </DropdownMenuItem>
          {targetVis === "private" ? (
            <DropdownMenuItem
              onClick={() =>
                setVisibilityTarget({
                  kind: target.kind,
                  id: target.item.id,
                  title: target.item.title,
                  targetFolderId: null,
                  targetVisibility: "workspace",
                })
              }
            >
              <Globe />
              {t(($) => $.visibility.publish_to_workspace)}
            </DropdownMenuItem>
          ) : canReclaim(target.item) ? (
            <DropdownMenuItem
              onClick={() =>
                setVisibilityTarget({
                  kind: target.kind,
                  id: target.item.id,
                  title: target.item.title,
                  targetFolderId: null,
                  targetVisibility: "private",
                })
              }
            >
              <Lock />
              {t(($) => $.visibility.make_private)}
            </DropdownMenuItem>
          ) : null}
          {canDelete(target.item) && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                variant="destructive"
                onClick={() => setDeleting(target)}
              >
                <Trash2 />
                {t(($) => $.actions.delete)}
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    );
  };

  const isEmptyFolder = (id: string) =>
    !(foldersByParent.get(id)?.length) &&
    !(docsByParent.get(id)?.length) &&
    !(inlineEdit?.mode === "create-folder" && inlineEdit.parentId === id);

  const branch = (
    parent: string | null,
    scope: DocVisibility,
    ancestors: Set<string>,
  ): ReactNode => {
    const key = scopeParentKey(parent, scope);
    const childFolders = (foldersByParent.get(key) ?? []).filter(
      (f) => !ancestors.has(f.id),
    );
    const childDocs = docsByParent.get(key) ?? [];
    const creatingHere =
      inlineEdit?.mode === "create-folder" &&
      inlineEdit.parentId === parent &&
      inlineEdit.visibility === scope;

    return (
      <PanelList>
        {creatingHere && (
          <li className={cn(PANEL_ROW_CLASS, "text-foreground")}>
            <Folder className="size-4 shrink-0 text-muted-foreground" />
            <InlineNameInput
              initialValue=""
              placeholder={t(($) => $.tree.folder_name_placeholder)}
              maxLength={200}
              ariaLabel={t(($) => $.actions.new_folder)}
              creating
              onCommit={(title) =>
                void commitInlineCreateFolder(parent, scope, title)
              }
              onCancel={() => setInlineEdit(null)}
            />
          </li>
        )}
        {childFolders.map((folder) => {
          const item: Item = { kind: "folder", item: folder };
          const open = expandedSet.has(folder.id);
          const located = !open && activeAncestorIds.has(folder.id);
          const isRenaming =
            inlineEdit?.mode === "rename" &&
            inlineEdit.target.kind === "folder" &&
            inlineEdit.target.item.id === folder.id;
          const dropLine =
            dropIntent &&
            (dropIntent.kind === "before" || dropIntent.kind === "after") &&
            dropIntent.targetKind === "folder" &&
            dropIntent.targetId === folder.id
              ? dropIntent.kind
              : null;
          const isDropTarget =
            dropIntent?.kind === "into" && dropIntent.folderId === folder.id;

          return (
            <DocFolderItem
              key={folder.id}
              item={item}
              open={open}
              onOpenChange={(next) => setFolderExpanded(folder.id, next)}
              located={located}
              docCount={showCount ? (docCounts.get(folder.id) ?? 0) : 0}
              isRenaming={isRenaming}
              onCommitRename={(title) => void commitInlineRename(item, title)}
              onCancelRename={() => setInlineEdit(null)}
              isDropTarget={isDropTarget}
              dropLine={dropLine}
              isDragging={
                dragged?.kind === "folder" && dragged.item.id === folder.id
              }
              actions={(rowMenu) => (
                <>
                  <button
                    type="button"
                    aria-label={t(($) => $.tree.new_doc_in, {
                      title: folder.title,
                    })}
                    title={t(($) => $.actions.new_doc)}
                    className={ROW_ACTION_CLASS}
                    disabled={creatingDoc}
                    onPointerDown={(e) => e.stopPropagation()}
                    onClick={() => handleNewDocInFolder(folder.id, scope)}
                  >
                    <Plus className="size-3.5" />
                  </button>
                  {menu(item, rowMenu)}
                </>
              )}
            >
              {isEmptyFolder(folder.id) ? (
                <p className="flex h-7 items-center px-3 text-caption text-faint-foreground">
                  {t(($) => $.tree.empty_folder)}
                </p>
              ) : (
                branch(folder.id, scope, new Set([...ancestors, folder.id]))
              )}
            </DocFolderItem>
          );
        })}
        {childDocs.map((doc) => {
          const item: Item = { kind: "doc", item: doc };
          const active = activeDoc?.id === doc.id;
          const isRenaming =
            inlineEdit?.mode === "rename" &&
            inlineEdit.target.kind === "doc" &&
            inlineEdit.target.item.id === doc.id;
          const dropLine =
            dropIntent &&
            (dropIntent.kind === "before" || dropIntent.kind === "after") &&
            dropIntent.targetKind === "doc" &&
            dropIntent.targetId === doc.id
              ? dropIntent.kind
              : null;

          return (
            <DocItem
              key={doc.id}
              item={item}
              href={p.docDetail(doc.id)}
              title={doc.title || t(($) => $.untitled)}
              active={active}
              isRenaming={isRenaming}
              onCommitRename={(title) => void commitInlineRename(item, title)}
              onCancelRename={() => setInlineEdit(null)}
              dropLine={dropLine}
              isDragging={dragged?.kind === "doc" && dragged.item.id === doc.id}
              linkProps={prefetchDoc(doc.id)}
              actions={(rowMenu) => menu(item, rowMenu)}
            />
          );
        })}
      </PanelList>
    );
  };

  const sectionAddMenu = (scope: DocVisibility, sectionLabel: string) => (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <IconButton
            size="icon-xs"
            label={t(($) => $.tree.new_in_section, { section: sectionLabel })}
            tooltipSide="right"
            className="text-muted-foreground data-popup-open:bg-surface-selected data-popup-open:text-foreground"
          >
            <Plus />
          </IconButton>
        }
      />
      <DropdownMenuContent align="end">
        <DropdownMenuItem
          disabled={creatingDoc}
          onClick={() => handleNewDocInFolder(null, scope)}
        >
          <Plus />
          {t(($) => $.actions.new_doc)}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => startNewFolder(null, scope)}>
          <FolderPlus />
          {t(($) => $.actions.new_folder)}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  return (
    <>
      <PanelHeader
        leading={leading}
        title={
          <AppLink
            href={p.docs()}
            className="min-w-0 truncate rounded-md outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
          >
            {t(($) => $.kb)}
          </AppLink>
        }
      >
        <DocTreeSettingsPopover
          folderIds={allFolderIds}
          expandedCount={expandedExistingCount}
        />
      </PanelHeader>
      <PanelBody>
        <DndContext
          sensors={sensors}
          collisionDetection={docTreeCollisionDetection}
          onDragStart={onDragStart}
          onDragMove={onDragMoveOrOver}
          onDragOver={onDragMoveOrOver}
          onDragEnd={onDragEnd}
          onDragCancel={onDragCancel}
        >
          {tree.isError ? (
            <Button variant="ghost" onClick={() => void tree.refetch()}>
              {t(($) => $.editor.retry)}
            </Button>
          ) : tree.isPending ? (
            <p className="px-3 py-1.5 text-caption text-muted-foreground">
              {t(($) => $.history.loading)}
            </p>
          ) : (
            <>
              <PanelSection
                label={t(($) => $.tree.section_workspace)}
                collapsed={workspaceCollapsed}
                onCollapsedChange={setWorkspaceCollapsed}
                action={sectionAddMenu(
                  "workspace",
                  t(($) => $.tree.section_workspace),
                )}
              >
                <ScopeDropZone
                  id={DOC_WORKSPACE_ROOT_DROP_ID}
                  isDropTarget={
                    dropIntent?.kind === "into" &&
                    dropIntent.folderId === null &&
                    dropIntent.targetVisibility === "workspace"
                  }
                >
                  {branch(null, "workspace", new Set())}
                  {!hasWorkspaceItems &&
                    !(
                      inlineEdit?.mode === "create-folder" &&
                      inlineEdit.parentId === null &&
                      inlineEdit.visibility === "workspace"
                    ) && (
                      <p className="px-3 py-1.5 text-caption text-muted-foreground">
                        {t(($) => $.tree.empty)}
                      </p>
                    )}
                </ScopeDropZone>
              </PanelSection>

              <PanelSection
                label={t(($) => $.tree.section_private)}
                icon={<Lock className="size-3 shrink-0 text-faint-foreground" />}
                collapsed={privateCollapsed}
                onCollapsedChange={setPrivateCollapsed}
                action={sectionAddMenu(
                  "private",
                  t(($) => $.tree.section_private),
                )}
              >
                <ScopeDropZone
                  id={DOC_PRIVATE_ROOT_DROP_ID}
                  isDropTarget={
                    dropIntent?.kind === "into" &&
                    dropIntent.folderId === null &&
                    dropIntent.targetVisibility === "private"
                  }
                >
                  {branch(null, "private", new Set())}
                  {!hasPrivateItems &&
                    !(
                      inlineEdit?.mode === "create-folder" &&
                      inlineEdit.parentId === null &&
                      inlineEdit.visibility === "private"
                    ) && (
                      <p className="px-3 py-1.5 text-caption text-faint-foreground">
                        {t(($) => $.tree.private_empty)}
                      </p>
                    )}
                </ScopeDropZone>
              </PanelSection>
            </>
          )}
          {/* Fixed to the viewport, so it cannot live in PanelBody: the
              scroll fade's containment would offset it by the panel. */}
          {typeof document !== "undefined" &&
            createPortal(
              <DragOverlay dropAnimation={dropAnimation}>
                {dragged && (
                  <div className={cn(DRAG_OVERLAY_CLASS, ISSUE_DRAG_OVERLAY_CLASS)}>
                    {dragged.kind === "folder" ? (
                      <Folder className="size-4 shrink-0 text-muted-foreground" />
                    ) : (
                      <FileText className="size-4 shrink-0 text-muted-foreground" />
                    )}
                    <span className="min-w-0 truncate">
                      {dragged.item.title || t(($) => $.untitled)}
                    </span>
                  </div>
                )}
              </DragOverlay>,
              document.body,
            )}
        </DndContext>
      </PanelBody>
      <MoveDialog
        target={moving}
        onOpenChange={(open) => {
          if (!open) setMoving(null);
        }}
      />
      <ConfirmVisibilityChangeDialog
        target={visibilityTarget}
        onOpenChange={(open) => {
          if (!open) setVisibilityTarget(null);
        }}
        onConfirmed={() => {
          if (visibilityTarget?.targetFolderId) {
            setFolderExpanded(visibilityTarget.targetFolderId, true);
          } else if (visibilityTarget?.targetVisibility === "private") {
            setPrivateCollapsed(false);
          } else if (visibilityTarget?.targetVisibility === "workspace") {
            setWorkspaceCollapsed(false);
          }
        }}
      />
      <DeleteDocDialog
        target={deleting}
        onOpenChange={(open) => {
          if (!open) setDeleting(null);
        }}
      />
    </>
  );
}

function ScopeDropZone({
  id,
  isDropTarget,
  children,
}: {
  id: string;
  isDropTarget: boolean;
  children: ReactNode;
}) {
  const { setNodeRef } = useDroppable({ id });
  return (
    <div
      ref={setNodeRef}
      className={cn(
        "min-h-8 rounded-nav-item transition-colors",
        isDropTarget && "bg-nav-item-hover/50",
      )}
    >
      {children}
    </div>
  );
}

function openRowMenu(rowMenu: RowMenu) {
  return (event: MouseEvent) => {
    if (shouldOpenRowMenu(event)) rowMenu.openAtPointer(event);
  };
}

function DocItem({
  item,
  href,
  title,
  active,
  isRenaming,
  onCommitRename,
  onCancelRename,
  dropLine,
  isDragging,
  linkProps,
  actions,
}: {
  item: Extract<Item, { kind: "doc" }>;
  href: string;
  title: string;
  active: boolean;
  isRenaming: boolean;
  onCommitRename: (title: string) => void;
  onCancelRename: () => void;
  dropLine: "before" | "after" | null;
  isDragging: boolean;
  linkProps: Record<string, unknown>;
  actions: (rowMenu: RowMenu) => ReactNode;
}) {
  const { t } = useT("docs");
  const rowMenu = useRowMenu();
  const id = docTreeItemId(item);
  const { listeners, setNodeRef: setDragRef } = useDraggable({
    id,
    data: { item },
    disabled: isRenaming,
  });
  const { setNodeRef: setDropRef } = useDroppable({
    id,
    data: { item },
  });
  const setRowRef = useCallback(
    (node: HTMLLIElement | null) => {
      setDragRef(node);
      setDropRef(node);
    },
    [setDragRef, setDropRef],
  );

  return (
    <li
      ref={setRowRef}
      {...listeners}
      {...panelRowAnchor(active)}
      data-doc-id={item.item.id}
      data-menu-open={rowMenu.menu.open ? "" : undefined}
      onContextMenu={openRowMenu(rowMenu)}
      className={cn(
        PANEL_ROW_CLASS,
        panelRowStateClass(active),
        !active && ROW_MENU_OPEN_CLASS,
        "group/row relative",
        active && "font-medium",
        isDragging && "opacity-40",
      )}
    >
      {dropLine && <DropInsertionLine position={dropLine} />}
      <FileText className="size-4 shrink-0" />
      {isRenaming ? (
        <InlineNameInput
          initialValue={item.item.title}
          maxLength={300}
          ariaLabel={t(($) => $.actions.rename)}
          onCommit={onCommitRename}
          onCancel={onCancelRename}
        />
      ) : (
        <>
          <TruncatedTooltip content={title} side="right">
            {/* Stretched over the row, under its actions, so the whole
                row opens the doc. */}
            <AppLink
              href={href}
              draggable={false}
              aria-current={active ? "page" : undefined}
              {...linkProps}
              className="min-w-0 flex-1 truncate outline-none after:absolute after:inset-0 after:rounded-nav-item focus-visible:after:outline-2 focus-visible:after:outline-ring"
            >
              {title}
            </AppLink>
          </TruncatedTooltip>
          <span className={ROW_ACTIONS_CLASS}>{actions(rowMenu)}</span>
        </>
      )}
    </li>
  );
}

function DocFolderItem({
  item,
  open,
  onOpenChange,
  located,
  docCount,
  isRenaming,
  onCommitRename,
  onCancelRename,
  isDropTarget,
  dropLine,
  isDragging,
  actions,
  children,
}: {
  item: Extract<Item, { kind: "folder" }>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  located: boolean;
  docCount: number;
  isRenaming: boolean;
  onCommitRename: (title: string) => void;
  onCancelRename: () => void;
  isDropTarget: boolean;
  dropLine: "before" | "after" | null;
  isDragging: boolean;
  actions: (rowMenu: RowMenu) => ReactNode;
  children: ReactNode;
}) {
  const { t } = useT("docs");
  const rowMenu = useRowMenu();
  const folder = item.item;
  const id = docTreeItemId(item);
  const { listeners, setNodeRef: setDragRef } = useDraggable({
    id,
    data: { item },
    disabled: isRenaming,
  });
  const { setNodeRef: setDropRef } = useDroppable({
    id,
    data: { item },
  });
  const setRowRef = useCallback(
    (node: HTMLDivElement | null) => {
      setDragRef(node);
      setDropRef(node);
    },
    [setDragRef, setDropRef],
  );

  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key === "ArrowRight" && !open) {
      event.preventDefault();
      onOpenChange(true);
    } else if (event.key === "ArrowLeft" && open) {
      event.preventDefault();
      onOpenChange(false);
    }
  };

  return (
    <li>
      <div
        ref={setRowRef}
        data-doc-folder={folder.id}
        data-located={located ? "" : undefined}
        data-menu-open={rowMenu.menu.open ? "" : undefined}
        {...listeners}
        onContextMenu={openRowMenu(rowMenu)}
        className={cn(
          PANEL_ROW_CLASS,
          panelRowStateClass(false),
          ROW_MENU_OPEN_CLASS,
          FOLDER_LOCATED_CLASS,
          "group/row relative transition-[background-color,box-shadow] duration-150 motion-reduce:transition-none",
          open && "text-foreground",
          isDropTarget && "bg-nav-item-hover text-nav-item-hover-foreground ring-1 ring-ring",
          isDragging && "opacity-40",
        )}
      >
        {dropLine && <DropInsertionLine position={dropLine} />}
        {/* Matches Work panel's TreeToggleRow: FolderOpen/Folder at rest, ChevronRight on hover/focus. */}
        <span className="relative flex size-4 shrink-0 items-center justify-center">
          <span
            className={cn(
              "flex",
              !isRenaming &&
                "group-hover/row:opacity-0 group-has-[:focus-visible]/row:opacity-0 [@media(pointer:coarse)]:opacity-0",
            )}
          >
            {open ? (
              <FolderOpen className="size-4 shrink-0" />
            ) : (
              <Folder className="size-4 shrink-0" />
            )}
          </span>
          {!isRenaming && (
            <ChevronRight
              aria-hidden="true"
              className={cn(
                "absolute size-3.5 text-muted-foreground opacity-0 transition-transform duration-200 ease-ui-out group-hover/row:opacity-100 group-has-[:focus-visible]/row:opacity-100 motion-reduce:transition-none [@media(pointer:coarse)]:opacity-100",
                open && "rotate-90",
              )}
            />
          )}
        </span>
        {isRenaming ? (
          <InlineNameInput
            initialValue={folder.title}
            maxLength={200}
            ariaLabel={t(($) => $.actions.rename)}
            onCommit={onCommitRename}
            onCancel={onCancelRename}
          />
        ) : (
          <>
            <TruncatedTooltip content={folder.title} side="right">
              {/* Stretched over the row, under its actions, so the whole row
                  toggles the folder while the actions stay sibling controls. */}
              <button
                type="button"
                aria-expanded={open}
                onClick={() => onOpenChange(!open)}
                onKeyDown={onKeyDown}
                className="min-w-0 flex-1 cursor-pointer truncate text-left outline-none after:absolute after:inset-0 after:rounded-nav-item focus-visible:after:outline-2 focus-visible:after:outline-ring"
              >
                {folder.title}
              </button>
            </TruncatedTooltip>
            {docCount > 0 && (
              <PanelCount
                value={docCount}
                className="group-hover/row:hidden group-has-[:focus-visible]/row:hidden group-data-menu-open/row:hidden [@media(pointer:coarse)]:hidden"
              />
            )}
            <span className={ROW_ACTIONS_CLASS}>{actions(rowMenu)}</span>
          </>
        )}
      </div>
      <PanelDisclosure open={open}>
        {/* Connector sits on the folder icon's centre line (`ml-5`):
            12px row padding + 8px half-icon = 20px. */}
        <div className="ml-5 border-l border-surface-border pl-[5px]">
          {children}
        </div>
      </PanelDisclosure>
    </li>
  );
}
