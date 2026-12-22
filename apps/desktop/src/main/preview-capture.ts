// Crop an element out of a preview webview, and hand its downloads back to the
// system browser.
//
// The guest page reports the element's CSS-pixel rectangle; the renderer asks
// for a crop by naming the webview's webContents id. This captures that
// webContents and slices the rectangle out as a PNG data URL. The page's own
// pixels never pass through the guest — capturePage runs in the main process.
//
// The preview guest lives in its own session partition, so the main window's
// download handler never sees its downloads. A download there is cancelled and
// opened in the system browser instead of being saved inside the app.

import { app, ipcMain, session, webContents, type WebContents } from "electron";
import { GRAB_BUDGET, type GrabRect } from "@shared/element-grab/grab-types";
import {
  PREVIEW_CAPTURE_CHANNEL,
  type PreviewCaptureFailure,
  type PreviewCaptureRequest,
  type PreviewCaptureResult,
} from "@shared/element-grab/preview-channels";
import { openExternalSafely } from "./external-url";

/** Must match the <webview partition> in the preview page. */
export const PREVIEW_PARTITION = "persist:multica-preview";

const MAX_EDGE_CSS_PX = 8000;

function isRect(value: unknown): value is GrabRect {
  if (!value || typeof value !== "object") return false;
  const rect = value as Record<string, unknown>;
  return [rect.x, rect.y, rect.width, rect.height].every(
    (n) => typeof n === "number" && Number.isFinite(n),
  );
}

function parseRequest(value: unknown): PreviewCaptureRequest | null {
  if (!value || typeof value !== "object") return null;
  const request = value as Record<string, unknown>;
  const ratio = request.devicePixelRatio;
  const id = request.webContentsId;
  if (typeof id !== "number" || !Number.isInteger(id) || id <= 0) return null;
  if (!isRect(request.rect)) return null;
  if (typeof ratio !== "number" || !Number.isFinite(ratio) || ratio <= 0 || ratio > 8) {
    return null;
  }
  const { rect } = request;
  if (rect.width <= 0 || rect.height <= 0) return null;
  if (rect.width > MAX_EDGE_CSS_PX || rect.height > MAX_EDGE_CSS_PX) return null;
  return { webContentsId: id, rect, devicePixelRatio: ratio };
}

export async function captureElement(
  contents: WebContents,
  request: PreviewCaptureRequest,
): Promise<PreviewCaptureResult | PreviewCaptureFailure> {
  try {
    const image = await contents.capturePage();
    const ratio = request.devicePixelRatio;
    const { rect } = request;
    const crop = {
      x: Math.max(0, Math.round(rect.x * ratio)),
      y: Math.max(0, Math.round(rect.y * ratio)),
      width: Math.round(rect.width * ratio),
      height: Math.round(rect.height * ratio),
    };
    const size = image.getSize();
    crop.width = Math.min(crop.width, size.width - crop.x);
    crop.height = Math.min(crop.height, size.height - crop.y);
    if (crop.width <= 0 || crop.height <= 0) {
      return { ok: false, reason: "outside-viewport" };
    }
    const cropped = image.crop(crop);
    const dataUrl = cropped.toDataURL();
    if (dataUrl.length > GRAB_BUDGET.screenshotMaxBytes) {
      return { ok: false, reason: "too-large" };
    }
    const croppedSize = cropped.getSize();
    return { ok: true, dataUrl, width: croppedSize.width, height: croppedSize.height };
  } catch (err) {
    const reason = err instanceof Error ? err.message : "capture-failed";
    return { ok: false, reason };
  }
}

/**
 * Capture is only allowed for a webContents that is a guest of the caller's
 * window and that lives in the preview partition. Anything else is refused, so
 * a renderer cannot screenshot an arbitrary webContents by guessing its id.
 */
export function guestOf(sender: WebContents, webContentsId: number): WebContents | null {
  const target = webContents.fromId(webContentsId);
  if (!target || target.isDestroyed()) return null;
  if (target.hostWebContents !== sender) return null;
  if (target.session !== session.fromPartition(PREVIEW_PARTITION)) return null;
  return target;
}

/**
 * A preview guest is untrusted third-party content. Pin the preferences that
 * keep it there: no Node, no preload of ours, and no way for the page to open
 * another window inside the app. `window.open` and `target=_blank` are denied
 * and handed to the system browser instead.
 */
export function configurePreviewGuest(
  event: { preventDefault: () => void },
  webPreferences: Electron.WebPreferences,
  params: Record<string, string>,
): void {
  delete webPreferences.preload;
  webPreferences.nodeIntegration = false;
  webPreferences.nodeIntegrationInSubFrames = false;
  webPreferences.sandbox = true;
  webPreferences.contextIsolation = true;
  const src = params.src ?? "";
  if (src && !src.startsWith("http://") && !src.startsWith("https://")) {
    event.preventDefault();
  }
}

/** Deny a guest's request to open a window and open it outside the app. */
export function openPreviewGuestWindow(url: string): { action: "deny" } {
  void openExternalSafely(url);
  return { action: "deny" };
}

/**
 * Cancel every download the preview guest starts and open it in the system
 * browser. Registered once: the partition session outlives any single webview.
 */
export function setupPreviewDownloads(): void {
  const previewSession = session.fromPartition(PREVIEW_PARTITION);
  previewSession.on("will-download", (event, item) => {
    event.preventDefault();
    const url = item.getURL();
    console.info(`[preview] handing download to the system browser: scheme=${safeScheme(url)}`);
    void openExternalSafely(url);
  });
}

function safeScheme(url: string): string {
  try {
    return new URL(url).protocol;
  } catch {
    return "invalid";
  }
}

export function setupPreviewCapture(): void {
  ipcMain.handle(
    PREVIEW_CAPTURE_CHANNEL,
    async (event, value: unknown): Promise<PreviewCaptureResult | PreviewCaptureFailure> => {
      const request = parseRequest(value);
      if (!request) return { ok: false, reason: "bad-request" };
      const guest = guestOf(event.sender, request.webContentsId);
      if (!guest) return { ok: false, reason: "not-a-preview-guest" };
      return captureElement(guest, request);
    },
  );
}

/** Wire both handlers. Called once, after the app is ready. */
export function setupPreview(): void {
  if (!app.isReady()) {
    throw new Error("setupPreview must run after app.ready");
  }
  setupPreviewDownloads();
  setupPreviewCapture();
}
