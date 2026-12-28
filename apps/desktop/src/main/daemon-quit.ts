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

const canStop = (activity: QuitActivity) => !activity.external && !activity.absent;

/** An approval never covers work, or a stoppable daemon, that appeared after it. */
export function needsNewApproval(approved: QuitActivity, current: QuitActivity): boolean {
  return (isIdle(approved) && !isIdle(current)) || (!canStop(approved) && canStop(current));
}

interface QuitDependencies {
  loadPrefs: () => Promise<Pick<DaemonPrefs, "autoStop" | "confirmQuitWhenIdle">>;
  activity: () => Promise<QuitActivity>;
  confirm: (activity: QuitActivity, stopping: boolean) => Promise<{ response: number; checkboxChecked?: boolean }>;
  skipIdleConfirmation: () => Promise<void>;
  update: () => "manual" | "automatic" | undefined;
  pause: () => void;
  resume: (restoreDesired: boolean) => void;
  /**
   * Re-reads activity right before stopping. Returns it without stopping when
   * the approval no longer covers it, and rejects if the stop is unconfirmed.
   */
  stop: (approved: QuitActivity, install: boolean) => Promise<QuitActivity | undefined>;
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
        let install = update === "automatic";
        if (prefs.autoStop || install) {
          deps.pause();
          paused = true;
        }
        let activity = await deps.activity();
        let remember = false;
        let reconfirm = false;
        for (;;) {
          const idle = isIdle(activity);
          // Once work appears, the update waits for a later quit.
          install &&= idle;
          const stopping = (prefs.autoStop || install) && canStop(activity);
          // Explicit restart already has its own confirmation. Preserve the
          // existing interruption warning if auto-stop could affect local work.
          const ask = manual ? stopping && !idle : !idle || prefs.confirmQuitWhenIdle;
          if (ask || reconfirm) {
            const choice = await deps.confirm(activity, stopping);
            if (choice.response !== 1) return;
            remember ||= idle && choice.checkboxChecked === true;
          }
          if (!prefs.autoStop && !install) break;
          try {
            const changed = await deps.stop(activity, install);
            if (!changed) break;
            activity = changed;
            reconfirm = true;
          } catch (error) {
            restoreDesired = false;
            if (!await deps.confirmIgnore(error)) return;
            // The daemon may still lock its executable.
            install = false;
            break;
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
