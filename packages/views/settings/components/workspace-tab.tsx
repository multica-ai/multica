"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { Copy, Maximize2, Minimize2, Trash2 } from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import { Collapsible, CollapsibleContent } from "@multica/ui/components/ui/collapsible";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogCancel,
  AlertDialogAction,
} from "@multica/ui/components/ui/alert-dialog";
import { toast } from "sonner";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { isImeComposing } from "@multica/core/utils";
import { useLeaveWorkspace, useDeleteWorkspace } from "@multica/core/workspace/mutations";
import {
  memberListOptions,
  workspaceKeys,
  workspaceListOptions,
} from "@multica/core/workspace/queries";
import { issueKeys } from "@multica/core/issues/queries";
import {
  deriveRequireIssueProject,
  REQUIRE_ISSUE_PROJECT_SETTING,
} from "@multica/core/workspace/settings";
import { api, errorCode, WORKSPACE_SUBSCRIPTION_ACTIVE_CODE } from "@multica/core/api";
import {
  resolvePostAuthDestination,
  useCurrentWorkspace,
  useHasOnboarded,
} from "@multica/core/paths";
import { setCurrentWorkspace } from "@multica/core/platform";
import type { Workspace } from "@multica/core/types";
import { AvatarUploadControl } from "../../common/avatar-upload-control";
import { useNavigation } from "../../navigation";
import { privateProjectOverviewOptions } from "@multica/core/projects/queries";
import { PrivateProjectsSection } from "./private-projects-section";
import { useT } from "../../i18n";
import {
  SettingsCard,
  SettingsReadOnlyNotice,
  SettingsRow,
  SettingsSaveState,
  SettingsSection,
  SettingsTab,
  type SettingsSaveStatus,
} from "./settings-layout";
import { useAutoSave } from "./use-auto-save";
import { useEditedValue } from "./use-edited-value";

interface WorkspaceDetailsDraft {
  name: string;
  description: string;
  context: string;
}

function workspaceDetailsEqual(
  left: WorkspaceDetailsDraft,
  right: WorkspaceDetailsDraft,
) {
  return (
    left.name === right.name &&
    left.description === right.description &&
    left.context === right.context
  );
}

