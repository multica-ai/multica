"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Building2,
  ChevronDown,
  Copy,
  Crown,
  Download,
  Loader2,
  X,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useModalStore } from "@multica/core/modals";
import { useSquadImportHandoffStore } from "@multica/core/squads/stores";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import type { SquadExportMember, Workspace } from "@multica/core/types";
import {
  Dialog,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { ActorAvatar as ActorAvatarBase } from "@multica/ui/components/common/actor-avatar";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../common/actor-avatar";
import { WorkspaceAvatar } from "../workspace/workspace-avatar";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";

const EMPTY_WORKSPACES: Workspace[] = [];

function triggerBlobDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.style.display = "none";
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ExportSquadModal({
  open = true,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open?: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data?: Record<string, unknown> | null;
}) {
  const { t } = useT("squads");
  const wsId = useWorkspaceId();
  const currentWorkspace = useCurrentWorkspace();
  const router = useNavigation();

  const squadId = typeof data?.squadId === "string" ? data.squadId : "";
  const initialSquadName =
    typeof data?.squadName === "string" ? data.squadName : "";

  const {
    data: preview,
    isPending,
    isError,
  } = useQuery({
    queryKey: ["squads", wsId, squadId, "export-preview"],
    queryFn: () => api.getSquadExportPreview(squadId),
    enabled: !!wsId && !!squadId && open,
    refetchOnWindowFocus: false,
  });

  const { data: workspaces = EMPTY_WORKSPACES } = useQuery(workspaceListOptions());

  const [selectedMemberKeys, setSelectedMemberKeys] = useState<Set<string> | null>(null);
  const [selectedSkillIds, setSelectedSkillIds] = useState<Set<string> | null>(null);
  const [busyAction, setBusyAction] = useState<"download" | "copy" | null>(null);

  useEffect(() => {
    if (!preview) return;
    setSelectedMemberKeys(
      (prev) =>
        prev ??
        new Set(
          preview.members
            .filter((m) => m.accessible && (!m.is_archived || m.is_leader))
            .map((m) => m.key),
        ),
    );
    setSelectedSkillIds(
      (prev) =>
        prev ??
        new Set(
          preview.skills
            .filter((s) => !s.unsafe_source_url && !s.unsafe_content)
            .map((s) => s.id),
        ),
    );
  }, [preview]);

  const squadName = preview?.squad.name || initialSquadName;

  const activeMemberKeys = useMemo(
    () => selectedMemberKeys ?? new Set<string>(),
    [selectedMemberKeys],
  );
  const activeSkillIds = useMemo(
    () => selectedSkillIds ?? new Set<string>(),
    [selectedSkillIds],
  );

  // Skills referenced by currently selected agent members.
  const selectedAgentIds = useMemo(() => {
    const ids = new Set<string>();
    for (const m of preview?.members ?? []) {
      if (m.member_type === "agent" && activeMemberKeys.has(m.key)) {
        ids.add(m.member_id);
      }
    }
    return ids;
  }, [preview, activeMemberKeys]);

  const visibleSkills = useMemo(
    () =>
      (preview?.skills ?? []).filter((s) =>
        s.agent_ids.some((aid) => selectedAgentIds.has(aid)),
      ),
    [preview, selectedAgentIds],
  );

  const selectedVisibleSkillIds = useMemo(
    () =>
      visibleSkills
        .filter((s) => !s.unsafe_source_url && !s.unsafe_content && activeSkillIds.has(s.id))
        .map((s) => s.id),
    [visibleSkills, activeSkillIds],
  );

  const hasUnsafeUrlSkills = useMemo(
    () => visibleSkills.some((s) => s.unsafe_source_url),
    [visibleSkills],
  );

  const unsafeContentFiles = useMemo(
    () =>
      visibleSkills
        .filter((s) => s.unsafe_content)
        .flatMap((s) => s.unsafe_files ?? []),
    [visibleSkills],
  );

  const hasUnsafeContentSkills = useMemo(
    () => visibleSkills.some((s) => s.unsafe_content),
    [visibleSkills],
  );

  const selectableMembers = useMemo(
    () => (preview?.members ?? []).filter((m) => m.accessible),
    [preview],
  );

  const otherWorkspaces = useMemo(
    () =>
      workspaces.filter(
        (w) => w.slug !== currentWorkspace?.slug && w.id !== currentWorkspace?.id,
      ),
    [workspaces, currentWorkspace],
  );

  const toggleMember = (member: SquadExportMember, checked: boolean) => {
    if (member.is_leader || !member.accessible) return;
    setSelectedMemberKeys((prev) => {
      const next = new Set(prev ?? []);
      if (checked) next.add(member.key);
      else next.delete(member.key);
      return next;
    });
  };

  const toggleSkill = (skillId: string, checked: boolean, unsafe?: boolean) => {
    if (unsafe) return;
    setSelectedSkillIds((prev) => {
      const next = new Set(prev ?? []);
      if (checked) next.add(skillId);
      else next.delete(skillId);
      return next;
    });
  };

  const exportPayload = () => ({
    include_member_keys: Array.from(activeMemberKeys),
    include_skill_ids: selectedVisibleSkillIds,
  });

  const handleDownload = async () => {
    if (!squadId || busyAction) return;
    setBusyAction("download");
    try {
      const { blob, filename } = await api.exportSquad(squadId, exportPayload());
      triggerBlobDownload(blob, filename);
      toast.success(t(($) => $.export_dialog.toast_downloaded));
      onClose();
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.export_dialog.toast_failed),
      );
    } finally {
      setBusyAction(null);
    }
  };

  const handleCopyToWorkspace = async (targetSlug: string) => {
    if (!squadId || busyAction) return;
    setBusyAction("copy");
    try {
      const { blob, filename } = await api.exportSquad(squadId, exportPayload());
      const file = new File([blob], filename, { type: "application/zip" });
      const sourceWorkspaceName = currentWorkspace?.name ?? "";

      if (targetSlug === currentWorkspace?.slug) {
        useModalStore.getState().open("import-squad", {
          initialFile: file,
          squadName,
          sourceWorkspaceName,
        });
        return;
      }

      if (router.workspacesInOtherWindows?.().includes(targetSlug)) {
        triggerBlobDownload(blob, filename);
        toast.info(t(($) => $.export_dialog.other_window_fallback));
        onClose();
        return;
      }

      useSquadImportHandoffStore.getState().setPending({
        targetSlug,
        file,
        squadName,
        sourceWorkspaceName,
      });
      onClose();
      router.push(paths.workspace(targetSlug).squads());
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.export_dialog.toast_failed),
      );
    } finally {
      setBusyAction(null);
    }
  };

  const canExport = !!preview && activeMemberKeys.size > 0 && busyAction === null;

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen && !busyAction) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        showCloseButton={false}
        className="flex !h-auto !max-h-[85%] !w-full !max-w-[560px] flex-col gap-0 overflow-hidden p-0"
      >
        {/* Header */}
        <div className="flex shrink-0 items-start justify-between gap-3 border-b px-5 pt-4 pb-3">
          <div className="min-w-0">
            <DialogTitle className="truncate text-title-sm font-medium">
              {t(($) => $.export_dialog.title, { name: squadName })}
            </DialogTitle>
            <p className="mt-0.5 text-caption text-muted-foreground">
              {t(($) => $.export_dialog.description)}
            </p>
          </div>
          <button
            type="button"
            disabled={busyAction !== null}
            onClick={onClose}
            aria-label={t(($) => $.export_dialog.cancel)}
            className="rounded-sm p-1 text-faint-foreground transition-colors hover:bg-accent/60 hover:text-muted-foreground"
          >
            <X className="size-3.5" />
          </button>
        </div>

        {/* Body */}
        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {isPending ? (
            <div className="space-y-3">
              <Skeleton className="h-4 w-24" />
              <Skeleton className="h-32 w-full rounded-lg" />
              <Skeleton className="h-4 w-24" />
              <Skeleton className="h-16 w-full rounded-lg" />
            </div>
          ) : isError || !preview ? (
            <p role="alert" className="text-caption text-destructive">
              {t(($) => $.export_dialog.load_failed)}
            </p>
          ) : (
            <>
              {/* Members */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between">
                  <span className="text-caption font-medium text-muted-foreground">
                    {t(($) => $.export_dialog.members_label)}
                  </span>
                  <span className="text-caption text-muted-foreground tabular-nums">
                    {t(($) => $.export_dialog.selected_count, {
                      selected: activeMemberKeys.size,
                      total: selectableMembers.length,
                    })}
                  </span>
                </div>
                <div className="divide-y divide-border rounded-lg border border-border bg-surface">
                  {preview.members.map((m) => {
                    const checked = activeMemberKeys.has(m.key);
                    const disabled = m.is_leader || !m.accessible || busyAction !== null;
                    const isHuman = m.member_type === "member";
                    const initials = (m.name || m.role || "M")
                      .slice(0, 2)
                      .toUpperCase();
                    return (
                      <label
                        key={m.key}
                        className={cn(
                          "flex items-center gap-2.5 px-3 py-2",
                          disabled ? "cursor-default" : "cursor-pointer hover:bg-accent/30",
                          (!checked || !m.accessible) && "bg-muted/20 opacity-60",
                        )}
                      >
                        <Checkbox
                          checked={checked}
                          disabled={disabled}
                          onCheckedChange={(val) => toggleMember(m, val === true)}
                        />
                        {m.accessible ? (
                          <ActorAvatar
                            actorType={m.member_type}
                            actorId={m.member_id}
                            size="xs"
                          />
                        ) : (
                          <ActorAvatarBase
                            name={m.name}
                            initials={initials}
                            isAgent={!isHuman}
                            size="xs"
                          />
                        )}
                        <div className="flex min-w-0 flex-1 items-center gap-1.5">
                          <span className="truncate text-label font-medium text-foreground">
                            {isHuman
                              ? m.role || t(($) => $.export_dialog.human_slot_default)
                              : m.name}
                          </span>
                          {m.is_leader ? (
                            <span className="inline-flex shrink-0 items-center gap-0.5 rounded-xs bg-muted px-1.5 py-0.5 text-micro font-medium text-foreground">
                              <Crown className="size-2.5" />
                              {t(($) => $.members_tab.leader_chip)}
                            </span>
                          ) : isHuman ? (
                            <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                              {t(($) => $.export_dialog.human_slot_badge)}
                            </span>
                          ) : !m.accessible ? (
                            <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                              {t(($) => $.export_dialog.inaccessible_badge)}
                            </span>
                          ) : m.is_archived ? (
                            <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                              {t(($) => $.profile_card.archived)}
                            </span>
                          ) : (
                            <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                              {t(($) => $.member_type.agent)}
                            </span>
                          )}
                        </div>
                        <span className="max-w-[180px] shrink-0 truncate text-caption text-muted-foreground">
                          {isHuman
                            ? t(($) => $.export_dialog.human_slot_hint)
                            : m.role}
                        </span>
                      </label>
                    );
                  })}
                </div>
              </div>

              {/* Linked skills */}
              {visibleSkills.length > 0 ? (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-caption font-medium text-muted-foreground">
                      {t(($) => $.export_dialog.skills_label)}
                    </span>
                    <span className="text-caption text-muted-foreground tabular-nums">
                      {t(($) => $.export_dialog.selected_count, {
                        selected: selectedVisibleSkillIds.length,
                        total: visibleSkills.length,
                      })}
                    </span>
                  </div>
                  <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                    {visibleSkills.map((sk) => {
                      const unsafeUrl = !!sk.unsafe_source_url;
                      const unsafeContent = !!sk.unsafe_content;
                      const unsafe = unsafeUrl || unsafeContent;
                      const checked = !unsafe && activeSkillIds.has(sk.id);
                      const external =
                        !unsafe &&
                        !!sk.source_url &&
                        (sk.origin_type === "github" ||
                          sk.origin_type === "skills_sh" ||
                          sk.origin_type === "clawhub");
                      return (
                        <label
                          key={sk.id}
                          title={
                            unsafeContent && sk.unsafe_files?.length
                              ? sk.unsafe_files.join(", ")
                              : undefined
                          }
                          className={cn(
                            "flex items-center justify-between gap-2 rounded-md border border-border bg-surface px-2.5 py-1.5",
                            unsafe
                              ? "cursor-not-allowed bg-muted/20 opacity-75"
                              : "cursor-pointer hover:bg-accent/30",
                            !checked && !unsafe && "opacity-60",
                          )}
                        >
                          <div className="flex min-w-0 items-center gap-2">
                            <Checkbox
                              checked={checked}
                              disabled={unsafe || busyAction !== null}
                              onCheckedChange={(val) =>
                                toggleSkill(sk.id, val === true, unsafe)
                              }
                            />
                            <span className="truncate font-mono text-caption text-foreground">
                              {sk.name}
                            </span>
                          </div>
                          <span
                            className={cn(
                              "shrink-0 text-micro",
                              unsafe
                                ? "font-medium text-warning"
                                : "text-muted-foreground",
                            )}
                          >
                            {unsafeUrl
                              ? t(($) => $.export_dialog.skill_origin_unsafe)
                              : unsafeContent
                                ? t(($) => $.export_dialog.skill_origin_unsafe_file)
                                : external
                                  ? t(($) => $.export_dialog.skill_origin_link)
                                  : t(($) => $.export_dialog.skill_origin_bundled)}
                          </span>
                        </label>
                      );
                    })}
                  </div>
                  {hasUnsafeUrlSkills ? (
                    <p role="status" className="text-caption text-warning">
                      {t(($) => $.export_dialog.unsafe_skill_hint)}
                    </p>
                  ) : null}
                  {hasUnsafeContentSkills ? (
                    <p role="status" className="text-caption text-warning">
                      {t(($) => $.export_dialog.unsafe_file_hint, {
                        files: unsafeContentFiles.join(", "),
                      })}
                    </p>
                  ) : null}
                </div>
              ) : null}
            </>
          )}
        </div>

        {/* Footer */}
        <div className="flex shrink-0 items-center justify-between gap-2 border-t bg-muted/30 px-5 py-3">
          {currentWorkspace ? (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={!canExport}
                  >
                    {busyAction === "copy" ? (
                      <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <Building2 className="size-3.5" />
                    )}
                    {t(($) => $.export_dialog.copy_to_workspace)}
                    <ChevronDown className="size-3 text-muted-foreground" />
                  </Button>
                }
              />
              <DropdownMenuContent align="start" className="w-60">
                <DropdownMenuGroup>
                  <DropdownMenuLabel className="text-micro font-medium text-muted-foreground">
                    {t(($) => $.export_dialog.copy_menu_hint)}
                  </DropdownMenuLabel>
                  {otherWorkspaces.map((ws) => (
                    <DropdownMenuItem
                      key={ws.id}
                      onClick={() => void handleCopyToWorkspace(ws.slug)}
                    >
                      <WorkspaceAvatar
                        name={ws.name}
                        avatarUrl={ws.avatar_url}
                        size="sm"
                        radius="md"
                      />
                      <span className="min-w-0 flex-1 truncate">{ws.name}</span>
                    </DropdownMenuItem>
                  ))}
                  {otherWorkspaces.length > 0 ? <DropdownMenuSeparator /> : null}
                  <DropdownMenuItem
                    onClick={() => void handleCopyToWorkspace(currentWorkspace.slug)}
                  >
                    <Copy className="size-3.5 text-muted-foreground" />
                    <span className="min-w-0 flex-1 truncate">
                      {t(($) => $.export_dialog.copy_same_workspace, {
                        workspace: currentWorkspace.name,
                      })}
                    </span>
                  </DropdownMenuItem>
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
          ) : (
            <div />
          )}

          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={busyAction !== null}
              onClick={onClose}
            >
              {t(($) => $.export_dialog.cancel)}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={!canExport}
              onClick={() => void handleDownload()}
            >
              {busyAction === "download" ? (
                <>
                  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  {t(($) => $.export_dialog.exporting)}
                </>
              ) : (
                <>
                  <Download className="size-3.5" />
                  {t(($) => $.export_dialog.download)}
                </>
              )}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
