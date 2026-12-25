"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, errorCode } from "@multica/core/api";
import {
  passedRuntimeIds,
  runtimeTrialsOptions,
  setupKeys,
  trialProblem,
  type TrialProblem,
} from "@multica/core/onboarding";
import { runtimeKeys, runtimeListOptions } from "@multica/core/runtimes/queries";
import { useWSEvent } from "@multica/core/realtime";
import type { AgentRuntime, RuntimeTrial } from "@multica/core/types";
import { ChevronDown, CircleAlert, CheckCircle2, Copy, Monitor, Terminal } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { openExternal } from "../../platform";
import { DOCS_URL } from "../../layout/help-links";
import { ProviderLogo } from "../../runtimes/components/provider-logo";
import { countRuntimeMachines, splitRuntimeName } from "../../runtimes/components/runtime-machines";
import {
  SetupBack,
  SetupCommand,
  SetupError,
  SetupHint,
  SetupRow,
  SetupRows,
  SetupSelected,
  SetupSubmit,
  SetupWaiting,
} from "./setup-card";
import { SETUP_TOOLS, installCommand, setupTool, toolName } from "./tools";

/** What one state of the step shows; the caller supplies the surface around it. */
export interface ConnectView {
  title: string;
  description?: string;
  body: ReactNode;
  footer?: ReactNode;
  onSubmit?: () => void;
}

/** How long an empty list still reads as "looking" rather than "nothing here". */
const LOOKING_MS = 5000;
const LOOKING_MAX_MS = 20000;
/** Between rescans of this computer while the install steps are on screen. */
const RESCAN_MS = 20000;

const PROVIDER_ORDER = SETUP_TOOLS.map((tool) => tool.provider);
const rank = (rt: AgentRuntime) => {
  const i = PROVIDER_ORDER.indexOf(rt.provider);
  return i < 0 ? PROVIDER_ORDER.length : i;
};

/**
 * Connects a tool that really works: the runtime's agent has to answer once
 * before `onConnected` is called (MUL-11767). An installed tool that is signed
 * out, out of quota or offline stops here, with the reason and what to do.
 */
