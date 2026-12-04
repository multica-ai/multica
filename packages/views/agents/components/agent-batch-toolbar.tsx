"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import type { AgentRuntime, MemberWithUser, UpdateAgentRequest } from "@multica/core/types";
import { api } from "@multica/core/api";
import { usesInvocationMembers } from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  isFeatureLockedError,
  refreshFeaturesOnLockedError,
  usePaidFeatureAccess,
} from "@multica/core/billing";
import { canEditAgent } from "@multica/core/permissions";
import { isRuntimeUsableForUser, runtimeListOptions, runtimeModelsOptions } from "@multica/core/runtimes";
import { cacheAgentResponse, workspaceKeys } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Archive, ArchiveRestore, Loader2 } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { usePaidFeatureErrorMessage } from "../../billing";
import { CollectionBatchBar } from "../../layout/collection-list";
import { AccessPicker, type AccessChange } from "./inspector/access-picker";
import { ModelDropdown } from "./model-dropdown";
import { RuntimePicker } from "./inspector/runtime-picker";
import { buildModelChangeUpdate } from "./inspector/model-change-cleanup";
import type { AgentListRow } from "./agents-page";

/**
 * Floating batch-toolbar for the agents list page. Renders archive/restore
 * actions (existing) and a "Set access scope" action (new, MUL-4302 / 2026-07-14)
 * that opens a single confirmation dialog with an embedded AccessPicker.
 *
 * The bulk action is gated by `isOwnedByMe` (not `canManage`) to match the
 * backend's owner-only write gate for `permission_mode` / `invocation_targets`.
 * Non-owned selected agents are skipped; the skip count is shown in both the
 * dialog summary and the partial-failure toast.
 */
