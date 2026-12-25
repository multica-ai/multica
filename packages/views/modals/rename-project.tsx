"use client";

import { useRef, useState } from "react";
import { onlineManager } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { useUpdateProject } from "@multica/core/projects/mutations";
import { useT } from "../i18n";
import { EmojiPicker } from "@multica/ui/components/common/emoji-picker";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";

// Workbench callers pass the current icon (including null). Legacy menus only rename.
export function RenameProjectModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data: Record<string, unknown> | null;
}) {
  const { t } = useT("modals");
  const { t: projects } = useT("projects");
  const editIcon = data != null && "icon" in data;
  const seedIcon = typeof data?.icon === "string" ? data.icon : null;
  const [icon, setIcon] = useState(seedIcon);
  const [pickerOpen, setPickerOpen] = useState(data?.openPicker === true);
  const heading = editIcon ? projects(($) => $.detail.edit_identity) : t(($) => $.rename_project.title);
  const projectId = typeof data?.projectId === "string" ? data.projectId : "";
  const seedTitle = typeof data?.title === "string" ? data.title : "";
  const [title, setTitle] = useState(seedTitle);
  const inputRef = useRef<HTMLInputElement>(null);
  const updateProject = useUpdateProject();
  const pending = updateProject.isPending;

  // Open with the current name selected so the first keystroke replaces it.
  // The popup's content mounts after this component does, so this runs when
  // the dialog moves focus in rather than from an effect here.
  const focusNameInput = () => {
    const input = inputRef.current;
    input?.select();
    return input;
  };

  const trimmed = title.trim();
  const titleChanged = trimmed !== seedTitle.trim();
  // Not gated on "empty" or "unchanged": handleSubmit explains the first and
  // closes on the second, so the button never becomes a dead control.
  const canSubmit = !!projectId && !pending;

  const handleSubmit = async () => {
    if (pending || !projectId) return;
    // The user cleared the field on purpose; say why nothing was saved rather
    // than closing as if it had been.
    if (!trimmed) {
      toast.error(t(($) => $.rename_project.title_required));
      return;
    }
    if (!titleChanged && icon === seedIcon) {
      onClose();
      return;
    }
    if (!onlineManager.isOnline()) {
      toast.error(
        editIcon ? projects(($) => $.detail.identity_offline) : t(($) => $.rename_project.offline_error),
      );
      return;
    }
    try {
      await updateProject.mutateAsync({
        id: projectId,
        ...(titleChanged && { title: trimmed }),
        ...(icon !== seedIcon && { icon }),
      });
      toast.success(
        editIcon ? projects(($) => $.detail.identity_saved) : t(($) => $.rename_project.toast_renamed),
      );
      onClose();
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : editIcon
            ? projects(($) => $.detail.identity_failed)
            : t(($) => $.rename_project.toast_failed),
      );
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        // The write is already in flight; closing now would drop its outcome.
        if (!v && !pending) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent className="sm:max-w-md" initialFocus={data?.openPicker ? false : focusNameInput}>
        <DialogHeader>
          <DialogTitle>{heading}</DialogTitle>
        </DialogHeader>
        <form
          className="flex items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            void handleSubmit();
          }}
        >
          {editIcon && (
            <Popover open={pickerOpen} onOpenChange={setPickerOpen}>
              <PopoverTrigger
                render={
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    disabled={pending}
                    aria-label={projects(($) => $.detail.icon_tooltip)}
                  >
                    {icon || "📁"}
                  </Button>
                }
              />
              <PopoverContent align="start" className="max-h-[var(--available-height)] w-auto max-w-[var(--available-width)] overflow-auto p-0">
                <EmojiPicker onSelect={(emoji) => {
                  setIcon(emoji);
                  setPickerOpen(false);
                }} />
              </PopoverContent>
            </Popover>
          )}
          <Input
            className="min-w-0 flex-1"
            ref={inputRef}
            value={title}
            disabled={pending}
            placeholder={t(($) => $.rename_project.placeholder)}
            aria-label={editIcon ? t(($) => $.rename_project.placeholder) : heading}
            onChange={(event) => setTitle(event.target.value)}
          />
        </form>
        {editIcon && (
          <p className="text-caption text-muted-foreground">{projects(($) => $.detail.identity_hint)}</p>
        )}
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={pending}
            onClick={onClose}
          >
            {t(($) => $.common.cancel)}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={!canSubmit}
            aria-busy={pending}
            onClick={() => void handleSubmit()}
          >
            {pending && <Spinner className="size-3.5" aria-hidden="true" />}
            {t(($) => $.rename_project.submit)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
