// IPC channel names for the page preview. One place so the preload bridge and
// the main-process handler cannot drift apart.
//
// Capture is requested by the *renderer*, which owns the <webview>, and names
// the guest by its webContents id. The guest page itself has no bridge: it
// reports a selection by logging a prefixed console line, and the webview tag
// forwards that line to the renderer as a DOM event.

export const PREVIEW_CAPTURE_CHANNEL = "preview:capture-element";

export interface PreviewCaptureRequest {
  /** WebContents id of the preview <webview>, from `webview.getWebContentsId()`. */
  webContentsId: number;
  /** Rectangle of the element in the guest viewport, CSS pixels. */
  rect: { x: number; y: number; width: number; height: number };
  /** The guest's devicePixelRatio, so the crop lands on physical pixels. */
  devicePixelRatio: number;
}

export interface PreviewCaptureResult {
  ok: true;
  dataUrl: string;
  width: number;
  height: number;
}

export interface PreviewCaptureFailure {
  ok: false;
  reason: string;
}
