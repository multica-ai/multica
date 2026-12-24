import { useEffect, useState } from "react";
import type { DaemonStatus } from "../../../shared/daemon-types";

export interface DesktopRuntimeContext {
  localDaemonId: string | null;
  localMachineName: string | null;
  bootstrapping: boolean;
  identityLoading: boolean;
}

interface DaemonIdentity {
  daemonId: string | null;
  deviceName: string | null;
}

// Route transitions remount this hook. Keep the last daemon identity at the
// desktop platform boundary so a stopped daemon still maps to the same local
// machine on both the collection and detail routes.
let lastDaemonIdentity: DaemonIdentity = {
  daemonId: null,
  deviceName: null,
};

/** Shared desktop bridge for both the machine list and machine detail route. */
export function useDesktopRuntimeContext(): DesktopRuntimeContext {
  const [status, setStatus] = useState<DaemonStatus | null>(null);
  const [lastIdentity, setLastIdentity] =
    useState<DaemonIdentity>(lastDaemonIdentity);
  const [hostName, setHostName] = useState<string | null>(null);

  useEffect(() => {
    const apply = (next: DaemonStatus) => {
      setStatus(next);
      if (next.daemonId) {
        const identity = {
          daemonId: next.daemonId,
          deviceName: next.deviceName ?? null,
        };
        lastDaemonIdentity = identity;
        setLastIdentity(identity);
      }
    };
    // A live update can beat the initial snapshot. Do not replace it with
    // an older identity or let a departed route update the next one's cache.
    let pending = true;
    void window.daemonAPI.getStatus().then(
      (snapshot) => { if (pending) apply(snapshot); },
      () => { if (pending) setStatus({ state: "stopped" }); },
    );
    window.daemonAPI.getHostName().then((name) => setHostName(name || null));
    const unsubscribe = window.daemonAPI.onStatusChange((next) => {
      pending = false;
      apply(next);
    });
    return () => {
      pending = false;
      unsubscribe();
    };
  }, []);

  return {
    identityLoading: status === null && !lastIdentity.daemonId,
    localDaemonId: status?.daemonId ?? lastIdentity.daemonId,
    localMachineName:
      status?.deviceName ?? lastIdentity.deviceName ?? hostName,
    bootstrapping:
      status?.state === "installing_cli" ||
      status?.state === "starting" ||
      status?.state === "running",
  };
}