export function WorkspaceTab() {
  const { t } = useT("settings");
  const { t: tc } = useT("common");
  const user = useAuthStore((s) => s.user);
  const workspace = useCurrentWorkspace();
  // Derive the id from useCurrentWorkspace instead of the throwing
  // useWorkspaceId: this component can legitimately render while the
  // workspace is gone from the list cache but the URL slug hasn't changed
  // yet (post-delete invalidation before navigation completes, or an
  // external delete of the workspace we're on). The `!workspace` guard
  // below renders null for that window; a throwing hook would crash first.
  const wsId = workspace?.id;
  const { data: members = [], isFetched: membersFetched } = useQuery({
    ...memberListOptions(wsId ?? ""),
    enabled: !!wsId,
  });
  const qc = useQueryClient();
  const leaveWorkspace = useLeaveWorkspace();
  const deleteWorkspace = useDeleteWorkspace();
  const navigation = useNavigation();
  const hasOnboarded = useHasOnboarded();

  /**
   * Send the user to a safe URL, computed from the current cached workspace
   * list minus the workspace that's going away.
   *
   * Call ordering differs per flow:
   *   - Delete calls this AFTER the mutation succeeds. The realtime
   *     `workspace:deleted` handler skips self-initiated deletes (see
   *     pending-delete.ts), so nothing races this navigation.
   *   - Leave still calls this BEFORE the mutation fires: `member:removed`
   *     has no self-initiated marker yet, so if the user were still on the
   *     workspace's URL when that event arrives, the realtime handler in
   *     `use-realtime-sync.ts` would trigger a parallel full-page relocate
   *     that races the mutation's `invalidateQueries` refetch — the loser's
   *     in-flight fetch gets cancelled, surfacing as an unhandled
   *     `CancelledError`. Navigating first makes the handler's
   *     "current === lost workspace" check fail and its relocate no-op.
   *     Known debt: give leave the same await-then-navigate shape as delete.
   */
  const navigateAwayFromCurrentWorkspace = () => {
    const cachedList =
      qc.getQueryData<Workspace[]>(workspaceListOptions().queryKey) ?? [];
    const remaining = cachedList.filter((w) => w.id !== workspace?.id);
    // Clear the workspace-context singleton BEFORE navigating. Three
    // downstream consumers read it:
    //  1. Realtime relocate handlers' "current === lost workspace" check
    //     (`member:removed` for leave; also a second line of defense for
    //     delete) — if the singleton still points at the lost workspace
    //     when the WS event arrives, they fire a parallel full-page
    //     relocate that races this navigation.
    //  2. Chrome gating (`{slug && <AppSidebar />}` on desktop) — if the
    //     singleton lingers, the sidebar stays mounted while the deleted
    //     workspace is no longer in the list, and `useWorkspaceId` throws.
    //  3. API client's `X-Workspace-Slug` header — stale header post-
    //     delete is at best a 404, at worst leaks into the next query.
    // WorkspaceRouteLayout re-sets the singleton when a new workspace's
    // route mounts; clearing here is safe — either the next workspace
    // takes over immediately, or the new-workspace overlay takes over
    // (which has no workspace context, so null is correct).
    setCurrentWorkspace(null, null);
    navigation.push(resolvePostAuthDestination(remaining, hasOnboarded));
  };

  const nameField = useEditedValue(workspace?.name ?? "", workspace?.id);
  const descriptionField = useEditedValue(workspace?.description ?? "", workspace?.id);
  const contextField = useEditedValue(workspace?.context ?? "", workspace?.id);
  const name = nameField.value;
  const description = descriptionField.value;
  const context = contextField.value;
  const [prefixDraft, setPrefixDraft] = useState<string | null>(null);
  const [prefixSaveStatus, setPrefixSaveStatus] =
    useState<SettingsSaveStatus>("idle");
  const [actionId, setActionId] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    description: string;
    variant?: "destructive";
    onConfirm: () => Promise<void>;
  } | null>(null);
  const [contextExpanded, setContextExpanded] = useState(false);
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const [deleteTyped, setDeleteTyped] = useState("");
  const [savingRequireProject, setSavingRequireProject] = useState(false);

  const currentMember = members.find((m) => m.user_id === user?.id) ?? null;
  const canManageWorkspace = currentMember?.role === "owner" || currentMember?.role === "admin";
  const isOwner = currentMember?.role === "owner";
  // The optional owner-only section sits immediately above destructive
  // actions. Keep those targets out of the way until its presence is known.
  const { isLoading: privateProjectsLoading } = useQuery({
    ...privateProjectOverviewOptions(wsId ?? ""),
    enabled: !!wsId && membersFetched && isOwner,
  });
  // Mirror the backend invariant (server/internal/handler/workspace.go:569):
  // a workspace must always have at least one owner, so the sole owner can't
  // leave. Pre-flight here instead of letting the 400 round-trip become a
  // confusing toast — disable Leave and tell the user what they need to do.
  const ownerCount = members.filter((m) => m.role === "owner").length;
  const isSoleOwner = isOwner && ownerCount <= 1;
  const isSoleMember = members.length <= 1;

  useEffect(() => {
    setPrefixDraft(null);
    setContextExpanded(false);
    setDeleteConfirmOpen(false);
    setDeleteTyped("");
  }, [workspace?.id]);

  // Reset the typed workspace name whenever the inline confirmation toggles
  // or the workspace is renamed elsewhere, preventing stale matches.
  useEffect(() => {
    setDeleteTyped("");
  }, [deleteConfirmOpen, workspace?.name]);

  // Letters + digits only, uppercase, capped at 10 chars. The backend
  // uppercases and trims on its side too — this is purely a UX guardrail
  // so the value the user sees in the input matches what gets persisted.
  const normalizePrefix = (raw: string) =>
    raw.toUpperCase().replace(/[^A-Z0-9]/g, "").slice(0, 10);

  const normalizedPrefix = normalizePrefix(prefixDraft ?? "");
  const prefixChanged =
    !!workspace && normalizedPrefix !== workspace.issue_prefix;
  const prefixInvalid = normalizedPrefix.length === 0;

  const detailsDraft = useMemo(
    () => ({ name, description, context }),
    [context, description, name],
  );
  const savedDetails = useMemo(
    () => ({
      name: workspace?.name ?? "",
      description: workspace?.description ?? "",
      context: workspace?.context ?? "",
    }),
    [workspace?.context, workspace?.description, workspace?.name],
  );
  const saveDetails = useCallback(
    async (next: WorkspaceDetailsDraft) => {
      if (!workspace) return;
      // Send only what was edited here, so the rest keeps changes made elsewhere.
      const changes: Partial<WorkspaceDetailsDraft> = {};
      if (nameField.edited) changes.name = next.name;
      if (descriptionField.edited) changes.description = next.description;
      if (contextField.edited) changes.context = next.context;
      if (Object.keys(changes).length === 0) return;
      const updated = await api.updateWorkspace(workspace.id, changes);
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      nameField.markSaved(next.name);
      descriptionField.markSaved(next.description);
      contextField.markSaved(next.context);
    },
    [contextField, descriptionField, nameField, qc, workspace],
  );
  const detailsAutoSave = useAutoSave({
    value: detailsDraft,
    savedValue: savedDetails,
    onSave: saveDetails,
    onError: (error) =>
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.workspace.toast_save_failed),
      ),
    enabled: !!workspace && canManageWorkspace && !!name.trim(),
    isEqual: workspaceDetailsEqual,
  });

  const persistRequireIssueProject = async (next: boolean) => {
    if (!workspace || !canManageWorkspace || savingRequireProject) return;
    setSavingRequireProject(true);
    try {
      // Merge into the stored settings so other keys keep their values.
      const updated = await api.updateWorkspace(workspace.id, {
        settings: {
          ...workspace.settings,
          [REQUIRE_ISSUE_PROJECT_SETTING]: next,
        },
      });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.workspace.toast_save_failed),
      );
    } finally {
      setSavingRequireProject(false);
    }
  };

  const performPrefixSave = async (nextPrefix: string) => {
    if (!workspace) return;
    setPrefixSaveStatus("saving");
    try {
      const updated = await api.updateWorkspace(workspace.id, {
        issue_prefix: nextPrefix,
      });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      // Issue identifiers are computed from the workspace prefix at read time,
      // so every cached issue key is stale after this confirmed change.
      await qc.invalidateQueries({ queryKey: issueKeys.all(updated.id) });
      setPrefixSaveStatus("saved");
      setPrefixDraft(null);
    } catch (error) {
      setPrefixSaveStatus("error");
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.workspace.toast_save_failed),
      );
    }
  };

  const handleLeaveWorkspace = () => {
    if (!workspace) return;
    setConfirmAction({
      title: t(($) => $.workspace.leave_confirm_title),
      description: t(($) => $.workspace.leave_confirm_description, { name: workspace.name }),
      variant: "destructive",
      onConfirm: async () => {
        setActionId("leave");
        navigateAwayFromCurrentWorkspace();
        try {
          await leaveWorkspace.mutateAsync(workspace.id);
        } catch (e) {
          toast.error(e instanceof Error ? e.message : t(($) => $.workspace.toast_leave_failed));
        } finally {
          setActionId(null);
        }
      },
    });
  };

  const deleteNameMatched = !!workspace && deleteTyped === workspace.name;

  const handleConfirmDelete = async () => {
    if (!workspace || !deleteNameMatched || actionId === "delete-workspace") return;
    setActionId("delete-workspace");
    // Await the DELETE with the inline confirmation in its loading state, and
    // only navigate on success (no optimistic removal). The realtime
    // `workspace:deleted` handler skips self-initiated deletes via the
    // pending-delete registry, so it can't race this navigation with its own
    // full-page relocate. On failure the inline panel stays open, the cache
    // was never touched, and the user is exactly where they started.
    try {
      await deleteWorkspace.mutateAsync(workspace.id);
      setDeleteConfirmOpen(false);
      navigateAwayFromCurrentWorkspace();
    } catch (e) {
      toast.error(
        errorCode(e) === WORKSPACE_SUBSCRIPTION_ACTIVE_CODE
          ? t(($) => $.workspace.toast_delete_subscription_active)
          : e instanceof Error
            ? e.message
            : t(($) => $.workspace.toast_delete_failed),
      );
    } finally {
      setActionId(null);
    }
  };

  if (!workspace) return null;

  const readOnly = membersFetched && !canManageWorkspace;
  const readOnlyText = (value: string) => (
    <p className="whitespace-pre-wrap break-words text-body text-foreground sm:text-right">
      {value || <span className="text-faint-foreground">—</span>}
    </p>
  );
  const saveStatus =
    prefixSaveStatus === "saving" || prefixSaveStatus === "error"
      ? prefixSaveStatus
      : detailsAutoSave.status === "idle"
        ? prefixSaveStatus
        : detailsAutoSave.status;

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.general)}
      scope="workspace"
      actions={
        <SettingsSaveState
          status={saveStatus}
          savingLabel={t(($) => $.auto_save.saving)}
          savedLabel={t(($) => $.auto_save.saved)}
          errorLabel={t(($) => $.auto_save.failed)}
        />
      }
    >
      {readOnly ? <SettingsReadOnlyNotice wsId={workspace.id} /> : null}
      <SettingsSection>
        <SettingsCard>
          <SettingsRow
            anchor="logo"
            label={t(($) => $.workspace.logo_label)}
            size="none"
          >
            <div className="flex justify-start sm:justify-end">
              <AvatarUploadControl
                variant="workspace"
                value={workspace.avatar_url ?? null}
                name={workspace.name}
                size={48}
                disabled={!canManageWorkspace}
                textIconEnabled
                ariaLabel={t(($) => $.workspace.change_logo_aria)}
                onUploaded={async (url) => {
                  try {
                    const updated = await api.updateWorkspace(workspace.id, {
                      avatar_url: url,
                    });
                    qc.setQueryData(
                      workspaceKeys.list(),
                      (old: Workspace[] | undefined) =>
                        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
                    );
                  } catch (error) {
                    toast.error(
                      error instanceof Error
                        ? error.message
                        : t(($) => $.workspace.toast_logo_failed),
                    );
                  }
                }}
              />
            </div>
          </SettingsRow>

          <SettingsRow
            anchor="name"
            label={t(($) => $.workspace.name_label)}
            size={readOnly ? undefined : "text"}
          >
            {readOnly ? (
              readOnlyText(workspace.name)
            ) : (
              <Input
                type="text"
                name="workspace-name"
                autoComplete="organization"
                aria-label={t(($) => $.workspace.name_label)}
                value={name}
                onChange={(event) => nameField.edit(event.target.value)}
                onBlur={detailsAutoSave.flush}
                disabled={!canManageWorkspace}
              />
            )}
          </SettingsRow>

          <SettingsRow
            anchor="description"
            label={t(($) => $.workspace.description_label)}
            size={readOnly ? undefined : "text"}
          >
            {readOnly ? (
              readOnlyText(workspace.description ?? "")
            ) : (
              <Input
                type="text"
                name="workspace-description"
                autoComplete="off"
                aria-label={t(($) => $.workspace.description_label)}
                value={description}
                onChange={(event) => descriptionField.edit(event.target.value)}
                onBlur={detailsAutoSave.flush}
                disabled={!canManageWorkspace}
                placeholder={t(($) => $.workspace.description_placeholder)}
              />
            )}
          </SettingsRow>

          <SettingsRow
            anchor="slug"
            label={t(($) => $.workspace.slug_label)}
            description={t(($) => $.workspace.slug_hint)}
          >
            <span className="flex items-center gap-1">
              <code className="rounded-md bg-muted px-2 py-1 font-mono text-caption text-foreground">
                {workspace.slug}
              </code>
              <IconButton
                variant="ghost"
                size="icon-xs"
                label={t(($) => $.workspace.copy_slug)}
                onClick={async () => {
                  if (!(await copyText(workspace.slug))) {
                    toast.error(t(($) => $.workspace.copy_failed));
                  }
                }}
              >
                <Copy />
              </IconButton>
            </span>
          </SettingsRow>

          <SettingsRow
            anchor="issue-prefix"
            label={t(($) => $.workspace.issue_prefix_label)}
            description={t(($) => $.workspace.issue_prefix_hint, {
              example: `${workspace.issue_prefix}-123`,
            })}
          >
            <span className="flex flex-wrap items-center gap-2">
              <code className="rounded-md bg-muted px-2 py-1 font-mono text-caption font-medium text-foreground">
                {workspace.issue_prefix}
              </code>
              {canManageWorkspace ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setPrefixSaveStatus("idle");
                    setPrefixDraft(workspace.issue_prefix);
                  }}
                >
                  {t(($) => $.workspace.change_prefix)}
                </Button>
              ) : null}
            </span>
          </SettingsRow>

          <SettingsRow
            anchor="require-issue-project"
            label={t(($) => $.workspace.require_issue_project_label)}
            description={t(($) => $.workspace.require_issue_project_hint)}
          >
            <Switch
              checked={deriveRequireIssueProject(workspace)}
              disabled={!canManageWorkspace || savingRequireProject}
              onCheckedChange={(next) => void persistRequireIssueProject(next)}
              aria-label={t(($) => $.workspace.require_issue_project_label)}
            />
          </SettingsRow>
        </SettingsCard>
      </SettingsSection>

      <SettingsSection
        anchor="context"
        title={t(($) => $.workspace.context_label)}
        description={t(($) => $.workspace.context_hint)}
      >
        {readOnly ? (
          <SettingsCard>
            <div className="px-4 py-3 whitespace-pre-wrap break-words text-body text-foreground">
              {workspace.context || <span className="text-faint-foreground">—</span>}
            </div>
          </SettingsCard>
        ) : (
          <div className="relative">
            <Textarea
              name="workspace-context"
              autoComplete="off"
              aria-label={t(($) => $.workspace.context_label)}
              value={context}
              onChange={(event) => contextField.edit(event.target.value)}
              onBlur={detailsAutoSave.flush}
              rows={contextExpanded ? 12 : 4}
              disabled={!canManageWorkspace}
              className={cn(
                "resize-y bg-surface pr-9 shadow-surface transition-[min-height] duration-200 ease-ui-out motion-reduce:transition-none",
                contextExpanded ? "min-h-64" : "min-h-24",
              )}
              placeholder={t(($) => $.workspace.context_placeholder)}
            />
            <IconButton
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-expanded={contextExpanded}
              label={
                contextExpanded
                  ? tc(($) => $.expandable_description.collapse)
                  : tc(($) => $.expandable_description.expand)
              }
              onClick={() => setContextExpanded((expanded) => !expanded)}
              className="absolute right-2 top-2 text-muted-foreground hover:text-foreground"
            >
              {contextExpanded ? (
                <Minimize2 className="size-3.5" aria-hidden="true" />
              ) : (
                <Maximize2 className="size-3.5" aria-hidden="true" />
              )}
            </IconButton>
          </div>
        )}
      </SettingsSection>

      {membersFetched && isOwner ? <PrivateProjectsSection /> : null}

      {membersFetched && !privateProjectsLoading && (
        <SettingsSection title={t(($) => $.workspace.danger_zone)}>
          <SettingsCard>
            <SettingsRow
              anchor="leave"
              label={t(($) => $.workspace.leave_title)}
              description={
                isSoleOwner
                  ? isSoleMember
                    ? t(($) => $.workspace.leave_sole_member)
                    : t(($) => $.workspace.leave_sole_owner)
                  : undefined
              }
            >
              <Button
                variant="outline"
                size="sm"
                onClick={handleLeaveWorkspace}
                disabled={actionId === "leave" || isSoleOwner}
              >
                {actionId === "leave" ? t(($) => $.workspace.leaving) : t(($) => $.workspace.leave_button)}
              </Button>
            </SettingsRow>

            {isOwner && (
              <div>
                <SettingsRow
                  anchor="delete"
                  label={t(($) => $.workspace.delete_title)}
                  description={t(($) => $.workspace.delete_description)}
                >
                  {!deleteConfirmOpen ? (
                    <Button
                      variant="outline"
                      size="sm"
                      className="border-destructive/35 text-destructive hover:bg-destructive-soft hover:text-destructive"
                      onClick={() => setDeleteConfirmOpen(true)}
                      disabled={actionId === "delete-workspace"}
                    >
                      <Trash2 className="size-3.5" aria-hidden="true" />
                      {t(($) => $.workspace.delete_button)}
                    </Button>
                  ) : null}
                </SettingsRow>
                <Collapsible open={deleteConfirmOpen}>
                  <CollapsibleContent>
                    <div className="space-y-2.5 px-4 pb-4 pt-0.5">
                      <Label
                        htmlFor="delete-workspace-confirm"
                        className="block text-caption font-normal text-muted-foreground"
                      >
                        {t(($) => $.delete_workspace_dialog.type_to_confirm_prefix)}{" "}
                        <code className="rounded-xs bg-muted px-1 py-0.5 font-mono text-caption text-foreground">
                          {workspace.name}
                        </code>{" "}
                        {t(($) => $.delete_workspace_dialog.type_to_confirm_suffix)}
                      </Label>
                      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
                        <Input
                          id="delete-workspace-confirm"
                          value={deleteTyped}
                          onChange={(event) => setDeleteTyped(event.target.value)}
                          onKeyDown={(event) => {
                            if (isImeComposing(event)) return;
                            if (event.key === "Enter") {
                              event.preventDefault();
                              void handleConfirmDelete();
                            }
                          }}
                          placeholder={workspace.name}
                          autoFocus
                          disabled={actionId === "delete-workspace"}
                          autoComplete="off"
                          autoCorrect="off"
                          autoCapitalize="off"
                          spellCheck={false}
                          className="sm:max-w-xs"
                        />
                        <div className="flex items-center justify-end gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            onClick={() => {
                              if (actionId === "delete-workspace") return;
                              setDeleteConfirmOpen(false);
                            }}
                            disabled={actionId === "delete-workspace"}
                          >
                            {t(($) => $.delete_workspace_dialog.cancel)}
                          </Button>
                          <Button
                            type="button"
                            variant="destructive"
                            size="sm"
                            onClick={() => void handleConfirmDelete()}
                            disabled={!deleteNameMatched || actionId === "delete-workspace"}
                          >
                            {actionId === "delete-workspace"
                              ? t(($) => $.delete_workspace_dialog.deleting)
                              : t(($) => $.delete_workspace_dialog.confirm)}
                          </Button>
                        </div>
                      </div>
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              </div>
            )}
          </SettingsCard>
        </SettingsSection>
      )}

      <Dialog
        open={prefixDraft !== null}
        onOpenChange={(open) => {
          if (!open && prefixSaveStatus !== "saving") setPrefixDraft(null);
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t(($) => $.workspace.prefix_dialog_title)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.workspace.prefix_dialog_description)}
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(event) => {
              event.preventDefault();
              if (prefixInvalid || !prefixChanged) return;
              void performPrefixSave(normalizedPrefix);
            }}
          >
            <div className="space-y-1.5">
              <Label htmlFor="workspace-issue-prefix">
                {t(($) => $.workspace.prefix_new_label)}
              </Label>
              <Input
                id="workspace-issue-prefix"
                name="workspace-issue-prefix"
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                value={prefixDraft ?? ""}
                onChange={(event) => setPrefixDraft(normalizePrefix(event.target.value))}
                maxLength={10}
                aria-invalid={prefixInvalid}
                className="font-mono uppercase"
                autoFocus
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.workspace.prefix_rule)}
              </p>
            </div>
            <div className="flex items-center gap-2 rounded-lg border border-surface-border px-3 py-2 font-mono text-label">
              <span className="text-muted-foreground line-through">
                {`${workspace.issue_prefix}-123`}
              </span>
              <span aria-hidden="true" className="text-muted-foreground">→</span>
              <span className="font-medium">
                {`${normalizedPrefix || workspace.issue_prefix}-123`}
              </span>
            </div>
            <p className="text-caption leading-5 text-destructive">
              {t(($) => $.workspace.prefix_external_warning, {
                oldExample: `${workspace.issue_prefix}-123`,
              })}
            </p>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                onClick={() => setPrefixDraft(null)}
                disabled={prefixSaveStatus === "saving"}
              >
                {t(($) => $.workspace.confirm_cancel)}
              </Button>
              <Button
                type="submit"
                variant="destructive"
                disabled={prefixInvalid || !prefixChanged || prefixSaveStatus === "saving"}
                aria-busy={prefixSaveStatus === "saving" || undefined}
              >
                {t(($) => $.workspace.prefix_confirm_action, {
                  prefix: normalizedPrefix || workspace.issue_prefix,
                })}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <AlertDialog open={!!confirmAction} onOpenChange={(v) => { if (!v) setConfirmAction(null); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{confirmAction?.title}</AlertDialogTitle>
            <AlertDialogDescription>{confirmAction?.description}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.workspace.confirm_cancel)}</AlertDialogCancel>
            <AlertDialogAction
              variant={confirmAction?.variant === "destructive" ? "destructive" : "default"}
              onClick={async () => {
                await confirmAction?.onConfirm();
                setConfirmAction(null);
              }}
            >
              {t(($) => $.workspace.confirm_action)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
