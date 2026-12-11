// @vitest-environment node
import { EventEmitter } from "node:events";
import type { DownloadItem, WebContents } from "electron";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { revealSavedDownload, trackSavedDownload } from "./saved-download";

const { showItemInFolder } = vi.hoisted(() => ({ showItemInFolder: vi.fn() }));
vi.mock("electron", () => ({ shell: { showItemInFolder } }));

function windowOwner() {
  const send = vi.fn();
  const owner = { send, isDestroyed: () => false } as unknown as WebContents;
  return { owner, send };
}

function download(owner: WebContents, path: string) {
  const item = Object.assign(new EventEmitter(), { getSavePath: () => path });
  trackSavedDownload(item as unknown as DownloadItem, owner);
  return item;
}

describe("completed native downloads", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    showItemInFolder.mockClear();
  });
  afterEach(() => {
    vi.runAllTimers();
    vi.useRealTimers();
  });

  it("reveals the chosen save paths independently when downloads finish out of order", () => {
    const { owner, send } = windowOwner();
    const first = download(owner, "/downloads/report.pdf");
    const second = download(owner, "/downloads/report (1).pdf");
    second.emit("done", {}, "completed");
    first.emit("done", {}, "completed");
    const [[channel, secondFile], [, firstFile]] = send.mock.calls;
    expect(channel).toBe("file:download-complete");
    expect(secondFile).toEqual({ id: expect.any(String), filename: "report (1).pdf" });
    expect(firstFile.id).not.toBe(secondFile.id);

    revealSavedDownload(windowOwner().owner, secondFile.id);
    revealSavedDownload(owner, "/downloads/other.pdf");
    expect(showItemInFolder).not.toHaveBeenCalled();
    revealSavedDownload(owner, firstFile.id);
    revealSavedDownload(owner, secondFile.id);
    revealSavedDownload(owner, firstFile.id);
    expect(showItemInFolder.mock.calls).toEqual([["/downloads/report.pdf"], ["/downloads/report (1).pdf"]]);
  });

  it.each(["cancelled", "interrupted"])("ignores %s downloads", (state) => {
    const { owner, send } = windowOwner();
    download(owner, "/downloads/report.pdf").emit("done", {}, state);
    expect(send).not.toHaveBeenCalled();
  });

  it("expires unused actions", () => {
    const { owner, send } = windowOwner();
    download(owner, "/downloads/report.pdf").emit("done", {}, "completed");
    vi.advanceTimersByTime(60_000);
    revealSavedDownload(owner, send.mock.calls[0][1].id);
    expect(showItemInFolder).not.toHaveBeenCalled();
  });
});
