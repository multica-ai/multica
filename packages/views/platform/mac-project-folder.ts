import type { PickDirectoryResult } from "./local-directory";

interface ProjectFolderHandler {
  postMessage(action: "pick"): Promise<PickDirectoryResult>;
}

// This one capability does not imply support for Electron shortcuts, downloads or integrations.
export function macProjectFolderPicker(): ProjectFolderHandler | undefined {
  if (typeof window === "undefined" || window.top !== window) return undefined;
  return (window as Window & {
    webkit?: { messageHandlers?: { multicaProjectFolder?: ProjectFolderHandler } };
  }).webkit?.messageHandlers?.multicaProjectFolder;
}
