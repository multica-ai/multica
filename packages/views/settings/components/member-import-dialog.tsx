"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Loader2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Badge } from "@multica/ui/components/ui/badge";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Label } from "@multica/ui/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import type { MemberImportRole } from "@multica/core/types";
import {
  memberImportCandidatesOptions,
  memberImportSourcesOptions,
} from "@multica/core/workspace/queries";
import { useImportMembers } from "@multica/core/workspace/mutations";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";

interface MemberImportDialogProps {
  wsId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function MemberImportDialog({ wsId, open, onOpenChange }: MemberImportDialogProps) {
  const { t } = useT("settings");
  const sources = useQuery(memberImportSourcesOptions(wsId, open)).data ?? [];
  const [pickedSourceId, setSourceId] = useState<string | null>(null);
  // A single source needs no choice.
  const sourceId = pickedSourceId ?? (sources.length === 1 ? sources[0]!.id : null);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const candidatesQuery = useQuery(memberImportCandidatesOptions(wsId, open ? sourceId : null));
  const candidates = candidatesQuery.data ?? [];
  const importMembers = useImportMembers(wsId);
  const pending = importMembers.isPending;

  const roleLabel: Record<MemberImportRole, string> = {
    admin: t(($) => $.members.roles.admin.label),
    member: t(($) => $.members.roles.member.label),
  };
  const sourceItems = sources.map((source) => ({ value: source.id, label: source.name }));
  // Selections survive a candidate refetch; only ids still listed are sent.
  const selectedIds = candidates.filter((c) => selected.has(c.user_id)).map((c) => c.user_id);
  const allSelected = candidates.length > 0 && selectedIds.length === candidates.length;

  const reset = () => {
    setSourceId(null);
    setSelected(new Set());
  };
  const close = () => {
    onOpenChange(false);
    reset();
  };
  const toggle = (userId: string, checked: boolean) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (checked) next.add(userId);
      else next.delete(userId);
      return next;
    });
  };

  const submit = () => {
    if (!sourceId || selectedIds.length === 0) return;
    // The toasts hang off the request promise, not per-call callbacks, so they
    // still fire if the settings page unmounts before the import settles.
    importMembers
      .mutateAsync({ source_workspace_id: sourceId, user_ids: selectedIds })
      .then(
        (result) => {
          if (result.added.length > 0) {
            toast.success(t(($) => $.members.toast_import_done, { count: result.added.length }));
          }
          if (result.skipped.length > 0) {
            toast.warning(t(($) => $.members.toast_import_skipped, { count: result.skipped.length }));
          }
          close();
        },
        () => {
          toast.error(t(($) => $.members.toast_import_failed));
        },
      );
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !pending) close();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.members.import_title)}</DialogTitle>
          <DialogDescription>{t(($) => $.members.import_description)}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="member-import-source">{t(($) => $.members.import_source_label)}</Label>
            <Select
              items={sourceItems}
              value={sourceId}
              onValueChange={(value) => {
                setSourceId(value as string | null);
                setSelected(new Set());
              }}
            >
              <SelectTrigger id="member-import-source" className="w-full">
                <SelectValue placeholder={t(($) => $.members.import_source_placeholder)} />
              </SelectTrigger>
              <SelectContent>
                {sources.map((source) => (
                  <SelectItem key={source.id} value={source.id}>
                    {source.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          {sourceId ? (
            candidatesQuery.isPending ? (
              <div className="flex justify-center py-6">
                <Loader2 className="size-4 animate-spin text-muted-foreground" />
              </div>
            ) : candidates.length === 0 ? (
              <p className="py-4 text-center text-body text-muted-foreground">
                {t(($) => $.members.import_empty)}
              </p>
            ) : (
              <div className="space-y-2">
                <label className="flex cursor-pointer items-center gap-3 px-1 text-body font-medium">
                  <Checkbox
                    aria-label={t(($) => $.members.import_select_all)}
                    checked={allSelected}
                    indeterminate={!allSelected && selectedIds.length > 0}
                    onCheckedChange={(checked) =>
                      setSelected(checked ? new Set(candidates.map((c) => c.user_id)) : new Set())
                    }
                  />
                  {t(($) => $.members.import_select_all)}
                </label>
                <ul className="max-h-72 space-y-1 overflow-y-auto rounded-lg border p-1">
                  {candidates.map((candidate) => (
                    <li key={candidate.user_id}>
                      <label className="flex cursor-pointer items-center gap-3 rounded-md px-2 py-1.5 hover:bg-surface-hover">
                        <Checkbox
                          aria-label={candidate.name}
                          checked={selected.has(candidate.user_id)}
                          onCheckedChange={(checked) => toggle(candidate.user_id, checked)}
                        />
                        <ActorAvatar
                          actorType="member"
                          actorId={candidate.user_id}
                          name={candidate.name}
                          avatarUrl={candidate.avatar_url}
                          profileRequiresDirectoryEntry
                        />
                        <span className="min-w-0 flex-1">
                          <span className="block truncate text-body font-medium">{candidate.name}</span>
                          <span className="block truncate text-caption text-muted-foreground">
                            {candidate.email}
                          </span>
                        </span>
                        <Badge variant="secondary" className="shrink-0">
                          {roleLabel[candidate.target_role]}
                        </Badge>
                      </label>
                    </li>
                  ))}
                </ul>
              </div>
            )
          ) : null}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={close} disabled={pending}>
            {t(($) => $.members.confirm_cancel)}
          </Button>
          <Button
            onClick={submit}
            disabled={pending || selectedIds.length === 0}
            aria-busy={pending || undefined}
          >
            {pending
              ? t(($) => $.members.importing)
              : t(($) => $.members.import_submit, { count: selectedIds.length })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
