import { useTabStore } from "../stores/tab-store";
import { useWindowOverlayStore } from "../stores/window-overlay-store";
import type { SessionTeardown } from "./session-teardown";

// Binds the teardown steps to this renderer's real stores and IPC. Which of
// them each path runs — and why logout stops the daemon while an expiry
// leaves it running — lives in ./session-teardown.
export const sessionTeardown: SessionTeardown = {
  reportAuthSession: (userId) =>
    window.desktopAPI.reportAuthSession?.(userId),
  resetTabs: () => useTabStore.getState().reset(),
  closeOverlay: () => useWindowOverlayStore.getState().close(),
  clearDaemonToken: () => window.daemonAPI.clearToken(),
  stopDaemon: () => window.daemonAPI.stop(),
};