export function ConnectTool({
  wsId,
  wsSlug,
  web,
  welcomeBack,
  intro,
  runtimeInstructions,
  onRescan,
  runtimesPending = false,
  onBack,
  onConnected,
  children,
}: {
  wsId: string;
  wsSlug?: string;
  /** In a browser, the tools are on a computer it has to be connected to. */
  web: boolean;
  /** Greets somebody who comes back to this step, e.g. on their computer. */
  welcomeBack?: string;
  /** Says what connecting is for, where this is not a step of setup. */
  intro?: { title: string; description: string };
  runtimeInstructions?: ReactNode;
  /** Makes this computer look for newly installed tools again. */
  onRescan?: () => void | Promise<void>;
  runtimesPending?: boolean;
  onBack?: () => void;
  onConnected: (runtime: AgentRuntime) => void;
  children: (view: ConnectView) => ReactNode;
}) {
  const { t } = useT("onboarding");
  const qc = useQueryClient();
  const isMobile = useIsMobile();
  const { data: all, isPending } = useQuery({
    ...runtimeListOptions(wsId, "me", wsSlug),
    // The tab may be in the background while the computer is being set up.
    refetchInterval: (query) => (query.state.data?.some((rt) => rt.status === "online") ? 10_000 : 2000),
    refetchIntervalInBackground: true,
  });
  const { data: trials = [] } = useQuery({ ...runtimeTrialsOptions(wsId, wsSlug), refetchOnMount: "always" });
  useWSEvent("daemon:register", () => void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) }));

  const runtimes = (all ?? []).filter((rt) => rt.status === "online").sort((a, b) => rank(a) - rank(b));
  const passed = passedRuntimeIds(runtimes, trials);
  const [picked, setPicked] = useState<string | null>(null);
  const selected =
    runtimes.find((rt) => rt.id === picked) ?? runtimes.find((rt) => passed.includes(rt.id)) ?? runtimes[0] ?? null;

  // The trial this screen is waiting for. A failure from an earlier visit is
  // not replayed, but one still running is picked up again.
  const [attempt, setAttempt] = useState<string | null>(null);
  const start = useMutation({
    mutationFn: (runtimeId: string) => api.startRuntimeTrial(runtimeId, wsSlug),
    onSuccess: (trial) => {
      qc.setQueryData<RuntimeTrial[]>(setupKeys.trials(wsId), (old = []) => [
        ...old.filter((other) => other.runtime_id !== trial.runtime_id),
        trial,
      ]);
      setAttempt(trial.runtime_id);
    },
  });
  const running = trials.find((trial) => trial.status === "running")?.runtime_id ?? null;
  const attempted = attempt ?? running;
  const trial = trials.find((other) => other.runtime_id === attempted) ?? null;
  const attemptedRuntime = (all ?? []).find((rt) => rt.id === attempted) ?? null;
  const testing = start.isPending ? (start.variables ?? null) : trial?.status === "running" ? attempted : null;

  const connected = useRef(onConnected);
  connected.current = onConnected;
  const done = attempted !== null && trial?.status === "passed" ? attemptedRuntime : null;
  const doneId = done?.id ?? null;
  const doneRef = useRef(done);
  doneRef.current = done;
  useEffect(() => {
    if (doneId && doneRef.current) connected.current(doneRef.current);
  }, [doneId]);

  const connect = (runtime: AgentRuntime | null) => {
    if (!runtime || testing) return;
    setPicked(runtime.id);
    if (passed.includes(runtime.id)) {
      onConnected(runtime);
      return;
    }
    setAttempt(null);
    start.mutate(runtime.id);
  };
  const reset = () => {
    setAttempt(null);
    start.reset();
  };

  const [installing, setInstalling] = useState<string | null>(null);
  const [terminalOpen, setTerminalOpen] = useState(false);
  // Only this computer's own app is still looking; a browser has asked already.
  const searching = useLooking(!web && runtimes.length === 0, runtimesPending);
  const looking = searching || isPending;
  // Tools this visit has seen are installed: when all are gone, the computer is off.
  const wasOnline = useRef(false);
  if (runtimes.length > 0) wasOnline.current = true;
  const wentOffline = !web && installing === null && runtimes.length === 0 && wasOnline.current;
  const showInstall = !web && !looking && !wentOffline && (installing !== null || runtimes.length === 0);
  useRescan(showInstall || wentOffline, onRescan);
  const installed = installing ? (runtimes.find((rt) => rt.provider === installing)?.id ?? null) : null;
  useEffect(() => {
    if (!installed) return;
    setPicked(installed);
    setInstalling(null);
  }, [installed]);

  const title = intro?.title ?? t(($) => $.setup.tool.title);
  const description = intro?.description ?? t(($) => $.setup.tool.description);
  const several = countRuntimeMachines(runtimes) > 1;
  const place = (rt: AgentRuntime) => {
    const host = splitRuntimeName(rt.name).hostname;
    return (web || several) && host
      ? t(($) => $.setup.tool.installed_on, { computer: host })
      : web
        ? t(($) => $.setup.tool.installed)
        : t(($) => $.setup.tool.installed_here);
  };
  const failed = trial?.status === "failed" && attempt !== null && attemptedRuntime ? attemptedRuntime : null;
  const terminal = (
    <Dialog open={terminalOpen} onOpenChange={setTerminalOpen}>
      <DialogContent className="sm:max-w-[560px]">
        <DialogHeader>
          <DialogTitle>{t(($) => $.setup.computer.terminal)}</DialogTitle>
        </DialogHeader>
        {runtimeInstructions}
      </DialogContent>
    </Dialog>
  );

  const view = (): ConnectView => {
    if (failed) {
      const others = runtimes.filter((rt) => rt.id !== failed.id);
      return failedView(failed, trialProblem(trial?.reason), others);
    }
    if (wentOffline) return offlineView();
    if (looking && runtimes.length === 0) {
      return {
        title,
        description,
        body: (
          <div aria-busy className="space-y-px rounded-xl border border-border px-4">
            {[0, 1].map((i) => (
              <div key={i} className="flex h-16 items-center gap-3">
                <Skeleton className="size-6" />
                <Skeleton className="h-4 w-40" />
              </div>
            ))}
          </div>
        ),
        footer: (
          <>
            <SetupBack onClick={onBack} />
            <SetupWaiting>{t(($) => $.setup.tool.looking)}</SetupWaiting>
          </>
        ),
      };
    }
    if (showInstall) return installView();
    if (runtimes.length === 0) return isMobile ? phoneView() : computerView();
    return listView();
  };

  const listView = (): ConnectView => {
    const found = new Set(runtimes.map((rt) => rt.provider));
    const missing = web ? [] : SETUP_TOOLS.filter((tool) => !found.has(tool.provider));
    const name = selected ? toolName(selected.provider) : "";
    return {
      title: welcomeBack ? t(($) => $.setup.tool.welcome_back, { name: welcomeBack }) : title,
      description: welcomeBack ? t(($) => $.setup.tool.welcome_back_description) : description,
      onSubmit: () => connect(selected),
      body: (
        <>
          <SetupRows>
            {runtimes.map((rt) => (
              <SetupRow
                key={rt.id}
                icon={<ProviderLogo provider={rt.provider} className="size-5" />}
                name={toolName(rt.provider)}
                detail={testing === rt.id ? t(($) => $.setup.tool.testing) : place(rt)}
                action={
                  testing === rt.id ? (
                    <Spinner className="size-4 text-muted-foreground" />
                  ) : rt.id === selected?.id ? (
                    <SetupSelected label={t(($) => $.setup.tool.selected)} />
                  ) : (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className={cn(testing && "invisible")}
                      onClick={() => setPicked(rt.id)}
                    >
                      {t(($) => $.setup.tool.use)}
                    </Button>
                  )
                }
              />
            ))}
            {missing.map((tool) => (
              <SetupRow
                key={tool.provider}
                icon={<ProviderLogo provider={tool.provider} className="size-5" />}
                name={toolName(tool.provider)}
                detail={t(($) => $.setup.tool.not_installed)}
                action={
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className={cn(testing && "invisible")}
                    onClick={() => setInstalling(tool.provider)}
                  >
                    {t(($) => $.setup.tool.install)}
                  </Button>
                }
              />
            ))}
          </SetupRows>
          <SetupHint>{testing ? t(($) => $.setup.tool.testing_hint) : t(($) => $.setup.tool.trial_hint)}</SetupHint>
          <SetupError>
            {start.isError &&
              (errorCode(start.error) === "runtime_offline"
                ? t(($) => $.setup.problem.offline)
                : t(($) => $.setup.problem.start_failed))}
          </SetupError>
        </>
      ),
      footer: (
        <>
          <SetupBack onClick={onBack} disabled={testing !== null} />
          <SetupSubmit pending={testing !== null} autoFocus>
            {t(($) => $.setup.tool.connect, { tool: name })}
          </SetupSubmit>
        </>
      ),
    };
  };

  const offlineView = (): ConnectView => ({
    title: t(($) => $.setup.problem.title),
    description: t(($) => $.setup.problem.description),
    onSubmit: () => void onRescan?.(),
    body: (
      <ul className="rounded-xl border border-border">
        <Check3 ok={false} title={t(($) => $.setup.problem.computer_off)} detail={t(($) => $.setup.problem.offline)} />
      </ul>
    ),
    footer: (
      <>
        <SetupBack onClick={onBack} />
        <SetupSubmit autoFocus>{t(($) => $.setup.problem.retry)}</SetupSubmit>
      </>
    ),
  });

  const installView = (): ConnectView => {
    const open = installing ?? SETUP_TOOLS[0]!.provider;
    return {
      title: t(($) => $.setup.install.title),
      description: t(($) => $.setup.tool.description),
      body: (
        <div className="divide-y divide-border rounded-xl border border-border">
          {SETUP_TOOLS.map((tool) => {
            const expanded = tool.provider === open;
            return (
              <div key={tool.provider}>
                <button
                  type="button"
                  aria-expanded={expanded}
                  onClick={() => setInstalling(tool.provider)}
                  className="flex min-h-14 w-full items-center gap-3 px-4 py-2.5 text-left"
                >
                  <ProviderLogo provider={tool.provider} className="size-5" />
                  <span className="min-w-0 flex-1">
                    <span className="block text-body font-medium">{toolName(tool.provider)}</span>
                    <span className="block text-caption text-muted-foreground">
                      {t(($) => $.setup.install.plan, { plan: tool.plan })}
                    </span>
                  </span>
                  <ChevronDown className={cn("size-4 text-muted-foreground", expanded && "rotate-180")} />
                </button>
                {expanded && (
                  <ol className="space-y-3.5 px-4 pb-4 pl-12 text-label">
                    <li className="space-y-1.5">
                      <div>{t(($) => $.setup.install.step_install)}</div>
                      <SetupCommand>{installCommand(tool)}</SetupCommand>
                    </li>
                    <li className="space-y-1.5">
                      <div>{t(($) => $.setup.install.step_sign_in)}</div>
                      <SetupCommand>{tool.signIn}</SetupCommand>
                    </li>
                  </ol>
                )}
              </div>
            );
          })}
        </div>
      ),
      footer: (
        <>
          <SetupBack onClick={runtimes.length > 0 ? () => setInstalling(null) : onBack} />
          <SetupWaiting>{t(($) => $.setup.install.waiting)}</SetupWaiting>
        </>
      ),
    };
  };

  const computerView = (): ConnectView => ({
    title: intro?.title ?? t(($) => $.setup.computer.title),
    description: intro?.description ?? t(($) => $.setup.computer.description),
    body: (
      <>
        <SetupRows>
          <SetupRow
            icon={<Monitor />}
            name={t(($) => $.setup.computer.desktop)}
            detail={t(($) => $.setup.computer.desktop_detail)}
            action={
              <Button type="button" size="sm" onClick={() => window.open("/download", "_blank", "noopener,noreferrer")}>
                {t(($) => $.setup.computer.download)}
              </Button>
            }
          />
          <SetupRow
            icon={<Terminal />}
            name={t(($) => $.setup.computer.terminal)}
            detail={t(($) => $.setup.computer.terminal_detail)}
            action={
              <Button type="button" variant="outline" size="sm" onClick={() => setTerminalOpen(true)}>
                {t(($) => $.setup.computer.show_steps)}
              </Button>
            }
          />
        </SetupRows>
        <SetupHint>
          {t(($) => $.setup.computer.have_desktop)}{" "}
          <a href="multica://open" className="text-foreground underline-offset-4 hover:underline">
            {t(($) => $.setup.computer.open_desktop)}
          </a>
        </SetupHint>
        {terminal}
      </>
    ),
    footer: (
      <>
        <SetupBack onClick={onBack} />
        <SetupWaiting>{t(($) => $.setup.computer.waiting)}</SetupWaiting>
      </>
    ),
  });

  const phoneView = (): ConnectView => ({
    title: t(($) => $.setup.phone.title),
    description: t(($) => $.setup.phone.description),
    body: <CopyAddress label={t(($) => $.setup.phone.copy)} copiedLabel={t(($) => $.setup.phone.copied)} />,
    footer: onBack && <SetupBack onClick={onBack} />,
  });

  const failedView = (rt: AgentRuntime, problem: TrialProblem, others: AgentRuntime[]): ConnectView => {
    const tool = toolName(rt.provider);
    const known = setupTool(rt.provider);
    const footer = (
      <>
        <SetupBack onClick={reset} disabled={testing !== null} />
        <Button
          type="button"
          variant="ghost"
          className="ml-auto text-muted-foreground"
          onClick={() => openExternal(`${DOCS_URL}/troubleshooting`)}
        >
          {t(($) => $.setup.problem.help)}
        </Button>
        <span>
          <SetupSubmit pending={testing !== null} autoFocus>
            {t(($) => $.setup.problem.retry)}
          </SetupSubmit>
        </span>
      </>
    );
    const onSubmit = () => connect(rt);

    if (problem === "sign_in") {
      return {
        title: t(($) => $.setup.problem.sign_in_title, { tool }),
        description: t(($) => $.setup.problem.sign_in_description),
        onSubmit,
        footer,
        body: (
          <>
            <div className="space-y-1.5 text-label">
              <div>
                {known ? t(($) => $.setup.problem.sign_in_run) : t(($) => $.setup.problem.sign_in_run_unknown, { tool })}
              </div>
              {known && <SetupCommand>{known.signIn}</SetupCommand>}
            </div>
            {others.length > 0 && (
              <>
                <div className="mt-6 mb-2 text-caption text-muted-foreground">{t(($) => $.setup.problem.or_switch)}</div>
                <SetupRows>
                  {others.map((other) => (
                    <SetupRow
                      key={other.id}
                      icon={<ProviderLogo provider={other.provider} className="size-5" />}
                      name={toolName(other.provider)}
                      detail={place(other)}
                      action={
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            reset();
                            setPicked(other.id);
                          }}
                        >
                          {t(($) => $.setup.tool.use)}
                        </Button>
                      }
                    />
                  ))}
                </SetupRows>
              </>
            )}
          </>
        ),
      };
    }

    const offline = rt.status !== "online";
    return {
      title: t(($) => $.setup.problem.title),
      description: t(($) => $.setup.problem.description),
      onSubmit,
      footer,
      body: (
        <>
          <ul className="divide-y divide-border rounded-xl border border-border">
            <Check3
              ok={!offline}
              title={offline ? t(($) => $.setup.problem.computer_off) : t(($) => $.setup.problem.computer_ok)}
              detail={offline ? t(($) => $.setup.problem.offline) : undefined}
            />
            {!offline && (
              <>
                <Check3 ok={problem !== "missing"} title={t(($) => $.setup.problem.tool_found, { tool })} />
                <Check3
                  ok={false}
                  title={t(($) => $.setup.problem.no_answer, { tool })}
                  detail={t(($) => $.setup.problem[problem], { tool })}
                />
              </>
            )}
          </ul>
          <div className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1 text-caption text-muted-foreground">
            {t(($) => $.setup.problem.other_ways)}
            <span className="ml-auto flex gap-4 text-foreground">
              <button type="button" className="hover:underline" onClick={reset}>
                {t(($) => $.setup.problem.other_tool)}
              </button>
              {runtimeInstructions && (
                <button type="button" className="hover:underline" onClick={() => setTerminalOpen(true)}>
                  {t(($) => $.setup.problem.other_computer)}
                </button>
              )}
            </span>
          </div>
          {terminal}
        </>
      ),
    };
  };

  return children(view());
}

