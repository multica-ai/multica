"use client";

import { useMemo, useState } from "react";
import { api } from "@multica/core/api";
import type { SquadMember } from "@multica/core/types";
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
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "../../i18n";
import { EnvVarEditor, type EnvVarEditorSource } from "../../agents/components/tabs/env-var-editor";

// Edits one squad member's own environment variables through the shared env
// editor. The member row carries only a key count, so nothing is fetched
// until the user opens the editor — each read is audited server-side — and
// the endpoint never serves a value: existing variables come back masked, so
// the editor can add, replace and remove them without ever holding a secret.
//
// The dialog is bound to the squadId / member it was mounted with: both are
// the submit target, so a parent that keeps it mounted across a route change
// cannot redirect a save to another squad.
export function SquadMemberEnvDialog({
  squadId,
  member,
  memberName,
  onClose,
  onSaved,
}: {
  squadId: string;
  member: SquadMember;
  memberName: string;
  onClose: () => void;
  // Called after a successful save so the owner refreshes the member list and
  // its key count.
  onSaved: () => void;
}) {
  const { t } = useT("squads");
  const [dirty, setDirty] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);

  // The submit target is frozen at mount. A parent that keeps this dialog
  // mounted across a route change must not be able to redirect a save to
  // another squad or member, and the editor's own state belongs to this
  // member alone.
  const [target] = useState(() => ({ squadId, member }));

  const source = useMemo<EnvVarEditorSource>(
    () => ({
      keyCount: target.member.custom_env_key_count ?? 0,
      reveal: async () =>
        (await api.getSquadMemberEnv(target.squadId, target.member.member_id)).custom_env,
      save: async (env) =>
        (await api.updateSquadMemberEnv(target.squadId, target.member.member_id, {
          custom_env: env,
        })).custom_env,
    }),
    [target],
  );

  // A dirty editor is only left through the discard confirmation, so closing
  // can never drop unsaved variables without the user saying so.
  const requestClose = () => {
    if (dirty) {
      setConfirmDiscard(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <Dialog open onOpenChange={(open) => { if (!open) requestClose(); }}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{t(($) => $.member_env_dialog.title)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.member_env_dialog.description, { name: memberName })}
            </DialogDescription>
          </DialogHeader>

          <p className="text-caption text-muted-foreground">
            {t(($) => $.member_env_dialog.masked_hint)}
          </p>

          <EnvVarEditor
            source={source}
            intro={
              <p>{t(($) => $.member_env_dialog.scope_hint, { name: memberName })}</p>
            }
            maskedValues
            onDirtyChange={setDirty}
            onSaved={onSaved}
          />

          <DialogFooter>
            <Button variant="outline" onClick={requestClose}>
              {t(($) => $.member_env_dialog.close)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {confirmDiscard && (
        <AlertDialog open onOpenChange={(open) => { if (!open) setConfirmDiscard(false); }}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{t(($) => $.member_env_dialog.discard_title)}</AlertDialogTitle>
              <AlertDialogDescription>
                {t(($) => $.member_env_dialog.discard_description)}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>{t(($) => $.member_env_dialog.keep_editing)}</AlertDialogCancel>
              <AlertDialogAction variant="destructive" onClick={onClose}>
                {t(($) => $.member_env_dialog.discard)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </>
  );
}