export function AgentBatchToolbar({
  rows,
  members,
  currentUserId,
  onClear,
}: {
  rows: AgentListRow[];
  members: MemberWithUser[];
  currentUserId: string | null;
  onClear: () => void;
}) {
  const { t } = useT("agents");
  const [edit, setEdit] = useState<"model" | "machine" | null>(null);
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [confirmArchive, setConfirmArchive] = useState(false);
  const [confirmAccess, setConfirmAccess] = useState(false);
  const [accessChange, setAccessChange] = useState<AccessChange | null>(null);
  const [busy, setBusy] = useState(false);
  const paidFeatureError = usePaidFeatureErrorMessage();
  const ownedRows = rows.filter((r) => r.isOwnedByMe);
  // A locked plan still lets every owned agent shrink its own member list. In
  // bulk that means picking only people all of them already have: any
  // non-empty subset of that intersection is a reduction for each agent.
  // Without a common person, a bulk member list would be new configuration
  // for some agent, so the option stays disabled.
  const sharedMembers = useMemo(
    () => sharedInvocationMembers(rows.filter((r) => r.isOwnedByMe)),
    [rows],
  );
  const membersAccess = usePaidFeatureAccess(wsId, "agent_invocation_members", {
    hasExistingConfig: sharedMembers.length > 0,
  });

  // Must be stable: AccessPicker lists this in the effect that notifies us, so
  // an inline callback would re-notify on every render we cause by storing the
  // change — that is an update loop, not a re-render.
  const handleAccessReadyChange = useCallback(
    (ready: boolean, change?: AccessChange) => {
      setAccessChange(ready && change ? change : null);
    },
    [],
  );

  // The picker owns the draft; we own `accessChange`. Reset it on every open and
  // close so a previous selection can never leak into the next dialog session.
  const setAccessDialogOpen = useCallback((open: boolean) => {
    setAccessChange(null);
    setConfirmAccess(open);
  }, []);

  // Keep an open draft tied to the same selection when live list data changes.
  const editKey = edit && JSON.stringify([wsId, currentUserId, edit,
    rows.map(({ agent, runtime }) => [agent.id, runtime?.provider]).sort(),
  ]);
  const allManageable = rows.every((r) => r.canManage);
  const anyOwned = ownedRows.length > 0;
  const anyActive = rows.some((r) => !r.agent.archived_at);
  const anyArchived = rows.some((r) => !!r.agent.archived_at);

  const invalidate = () =>
    qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });

  const accessConfirmEnabled = accessChange !== null;

  useEffect(() => {
    if (rows.length > 0) return;
    setEdit(null);
    setConfirmArchive(false);
    setConfirmAccess(false);
    setAccessChange(null);
  }, [rows.length]);

  const applyAccessBulk = async (change: AccessChange) => {
    const summary = await runBatch(
      (id) =>
        api.updateAgent(id, {
          permission_mode: change.permission_mode,
          invocation_targets: change.invocation_targets,
        }),
      ownedRows,
    );
    if (summary.failed > 0) {
      toast.error(
        t(($) => $.row_actions.set_access_bulk_partial, {
          succeeded: summary.succeeded,
          failed: summary.failed,
        }),
      );
    }
  };

  const runBatch = async (
    fn: (id: string) => Promise<unknown>,
    targets: AgentListRow[],
  ): Promise<{ succeeded: number; failed: number }> => {
    setBusy(true);
    const settled = await Promise.allSettled(
      targets.map((row) => fn(row.agent.id)),
    );
    const failed = settled.filter((s) => s.status === "rejected").length;
    const succeeded = settled.length - failed;
    invalidate();
    onClear();
    setBusy(false);
    if (failed > 0) {
      const reasons = settled.flatMap((s) =>
        s.status === "rejected" ? [s.reason as unknown] : [],
      );
      // A plan refusal explains the failure better than whichever error came
      // first, and means this client's view of the plan is stale.
      const locked = reasons.find(isFeatureLockedError);
      if (locked) refreshFeaturesOnLockedError(qc, wsId, locked);
      const first = locked ?? reasons[0];
      toast.error(
        paidFeatureError(first, first instanceof Error ? first.message : String(first)),
      );
    }
    return { succeeded, failed };
  };

  return (
    <>
      <div className="contents [&>div]:w-max [&>div]:max-w-[calc(100%-1rem)] [&_[role=toolbar]]:flex-wrap">
        <CollectionBatchBar count={rows.length} onClear={onClear}>
          {anyArchived && (
            <Button
              variant="ghost"
              size="sm"
              disabled={!allManageable || busy}
              onClick={() =>
                runBatch(
                  (id) => api.restoreAgent(id),
                  rows.filter((r) => !!r.agent.archived_at),
                )
              }
            >
              <ArchiveRestore className="mr-1 size-3.5" />
              {t(($) => $.row_actions.restore)}
            </Button>
          )}
          {anyActive && (
            <Button
              variant="ghost"
              size="sm"
              disabled={!anyOwned || busy}
              onClick={() => setAccessDialogOpen(true)}
            >
              {t(($) => $.row_actions.set_access)}
            </Button>
          )}
          {anyActive && (
            <>
              <Button variant="ghost" size="sm" disabled={busy} onClick={() => setEdit("model")}>
                {t(($) => $.batch_execution.model)}
              </Button>
              <Button variant="ghost" size="sm" disabled={busy} onClick={() => setEdit("machine")}>
                {t(($) => $.batch_execution.machine)}
              </Button>
            </>
          )}
          {/* Archive sits last: it is the destructive action, kept furthest from
              the other batch actions. */}
          {anyActive && (
            <Button
              variant="ghost"
              size="sm"
              disabled={!allManageable || busy}
              onClick={() => setConfirmArchive(true)}
            >
              <Archive className="mr-1 size-3.5" />
              {t(($) => $.row_actions.archive)}
            </Button>
          )}
        </CollectionBatchBar>
      </div>

      {edit && rows.length > 0 && (
        <BulkExecutionDialog
          key={editKey}
          action={edit}
          rows={rows}
          members={members}
          currentUserId={currentUserId}
          onClose={() => setEdit(null)}
          onSaved={onClear}
        />
      )}

      {/* Archive confirm dialog */}
      {rows.length > 0 && <Dialog open={confirmArchive} onOpenChange={setConfirmArchive}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="break-all">
              {t(($) => $.row_actions.archive_dialog_title, {
                name:
                  rows.length === 1 && rows[0]
                    ? rows[0].agent.name
                    : String(rows.length),
              })}
            </DialogTitle>
            <DialogDescription>
              {t(($) => $.row_actions.archive_dialog_description)}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => setConfirmArchive(false)}
            >
              {t(($) => $.row_actions.archive_dialog_cancel)}
            </Button>
            <Button
              type="button"
              variant="destructive"
              size="sm"
              disabled={busy}
              onClick={async () => {
                await runBatch(
                  (id) => api.archiveAgent(id),
                  rows.filter((r) => !r.agent.archived_at),
                );
                setConfirmArchive(false);
              }}
            >
              {busy ? (
                <Loader2 className="mr-1 size-3.5 animate-spin" />
              ) : null}
              {t(($) => $.row_actions.archive_dialog_confirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>}

      {/* Bulk access dialog — AccessPicker's internal Save is hidden (hideFooter)
          so this dialog's Confirm button is the sole apply trigger via onChange.
          a11y: focus trap + restore via Dialog; aria-live summary; accessible name. */}
      {rows.length > 0 && <Dialog open={confirmAccess} onOpenChange={setAccessDialogOpen}>
        <DialogContent
          className="sm:max-w-md"
          aria-describedby="bulk-access-summary"
        >
          <DialogHeader>
            <DialogTitle>
              {t(($) => $.row_actions.set_access_dialog_title)}
            </DialogTitle>
            <DialogDescription id="bulk-access-summary">
              <span aria-live="polite">
                {t(($) => $.row_actions.set_access_applies_to, {
                  count: ownedRows.length,
                })}
                {rows.length > ownedRows.length
                  ? ` ${t(($) => $.row_actions.set_access_skipped, { count: rows.length - ownedRows.length })}`
                  : ""}
              </span>
            </DialogDescription>
          </DialogHeader>
          <AccessPicker
            permissionMode="private"
            invocationTargets={undefined}
            visibility="private"
            members={members}
            ownerId={currentUserId}
            canEdit
            hideFooter
            membersAccess={membersAccess}
            lockedMemberPool={sharedMembers}
            onReadyChange={handleAccessReadyChange}
          />
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => setAccessDialogOpen(false)}
            >
              {t(($) => $.row_actions.archive_dialog_cancel)}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={busy || !accessConfirmEnabled}
              onClick={async () => {
                if (!accessChange) return;
                const change = accessChange;
                setAccessDialogOpen(false);
                await applyAccessBulk(change);
              }}
            >
              {busy ? (
                <Loader2 className="mr-1 size-3.5 animate-spin" />
              ) : null}
              {t(($) => $.row_actions.set_access_dialog_confirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>}
    </>
  );
}

function BulkExecutionDialog({
  action, rows, members, currentUserId, onClose, onSaved,
}: {
  action: "model" | "machine";
  rows: AgentListRow[];
  members: MemberWithUser[];
  currentUserId: string | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [value, setValue] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const runtimeList = useQuery({
    ...runtimeListOptions(wsId),
    enabled: action === "machine",
  });
  const provider = rows[0]?.runtime?.provider;
  const sameProvider = !!provider && rows.every((r) => r.runtime?.provider === provider);
  const canUse = (runtime: AgentRuntime | null): runtime is AgentRuntime =>
    !!currentUserId && runtime?.status === "online" && isRuntimeUsableForUser(runtime, currentUserId);
  const targets = (runtimeList.data ?? []).filter((r) => r.provider === provider && canUse(r));
  const catalogRuntime = rows.map((r) => r.runtime).find(canUse);
  const isModel = action === "model";
  const title = isModel ? t(($) => $.batch_execution.model) : t(($) => $.batch_execution.machine);
  const blocked = !sameProvider ? t(($) => $.batch_execution.mixed)
    : provider === "qoder_cloud" ? t(($) => $.inspector.qoder_execution_note)
    : !isModel && runtimeList.isError ? t(($) => $.batch_execution.load_failed)
    : !isModel && runtimeList.isSuccess && !targets.length ? t(($) => $.batch_execution.no_targets)
    : null;
  const valid = !blocked && value !== null && (isModel || targets.some((r) => r.id === value));

  async function save() {
    if (!provider || !valid || value === null || saving) return;
    setSaving(true);
    const role = members.find((m) => m.user_id === currentUserId)?.role ?? null;
    const settled = await Promise.allSettled(rows.map(async ({ agent, runtime }) => {
      if (!canEditAgent(agent, { userId: currentUserId, role }).allowed) {
        throw new Error(t(($) => $.batch_execution.denied));
      }
      if (agent.archived_at) throw new Error(t(($) => $.batch_execution.archived));
      let patch: UpdateAgentRequest;
      if (isModel) {
        const catalog = canUse(runtime)
          ? await qc.fetchQuery(runtimeModelsOptions(runtime.id)).catch(() => null)
          : null;
        if (catalog?.supported === false) {
          throw new Error(t(($) => $.model_dropdown.managed_by_runtime_title));
        }
        patch = buildModelChangeUpdate({
          provider,
          model: value,
          thinkingLevel: agent.thinking_level ?? "",
          serviceTier: agent.service_tier ?? "",
          catalog: catalog?.models ?? null,
        });
      } else {
        patch = { runtime_id: value };
      }
      const updated = await api.updateAgent(agent.id, patch);
      cacheAgentResponse(qc, wsId, updated, { insertIntoList: false });
    }));
    const failures = settled.flatMap((result, i) => {
      if (result.status === "fulfilled") return [];
      const reason = result.reason instanceof Error ? result.reason.message : String(result.reason);
      return [`${rows[i]!.agent.name} — ${reason}`];
    });
    const summary = t(($) => $.batch_execution.result, {
      succeeded: rows.length - failures.length,
      failed: failures.length,
    });
    if (failures.length) toast.error(summary, { description: failures.join("\n") });
    else toast.success(summary);
    void qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    onClose();
    onSaved();
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !saving) onClose(); }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{blocked ?? t(($) => $.batch_execution.selected, { count: rows.length })}</DialogDescription>
        </DialogHeader>
        {!blocked && (isModel ? (
          <ModelDropdown runtimeId={catalogRuntime?.id ?? null} runtimeOnline={!!catalogRuntime}
            value={value ?? ""} onChange={setValue} onAutomaticChange={() => setValue(null)} disabled={saving} />
        ) : (
          <RuntimePicker variant="field" value={value ?? ""} runtimes={targets} members={members}
            currentUserId={currentUserId} canEdit={!saving} onChange={setValue} />
        ))}
        <DialogFooter>
          <Button variant="outline" size="sm" disabled={saving} onClick={onClose}>{t(($) => $.row_actions.archive_dialog_cancel)}</Button>
          <Button size="sm" disabled={!valid || saving} aria-busy={saving} onClick={save}>
            {saving && <Loader2 className="mr-1 size-3.5 animate-spin" />}
            {t(($) => $.row_actions.set_access_dialog_confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** The member targets every given agent already uses; empty when any of them
 *  has no specific-people list. */
function sharedInvocationMembers(rows: AgentListRow[]): string[] {
  let shared: string[] | null = null;
  for (const { agent } of rows) {
    if (!usesInvocationMembers(agent.permission_mode, agent.invocation_targets)) return [];
    const ids = new Set(
      (agent.invocation_targets ?? []).flatMap((target) =>
        target.target_type === "member" && target.target_id ? [target.target_id] : [],
      ),
    );
    shared = (shared ?? Array.from(ids)).filter((id) => ids.has(id));
    if (shared.length === 0) return [];
  }
  return shared ?? [];
}
