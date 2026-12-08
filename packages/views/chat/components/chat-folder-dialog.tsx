"use client";

import { useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import type { ChatFolder, ChatSession } from "@multica/core/types";

import { useT } from "../../i18n";

export type ChatFolderAction =
  | { kind: "create" }
  | { kind: "rename" | "delete"; folder: ChatFolder }
  | { kind: "move"; session: ChatSession };

export function ChatFolderDialog({
  action, folders, onClose, onSubmit,
}: {
  action: ChatFolderAction;
  folders: ChatFolder[];
  onClose: () => void;
  onSubmit: (value: string) => Promise<void>;
}) {
  const { t } = useT("chat");
  const { t: common } = useT("common");
  const [value, setValue] = useState(
    action.kind === "rename" ? action.folder.name
      : action.kind === "move" ? action.session.folder_id ?? "" : "",
  );
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  const names = action.kind === "create" || action.kind === "rename";
  const title = {
    create: t(($) => $.folders.create),
    rename: t(($) => $.folders.rename),
    delete: t(($) => $.folders.delete),
    move: t(($) => $.folders.move),
  }[action.kind];
  const isDelete = action.kind === "delete";
  const label = names ? t(($) => $.folders.name) : t(($) => $.folders.destination);
  const valid = isDelete || action.kind === "move" || Boolean(value.trim());

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !saving) onClose(); }}>
      <DialogContent>
        <form
          className="flex flex-col gap-4"
          onSubmit={async (event) => {
            event.preventDefault();
            if (!valid || saving) return;
            setSaving(true);
            setFailed(false);
            try {
              await onSubmit(value.trim());
              onClose();
            } catch {
              setFailed(true);
              setSaving(false);
            }
          }}
        >
          <DialogHeader>
            <DialogTitle>{title}</DialogTitle>
            {isDelete && <DialogDescription>{t(($) => $.folders.delete_description)}</DialogDescription>}
          </DialogHeader>
          {!isDelete && (
            <label className="flex flex-col gap-2 text-body">
              {label}
              {names ? (
                <Input value={value} onChange={(event) => setValue(event.target.value)} maxLength={100} required />
              ) : (
                <select
                  className="h-9 rounded-md border border-input bg-background px-2 text-body"
                  value={value}
                  onChange={(event) => setValue(event.target.value)}
                >
                  <option value="">{t(($) => $.folders.ungrouped)}</option>
                  {folders.map((folder) => <option key={folder.id} value={folder.id}>{folder.name}</option>)}
                </select>
              )}
            </label>
          )}
          {failed && <p className="text-caption text-destructive" role="alert">{t(($) => $.folders.error)}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={onClose}>
              {common(($) => $.cancel)}
            </Button>
            <Button type="submit" variant={isDelete ? "destructive" : "default"} disabled={saving || !valid}>
              {isDelete ? common(($) => $.delete) : common(($) => $.save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
