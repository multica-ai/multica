"use client";

import { useState, type ReactNode } from "react";
import { toast } from "sonner";
import type { Agent } from "@multica/core/types";
import { parseActiveAgentsConflict } from "./delete-runtime-dialog";
import { useT } from "../../i18n";
import { Button } from "@multica/ui/components/ui/button";
import { ConnectionSection } from "./connection-section";
import { AgentNames, ManageRow } from "./managed-detail-layout";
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

export function ConnectionManagement({
  providerKey, enabled, boundAgents, pausing, resuming, resume, pause, disconnectDialog,
}: {
  providerKey: "qoder" | "agents_api";
  enabled: boolean;
  boundAgents: Agent[];
  pausing: boolean;
  resuming: boolean;
  resume: () => void;
  pause: (settled: () => void) => void;
  disconnectDialog: (close: () => void) => ReactNode;
}) {
  const { t } = useT("runtimes");
  const [pauseOpen, setPauseOpen] = useState(false);
  const [disconnectOpen, setDisconnectOpen] = useState(false);
  const busy = pausing || resuming;
  return (
    <ConnectionSection title={t(($) => $.managed_connection.page.manage_title)}>
      <div className="divide-y">
        {enabled ? (
          <ManageRow
            title={t(($) => $[providerKey].page.pause_title)}
            hint={t(($) => $[providerKey].page.pause_hint)}
          >
            <Button
              variant="outline"
              size="xs"
              disabled={busy}
              onClick={() => setPauseOpen(true)}
            >
              {t(($) => $.managed_connection.stop)}
            </Button>
          </ManageRow>
        ) : (
          <ManageRow
            title={t(($) => $[providerKey].page.resume_title)}
          >
            <Button
              variant="outline"
              size="xs"
              disabled={busy}
              aria-busy={resuming}
              onClick={resume}
            >
              {t(($) => $.managed_connection.page.resume)}
            </Button>
          </ManageRow>
        )}
        <ManageRow
          title={t(($) => $[providerKey].page.disconnect_title)}
          hint={t(($) => $[providerKey].page.disconnect_hint)}
          destructive
        >
          <Button
            variant="destructive"
            size="xs"
            disabled={busy}
            onClick={() => setDisconnectOpen(true)}
          >
            {t(($) => $.managed_connection.page.disconnect)}
          </Button>
        </ManageRow>
      </div>

      <AlertDialog
        open={pauseOpen}
        onOpenChange={(open) => {
          if (!open && !pausing) setPauseOpen(false);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $[providerKey].stop_confirm.title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {boundAgents.length > 0
                ? t(($) => $[providerKey].stop_confirm.description_agents, {
                    count: boundAgents.length,
                  })
                : t(($) => $[providerKey].stop_confirm.description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AgentNames agents={boundAgents} />
          <AlertDialogFooter>
            <AlertDialogCancel disabled={pausing}>
              {t(($) => $.managed_connection.stop_confirm.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={pausing}
              onClick={() => pause(() => setPauseOpen(false))}
            >
              {t(($) => $.managed_connection.stop)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      {disconnectOpen && disconnectDialog(() => setDisconnectOpen(false))}
    </ConnectionSection>
  );
}

/**
 * Confirms the agents that lose their runtime. The server refuses when that
 * set changed since the dialog opened; the dialog then shows the new set and
 * asks again.
 */
export interface DisconnectDialogProps {
  wsId: string;
  agents: Agent[];
  onClose: () => void;
  onDisconnected: () => void;
}

export function DisconnectConnectionDialog({
  agents, onClose, onDisconnected, providerKey, pending, disconnect,
}: Omit<DisconnectDialogProps, "wsId"> & {
  providerKey: "qoder" | "agents_api";
  pending: boolean;
  disconnect: (ids: string[], callbacks: { onSuccess: () => void; onError: (err: Error) => void }) => void;
}) {
  const { t } = useT("runtimes");
  const [planAgents, setPlanAgents] = useState(agents);
  const [notice, setNotice] = useState<string | null>(null);

  const confirm = () =>
    disconnect(
      planAgents.map((agent) => agent.id),
      {
        onSuccess: onDisconnected,
        onError: (err) => {
          const conflict = parseActiveAgentsConflict(err);
          if (conflict?.code === "runtime_delete_plan_changed") {
            setPlanAgents(conflict.activeAgents);
            setNotice(t(($) => $[providerKey].disconnect_confirm.plan_changed));
            return;
          }
          toast.error(err.message);
        },
      },
    );

  return (
    <AlertDialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {t(($) => $[providerKey].disconnect_confirm.title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $[providerKey].disconnect_confirm.description)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        {planAgents.length > 0 && (
          <div className="space-y-2">
            <p className="text-caption text-muted-foreground">
              {t(($) => $.managed_connection.disconnect_confirm.description_agents, {
                count: planAgents.length,
              })}
            </p>
            <AgentNames agents={planAgents} />
          </div>
        )}
        {notice && (
          <p role="alert" className="text-caption text-warning">
            {notice}
          </p>
        )}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>
            {t(($) => $.managed_connection.disconnect_confirm.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={pending}
            aria-busy={pending}
            onClick={confirm}
          >
            {pending
              ? t(($) => $.managed_connection.disconnect_confirm.working)
              : t(($) => $.managed_connection.disconnect_confirm.confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
