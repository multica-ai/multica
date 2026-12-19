import { randomUUID } from "node:crypto";
import { basename } from "node:path";
import { shell, type DownloadItem, type WebContents } from "electron";

interface SavedDownload {
  owner: WebContents;
  path: string;
}

const recent = new Map<string, SavedDownload>();

export function trackSavedDownload(item: DownloadItem, owner: WebContents) {
  item.once("done", (_event, state) => {
    if (state !== "completed" || owner.isDestroyed()) return;
    const path = item.getSavePath();
    if (!path) return;
    const id = randomUUID();
    recent.set(id, { owner, path });
    setTimeout(() => recent.delete(id), 60_000).unref();
    owner.send("file:download-complete", { id, filename: basename(path) });
  });
}

export function revealSavedDownload(owner: WebContents, id: string) {
  const download = recent.get(id);
  if (!download || download.owner !== owner) return;
  recent.delete(id);
  shell.showItemInFolder(download.path);
}
