import { join } from "node:path";

export const PROTOCOL = "multica";

export type DesktopLinkEvent =
  | { type: "open-url"; url: string }
  | { type: "second-instance"; argv: string[] };

export interface DesktopLinkGate {
  /**
   * Install the handler for protocol links and second-instance launches.
   * Events received before this call are replayed in arrival order; later
   * events are delivered immediately. Used once the heavy app module loads.
   */
  onEvent(handler: (event: DesktopLinkEvent) => void): void;
}

export interface DesktopSingleInstanceApp {
  readonly isPackaged: boolean;
  getPath(name: string): string;
  setPath(name: string, path: string): void;
  setName(name: string): void;
  setAsDefaultProtocolClient(protocol: string, path?: string, args?: string[]): boolean;
  getAppPath(): string;
  requestSingleInstanceLock(): boolean;
  on(event: "open-url" | "second-instance", listener: (...args: any[]) => void): unknown;
  quit(): void;
}

export interface DesktopSingleInstanceOptions {
  isDev: boolean;
  defaultApp: boolean;
  execPath: string;
  suffix?: string;
}

/**
 * Configure the app identity, register the protocol handler and take the
 * single-instance lock before importing the main app bundle. A second
 * instance reaches the lock synchronously here, forwards its argv to the
 * primary through Electron's second-instance event, and quits without loading
 * the windows, daemon manager, updater, tray, database, or UI modules.
 */
export function acquireDesktopSingleInstance(
  app: DesktopSingleInstanceApp,
  options: DesktopSingleInstanceOptions,
): DesktopLinkGate | null {
  const devAppName = options.suffix ? `Multica Canary ${options.suffix}` : "Multica Canary";
  if (options.isDev) {
    app.setName(devAppName);
    app.setPath("userData", join(app.getPath("appData"), devAppName));
  } else {
    app.setName("Multica");
  }

  if (options.defaultApp) {
    app.setAsDefaultProtocolClient(PROTOCOL, options.execPath, [app.getAppPath()]);
  } else {
    app.setAsDefaultProtocolClient(PROTOCOL);
  }

  if (!app.requestSingleInstanceLock()) {
    app.quit();
    return null;
  }

  const queued: DesktopLinkEvent[] = [];
  let handler: ((event: DesktopLinkEvent) => void) | null = null;
  const deliver = (event: DesktopLinkEvent) => {
    if (handler) handler(event);
    else queued.push(event);
  };

  app.on("open-url", (event: { preventDefault?: () => void }, url: string) => {
    event?.preventDefault?.();
    deliver({ type: "open-url", url });
  });
  app.on("second-instance", (_event: unknown, argv: string[]) => {
    deliver({ type: "second-instance", argv });
  });

  return {
    onEvent(next) {
      handler = next;
      for (const event of queued.splice(0)) next(event);
    },
  };
}
