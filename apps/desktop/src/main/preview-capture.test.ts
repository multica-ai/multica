// @vitest-environment node
import { describe, expect, it, vi } from "vitest";

vi.mock("electron", () => ({
  ipcMain: { handle: vi.fn() },
  webContents: { fromId: vi.fn() },
  session: { fromPartition: vi.fn() },
}));

import { session, webContents } from "electron";
import { configurePreviewGuest, guestOf, PREVIEW_PARTITION } from "./preview-capture";
import { captureElement } from "./preview-capture";

function fakeImage(width: number, height: number) {
  return {
    getSize: () => ({ width, height }),
    crop: (rect: { x: number; y: number; width: number; height: number }) => ({
      getSize: () => ({ width: rect.width, height: rect.height }),
      toDataURL: () => `data:image/png;base64,${"a".repeat(rect.width * rect.height)}`,
    }),
  };
}

function fakeContents(image: ReturnType<typeof fakeImage>) {
  return { capturePage: async () => image } as unknown as Electron.WebContents;
}

describe("captureElement", () => {
  it("crops the element rectangle at the device pixel ratio", async () => {
    const result = await captureElement(fakeContents(fakeImage(2000, 1000)), {
      rect: { x: 10, y: 20, width: 100, height: 50 },
      webContentsId: 1,
      devicePixelRatio: 2,
    });
    expect(result).toMatchObject({ ok: true, width: 200, height: 100 });
    if (result.ok) expect(result.dataUrl.startsWith("data:image/png;base64,")).toBe(true);
  });

  it("clips the crop to the captured image", async () => {
    const result = await captureElement(fakeContents(fakeImage(300, 200)), {
      rect: { x: 100, y: 50, width: 500, height: 500 },
      webContentsId: 1,
      devicePixelRatio: 1,
    });
    expect(result).toMatchObject({ ok: true, width: 200, height: 150 });
  });

  it("rejects a rectangle that falls entirely outside the image", async () => {
    const result = await captureElement(fakeContents(fakeImage(100, 100)), {
      rect: { x: 500, y: 500, width: 10, height: 10 },
      webContentsId: 1,
      devicePixelRatio: 1,
    });
    expect(result).toEqual({ ok: false, reason: "outside-viewport" });
  });

  it("drops a crop whose data url exceeds the byte budget", async () => {
    const result = await captureElement(fakeContents(fakeImage(4000, 4000)), {
      rect: { x: 0, y: 0, width: 2000, height: 2000 },
      webContentsId: 1,
      devicePixelRatio: 1,
    });
    expect(result).toEqual({ ok: false, reason: "too-large" });
  });

  it("reports a capture failure instead of throwing", async () => {
    const contents = {
      capturePage: async () => {
        throw new Error("page crashed");
      },
    } as unknown as Electron.WebContents;
    const result = await captureElement(contents, {
      rect: { x: 0, y: 0, width: 10, height: 10 },
      webContentsId: 1,
      devicePixelRatio: 1,
    });
    expect(result).toEqual({ ok: false, reason: "page crashed" });
  });
});

describe("guestOf", () => {
  const previewSession = { name: "preview" };
  const sender = {} as Electron.WebContents;

  function contents(overrides: Partial<Electron.WebContents>): Electron.WebContents {
    return {
      isDestroyed: () => false,
      hostWebContents: sender,
      session: previewSession,
      ...overrides,
    } as unknown as Electron.WebContents;
  }

  it("returns the guest only when it is hosted by the caller and in the preview partition", () => {
    vi.mocked(session.fromPartition).mockReturnValue(previewSession as unknown as Electron.Session);
    const guest = contents({});
    vi.mocked(webContents.fromId).mockReturnValue(guest);
    expect(guestOf(sender, 7)).toBe(guest);
    expect(session.fromPartition).toHaveBeenCalledWith(PREVIEW_PARTITION);
  });

  it("refuses a webContents that belongs to another window", () => {
    vi.mocked(session.fromPartition).mockReturnValue(previewSession as unknown as Electron.Session);
    vi.mocked(webContents.fromId).mockReturnValue(contents({ hostWebContents: {} as Electron.WebContents }));
    expect(guestOf(sender, 7)).toBeNull();
  });

  it("refuses a webContents outside the preview partition", () => {
    vi.mocked(session.fromPartition).mockReturnValue(previewSession as unknown as Electron.Session);
    vi.mocked(webContents.fromId).mockReturnValue(contents({ session: {} as Electron.Session }));
    expect(guestOf(sender, 7)).toBeNull();
  });

  it("refuses an unknown or destroyed webContents", () => {
    vi.mocked(webContents.fromId).mockReturnValue(undefined as unknown as Electron.WebContents);
    expect(guestOf(sender, 7)).toBeNull();
    vi.mocked(webContents.fromId).mockReturnValue(contents({ isDestroyed: () => true }));
    expect(guestOf(sender, 7)).toBeNull();
  });
});

describe("configurePreviewGuest", () => {
  it("strips node integration and any preload from the guest", () => {
    const prefs: Electron.WebPreferences = { preload: "/tmp/preload.js", nodeIntegration: true };
    const preventDefault = vi.fn();
    configurePreviewGuest({ preventDefault }, prefs, { src: "https://localhost:3000" });
    expect(prefs.preload).toBeUndefined();
    expect(prefs.nodeIntegration).toBe(false);
    expect(prefs.sandbox).toBe(true);
    expect(preventDefault).not.toHaveBeenCalled();
  });

  it("refuses to attach a guest whose source is not http(s)", () => {
    const preventDefault = vi.fn();
    configurePreviewGuest({ preventDefault }, {}, { src: "file:///etc/passwd" });
    expect(preventDefault).toHaveBeenCalledOnce();
  });
});
