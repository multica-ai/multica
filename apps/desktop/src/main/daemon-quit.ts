import type { DaemonPrefs } from "../shared/daemon-types";

export interface QuitActivity {
  runs: number | null;
  environments: boolean | null;
  absent?: boolean;
  external?: boolean;
}

export function isIdle(activity: QuitActivity): boolean {
  return activity.runs === 0 && activity.environments === false;
}

interface QuitDependencies {
  loadPrefs: () => Promise<Pick<DaemonPrefs, "autoStop" | "confirmQuitWhenIdle">>;
  activity: () => Promise<QuitActivity>;
  confirm: (activity: QuitActivity, stopping: boolean) => Promise<{ response: number; checkboxChecked?: boolean }>;
  skipIdleConfirmation: () => Promise<void>;
  update: () => "manual" | "automatic" | undefined;
  pause: () => void;
  resume: (restoreDesired: boolean) => void;
  stop: () => Promise<void>;
  confirmIgnore: (error: unknown) => Promise<boolean>;
  quit: (install: boolean) => void;
}

export function createDaemonQuitHandler(deps: QuitDependencies) {
  let busy = false;
  let ready = false;
  return (event: { preventDefault: () => void }) => {
    if (ready) return;
    event.preventDefault();
    if (busy) return;
    busy = true;
    void (async () => {
      let paused = false;
      let restoreDesired = true;
      try {
        const prefs = await deps.loadPrefs();
        const update = deps.update();
        const manual = update === "manual";
        if (manual && !prefs.autoStop) {
          ready = true;
          deps.quit(false);
          return;
        }
        if (prefs.autoStop) {
          deps.pause();
          paused = true;
        }
        const initial = await deps.activity();
        const idle = isIdle(initial);
        let install = update === "automatic" && idle;
        let stop = (prefs.autoStop || install) && !initial.external && !initial.absent;
        let remember = false;
        // Explicit restart already has its own confirmation. Preserve the
        // existing interruption warning if auto-stop could affect local work.
        const ask = manual ? stop && !idle : !idle || prefs.confirmQuitWhenIdle;
        if (ask) {
          const choice = await deps.confirm(initial, stop);
          if (choice.response !== 1) return;
          remember = idle && choice.checkboxChecked === true;
        }
        // Work can start while the dialog is open. An idle approval never
        // authorizes interrupting newly active or unverifiable work.
        if (idle && (prefs.autoStop || install)) {
          const current = await deps.activity();
          if (!isIdle(current)) install = false;
          stop = (prefs.autoStop || install) && !current.external && !current.absent;
          if (!isIdle(current) || ((initial.absent || initial.external) && stop)) {
            if ((await deps.confirm(current, stop)).response !== 1) return;
          }
        }
        if (stop && !install) {
          try {
            await deps.stop();
          } catch (error) {
            restoreDesired = false;
            if (!await deps.confirmIgnore(error)) return;
          }
        }
        if (remember) await deps.skipIdleConfirmation();
        ready = true;
        deps.quit(install);
      } finally {
        if (paused && !ready) deps.resume(restoreDesired);
        busy = false;
      }
    })().catch((error) => console.warn("[daemon] quit interrupted:", error));
  };
}
