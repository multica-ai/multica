"use client";

import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient, useMutation } from "@tanstack/react-query";
import { api, ApiError, type RuntimeRestart } from "@multica/core/api";
import { runtimeKeys } from "@multica/core/runtimes/queries";
import type { AgentRuntime } from "@multica/core/types";
import { AlertCircle, CheckCircle2, Clock, Loader2, RotateCw, Terminal } from "@multica/ui/icons";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { useT } from "../../i18n";
import { ObjectSection, ObjectSectionCard } from "../../layout/object-page";
import type { RuntimeMachine } from "./runtime-machines";
import { RestartGuide } from "./restart-guide";

export function cliRestartRuntime(machine: RuntimeMachine, userId?: string) {
  if (!userId || machine.mode !== "local" || (machine.launchedBy && machine.launchedBy !== "cli"))
    return null;
  const owned = machine.runtimes.filter(
    (rt) =>
      rt.owner_id === userId &&
      rt.runtime_mode === "local" &&
      rt.provider !== "qoder_cloud" &&
      !rt.daemon_id?.startsWith("qoder-managed-") &&
      (!rt.metadata?.launched_by || rt.metadata.launched_by === "cli"),
  );
  return owned.find((rt) => rt.status === "online") ?? owned[0] ?? null;
}

type Operation = NonNullable<RuntimeRestart["operation"]>;
type Instance = NonNullable<RuntimeRestart["instance"]>;
type DialogState =
  | { kind: "confirm"; instance: Instance; previous: string }
  | { kind: "guide"; profile?: string }
  | { kind: "result"; operation: Operation };

function timedOut(op: Operation) {
  return op.status === "restarting" && Date.now() - Date.parse(op.updated_at) >= 60000;
}

