"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import type { MemberWithUser } from "@multica/core/types";
import { api } from "@multica/core/api";
import { usesInvocationMembers } from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  isFeatureLockedError,
  refreshFeaturesOnLockedError,
  usePaidFeatureAccess,
} from "@multica/core/billing";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Archive, ArchiveRestore, Loader2, SquareTerminal } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { usePaidFeatureErrorMessage } from "../../billing";
import { CollectionBatchBar } from "../../layout/collection-list";
import { AccessPicker, type AccessChange } from "./inspector/access-picker";
import { AgentBulkEnvDialog } from "./agent-bulk-env-dialog";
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
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [confirmArchive, setConfirmArchive] = useState(false);
  const [confirmAccess, setConfirmAccess] = useState(false);
  const [envOpen, setEnvOpen] = useState(false);
  // Remounts the env dialog on every open so it never shows the last draft.
  const [envDialogKey, setEnvDialogKey] = useState(0);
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

  const allManageable = rows.every((r) => r.canManage);
  // Env follows the same rule as canManage (agent owner or workspace
  // owner/admin); the server skips the rest of the selection.
  const anyManageable = rows.some((r) => r.canManage);
  const anyOwned = ownedRows.length > 0;
  const anyActive = rows.some((r) => !r.agent.archived_at);
  const anyArchived = rows.some((r) => !!r.agent.archived_at);

  const invalidate = () =>
    qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });

  const accessConfirmEnabled = accessChange !== null;

  useEffect(() => {
    if (rows.length > 0) return;
    setConfirmArchive(false);
    setConfirmAccess(false);
    setAccessChange(null);
    setEnvOpen(false);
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
        <Button
          variant="ghost"
          size="sm"
          disabled={!anyManageable || busy}
          onClick={() => {
            setEnvDialogKey((key) => key + 1);
            setEnvOpen(true);
          }}
        >
          <SquareTerminal className="mr-1 size-3.5" />
          {t(($) => $.row_actions.set_env)}
        </Button>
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

      {/* Archive confirm dialog */}
      {rows.length > 0 && <Dialog open={confirmArchive} onOpenChange={setConfirmArchive}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="break-all pr-6 leading-tight">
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
                <Loader2 className="mr-1 size-3.5 animate-spin motion-reduce:animate-none" />
              ) : null}
              {t(($) => $.row_actions.archive_dialog_confirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>}

      {rows.length > 0 && (
        <AgentBulkEnvDialog
          key={envDialogKey}
          open={envOpen}
          onOpenChange={setEnvOpen}
          rows={rows}
          onApplied={() => {
            setEnvOpen(false);
            onClear();
          }}
        />
      )}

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
            workspaceId={wsId}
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
                <Loader2 className="mr-1 size-3.5 animate-spin motion-reduce:animate-none" />
              ) : null}
              {t(($) => $.row_actions.set_access_dialog_confirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>}
    </>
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