function Check3({ ok, title, detail }: { ok: boolean; title: string; detail?: string }) {
  return (
    <li className="flex gap-3 px-4 py-3.5">
      {ok ? (
        <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success" />
      ) : (
        <CircleAlert className="mt-0.5 size-4 shrink-0 text-destructive" />
      )}
      <div className="min-w-0">
        <div className={cn("text-body", !ok && "font-medium")}>{title}</div>
        {detail && <div className="mt-0.5 text-caption text-pretty text-muted-foreground">{detail}</div>}
      </div>
    </li>
  );
}

function CopyAddress({ label, copiedLabel }: { label: string; copiedLabel: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      type="button"
      size="lg"
      className="w-full"
      onClick={() => void copyText(window.location.origin).then((ok) => setCopied(ok))}
    >
      <Copy />
      {copied ? copiedLabel : label}
    </Button>
  );
}

/** True while an empty list may still fill by itself. */
function useLooking(empty: boolean, pending: boolean): boolean {
  const [waited, setWaited] = useState<"no" | "some" | "enough">("no");
  useEffect(() => {
    if (!empty) return;
    setWaited("no");
    const some = setTimeout(() => setWaited("some"), LOOKING_MS);
    const enough = setTimeout(() => setWaited("enough"), LOOKING_MAX_MS);
    return () => {
      clearTimeout(some);
      clearTimeout(enough);
    };
  }, [empty]);
  // Settled once: a rescan while the install steps are up must not take them away.
  useEffect(() => {
    if (waited === "some" && !pending) setWaited("enough");
  }, [waited, pending]);
  return empty && waited !== "enough";
}

/** The computer only looks for new tools when asked, so ask while someone installs one. */
function useRescan(active: boolean, rescan?: () => void | Promise<void>) {
  const latest = useRef(rescan);
  latest.current = rescan;
  const available = rescan !== undefined;
  useEffect(() => {
    if (!active || !available) return;
    let busy = false;
    const run = async () => {
      if (busy) return;
      busy = true;
      try {
        await latest.current?.();
      } catch {
        // The next round tries again.
      } finally {
        busy = false;
      }
    };
    const timer = setInterval(run, RESCAN_MS);
    window.addEventListener("focus", run);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", run);
    };
  }, [active, available]);
}
