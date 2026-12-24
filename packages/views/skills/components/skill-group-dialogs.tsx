"use client";

import { useEffect, useMemo, useState, type ReactElement } from "react";
import {
  AlertCircle,
  ArrowDown,
  ArrowUp,
  Check,
  Folder,
  FolderInput,
  FolderMinus,
  Loader2,
  Pencil,
  Plus,
  Trash2,
} from "@multica/ui/icons";
import { toast } from "sonner";
import type { SkillGroup } from "@multica/core/types";
import {
  useAssignSkillGroup,
  useCreateSkillGroup,
  useDeleteSkillGroup,
  useReorderSkillGroups,
  useUpdateSkillGroup,
} from "@multica/core/skills/mutations";
import { isImeComposing } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

export function SkillGroupDialog({
  wsId,
  group,
  open,
  onOpenChange,
  onSaved,
}: {
  wsId: string;
  /** When provided, edits this group; otherwise creates a new group. */
  group?: SkillGroup | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSaved?: (saved: SkillGroup) => void;
}) {
  const { t } = useT("skills");
  const isEdit = !!group;
  const [name, setName] = useState(group?.name ?? "");
  const [description, setDescription] = useState(group?.description ?? "");
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) {
      setName(group?.name ?? "");
      setDescription(group?.description ?? "");
      setError("");
    }
  }, [open, group]);

  const createGroup = useCreateSkillGroup(wsId, {
    onSuccess: (created) => {
      toast.success(t(($) => $.groups.created_toast, { name: created.name }));
    },
  });

  const updateGroup = useUpdateSkillGroup(wsId, {
    onSuccess: (updated) => {
      toast.success(t(($) => $.groups.updated_toast, { name: updated.name }));
    },
  });

  const pending = createGroup.isPending || updateGroup.isPending;

  const submit = async () => {
    const trimmedName = name.trim();
    if (!trimmedName || pending) return;
    setError("");
    try {
      const saved = group
        ? await updateGroup.mutateAsync({
            groupId: group.id,
            data: { name: trimmedName, description: description.trim() },
          })
        : await createGroup.mutateAsync({
            name: trimmedName,
            description: description.trim(),
          });
      onOpenChange(false);
      onSaved?.(saved);
    } catch (err) {
      setError(
        err instanceof Error && err.message
          ? err.message
          : isEdit
            ? t(($) => $.groups.update_failed)
            : t(($) => $.groups.create_failed),
      );
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!pending) onOpenChange(v);
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {isEdit
              ? t(($) => $.groups.edit_title)
              : t(($) => $.groups.create_title)}
          </DialogTitle>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-1.5">
            <Label
              htmlFor="skill-group-name"
              className="text-caption text-muted-foreground"
            >
              {t(($) => $.groups.name_label)}
            </Label>
            <Input
              id="skill-group-name"
              autoFocus
              maxLength={64}
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                setError("");
              }}
              placeholder={t(($) => $.groups.name_placeholder)}
              onKeyDown={(e) => {
                if (isImeComposing(e)) return;
                if (e.key === "Enter") {
                  e.preventDefault();
                  void submit();
                }
              }}
            />
          </div>

          <div className="space-y-1.5">
            <Label
              htmlFor="skill-group-desc"
              className="text-caption text-muted-foreground"
            >
              {t(($) => $.groups.description_label)}
            </Label>
            <Textarea
              id="skill-group-desc"
              maxLength={200}
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t(($) => $.groups.description_placeholder)}
              className="resize-none"
            />
          </div>

          {error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-md bg-destructive/10 px-3 py-2 text-caption text-destructive"
            >
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
              <span>{error}</span>
            </div>
          )}
        </div>

        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            onClick={() => onOpenChange(false)}
            disabled={pending}
          >
            {t(($) => $.actions.cancel)}
          </Button>
          <Button
            type="button"
            onClick={() => void submit()}
            disabled={!name.trim() || pending}
          >
            {pending ? (
              <>
                <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                {isEdit
                  ? t(($) => $.groups.saving)
                  : t(($) => $.groups.creating)}
              </>
            ) : isEdit ? (
              t(($) => $.groups.save_confirm)
            ) : (
              t(($) => $.groups.create_confirm)
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DeleteSkillGroupDialog({
  wsId,
  group,
  skillCount,
  open,
  onOpenChange,
}: {
  wsId: string;
  group: SkillGroup | null;
  skillCount: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("skills");
  const deleteGroup = useDeleteSkillGroup(wsId, {
    onSuccess: () => {
      if (group) {
        toast.success(t(($) => $.groups.deleted_toast, { name: group.name }));
      }
    },
    onError: (err) => {
      toast.error(err.message || t(($) => $.groups.delete_failed));
    },
  });

  const handleConfirm = async () => {
    if (!group || deleteGroup.isPending) return;
    try {
      await deleteGroup.mutateAsync(group.id);
      onOpenChange(false);
    } catch {
      // Handled by hook-level onError toast.
    }
  };

  return (
    <Dialog
      open={open && !!group}
      onOpenChange={(v) => {
        if (!deleteGroup.isPending) onOpenChange(v);
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>
            {group ? t(($) => $.groups.delete_title, { name: group.name }) : ""}
          </DialogTitle>
          <DialogDescription>
            {skillCount > 0
              ? t(($) => $.groups.delete_desc_with_skills, { count: skillCount })
              : t(($) => $.groups.delete_desc_empty)}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            type="button"
            variant="ghost"
            onClick={() => onOpenChange(false)}
            disabled={deleteGroup.isPending}
          >
            {t(($) => $.actions.cancel)}
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={() => void handleConfirm()}
            disabled={deleteGroup.isPending}
          >
            {deleteGroup.isPending ? (
              <>
                <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                {t(($) => $.groups.deleting)}
              </>
            ) : (
              <>
                <Trash2 className="size-3" />
                {t(($) => $.groups.delete)}
              </>
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ManageSkillGroupsDialog({
  wsId,
  groups,
  countsByGroupId,
  open,
  onOpenChange,
  onCreateGroup,
  onEditGroup,
  onDeleteGroup,
}: {
  wsId: string;
  groups: SkillGroup[];
  countsByGroupId: ReadonlyMap<string, number>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreateGroup: () => void;
  onEditGroup: (group: SkillGroup) => void;
  onDeleteGroup: (group: SkillGroup) => void;
}) {
  const { t } = useT("skills");
  const reorder = useReorderSkillGroups(wsId, {
    onError: (err) => {
      toast.error(err.message || t(($) => $.groups.reorder_failed));
    },
  });

  const move = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= groups.length) return;
    const ids = groups.map((g) => g.id);
    const [moved] = ids.splice(index, 1);
    if (!moved) return;
    ids.splice(target, 0, moved);
    reorder.mutate(ids);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.groups.manage_title)}</DialogTitle>
        </DialogHeader>

        <div
          role={groups.length > 0 ? "list" : undefined}
          className="max-h-80 space-y-1 overflow-y-auto rounded-lg border bg-card p-1.5"
        >
          {groups.length === 0 ? (
            <div className="py-6 text-center text-caption text-muted-foreground">
              {t(($) => $.groups.manage_empty)}
            </div>
          ) : (
            groups.map((group, index) => (
              <div
                key={group.id}
                role="listitem"
                className="flex items-center gap-2 rounded-md px-2 py-1.5 hover:bg-accent/50"
              >
                <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                <div className="min-w-0 flex-1">
                  <div className="truncate text-body">{group.name}</div>
                  {group.description && (
                    <div className="truncate text-caption text-muted-foreground">
                      {group.description}
                    </div>
                  )}
                </div>
                <span className="shrink-0 text-caption tabular-nums text-muted-foreground">
                  {countsByGroupId.get(group.id) ?? 0}
                </span>
                <div className="flex shrink-0 items-center gap-0.5">
                  <IconButton
                    size="sm"
                    label={t(($) => $.groups.move_up)}
                    disabled={index === 0 || reorder.isPending}
                    onClick={() => move(index, -1)}
                  >
                    <ArrowUp className="size-3.5" />
                  </IconButton>
                  <IconButton
                    size="sm"
                    label={t(($) => $.groups.move_down)}
                    disabled={index === groups.length - 1 || reorder.isPending}
                    onClick={() => move(index, 1)}
                  >
                    <ArrowDown className="size-3.5" />
                  </IconButton>
                  <IconButton
                    size="sm"
                    label={t(($) => $.groups.rename)}
                    onClick={() => onEditGroup(group)}
                  >
                    <Pencil className="size-3.5" />
                  </IconButton>
                  <IconButton
                    size="sm"
                    label={t(($) => $.groups.delete)}
                    onClick={() => onDeleteGroup(group)}
                  >
                    <Trash2 className="size-3.5 text-destructive" />
                  </IconButton>
                </div>
              </div>
            ))
          )}
        </div>

        <DialogFooter className="sm:justify-between">
          <Button type="button" variant="outline" size="sm" onClick={onCreateGroup}>
            <Plus className="size-3.5" />
            {t(($) => $.groups.new_group)}
          </Button>
          <Button type="button" size="sm" onClick={() => onOpenChange(false)}>
            {t(($) => $.groups.done)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Searchable single-select group picker with inline group creation. Used in
 * the skill detail properties panel, the batch toolbar, and the create dialog.
 */
export function SkillGroupPicker({
  wsId,
  groups,
  value,
  onSelect,
  trigger,
  align = "start",
  side = "bottom",
  allowCreate = true,
  disabled = false,
}: {
  wsId: string;
  groups: SkillGroup[];
  /** Currently selected group id, null for ungrouped, or undefined for mixed/batch. */
  value?: string | null;
  onSelect: (groupId: string | null, groupName?: string) => void;
  trigger: ReactElement;
  align?: "start" | "center" | "end";
  side?: "top" | "bottom" | "left" | "right";
  allowCreate?: boolean;
  disabled?: boolean;
}) {
  const { t } = useT("skills");
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");

  const createGroup = useCreateSkillGroup(wsId, {
    onSuccess: (created) => {
      toast.success(t(($) => $.groups.created_toast, { name: created.name }));
    },
    onError: (err) => {
      toast.error(err.message || t(($) => $.groups.create_failed));
    },
  });

  const trimmed = query.trim();
  const lowered = trimmed.toLowerCase();
  const filtered = useMemo(
    () => groups.filter((g) => g.name.toLowerCase().includes(lowered)),
    [groups, lowered],
  );
  const exactMatch = useMemo(
    () => groups.some((g) => g.name.toLowerCase() === lowered),
    [groups, lowered],
  );
  const showInlineCreate =
    allowCreate && trimmed.length > 0 && trimmed.length <= 64 && !exactMatch;

  const handleSelect = (groupId: string | null, groupName?: string) => {
    setOpen(false);
    setQuery("");
    onSelect(groupId, groupName);
  };

  const handleInlineCreate = async () => {
    if (!showInlineCreate || createGroup.isPending) return;
    try {
      const created = await createGroup.mutateAsync({ name: trimmed });
      handleSelect(created.id, created.name);
    } catch {
      // Handled by hook-level onError toast.
    }
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (disabled) return;
        setOpen(next);
        if (!next) setQuery("");
      }}
    >
      <PopoverTrigger render={trigger} />
      <PopoverContent side={side} align={align} className="w-56 p-0">
        <div className="border-b border-foreground/5 px-2.5 py-1.5">
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (isImeComposing(e)) return;
              if (e.key === "Enter" && showInlineCreate) {
                e.preventDefault();
                void handleInlineCreate();
              }
            }}
            placeholder={t(($) => $.groups.search_placeholder)}
            className="w-full bg-transparent text-body outline-none placeholder:text-muted-foreground"
            autoFocus
          />
        </div>
        <div className="max-h-60 overflow-y-auto p-1">
          {filtered.map((g) => {
            const active = value === g.id;
            return (
              <button
                key={g.id}
                type="button"
                onClick={() => handleSelect(g.id, g.name)}
                className={cn(
                  "flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-body transition-colors hover:bg-accent",
                  active && "bg-accent/60 font-medium",
                )}
              >
                <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{g.name}</span>
                {active && <Check className="size-3.5 shrink-0 text-primary" />}
              </button>
            );
          })}

          {!trimmed && (
            <>
              {filtered.length > 0 && (
                <div className="my-1 border-t border-foreground/5" />
              )}
              <button
                type="button"
                onClick={() => handleSelect(null)}
                className={cn(
                  "flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-body text-muted-foreground transition-colors hover:bg-accent hover:text-foreground",
                  value === null && "bg-accent/60 font-medium text-foreground",
                )}
              >
                <FolderMinus className="size-3.5 shrink-0" />
                <span className="min-w-0 flex-1 truncate">
                  {t(($) => $.groups.ungrouped)}
                </span>
                {value === null && (
                  <Check className="size-3.5 shrink-0 text-primary" />
                )}
              </button>
            </>
          )}

          {showInlineCreate && (
            <button
              type="button"
              disabled={createGroup.isPending}
              onClick={() => void handleInlineCreate()}
              className="mt-0.5 flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-body text-primary transition-colors hover:bg-accent"
            >
              {createGroup.isPending ? (
                <Loader2 className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />
              ) : (
                <Plus className="size-3.5 shrink-0" />
              )}
              <span className="min-w-0 flex-1 truncate">
                {t(($) => $.groups.create_inline, { name: trimmed })}
              </span>
            </button>
          )}

          {filtered.length === 0 && !showInlineCreate && (
            <div className="px-2 py-3 text-center text-caption text-muted-foreground">
              {trimmed
                ? t(($) => $.toolbar.no_results)
                : t(($) => $.toolbar.no_groups)}
            </div>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}

export function SkillGroupRowSubmenu({
  wsId,
  skillId,
  currentGroupId,
  groups,
}: {
  wsId: string;
  skillId: string;
  currentGroupId: string | null;
  groups: SkillGroup[];
}) {
  const { t } = useT("skills");
  const assign = useAssignSkillGroup(wsId, {
    onError: (err) => {
      toast.error(err.message || t(($) => $.groups.move_failed));
    },
  });

  const handleAssign = (groupId: string | null, groupName?: string) => {
    if (groupId === currentGroupId) return;
    void assign.mutateAsync({ skillIds: [skillId], groupId }).then(() => {
      toast.success(
        groupId && groupName
          ? t(($) => $.groups.moved_toast, { count: 1, group: groupName })
          : t(($) => $.groups.unassigned_toast, { count: 1 }),
      );
    }).catch(() => {
      // Handled by hook-level onError toast.
    });
  };

  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <FolderInput className="size-3.5" />
        <span>{t(($) => $.groups.move_to_group)}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-h-72 w-52 overflow-y-auto">
        {groups.length === 0 ? (
          <div className="px-2 py-2 text-center text-caption text-muted-foreground">
            {t(($) => $.toolbar.no_groups)}
          </div>
        ) : (
          groups.map((group) => {
            const active = currentGroupId === group.id;
            return (
              <DropdownMenuItem
                key={group.id}
                onClick={() => handleAssign(group.id, group.name)}
              >
                <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{group.name}</span>
                {active && <Check className="size-3.5 shrink-0 text-primary" />}
              </DropdownMenuItem>
            );
          })
        )}
        {currentGroupId !== null && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={() => handleAssign(null)}>
              <FolderMinus className="size-3.5 shrink-0 text-muted-foreground" />
              <span>{t(($) => $.groups.remove_from_group)}</span>
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}
