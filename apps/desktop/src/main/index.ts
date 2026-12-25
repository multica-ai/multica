import { app } from "electron";
import { acquireDesktopSingleInstance, PROTOCOL } from "./bootstrap";

// Keep this entry tiny. Windows opens a fresh Electron process for every
// `multica://` link; it must reach the single-instance lock before importing
// the main app bundle (windows, updater, daemon manager, tray, UI). A second
// instance forwards its argv through Electron's second-instance event and quits.
const linkGate = acquireDesktopSingleInstance(app, {
  isDev: !app.isPackaged,
  defaultApp: Boolean(process.defaultApp),
  execPath: process.execPath,
  suffix: process.env.DESKTOP_APP_SUFFIX,
});

if (linkGate) {
  const coldStartDeepLink = process.argv.find((arg) =>
    arg.startsWith(`${PROTOCOL}://`),
  );
  void import("./desktop-app")
    .then(({ startDesktopApp }) => {
      startDesktopApp({ coldStartDeepLink, linkGate });
    })
    .catch((error) => {
      console.error("Failed to load Multica Desktop:", error);
      app.quit();
    });
}