export function CliRestartSection({
  runtime,
  name,
  localActions,
  children,
}: {
  runtime: AgentRuntime;
  name: string;
  localActions?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useT("runtimes");
  const { t: common } = useT("common");
  const qc = useQueryClient();
  const key = runtimeKeys.restart(
    runtime.workspace_id,
    runtime.owner_id ?? "",
    runtime.daemon_id ?? runtime.id,
  );
  const [dialog, setDialog] = useState<DialogState>({ kind: "guide" });
  const [open, setOpen] = useState(false);
  const show = (value: DialogState) => {
    setDialog(value);
    setOpen(true);
  };
  const query = useQuery({
    queryKey: key,
    queryFn: () => api.runtimeRestart(runtime.id),
    enabled: !!runtime.daemon_id,
    retry: false,
    refetchInterval: ({ state }) => {
      const op = state.data?.operation;
      if (op?.status === "queued" || (op?.status === "restarting" && !timedOut(op))) return 2000;
      return state.error || op?.status === "unconfirmed" || (op && timedOut(op)) ? false : 20000;
    },
  });
  const action = useMutation({
    mutationFn: (input: NonNullable<Parameters<typeof api.runtimeRestart>[1]>) =>
      api.runtimeRestart(runtime.id, input),
    retry: false,
    onMutate: () => qc.cancelQueries({ queryKey: key }),
    onSuccess: (next) => {
      if (next) qc.setQueryData(key, next);
    },
    onSettled: () => qc.invalidateQueries({ queryKey: key }),
  });

  const op = query.data?.operation;
  const online = runtime.status === "online";
  const instance = !query.isError && !query.data?.ambiguous && online ? query.data?.instance : null;
  const profile = (value: string) => value || t(($) => $.restart.default);
  const waiting = op?.status === "queued";
  const restarting = op?.status === "restarting";
  const pending = action.isPending || query.isLoading;
  const completed =
    op?.status === "completed" &&
    op.successor &&
    op.successor.id !== op.source.id &&
    op.registration;
  const warning =
    completed &&
    (completed.incomplete || completed.failed.length > 0 || completed.fallback.length > 0);
  const uncertain =
    action.isError ||
    (action.isSuccess && !action.data) ||
    (op &&
      (timedOut(op) ||
        (op.status === "completed" && !completed) ||
        (query.isError && (waiting || restarting))));
  const guide = () => show({ kind: "guide", profile: instance?.profile });
  const active = instance?.active_tasks ?? op?.source.active_tasks ?? 0;
  const check = async () => {
    const result = await query.refetch();
    if (result.isSuccess && result.data) action.reset();
  };

  let note: ReactNode;
  let icon = <AlertCircle className="size-3.5 shrink-0 text-warning" />;
  if (uncertain || op?.status === "unconfirmed") {
    note =
      action.error instanceof ApiError && action.error.status === 409 ? (
        t(($) => $.restart.conflict)
      ) : (
        <>
          {t(($) => $.restart.unknown)}
          <Button size="xs" variant="link" onClick={guide}>
            {t(($) => $.restart.commands)}
          </Button>
        </>
      );
  } else if (waiting) {
    icon = <Clock className="size-3.5 shrink-0" />;
    note = active ? t(($) => $.restart.wait, { total: active }) : t(($) => $.restart.checking);
  } else if (restarting) {
    icon = <Loader2 className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" />;
    note = t(($) => $.restart.reconnecting);
  } else if (op && completed) {
    if (!warning) icon = <CheckCircle2 className="size-3.5 shrink-0 text-success" />;
    note = (
      <>
        {warning
          ? t(($) => $.restart.partial)
          : t(($) => $.restart.done, { total: completed.registered })}
        <Button size="xs" variant="link" onClick={() => show({ kind: "result", operation: op })}>
          {t(($) => $.restart.result)}
        </Button>
      </>
    );
  } else if (op?.status === "preflight_failed" || op?.status === "unavailable") {
    note = (
      <>
        {op.status === "preflight_failed"
          ? t(($) => $.restart.preflight)
          : t(($) => $.restart.unavailable)}
        <Button size="xs" variant="link" onClick={guide}>
          {t(($) => $.restart.commands)}
        </Button>
      </>
    );
  } else if (op?.status === "expired" || op?.status === "cancelled") {
    icon = <Clock className="size-3.5 shrink-0" />;
    note = op.status === "expired" ? t(($) => $.restart.expired) : t(($) => $.restart.cancelled);
  } else if (query.data?.ambiguous) {
    note = t(($) => $.restart.multiple);
  }

  let control: ReactNode;
  if (uncertain || op?.status === "unconfirmed") {
    control = (
      <Button size="sm" variant="outline" disabled={query.isFetching} onClick={check}>
        {t(($) => $.restart.check)}
      </Button>
    );
  } else if (waiting) {
    control = (
      <Button
        size="sm"
        variant="outline"
        disabled={pending}
        onClick={() => action.mutate({ cancel: op.id })}
      >
        {t(($) => $.restart.cancel)}
      </Button>
    );
  } else if (restarting || pending) {
    control = (
      <Button size="sm" variant="outline" disabled>
        <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
        {t(($) => $.restart.action)}
      </Button>
    );
  } else if (instance) {
    control = (
      <Button
        size="sm"
        variant="outline"
        onClick={() => show({ kind: "confirm", instance, previous: op?.id ?? "" })}
      >
        <RotateCw className="size-3.5" />
        {t(($) => $.restart.action)}
      </Button>
    );
  } else {
    control = (
      <Button size="sm" variant="outline" onClick={guide}>
        <Terminal className="size-3.5" />
        {t(($) => $.restart.terminal)}
      </Button>
    );
  }

  return (
    <ObjectSection
      title={t(($) => $.machine.daemon_title)}
      action={
        <div className="flex flex-wrap items-center justify-end gap-1.5">
          {localActions}
          {control}
        </div>
      }
    >
      <ObjectSectionCard className="divide-y-0 px-3 py-2.5 text-caption">
        {children}
        <AnimatedHeight role="status" aria-live="polite">
          {note && (
            <div className="flex items-center gap-2 pt-2">
              {icon}
              <span>{note}</span>
            </div>
          )}
        </AnimatedHeight>
      </ObjectSectionCard>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-lg">
          {dialog.kind === "confirm" && (
            <>
              <DialogHeader>
                <DialogTitle>{t(($) => $.restart.title)}</DialogTitle>
                <DialogDescription className="break-words">
                  {t(($) => $.restart.impact, {
                    name,
                    profile: profile(dialog.instance.profile),
                    pid: dialog.instance.pid,
                  })}
                </DialogDescription>
              </DialogHeader>
              {dialog.instance.active_tasks > 0 && (
                <div className="flex items-center gap-2 rounded-md bg-muted p-3 text-label">
                  <Clock className="size-4 shrink-0" />
                  {t(($) => $.restart.busy, { total: dialog.instance.active_tasks })}
                </div>
              )}
              <p className="text-caption text-muted-foreground">
                {t(($) => $.restart.env)}
                <Button
                  size="xs"
                  variant="link"
                  onClick={() => show({ kind: "guide", profile: dialog.instance.profile })}
                >
                  {t(($) => $.restart.commands)}
                </Button>
              </p>
              <DialogFooter>
                <Button variant="outline" size="sm" onClick={() => setOpen(false)}>
                  {common(($) => $.cancel)}
                </Button>
                <Button
                  size="sm"
                  disabled={
                    pending ||
                    instance?.id !== dialog.instance.id ||
                    (op?.id ?? "") !== dialog.previous
                  }
                  onClick={() => {
                    setOpen(false);
                    action.mutate({
                      instance_id: dialog.instance.id,
                      previous_id: dialog.previous,
                    });
                  }}
                >
                  {dialog.instance.active_tasks
                    ? t(($) => $.restart.idle)
                    : t(($) => $.restart.confirm)}
                </Button>
              </DialogFooter>
            </>
          )}
          {dialog.kind === "guide" && (
            <RestartGuide name={name} profile={dialog.profile} onClose={() => setOpen(false)} />
          )}
          {dialog.kind === "result" && <RestartResult op={dialog.operation} />}
        </DialogContent>
      </Dialog>
    </ObjectSection>
  );
}

function RestartResult({ op }: { op: Operation }) {
  const { t } = useT("runtimes");
  const result = op.registration;
  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.restart.result)}</DialogTitle>
        <DialogDescription>
          {op.source.profile || t(($) => $.restart.default)}
          {` · PID `}
          {op.source.pid} → {op.successor?.pid}
        </DialogDescription>
      </DialogHeader>
      {result && (
        <div className="space-y-2 break-words text-label">
          <p>{t(($) => $.restart.done, { total: result.registered })}</p>
          {result.incomplete && <p>{t(($) => $.restart.incomplete)}</p>}
          {result.failed.length > 0 && (
            <p>{t(($) => $.restart.failed, { names: result.failed.join(", ") })}</p>
          )}
          {result.fallback.length > 0 && (
            <p>{t(($) => $.restart.fallback, { names: result.fallback.join(", ") })}</p>
          )}
        </div>
      )}
      <p className="text-caption text-muted-foreground">{t(($) => $.restart.verify)}</p>
    </>
  );
}
