import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render as rtlRender, screen, waitFor } from "@testing-library/react";
import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactElement } from "react";
import type { Attachment } from "@multica/core/types";
import { ApiError } from "@multica/core/api/client";
import { configStore } from "@multica/core/config";

const { openExternalMock, isDesktopShellMock, copyImageMock, copyTextMock, toastMock } =
  vi.hoisted(() => ({
    openExternalMock: vi.fn(),
    // Web by default; the copy-image tests flip it to the desktop shell.
    isDesktopShellMock: vi.fn(() => false),
    copyImageMock: vi.fn(async (_url: string) => true),
    copyTextMock: vi.fn(async (_text: string) => true),
    toastMock: { success: vi.fn(), error: vi.fn() },
  }));

vi.mock("../platform", () => ({
  openExternal: openExternalMock,
}));

vi.mock("../platform/local-directory", () => ({
  isDesktopShell: isDesktopShellMock,
}));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyImage: copyImageMock,
  copyText: copyTextMock,
}));

vi.mock("sonner", () => ({ toast: toastMock }));

// vi.hoisted: factories run before module evaluation, letting us name mocks
// referenced from inside vi.mock factories below. The Error classes must be
// hoisted too because vi.mock is itself hoisted above the top-level `class`
// declarations.
const {
  getAttachmentTextContentMock,
  getAttachmentBinaryContentMock,
  getAttachmentMock,
  getAttachmentForDownloadMock,
  getAttachmentBlobMock,
  downloadMock,
  getBaseUrlMock,
  FakePreviewTooLargeError,
  FakePreviewUnsupportedError,
} = vi.hoisted(() => {
  class FakePreviewTooLargeError extends Error {
    constructor() {
      super("too large");
      this.name = "PreviewTooLargeError";
    }
  }
  class FakePreviewUnsupportedError extends Error {
    constructor() {
      super("unsupported");
      this.name = "PreviewUnsupportedError";
    }
  }
  return {
    getAttachmentTextContentMock: vi.fn(),
    getAttachmentBinaryContentMock: vi.fn(),
    // Re-sign metadata. Rejects by default: a deployment with nothing to
    // upgrade to, so the picked URL stands.
    getAttachmentMock: vi.fn<(id: string) => Promise<Attachment>>(() => Promise.reject(new Error("no re-sign"))),
    getAttachmentBlobMock: vi.fn(),
    getAttachmentForDownloadMock: vi.fn(),
    downloadMock: vi.fn(),
    // Default to the web shape (empty base, same-origin). Tests covering
    // the desktop-renderer / standalone-shell case override per-test.
    getBaseUrlMock: vi.fn(() => ""),
    FakePreviewTooLargeError,
    FakePreviewUnsupportedError,
  };
});

vi.mock("@multica/core/api", () => ({
  api: {
    getAttachmentTextContent: getAttachmentTextContentMock,
    getAttachmentBinaryContent: getAttachmentBinaryContentMock,
    getAttachment: getAttachmentMock,
    getAttachmentForDownload: getAttachmentForDownloadMock,
    getAttachmentBlob: getAttachmentBlobMock,
    getBaseUrl: getBaseUrlMock,
  },
  PreviewTooLargeError: FakePreviewTooLargeError,
  PreviewUnsupportedError: FakePreviewUnsupportedError,
}));

vi.mock("./use-download-attachment", () => ({
  useDownloadAttachment: () => downloadMock,
}));

// Module-level flags toggled per-test: simulate desktop (openInNewTab
// adapter present) vs web (omitted), and the no-slug case where the
// modal sits outside a workspace route.
const {
  openInNewTabMock,
  getShareableUrlMock,
  navState,
  slugState,
  standaloneState,
} = vi.hoisted(() => ({
    openInNewTabMock: vi.fn(),
    getShareableUrlMock: vi.fn((p: string) => `https://app.example${p}`),
    navState: { hasOpenInNewTab: true },
    slugState: { value: "acme" as string | null },
    standaloneState: { value: false },
  }));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    ...(navState.hasOpenInNewTab ? { openInNewTab: openInNewTabMock } : {}),
    getShareableUrl: getShareableUrlMock,
  }),
}));

vi.mock("../platform/standalone", () => ({
  useIsIosStandalonePwa: () => standaloneState.value,
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => slugState.value,
  };
});

// ReadonlyContent has a heavy import surface (lowlight + KaTeX + Mermaid).
// Stub it so the markdown dispatch test only verifies wiring.
vi.mock("./readonly-content", () => ({
  ReadonlyContent: ({ content }: { content: string }) => (
    <div data-testid="readonly-content">{content}</div>
  ),
}));

vi.mock("../i18n", () => ({
  useT: () => ({
    t: (sel: (s: Record<string, Record<string, string>>) => string) =>
      sel({
        image: {
          download: "Download",
          copy_image: "Copy image",
          image_copied: "Image copied",
          copy_image_failed: "Couldn't copy image",
          canvas_label: "Image canvas",
        },
        canvas: {
          zoom_in: "Zoom in",
          zoom_out: "Zoom out",
          zoom_fit: "Fit to view",
          zoom_actual: "Actual size",
        },
        attachment: {
          preview: "Preview",
          preview_loading: "Loading preview…",
          preview_failed: "Couldn't load preview",
          preview_too_large: "File is too large to preview. Please download.",
          preview_unsupported: "This file type can't be previewed.",
          close: "Close",
          download_failed: "",
          copy_contents: "Copy contents",
          contents_copied: "Contents copied",
          copy_failed: "Couldn't copy contents",
          more_actions: "More actions",
          open_in_new_tab: "Open in new tab",
          wrap_lines: "Wrap lines",
          viewport: "Viewport width",
          viewport_fill: "Fit",
          viewport_desktop: "Desktop",
          viewport_tablet: "Tablet",
          viewport_phone: "Phone",
          viewport_scale: "Scaled",
          view_source: "View source",
          view_mode: "View",
          view_tree: "Tree",
          view_diff: "Diff",
          view_notebook: "Notebook",
          view_raw: "Raw",
          structured_parse_failed: "Couldn't parse this file, so it's shown as text.",
          tree_show_more: "Show more",
          tree_items: "items",
          tree_keys: "keys",
          table_empty: "No rows",
          table_rows: "rows",
          table_columns: "columns",
          spreadsheet_sheets: "Sheets",
          spreadsheet_truncated: "Showing first rows",
          docx_frame_title: "Word document preview",
          archive_empty: "This archive is empty.",
          archive_filter: "Filter files...",
          archive_no_matches: "No matching files",
          archive_select_file: "Select a file to preview",
          archive_truncated: "truncated",
          archive_files: "files",
          diff_files: "files changed",
          notebook_cells: "cells",
          address: "Address",
          address_hint: "?query",
          reload: "Reload",
        },
      }),
  }),
}));

import {
  AttachmentPreviewModal,
  AttachmentPreviewStandalone,
  PreviewImagePrefetch,
  useAttachmentPreview,
} from "./attachment-preview-modal";
import { withFragmentNavShim } from "./utils/iframe-fragment-nav";
import { withWidthBridge } from "./utils/iframe-width-bridge";
import { withLocationBridge } from "./utils/iframe-location-bridge";
import { renderHook, act as hookAct } from "@testing-library/react";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";

// Fresh QueryClient per render — no retries (preview errors are typed,
// not transient) and no caching across tests so each scenario is hermetic.
function render(ui: ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return rtlRender(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

function makeAttachment(overrides: Partial<Attachment> = {}): Attachment {
  return {
    id: "att-1",
    workspace_id: "ws-1",
    issue_id: null,
    comment_id: null,
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "member",
    uploader_id: "u-1",
    filename: "test.bin",
    url: "https://cdn.example.test/att-1.bin",
    download_url: "https://cdn.example.test/att-1.bin?Signature=s",
    markdown_url: "https://cdn.example.test/api/attachments/att-1/download",
    content_type: "application/octet-stream",
    size_bytes: 0,
    created_at: "2026-05-13T00:00:00Z",
    ...overrides,
  };
}

function ClosablePreview({ attachment }: { attachment: Attachment }) {
  const [open, setOpen] = useState(true);
  return (
    <AttachmentPreviewModal
      source={{ kind: "full", attachment }}
      open={open}
      onClose={() => setOpen(false)}
    />
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  getAttachmentMock.mockReset().mockRejectedValue(new ApiError("no re-sign", 404, "Not Found"));
  getAttachmentBlobMock.mockReset();
  getAttachmentForDownloadMock.mockReset();
  downloadMock.mockReset();
  // Drops any body a test queued but never consumed (a media kind skips the
  // text fetch), so it cannot answer the next test's request.
  getAttachmentTextContentMock.mockReset();
  navState.hasOpenInNewTab = true;
  slugState.value = "acme";
  standaloneState.value = false;
  isDesktopShellMock.mockReturnValue(false);
  copyImageMock.mockResolvedValue(true);
  copyTextMock.mockResolvedValue(true);
  // Default to web's same-origin empty base so existing absolute-URL tests
  // remain unaffected by the relative-URL resolution added in normalize().
  getBaseUrlMock.mockReturnValue("");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Markdown reading position", () => {
  const attachment = makeAttachment({ filename: "notes.md", content_type: "text/markdown" });
  const key = "multica:attachment-preview:reading:v1:ws-1:att-1";

  beforeEach(() => {
    getAttachmentTextContentMock.mockResolvedValue({ text: "Reading notes", originalContentType: "text/markdown" });
  });

  afterEach(() => window.sessionStorage.removeItem(key));

  it("saves the last document and nested scroll on exit and restores them on reopen", async () => {
    const first = render(<ClosablePreview attachment={attachment} />);
    const body = await screen.findByText("Reading notes");
    const viewport = body.closest<HTMLElement>(".overflow-y-auto")!;
    const table = document.createElement("div");
    table.className = "tableWrapper";
    body.append(table);
    viewport.scrollTop = 430;
    viewport.scrollLeft = 15;
    table.scrollLeft = 74;
    fireEvent.scroll(table);
    fireEvent.keyDown(document, { key: "Escape" });
    expect(JSON.parse(window.sessionStorage.getItem(key)!)).toEqual({
      v: 1, t: expect.any(Number), x: 15, y: 430, z: 1, tw: [74],
    });
    first.unmount();

    render(<ClosablePreview attachment={attachment} />);
    const reopened = (await screen.findByText("Reading notes")).closest<HTMLElement>(".overflow-y-auto")!;
    expect(reopened.scrollTop).toBe(430);
    expect(reopened.scrollLeft).toBe(15);
  });

  it("owns only Ctrl+wheel, including both limits, and remembers the zoom", async () => {
    const first = render(<ClosablePreview attachment={attachment} />);
    const body = await screen.findByText("Reading notes");
    const sheet = body.parentElement!;
    expect(fireEvent.wheel(body, { deltaY: 60 })).toBe(true);
    for (const modifier of [{ metaKey: true }, { altKey: true }]) {
      expect(fireEvent.wheel(body, { ctrlKey: true, deltaY: 60, ...modifier })).toBe(true);
    }
    for (const [deltaY, zoom] of [[1000, 0.5], [1000, 0.5], [-1000, 3], [-1000, 3]]) {
      expect(fireEvent.wheel(body, { ctrlKey: true, deltaY })).toBe(false);
      expect(Number(sheet.style.zoom)).toBe(zoom);
    }
    first.unmount();
    render(<ClosablePreview attachment={attachment} />);
    expect(Number((await screen.findByText("Reading notes")).parentElement!.style.zoom)).toBe(3);
  });

  it("keeps the exiting frame and cannot overwrite a rapid reopen", async () => {
    const first = render(<ClosablePreview attachment={attachment} />);
    const body = await screen.findByText("Reading notes");
    fireEvent.wheel(body, { ctrlKey: true, deltaY: -1000 });
    fireEvent.keyDown(document, { key: "Escape" });
    expect(Number(body.parentElement!.style.zoom)).toBe(3);
    expect(JSON.parse(window.sessionStorage.getItem(key)!).z).toBe(3);

    const second = render(<ClosablePreview attachment={attachment} />);
    await waitFor(() => expect(screen.getAllByText("Reading notes").at(-1)).not.toBe(body));
    const current = screen.getAllByText("Reading notes").at(-1)!;
    fireEvent.wheel(current, { ctrlKey: true, deltaY: 1000 });
    second.unmount();
    first.unmount();
    expect(JSON.parse(window.sessionStorage.getItem(key)!).z).toBe(0.5);
  });

  it("does not persist clamped offsets when closed during restoration", async () => {
    const stored = JSON.stringify({ v: 1, t: Date.now(), x: 0, y: 1600, z: 2, tw: [240] });
    window.sessionStorage.setItem(key, stored);
    const view = render(<ClosablePreview attachment={attachment} />);
    const viewport = (await screen.findByText("Reading notes")).closest<HTMLElement>(".overflow-y-auto")!;
    viewport.scrollTop = 100;
    fireEvent.scroll(viewport);
    view.unmount();
    expect(window.sessionStorage.getItem(key)).toBe(stored);
  });

  it("leaves standalone Markdown at its own scale and position", async () => {
    window.sessionStorage.setItem(key, JSON.stringify({ v: 1, t: Date.now(), x: 0, y: 100, z: 2, tw: [] }));
    render(<AttachmentPreviewStandalone attachment={attachment} />);
    const body = await screen.findByText("Reading notes");
    expect(body.closest(".overflow-y-auto")!.scrollTop).toBe(0);
    expect(fireEvent.wheel(body, { ctrlKey: true, deltaY: 60 })).toBe(true);
  });
});

describe("AttachmentPreviewModal — dispatch", () => {
  it("renders an <img> centered in the modal for image content types", async () => {
    const att = makeAttachment({ filename: "shot.png", content_type: "image/png" });
    getAttachmentMock.mockResolvedValueOnce(att);
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    const img = await screen.findByRole("img", { name: att.filename });
    expect(img).toBeTruthy();
    expect(img?.getAttribute("src")).toBe(att.download_url);
    expect(img?.getAttribute("alt")).toBe(att.filename);
  });

  it("resolves an image whose cached record has no download URL from current metadata", async () => {
    const att = makeAttachment({
      filename: "shot.png",
      content_type: "image/png",
      download_url: "",
    });
    const fresh = "https://cdn.example.test/shot.png?Signature=current";
    getAttachmentMock.mockResolvedValueOnce({ ...att, download_url: fresh });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    expect(
      (await screen.findByRole("img", { name: att.filename })).getAttribute("src")).toBe(fresh);
  });

  it("renders an <img> from a URL-only source for image filenames", () => {
    const url = "https://cdn.example.test/orphan.png?Signature=s";
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "orphan.png" }}
        open
        onClose={() => {}}
      />,
    );
    const img = document.querySelector("img");
    expect(img?.getAttribute("src")).toBe(url);
  });

  it("renders a same-origin proxy PDF through the stable authenticated URL", async () => {
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    getAttachmentMock.mockResolvedValueOnce({ ...att, download_url: `/api/attachments/${att.id}/signed-download?exp=${Math.floor(Date.now() / 1000) + 60}&sig=fresh` });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(document.querySelector("iframe")?.getAttribute("src")).toBe(`/api/attachments/${att.id}/download`);
    });
  });

  it("renders a <video> for video/* content types", async () => {
    const att = makeAttachment({ filename: "clip.mp4", content_type: "video/mp4" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(document.querySelector("video")?.getAttribute("src")).toBe(att.download_url);
    });
  });

  it("renders an <audio> for audio/* content types", async () => {
    const att = makeAttachment({ filename: "note.mp3", content_type: "audio/mpeg" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(document.querySelector("audio")).toBeTruthy();
    });
  });

  it("fetches text and hands it to ReadonlyContent for Markdown", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "# heading\n\nbody\n",
      originalContentType: "text/markdown",
    });
    const att = makeAttachment({ filename: "README.md", content_type: "text/markdown" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(getAttachmentTextContentMock).toHaveBeenCalledWith("att-1", { workspaceId: "ws-1" });

    await waitFor(() => {
      expect(screen.getByTestId("readonly-content")).toBeTruthy();
    });
    expect(screen.getByTestId("readonly-content").textContent).toContain("# heading");
  });

  it("renders an iframe with srcdoc + sandbox='allow-scripts' for HTML", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({ filename: "page.html", content_type: "text/html" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    await waitFor(() => {
      const frame = document.querySelector("iframe[sandbox]") as HTMLIFrameElement | null;
      expect(frame).toBeTruthy();
      // `allow-scripts` is required so vanilla-JS chart libraries render
      // (MUL-2330). The combination with `allow-same-origin` would defeat
      // the sandbox, so this assertion must stay exact.
      expect(frame?.getAttribute("sandbox")).toBe("allow-scripts");
      // srcdoc carries the original HTML (with the width bridge,
      // utils/iframe-width-bridge.ts) between the address bridge in
      // front (utils/iframe-location-bridge.ts) and the fragment-nav shim
      // appended at the end (utils/iframe-fragment-nav.ts).
      expect(frame?.getAttribute("srcdoc")).toBe(
        withLocationBridge(withFragmentNavShim(withWidthBridge("<p>hi</p>")), ""),
      );
    });
  });

  it("loads the HTML at the address typed into its address bar", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({ filename: "mock.html", content_type: "text/html" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    const input = await screen.findByLabelText("Address");
    fireEvent.change(input, { target: { value: "mock.html?s=overview" } });
    fireEvent.submit(input.closest("form")!);

    const frame = document.querySelector("iframe[sandbox]") as HTMLIFrameElement;
    expect(frame.getAttribute("srcdoc")).toBe(
      withLocationBridge(withFragmentNavShim(withWidthBridge("<p>hi</p>")), "?s=overview"),
    );
    expect((input as HTMLInputElement).value).toBe("?s=overview");
  });

  it("keeps the HTML's address across the source view", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({ filename: "mock.html", content_type: "text/html" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    const input = await screen.findByLabelText("Address");
    fireEvent.change(input, { target: { value: "?s=ia" } });
    fireEvent.submit(input.closest("form")!);
    fireEvent.click(screen.getByRole("button", { name: "View source" }));
    // The source is the file, not a page: no address, nothing to reload.
    expect(screen.queryByLabelText("Address")).toBeNull();
    expect(screen.getByText("mock.html", { selector: "p" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reload" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "View source" }));

    expect(screen.getByLabelText("Address")).toHaveValue("?s=ia");
    expect(document.querySelector("iframe[sandbox]")?.getAttribute("srcdoc")).toBe(
      withLocationBridge(withFragmentNavShim(withWidthBridge("<p>hi</p>")), "?s=ia"),
    );
  });

  it("drops an unsubmitted address on Escape without closing the viewer", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({ filename: "mock.html", content_type: "text/html" });
    render(<ClosablePreview attachment={att} />);

    const input = (await screen.findByLabelText("Address")) as HTMLInputElement;
    fireEvent.change(input, { target: { value: "?s=draft" } });
    fireEvent.keyDown(input, { key: "Escape" });
    expect(input.value).toBe("");
    expect(screen.getByRole("dialog")).toBeTruthy();

    // With nothing left to drop, Escape closes the viewer as usual.
    fireEvent.keyDown(input, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("closes only the viewer on Escape when it was opened from inside a dialog", async () => {
    const att = makeAttachment({ filename: "notes.txt", content_type: "text/plain" });
    getAttachmentTextContentMock.mockResolvedValueOnce({ text: "hi", originalContentType: "text/plain" });
    const onDialogOpenChange = vi.fn();
    function DialogWithPreview() {
      const [previewOpen, setPreviewOpen] = useState(false);
      return (
        <Dialog open onOpenChange={onDialogOpenChange}>
          <DialogContent showCloseButton={false}>
            <DialogTitle>New issue</DialogTitle>
            <button type="button" onClick={() => setPreviewOpen(true)}>Preview</button>
            <AttachmentPreviewModal
              source={{ kind: "full", attachment: att }}
              open={previewOpen}
              onClose={() => setPreviewOpen(false)}
            />
          </DialogContent>
        </Dialog>
      );
    }
    render(<DialogWithPreview />);
    // The dialog is already up when the reader opens a file from its editor.
    fireEvent.click(await screen.findByRole("button", { name: "Preview" }));

    const viewer = await screen.findByRole("dialog", { name: att.filename });
    fireEvent.keyDown(viewer, { key: "Escape" });

    await waitFor(() => expect(screen.queryByRole("dialog", { name: att.filename })).toBeNull());
    expect(screen.getByRole("dialog", { name: "New issue" })).toBeTruthy();
    expect(onDialogOpenChange).not.toHaveBeenCalled();
  });

  it("keeps the dialog open on Escape after focus left the viewer for the body", async () => {
    const att = makeAttachment({ filename: "notes.txt", content_type: "text/plain" });
    getAttachmentTextContentMock.mockResolvedValueOnce({ text: "hi", originalContentType: "text/plain" });
    const onDialogOpenChange = vi.fn();
    const onPreviewClose = vi.fn();
    function DialogWithPreview() {
      const [previewOpen, setPreviewOpen] = useState(false);
      return (
        <Dialog open onOpenChange={onDialogOpenChange}>
          <DialogContent showCloseButton={false}>
            <DialogTitle>New issue</DialogTitle>
            <button type="button" onClick={() => setPreviewOpen(true)}>Preview</button>
            <AttachmentPreviewModal
              source={{ kind: "full", attachment: att }}
              open={previewOpen}
              onClose={() => {
                onPreviewClose();
                setPreviewOpen(false);
              }}
            />
          </DialogContent>
        </Dialog>
      );
    }
    render(<DialogWithPreview />);
    // Wait for Base UI Dialog's initial focus rAF to settle on the dialog's
    // trigger before clicking Preview, otherwise it fires after the viewer
    // mounts and steals focus back to the button.
    const previewBtn = await screen.findByRole("button", { name: "Preview" });
    await waitFor(() => expect(previewBtn).toHaveFocus());
    fireEvent.click(previewBtn);

    const viewer = await screen.findByRole("dialog", { name: att.filename });
    await waitFor(() => expect(viewer).toHaveFocus());
    // Clicking non-focusable content (or a control that disables itself) can
    // then move focus back to the body.
    viewer.blur();
    fireEvent.keyDown(document.body, { key: "Escape" });

    await waitFor(() => expect(screen.queryByRole("dialog", { name: att.filename })).toBeNull());
    expect(onPreviewClose).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("dialog", { name: "New issue" })).toBeTruthy();
    expect(onDialogOpenChange).not.toHaveBeenCalled();
  });

  it("renders a code block with lowlight for source files", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "package main\n",
      originalContentType: "text/plain",
    });
    const att = makeAttachment({ filename: "main.go", content_type: "text/plain" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    await waitFor(() => {
      const code = document.querySelector("code.hljs");
      expect(code).toBeTruthy();
      expect(code?.className).toContain("language-go");
    });
  });

  it("shows unsupported fallback when no PreviewKind matches", () => {
    const att = makeAttachment({ filename: "blob.bin", content_type: "application/octet-stream" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    expect(screen.getByText("This file type can't be previewed.")).toBeTruthy();
  });
});

describe("AttachmentPreviewModal — server-relative download_url resolution (MUL-2976)", () => {
  // The unified `/api/attachments/{id}/download` endpoint returns a
  // server-relative path on non-CloudFront deployments. The web app keeps
  // working same-origin because `apiBaseUrl=""`, but the desktop renderer
  // is loaded from `app://` / file: / dev-server origin and needs the
  // absolute URL — otherwise `<img src>`, `<iframe src>`, `<video src>`
  // hit the shell origin and fail.
  it.each(["https://api.example.test", "", "https://api.example.test/"])(
    "loads authenticated image bytes with API base '%s'",
    async (base) => {
    getBaseUrlMock.mockReturnValue(base);
    const att = makeAttachment({
      filename: "shot.png",
      content_type: "image/png",
      download_url: "/api/attachments/att-1/download",
      });
      getAttachmentMock.mockResolvedValueOnce(att);
      getAttachmentBlobMock.mockResolvedValueOnce(
        new Blob(["image"], { type: "image/png" }),
      );
      const create = vi.fn(() => "blob:authenticated-image");
      vi.stubGlobal(
        "URL",
        class extends URL {
          static createObjectURL = create;
          static revokeObjectURL = vi.fn();
        });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
      await waitFor(() =>
        expect(document.querySelector("img")?.getAttribute("src")).toBe(
          "blob:authenticated-image",
        ),
      );
      expect(getAttachmentBlobMock).toHaveBeenCalledWith(att.id);
    });

  it("waits for the re-sign before loading an auth-gated image", async () => {
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    let resolveMeta: (value: Attachment) => void = () => {};
    getAttachmentMock.mockImplementationOnce(
      () => new Promise<Attachment>((resolve) => { resolveMeta = resolve; }),
    );
    const onImageError = vi.fn();
    // A real id: only the stable `/api/attachments/<uuid>/download` shape is
    // recognised as the auth-gated endpoint.
    const id = "11111111-1111-4111-8111-111111111111";
    const att = makeAttachment({
      id,
      filename: "shot.png",
      content_type: "image/png",
      download_url: `/api/attachments/${id}/download`,
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
        onImageError={onImageError}
      />,
    );

    expect(screen.getByRole("dialog").querySelector("img")).toBeNull();
    expect(screen.getByText("Loading preview…")).toBeInTheDocument();

    await act(async () => {
      resolveMeta({ ...att, download_url: "https://cdn.example.test/att-1.png?Signature=fresh" });
    });
    await waitFor(() => {
      expect(screen.getByRole("dialog").querySelector("img")?.getAttribute("src")).toBe(
        "https://cdn.example.test/att-1.png?Signature=fresh",
      );
    });
    expect(onImageError).not.toHaveBeenCalled();
  });

  it("prefixes the configured API base for PDF previews when download_url is server-relative", async () => {
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    const att = makeAttachment({
      filename: "manual.pdf",
      content_type: "application/pdf",
      download_url: "/api/attachments/att-1/download",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    await waitFor(() => {
      expect(document.querySelector("iframe")?.getAttribute("src")).toBe(
        "https://api.example.test/api/attachments/att-1/download",
      );
    });
  });

  it("passes an already-absolute CloudFront/presigned download_url through unchanged", async () => {
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    const att = makeAttachment({
      filename: "shot.png",
      content_type: "image/png",
      download_url: "https://cdn.example.test/att-1.png?Signature=s",
    });
    getAttachmentMock.mockResolvedValueOnce(att);
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    const img = await screen.findByRole("img", { name: att.filename });
    expect(img?.getAttribute("src")).toBe(
      "https://cdn.example.test/att-1.png?Signature=s",
    );
  });
});

describe("AttachmentPreviewModal — error states", () => {
  it("shows the too-large fallback on PreviewTooLargeError", async () => {
    getAttachmentTextContentMock.mockRejectedValueOnce(new FakePreviewTooLargeError());
    const att = makeAttachment({ filename: "huge.txt", content_type: "text/plain" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(screen.getByText("File is too large to preview. Please download.")).toBeTruthy();
    });
  });

  it("shows the unsupported fallback on PreviewUnsupportedError (server/client drift)", async () => {
    getAttachmentTextContentMock.mockRejectedValueOnce(new FakePreviewUnsupportedError());
    const att = makeAttachment({ filename: "weird.txt", content_type: "text/plain" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(screen.getByText("This file type can't be previewed.")).toBeTruthy();
    });
  });

  it("shows the generic failed fallback on a transport error", async () => {
    getAttachmentTextContentMock.mockRejectedValueOnce(new Error("network down"));
    const att = makeAttachment({ filename: "x.md", content_type: "text/markdown" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(screen.getByText("Couldn't load preview")).toBeTruthy();
    });
  });
});

describe("AttachmentPreviewModal — streamed media (MUL-8892)", () => {
  it.each(["video", "audio"] as const)("restores %s and its playback position after signing recovers from an outage", async (kind) => {
    const id = "11111111-2222-3333-4444-555555555555";
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const cap = (sig: string, exp: number) => `/api/attachments/${id}/signed-download?exp=${exp}&sig=${sig}`;
    const old = cap("first", Math.floor(now / 1000) + 60);
    const fresh = cap("recovered", Math.floor(now / 1000) + 120);
    const att = makeAttachment({ id, filename: kind === "audio" ? "clip.wav" : "clip.mp4", content_type: `${kind}/${kind === "audio" ? "wav" : "mp4"}`, download_url: `/api/attachments/${id}/download` });
    getAttachmentMock.mockReset();
    getAttachmentMock.mockResolvedValueOnce({ ...att, download_url: old })
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockRejectedValueOnce(new TypeError("Failed to fetch"))
      .mockResolvedValue({ ...att, download_url: fresh });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, retryDelay: 0, gcTime: 0 } } });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    try {
      rtlRender(<QueryClientProvider client={qc}><AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} /></QueryClientProvider>);
      const audio = await waitFor(() => {
        const el = document.querySelector<HTMLMediaElement>(kind);
        expect(el?.getAttribute("src")).toBe(old);
        return el!;
      });
      audio.currentTime = 23;
      audio.playbackRate = 1.5;
      Object.defineProperty(audio, "paused", { configurable: true, value: false });
      const play = vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue();
      clock.mockReturnValue(now + 61000);
      fireEvent.error(audio);
      await act(async () => { await vi.advanceTimersByTimeAsync(6000); });
      await waitFor(() => expect(screen.getByText("Couldn't load preview")).toBeInTheDocument());
      act(() => { focusManager.setFocused(false); focusManager.setFocused(true); });
      await waitFor(() => expect(getAttachmentMock).toHaveBeenCalledTimes(5));
      expect(qc.getQueryData<Attachment>(["attachment-stream-resign", id])?.download_url).toBe(fresh);
      const restored = await waitFor(() => {
        const el = document.querySelector<HTMLMediaElement>(kind);
        expect(el?.getAttribute("src")).toBe(fresh);
        return el!;
      });
      fireEvent.loadedMetadata(restored);
      expect(restored.currentTime).toBe(23);
      expect(restored.playbackRate).toBe(1.5);
      expect(play).toHaveBeenCalled();
      play.mockRestore();
    } finally { vi.useRealTimers(); clock.mockRestore(); qc.clear(); focusManager.setFocused(undefined); }
  });

  it.each(["video", "audio"] as const)("renews an expired local %s and restores the seek and play state", async (kind) => {
    const id = "11111111-2222-3333-4444-555555555555";
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    const cap = (suffix: string, exp: number) => `/api/attachments/${id}/signed-download?exp=${exp}&sig=${suffix}`;
    const old = cap("first", Math.floor(now / 1000) + 60);
    const fresh = cap("renewed", Math.floor(now / 1000) + 120);
    const att = makeAttachment({ id, filename: kind === "audio" ? "clip.wav" : "clip.mp4", content_type: `${kind}/${kind === "audio" ? "wav" : "mp4"}`, download_url: `/api/attachments/${id}/download` });
    getAttachmentMock.mockResolvedValueOnce({ ...att, download_url: old }).mockResolvedValueOnce({ ...att, download_url: fresh });
    try {
      render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
      const media = await waitFor(() => {
        const el = document.querySelector<HTMLMediaElement>(kind);
        expect(el?.getAttribute("src")).toBe(old);
        return el!;
      });
      media.currentTime = 23;
      media.playbackRate = 1.5;
      Object.defineProperty(media, "paused", { configurable: true, value: false });
      const play = vi.spyOn(media, "play").mockResolvedValue();
      clock.mockReturnValue(now + 61000);
      fireEvent.error(media);
      await waitFor(() => expect(media.getAttribute("src")).toBe(fresh));
      expect(document.querySelector(kind)).toBe(media);
      media.currentTime = 0;
      fireEvent.loadedMetadata(media);
      expect(media.currentTime).toBe(23);
      expect(media.playbackRate).toBe(1.5);
      expect(play).toHaveBeenCalledOnce();
      expect(getAttachmentMock).toHaveBeenCalledTimes(2);
    } finally { clock.mockRestore(); }
  });

  // The record comes from a cache that never goes stale; its signed
  // download_url may have expired long before the reader clicks play.
  const staleVideo = () =>
    makeAttachment({
      filename: "clip.mp4",
      content_type: "video/mp4",
      download_url: "https://cdn.example.test/clip.mp4?Signature=expired",
    });

  it("plays a video from a freshly signed URL, not the one cached on the record", async () => {
    let resolveMeta: (value: Attachment) => void = () => {};
    getAttachmentMock.mockImplementationOnce(
      () => new Promise<Attachment>((resolve) => { resolveMeta = resolve; }),
    );
    const att = staleVideo();
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(getAttachmentMock).toHaveBeenCalledWith("att-1", { workspaceId: "ws-1" });
    expect(document.querySelector("video")).toBeNull();
    expect(screen.getByText("Loading preview…")).toBeInTheDocument();

    await act(async () => {
      resolveMeta({ ...att, download_url: "https://cdn.example.test/clip.mp4?Signature=fresh" });
    });
    await waitFor(() => {
      expect(document.querySelector("video")?.getAttribute("src")).toBe(
        "https://cdn.example.test/clip.mp4?Signature=fresh",
      );
    });
  });

  it.each(["", "https://api.example.test"])("signs a PDF afresh with API base '%s'", async (base) => {
    getBaseUrlMock.mockReturnValue(base);
    getAttachmentMock.mockResolvedValueOnce(
      makeAttachment({ download_url: "https://cdn.example.test/manual.pdf?Signature=fresh" }),
    );
    const att = makeAttachment({
      filename: "manual.pdf",
      content_type: "application/pdf",
      download_url: "https://cdn.example.test/manual.pdf?Signature=expired",
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(document.querySelector("iframe")?.getAttribute("src")).toBe(
        "https://cdn.example.test/manual.pdf?Signature=fresh",
      );
    });
  });

  it("keeps the record's URL when the server has no storage URL to sign (proxy mode)", async () => {
    getAttachmentMock.mockResolvedValueOnce(
      makeAttachment({ download_url: "/api/attachments/att-1/capability?token=t" }),
    );
    const att = makeAttachment({
      filename: "clip.mp4",
      content_type: "video/mp4",
      download_url: "/api/attachments/att-1/download",
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    await waitFor(() => {
      expect(document.querySelector("video")?.getAttribute("src")).toBe(
        "/api/attachments/att-1/download",
      );
    });
  });

  it("says so, with a download, when the video cannot be played", async () => {
    const att = staleVideo();
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    const video = await waitFor(() => {
      const el = document.querySelector("video");
      expect(el).toBeTruthy();
      return el!;
    });

    fireEvent.error(video);

    await waitFor(() => expect(document.querySelector("video")).toBeNull());
    expect(screen.getByText("Couldn't load preview")).toBeInTheDocument();
    const downloads = screen.getAllByRole("button", { name: "Download" });
    fireEvent.click(downloads[downloads.length - 1]!);
    expect(downloadMock).toHaveBeenCalledWith("att-1", "ws-1");
  });
});

describe("AttachmentPreviewModal — controls", () => {
  it("ESC closes the modal", () => {
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    act(() => {
      document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    });
    expect(onClose).toHaveBeenCalled();
  });

  it("Download button invokes useDownloadAttachment with the attachment id", () => {
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    // Two Download CTAs may exist (header + unsupported fallback). The header
    // button is always present, look it up by aria-label/title.
    const buttons = screen.getAllByRole("button", { name: "Download" });
    expect(buttons.length).toBeGreaterThan(0);
    fireEvent.click(buttons[0]!);
    expect(downloadMock).toHaveBeenCalledWith("att-1", "ws-1");
  });

  it("describes the file by type and size instead of its MIME type", () => {
    const att = makeAttachment({
      filename: "manual.pdf",
      content_type: "application/pdf",
      size_bytes: 2 * 1024 * 1024,
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);
    expect(screen.getByText("PDF · 2.0 MB")).toBeInTheDocument();
    expect(screen.queryByText("application/pdf")).toBeNull();
  });

  it("hides the desktop window buttons while open and restores them on close", async () => {
    const setImmersiveMode = vi.fn();
    (window as unknown as { desktopAPI?: unknown }).desktopAPI = { setImmersiveMode };
    try {
      const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
      render(<ClosablePreview attachment={att} />);
      expect(setImmersiveMode).toHaveBeenLastCalledWith(true);

      fireEvent.click(screen.getByRole("button", { name: "Close" }));
      await waitFor(() => {
        expect(setImmersiveMode).toHaveBeenLastCalledWith(false);
      });
    } finally {
      delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
    }
  });

  it("starts below the host's window controls, and a click up there closes", () => {
    // Windows desktop draws its native caption buttons over the top of the
    // window; the host publishes their height as --window-controls-inset-top
    // (unset, so 0, everywhere else).
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveClass("inset-0", "top-[var(--window-controls-inset-top,0px)]");
    const scrim = dialog.querySelector('[data-slot="preview-title-bar-scrim"]')!;
    expect(scrim).toHaveClass("bottom-full", "h-[var(--window-controls-inset-top,0px)]");
    fireEvent.mouseDown(scrim);
    fireEvent.mouseUp(scrim);
    fireEvent.click(scrim, { detail: 1 });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("clicking the backdrop closes the modal", () => {
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const dialog = screen.getByRole("dialog");
    fireEvent.click(dialog);
    expect(onClose).toHaveBeenCalled();
  });

  it("keeps a text selection released over the backdrop from closing the modal", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "# A wide table",
      originalContentType: "text/markdown",
    });
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "report.md", content_type: "text/markdown" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const text = await screen.findByText(/A wide table/);
    const dialog = screen.getByRole("dialog");
    const gutter = text.closest(".overflow-y-auto")!;

    // The browser sends the click to the closest element around both ends of
    // the drag: the gutter beside the document, or the dialog above it. Even
    // a 3 or 4 px drag off the content's edge must not count as a click.
    for (const target of [gutter, dialog]) {
      for (const dx of [3, 4, 600]) {
        fireEvent.mouseDown(text, { clientX: 300, clientY: 200 });
        fireEvent.mouseUp(target, { clientX: 300 + dx, clientY: 200 });
        fireEvent.click(target, { clientX: 300 + dx, clientY: 200, detail: 1 });
      }
    }
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.mouseDown(gutter, { clientX: 900, clientY: 210 });
    fireEvent.mouseUp(gutter, { clientX: 900, clientY: 210 });
    fireEvent.click(gutter, { clientX: 900, clientY: 210, detail: 1 });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("keeps a drag that starts on the backdrop and ends on the content open", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "# A wide table",
      originalContentType: "text/markdown",
    });
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "report.md", content_type: "text/markdown" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const text = await screen.findByText(/A wide table/);
    const gutter = text.closest(".overflow-y-auto")!;

    fireEvent.mouseDown(gutter, { clientX: 900, clientY: 210 });
    fireEvent.mouseUp(text, { clientX: 300, clientY: 200 });
    fireEvent.click(gutter, { clientX: 300, clientY: 200, detail: 1 });
    expect(onClose).not.toHaveBeenCalled();
  });

  it("still closes when a press and its release both land on the backdrop", () => {
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const dialog = screen.getByRole("dialog");

    // Movement within the backdrop is still a backdrop click, as before.
    fireEvent.mouseDown(dialog, { clientX: 100, clientY: 100 });
    fireEvent.mouseMove(dialog, { clientX: 140, clientY: 100, buttons: 1 });
    fireEvent.mouseUp(dialog, { clientX: 140, clientY: 100 });
    fireEvent.click(dialog, { clientX: 140, clientY: 100, detail: 1 });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("ignores a mouse click whose press was never seen", () => {
    const onClose = vi.fn();
    const att = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={onClose} />);
    const dialog = screen.getByRole("dialog");

    fireEvent.click(dialog, { detail: 1 });
    expect(onClose).not.toHaveBeenCalled();
    // A keyboard-made click has no press and closes as before.
    fireEvent.click(dialog, { detail: 0 });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("keeps the dialog mounted for its exit and then removes it", async () => {
    const att = makeAttachment({
      filename: "manual.pdf",
      content_type: "application/pdf",
    });
    render(<ClosablePreview attachment={att} />);

    fireEvent.click(screen.getByRole("button", { name: "Close" }));

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
  });
});

describe("AttachmentPreviewModal — copy contents", () => {
  it.each([
    ["example.php", "text/plain", "<?php\r\n// 示例\r\necho 'Hello';\r\n"],
    ["README.md", "text/markdown", "# Heading\n\n**Keep the source**\n"],
    ["config.json", "application/json", '{ "enabled": true, "items": [1, 2] }\n'],
    ["report.csv", "text/csv", 'name,value\n"Example",42\n'],
  ])("copies the complete original %s body without line numbers or formatting", async (filename, contentType, text) => {
    getAttachmentTextContentMock.mockResolvedValueOnce({ text, originalContentType: contentType });
    const attachment = makeAttachment({ filename, content_type: contentType });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment }} open onClose={() => {}} />);
    const button = screen.getByRole("button", { name: "Copy contents" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    expect(copyTextMock).toHaveBeenCalledWith(text);
    expect(getAttachmentTextContentMock).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(toastMock.success).toHaveBeenCalledWith("Contents copied"));
  });

  it("uses the same copy action in the standalone preview", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({ text: "complete file\n", originalContentType: "text/plain" });
    render(<AttachmentPreviewStandalone attachment={makeAttachment({ filename: "example.txt", content_type: "text/plain" })} />);
    const button = screen.getByRole("button", { name: "Copy contents" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    expect(copyTextMock).toHaveBeenCalledWith("complete file\n");
  });

  it("keeps copy disabled while loading and after a text fetch failure", async () => {
    let reject!: (reason: Error) => void;
    getAttachmentTextContentMock.mockReturnValueOnce(new Promise((_, fail) => { reject = fail; }));
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: makeAttachment({ filename: "example.txt", content_type: "text/plain" }) }} open onClose={() => {}} />);
    expect(screen.getByRole("button", { name: "Copy contents" })).toBeDisabled();
    await act(async () => reject(new Error("unavailable")));
    expect(await screen.findByText("Couldn't load preview")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy contents" })).toBeDisabled();
    expect(copyTextMock).not.toHaveBeenCalled();
  });

  it("reports clipboard failure without claiming success", async () => {
    copyTextMock.mockResolvedValueOnce(false);
    getAttachmentTextContentMock.mockResolvedValueOnce({ text: "example", originalContentType: "text/plain" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: makeAttachment({ filename: "example.txt", content_type: "text/plain" }) }} open onClose={() => {}} />);
    const button = screen.getByRole("button", { name: "Copy contents" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    await waitFor(() => expect(toastMock.error).toHaveBeenCalledWith("Couldn't copy contents"));
    expect(toastMock.success).not.toHaveBeenCalled();
  });

  it("offers HTML copying only in source view", async () => {
    const text = "<!doctype html>\n<p>Example</p>\n";
    getAttachmentTextContentMock.mockResolvedValueOnce({ text, originalContentType: "text/html" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: makeAttachment({ filename: "example.html", content_type: "text/html" }) }} open onClose={() => {}} />);
    expect(screen.queryByRole("button", { name: "Copy contents" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "View source" }));
    const button = await screen.findByRole("button", { name: "Copy contents" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    expect(copyTextMock).toHaveBeenCalledWith(text);
  });

  it.each([
    ["example.png", "image/png"],
    ["example.pdf", "application/pdf"],
  ])("does not offer text copying for %s", (filename, contentType) => {
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: makeAttachment({ filename, content_type: contentType }) }} open onClose={() => {}} />);
    expect(screen.queryByRole("button", { name: "Copy contents" })).toBeNull();
  });
});

describe("AttachmentPreviewModal — copy image (MUL-7759)", () => {
  const image = () =>
    makeAttachment({
      filename: "screenshot.png",
      content_type: "image/png",
      download_url: "https://cdn.example.test/screenshot.png?Signature=s",
    });

  it("copies the image on screen from the desktop shell", async () => {
    isDesktopShellMock.mockReturnValue(true);
    getAttachmentMock.mockResolvedValue(image());
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: image() }} open onClose={() => {}} />,
    );

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Copy image" })).toBeEnabled(),
    );

    fireEvent.click(screen.getByRole("button", { name: "Copy image" }));

    expect(copyImageMock).toHaveBeenCalledWith(
      "https://cdn.example.test/screenshot.png?Signature=s",
    );
    await waitFor(() => expect(toastMock.success).toHaveBeenCalledWith("Image copied"));
  });

  it("says so when the copy fails", async () => {
    isDesktopShellMock.mockReturnValue(true);
    copyImageMock.mockResolvedValue(false);
    getAttachmentMock.mockResolvedValue(image());
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: image() }} open onClose={() => {}} />,
    );

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Copy image" })).toBeEnabled(),
    );

    fireEvent.click(screen.getByRole("button", { name: "Copy image" }));

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledWith("Couldn't copy image"));
    expect(toastMock.success).not.toHaveBeenCalled();
  });

  it("offers no copy button on web, where the storage CDN can't be read from script", () => {
    getAttachmentMock.mockResolvedValue(image());
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: image() }} open onClose={() => {}} />);
    expect(screen.queryByRole("button", { name: "Copy image" })).toBeNull();
  });

  it("offers no copy button for files that aren't images", () => {
    isDesktopShellMock.mockReturnValue(true);
    const pdf = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: pdf }} open onClose={() => {}} />);
    expect(screen.queryByRole("button", { name: "Copy image" })).toBeNull();
  });
});

describe("AttachmentPreviewModal — URL-only source", () => {
  it("renders a PDF iframe from the URL when no attachment record is available", () => {
    const url = "https://cdn.example.test/orphan.pdf?Signature=s";
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "orphan.pdf" }}
        open
        onClose={() => {}}
      />,
    );
    const iframe = document.querySelector("iframe");
    expect(iframe).toBeTruthy();
    expect(iframe?.getAttribute("src")).toBe(url);
  });

  it("renders <video> from the URL when no attachment record is available", () => {
    const url = "https://cdn.example.test/clip.mp4?Signature=s";
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "clip.mp4" }}
        open
        onClose={() => {}}
      />,
    );
    const video = document.querySelector("video");
    expect(video?.getAttribute("src")).toBe(url);
  });

  it("falls back to unsupported when a text kind is forced through a URL source", () => {
    // The tryOpen gate normally prevents this; direct mount tests the
    // defensive branch inside PreviewContent.
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url: "https://x/y.md", filename: "y.md" }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.getByText("This file type can't be previewed.")).toBeTruthy();
  });

  it("renders an <img> for a caller-declared image whose filename is a caption (MUL-7518)", () => {
    // A body image's "filename" is the markdown caption — prose, with no
    // extension to read. The caller knows the slot is an image and says so.
    const url = "https://cdn.example.test/chart.png?Signature=s";
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "报告图表", forceKind: "image" }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.queryByText("This file type can't be previewed.")).toBeNull();
    expect(document.querySelector("img")?.getAttribute("src")).toBe(url);
  });

  it("Download button opens the raw URL externally when no attachment id is available", () => {
    const url = "https://cdn.example.test/orphan.pdf?Signature=s";
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "orphan.pdf" }}
        open
        onClose={() => {}}
      />,
    );
    const button = screen.getAllByRole("button", { name: "Download" })[0]!;
    fireEvent.click(button);
    expect(openExternalMock).toHaveBeenCalledWith(url);
    expect(downloadMock).not.toHaveBeenCalled();
  });
});

describe("attachment preview download feedback", () => {
  it("shows pending feedback in the viewer header and restores the button on completion", async () => {
    const pending = Promise.withResolvers<void>();
    downloadMock.mockReturnValueOnce(pending.promise);
    const attachment = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment }} open onClose={() => {}} />);
    const button = screen.getByRole("button", { name: "Download" });

    fireEvent.click(button);

    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("aria-busy", "true");
    expect(button.querySelector(".animate-spin")).toBeInTheDocument();
    fireEvent.click(button);
    expect(downloadMock).toHaveBeenCalledExactlyOnceWith(attachment.id, attachment.workspace_id);

    await act(async () => pending.resolve());

    expect(button).toBeEnabled();
    expect(button).toHaveAttribute("aria-busy", "false");
    expect(button.querySelector(".animate-spin")).toBeNull();
  });

  it("shares pending state between the unsupported-file action and the header", async () => {
    const pending = Promise.withResolvers<void>();
    downloadMock.mockReturnValueOnce(pending.promise);
    const attachment = makeAttachment();
    render(<AttachmentPreviewModal source={{ kind: "full", attachment }} open onClose={() => {}} />);
    const [header, fallback] = screen.getAllByRole("button", { name: "Download" });

    fireEvent.click(fallback!);

    for (const button of [header!, fallback!]) {
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("aria-busy", "true");
      expect(button.querySelector(".animate-spin")).toBeInTheDocument();
      fireEvent.click(button);
    }
    expect(downloadMock).toHaveBeenCalledExactlyOnceWith(attachment.id, attachment.workspace_id);
    await act(async () => pending.resolve());
  });

  it("shows pending feedback on the download action after a text preview fails", async () => {
    getAttachmentTextContentMock.mockRejectedValueOnce(new FakePreviewTooLargeError());
    const pending = Promise.withResolvers<void>();
    downloadMock.mockReturnValueOnce(pending.promise);
    const attachment = makeAttachment({ filename: "large.md", content_type: "text/markdown" });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment }} open onClose={() => {}} />);
    await screen.findByText("File is too large to preview. Please download.");
    const [, fallback] = screen.getAllByRole("button", { name: "Download" });

    fireEvent.click(fallback!);

    expect(fallback).toBeDisabled();
    expect(fallback).toHaveAttribute("aria-busy", "true");
    await act(async () => pending.resolve());
  });

  it("shows the same pending feedback on the standalone preview page", async () => {
    const pending = Promise.withResolvers<void>();
    downloadMock.mockReturnValueOnce(pending.promise);
    const attachment = makeAttachment({ filename: "manual.pdf", content_type: "application/pdf" });
    render(<AttachmentPreviewStandalone attachment={attachment} />);
    const button = screen.getByRole("button", { name: "Download" });

    fireEvent.click(button);

    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("aria-busy", "true");
    expect(button.querySelector(".animate-spin")).toBeInTheDocument();
    await act(async () => pending.resolve());
  });

  it("allows downloading another file while the previous preview's download is pending", async () => {
    const first = makeAttachment({ filename: "first.pdf", content_type: "application/pdf" });
    const second = makeAttachment({ id: "att-2", filename: "second.pdf", content_type: "application/pdf" });
    const firstDownload = Promise.withResolvers<void>();
    const secondDownload = Promise.withResolvers<void>();
    downloadMock.mockReturnValueOnce(firstDownload.promise).mockReturnValueOnce(secondDownload.promise);
    function PreviewSequence() {
      const [index, setIndex] = useState(0);
      return (
        <AttachmentPreviewModal
          source={{ kind: "full", attachment: index === 0 ? first : second }}
          open
          onClose={() => {}}
          sequence={{ index, total: 2, onNext: () => setIndex(1), onPrev: () => setIndex(0) }}
        />
      );
    }
    render(<PreviewSequence />);
    fireEvent.click(screen.getByRole("button", { name: "Download" }));

    fireEvent.keyDown(document, { key: "ArrowRight" });
    const button = screen.getByRole("button", { name: "Download" });
    expect(button).toBeEnabled();
    fireEvent.click(button);

    expect(downloadMock.mock.calls).toEqual([
      [first.id, first.workspace_id],
      [second.id, second.workspace_id],
    ]);
    await act(async () => firstDownload.resolve());
    expect(button).toBeDisabled();
    await act(async () => secondDownload.resolve());
    expect(button).toBeEnabled();
  });
});

describe("AttachmentPreviewModal — open-in-new-tab", () => {
  it("renders the open-in-new-tab button in the header for HTML attachments", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.getByRole("button", { name: "Open in new tab" })).toBeTruthy();
  });

  it("invokes navigation.openInNewTab with the preview path and closes the modal (desktop)", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    const onClose = vi.fn();
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={onClose}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Open in new tab" }));
    expect(openInNewTabMock).toHaveBeenCalledWith(
      "/acme/attachments/att-1/preview?name=report.html",
      "report.html",
      { activate: true },
    );
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("opens the new tab at the address the HTML is at", async () => {
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    const input = await screen.findByLabelText("Address");
    fireEvent.change(input, { target: { value: "?s=ia#top" } });
    fireEvent.submit(input.closest("form")!);
    fireEvent.click(screen.getByRole("button", { name: "Open in new tab" }));
    expect(openInNewTabMock).toHaveBeenCalledWith(
      "/acme/attachments/att-1/preview?name=report.html&loc=%3Fs%3Dia%23top",
      "report.html",
      { activate: true },
    );
  });

  it("falls back to window.open against the shareable URL and closes the modal (web)", async () => {
    navState.hasOpenInNewTab = false;
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const windowOpenSpy = vi
      .spyOn(window, "open")
      .mockImplementation(() => null);
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    const onClose = vi.fn();
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={onClose}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Open in new tab" }));
    expect(openInNewTabMock).not.toHaveBeenCalled();
    expect(windowOpenSpy).toHaveBeenCalledWith(
      "https://app.example/acme/attachments/att-1/preview?name=report.html",
      "_blank",
      "noopener,noreferrer",
    );
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["manual.pdf", "application/pdf"],
    ["shot.png", "image/png"],
    ["clip.mp4", "video/mp4"],
    ["report.csv", "text/csv"],
    ["data.json", "application/json"],
    ["server.log", "text/plain"],
  ])("opens %s in a new tab too — the page shows every kind", (filename, contentType) => {
    getAttachmentTextContentMock.mockResolvedValue({ text: "a", originalContentType: contentType });
    const att = makeAttachment({ filename, content_type: contentType });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Open in new tab" }));
    expect(openInNewTabMock).toHaveBeenCalledWith(
      `/acme/attachments/att-1/preview?name=${filename}`,
      filename,
      { activate: true },
    );
  });

  it("does not render the new-tab button for a file the viewer cannot show", () => {
    const att = makeAttachment({
      filename: "blob.bin",
      content_type: "application/octet-stream",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: "Open in new tab" })).toBeNull();
  });

  it("does not render the new-tab button for a URL-only source — the page loads by id", () => {
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url: "https://cdn.example/manual.pdf", filename: "manual.pdf" }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: "Open in new tab" })).toBeNull();
  });

  it("does not render the new-tab button in an iOS home-screen app — a second window is a dead end there", async () => {
    standaloneState.value = true;
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: "Open in new tab" })).toBeNull();
    expect(screen.getAllByRole("button", { name: "Download" }).length).toBeGreaterThan(0);
  });

  it("does not render the new-tab button when there is no workspace slug", async () => {
    slugState.value = null;
    getAttachmentTextContentMock.mockResolvedValueOnce({
      text: "<p>hi</p>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({
      filename: "report.html",
      content_type: "text/html",
    });
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
    expect(screen.queryByRole("button", { name: "Open in new tab" })).toBeNull();
  });
});

describe("useAttachmentPreview — tryOpen gate", () => {
  it("accepts a full attachment for a media kind", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    const att = makeAttachment({ filename: "x.pdf", content_type: "application/pdf" });
    let opened = false;
    hookAct(() => {
      opened = result.current.tryOpen({ kind: "full", attachment: att });
    });
    expect(opened).toBe(true);
  });

  it("accepts a URL source for a media kind", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    let opened = false;
    hookAct(() => {
      opened = result.current.tryOpen({
        kind: "url",
        url: "https://x/y.pdf",
        filename: "y.pdf",
      });
    });
    expect(opened).toBe(true);
  });

  it("rejects a URL source for a text kind — /content proxy needs an id", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    let opened = true;
    hookAct(() => {
      opened = result.current.tryOpen({
        kind: "url",
        url: "https://x/y.md",
        filename: "y.md",
      });
    });
    expect(opened).toBe(false);
  });

  it("accepts a URL source whose kind the caller declares, extension or not (MUL-7518)", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    let opened = false;
    hookAct(() => {
      opened = result.current.tryOpen({
        kind: "url",
        url: "https://x/chart.png",
        filename: "报告图表",
        forceKind: "image",
      });
    });
    expect(opened).toBe(true);
  });

  it("still rejects a declared text kind from a URL source — the id gate wins", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    let opened = true;
    hookAct(() => {
      opened = result.current.tryOpen({
        kind: "url",
        url: "https://x/notes",
        filename: "notes",
        forceKind: "markdown",
      });
    });
    expect(opened).toBe(false);
  });

  it("rejects a source whose filename isn't a previewable type", () => {
    const { result } = renderHook(() => useAttachmentPreview());
    let opened = true;
    hookAct(() => {
      opened = result.current.tryOpen({
        kind: "url",
        url: "https://x/y.zip",
        filename: "y.zip",
      });
    });
    expect(opened).toBe(false);
  });
});

// ---------------------------------------------------------------------------
// Image zoom canvas
// ---------------------------------------------------------------------------

// jsdom has no layout and never decodes images, so both inputs the canvas
// needs — its own size and the image's intrinsic size — have to be pinned.
const CANVAS_VIEWPORT = { width: 800, height: 400 };

function stubCanvasViewport() {
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(
    CANVAS_VIEWPORT.width,
  );
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(
    CANVAS_VIEWPORT.height,
  );
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
    bottom: CANVAS_VIEWPORT.height,
    height: CANVAS_VIEWPORT.height,
    left: 0,
    right: CANVAS_VIEWPORT.width,
    top: 0,
    width: CANVAS_VIEWPORT.width,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  });
}

function stubNaturalSize(size: { width: number; height: number }) {
  vi.spyOn(HTMLImageElement.prototype, "naturalWidth", "get").mockReturnValue(
    size.width,
  );
  vi.spyOn(HTMLImageElement.prototype, "naturalHeight", "get").mockReturnValue(
    size.height,
  );
}

function imageAttachment(): Attachment {
  return makeAttachment({ filename: "shot.png", content_type: "image/png" });
}

function zoomCanvas(): HTMLElement {
  return screen.getByRole("application");
}

function canvasContent(): HTMLElement {
  return document.querySelector<HTMLElement>(".zoom-canvas-content")!;
}

function currentScale(): number {
  const match = /scale\(([\d.]+)\)/.exec(canvasContent().style.transform);
  return Number.parseFloat(match![1]!);
}

async function renderImagePreview(attachment: Attachment = imageAttachment()) {
  getAttachmentMock.mockResolvedValue(attachment);
  const view = render(
    <AttachmentPreviewModal
      source={{ kind: "full", attachment }}
      open
      onClose={() => {}}
    />,
  );
  await screen.findByRole("img", { name: attachment.filename });
  return view;
}

describe("AttachmentPreviewModal — image zoom", async () => {
  beforeEach(() => {
    stubCanvasViewport();
  });

  it("fits an oversized image to the canvas on open", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    // 1600x800 in an 800x400 canvas fits at exactly 50%.
    expect(currentScale()).toBeCloseTo(0.5, 5);
    expect(screen.getByText("50%")).toBeInTheDocument();
  });

  it("opens a small image at 100% instead of magnifying it", async () => {
    stubNaturalSize({ width: 200, height: 100 });
    await renderImagePreview();

    expect(currentScale()).toBe(1);
  });

  it("shows a long screenshot in full, below the 25% floor", async () => {
    // The regression this pins: with a hard MIN_SCALE floor the fit snapped
    // back up to 25% and a full-page screenshot opened cropped, with no zoom
    // level that showed all of it.
    stubNaturalSize({ width: 1600, height: 8000 });
    await renderImagePreview();

    const scale = currentScale();
    expect(scale).toBeLessThan(0.25);
    expect(8000 * scale).toBeLessThanOrEqual(CANVAS_VIEWPORT.height + 0.001);
  });

  it("zooms in and out from the toolbar", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(currentScale()).toBeCloseTo(0.5 * 1.2, 5);

    fireEvent.click(screen.getByRole("button", { name: "Zoom out" }));
    expect(currentScale()).toBeCloseTo(0.5, 5);
  });

  it("jumps to natural size and back to fit", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    fireEvent.click(screen.getByRole("button", { name: "Actual size" }));
    expect(currentScale()).toBe(1);

    fireEvent.click(screen.getByRole("button", { name: "Fit to view" }));
    expect(currentScale()).toBeCloseTo(0.5, 5);
  });

  it("zooms on wheel without scrolling the page behind the modal", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    const wheel = new WheelEvent("wheel", {
      deltaY: -100,
      clientX: 400,
      clientY: 200,
      bubbles: true,
      cancelable: true,
    });
    // Dispatched raw rather than via fireEvent.wheel so the test can assert
    // preventDefault — the thing that stops the page behind from scrolling.
    act(() => {
      zoomCanvas().dispatchEvent(wheel);
    });

    expect(currentScale()).toBeGreaterThan(0.5);
    expect(wheel.defaultPrevented).toBe(true);
  });

  it("pans on drag", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();
    const before = canvasContent().style.transform;

    fireEvent.pointerDown(zoomCanvas(), { pointerId: 1, clientX: 400, clientY: 200 });
    fireEvent.pointerMove(zoomCanvas(), { pointerId: 1, clientX: 340, clientY: 170 });
    fireEvent.pointerUp(zoomCanvas(), { pointerId: 1 });

    expect(canvasContent().style.transform).not.toBe(before);
  });

  it("toggles between fit and 100% on double-click", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    fireEvent.doubleClick(zoomCanvas(), { clientX: 400, clientY: 200 });
    expect(currentScale()).toBe(1);

    fireEvent.doubleClick(zoomCanvas(), { clientX: 400, clientY: 200 });
    expect(currentScale()).toBeCloseTo(0.5, 5);
  });

  it("focuses the canvas on open so the keyboard controls work without a click first", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    expect(document.activeElement).toBe(zoomCanvas());

    fireEvent.keyDown(zoomCanvas(), { key: "+" });
    expect(currentScale()).toBeCloseTo(0.5 * 1.2, 5);
  });

  // The focus placed on open is for the keyboard controls; drawn as a ring it
  // framed the whole full-window stage. It stays marked (CSS drops the ring)
  // until focus leaves, so a reader tabbing back in still sees one.
  it("keeps the focus ring off for the focus it places itself", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    await renderImagePreview();

    expect(zoomCanvas()).toHaveAttribute("data-autofocused");
    fireEvent.blur(zoomCanvas());
    expect(zoomCanvas()).not.toHaveAttribute("data-autofocused");
  });

  it("re-fits on reopen instead of restoring the previous zoom", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    const att = imageAttachment();
    getAttachmentMock.mockResolvedValue(att);
    render(<ClosablePreview attachment={att} />);
    await screen.findByRole("img", { name: att.filename });

    fireEvent.click(screen.getByRole("button", { name: "Actual size" }));
    expect(currentScale()).toBe(1);

    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    await renderImagePreview(att);
    expect(currentScale()).toBeCloseTo(0.5, 5);
  });

  it("letterboxes an image with no intrinsic size and hides the zoom controls", async () => {
    // An SVG that declares only a viewBox has no intrinsic size in Chromium,
    // so there is nothing to build a transform against. It must still render.
    stubNaturalSize({ width: 0, height: 0 });
    await renderImagePreview(
      makeAttachment({ filename: "chart.svg", content_type: "image/svg+xml" }),
    );

    expect(document.querySelector(".zoom-canvas-content")).toBeNull();
    expect(document.querySelector(".zoom-canvas-fit")).not.toBeNull();
    expect(document.querySelector("img")?.className).toContain("object-contain");
    expect(screen.queryByRole("button", { name: "Zoom in" })).toBeNull();
  });

  it("keeps a pan that ends over the backdrop from closing the modal", async () => {
    stubNaturalSize({ width: 1600, height: 800 });
    const onClose = vi.fn();
    const att = imageAttachment();
    getAttachmentMock.mockResolvedValueOnce(att);
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={onClose}
      />,
    );

    await screen.findByRole("img", { name: att.filename });

    // A drag released outside the panel bubbles its click to the backdrop.
    fireEvent.click(zoomCanvas());
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("dialog"));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("shows no zoom controls for non-image kinds", async () => {
    render(
      <AttachmentPreviewModal
        source={{
          kind: "full",
          attachment: makeAttachment({
            filename: "manual.pdf",
            content_type: "application/pdf",
          }),
        }}
        open
        onClose={() => {}}
      />,
    );

    expect(screen.queryByRole("button", { name: "Zoom in" })).toBeNull();
    expect(screen.queryByRole("application")).toBeNull();
  });
});

describe("AttachmentPreviewModal — text views", () => {
  function openText(filename: string, text: string, contentType = "text/plain") {
    getAttachmentTextContentMock.mockResolvedValue({ text, originalContentType: contentType });
    const att = makeAttachment({ filename, content_type: contentType });
    return render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
      />,
    );
  }

  it("numbers the lines of a code file and leaves them unwrapped", async () => {
    openText("main.go", "package main\n\nfunc main() {}\n");
    await waitFor(() => expect(document.querySelectorAll(".code-line")).toHaveLength(3));
    expect(document.querySelector("pre.code-lines")).not.toHaveClass("code-lines-wrap");
    expect(screen.getByRole("button", { name: "Wrap lines" })).toHaveAttribute("aria-pressed", "false");
  });

  it("wraps a log by default and lets the reader turn it off", async () => {
    openText("server.log", "a very long line\n");
    await waitFor(() => expect(document.querySelector("pre.code-lines")).toBeTruthy());
    const pre = document.querySelector("pre.code-lines");
    expect(pre).toHaveClass("code-lines-wrap");

    fireEvent.click(screen.getByRole("button", { name: "Wrap lines" }));
    expect(document.querySelector("pre.code-lines")).not.toHaveClass("code-lines-wrap");
    expect(screen.getByRole("button", { name: "Wrap lines" })).toHaveAttribute("aria-pressed", "false");
  });

  it("keeps the reader's wrap choice when the viewer moves to another file", async () => {
    getAttachmentTextContentMock.mockResolvedValue({ text: "x\n", originalContentType: "text/plain" });
    const first = makeAttachment({ id: "att-1", filename: "a.go", content_type: "text/plain" });
    const second = makeAttachment({ id: "att-2", filename: "b.go", content_type: "text/plain" });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const viewer = (attachment: Attachment) => (
      <QueryClientProvider client={qc}>
        <AttachmentPreviewModal source={{ kind: "full", attachment }} open onClose={() => {}} />
      </QueryClientProvider>
    );
    const { rerender } = rtlRender(viewer(first));
    await waitFor(() => expect(document.querySelector("pre.code-lines")).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Wrap lines" }));

    rerender(viewer(second));
    await waitFor(() => expect(document.querySelector("pre.code-lines")).toBeTruthy());
    expect(document.querySelector("pre.code-lines")).toHaveClass("code-lines-wrap");
  });
});

describe("AttachmentPreviewModal — html viewports", () => {
  function openHtml() {
    getAttachmentTextContentMock.mockResolvedValue({
      text: "<h1>Prototype</h1>",
      originalContentType: "text/html",
    });
    const att = makeAttachment({ filename: "prototype.html", content_type: "text/html" });
    render(
      <AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />,
    );
  }

  it("fills the stage by default and switches to a device width without reloading", async () => {
    openHtml();
    const iframe = await screen.findByTitle("prototype.html");
    expect(screen.getByRole("button", { name: "Fit" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("html-viewport").style.width).toBe("100%");

    fireEvent.click(screen.getByRole("button", { name: "Phone" }));
    expect(screen.getByRole("button", { name: "Phone" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("html-viewport").style.width).toBe("390px");
    expect(screen.getByText("390")).toBeTruthy();
    // Same element: the document keeps its state across the switch.
    expect(screen.getByTitle("prototype.html")).toBe(iframe);

    fireEvent.click(screen.getByRole("button", { name: "Desktop" }));
    expect(screen.getByTestId("html-viewport").style.width).toBe("1440px");
  });

  it("shows the source with line numbers, and holds the viewport while it does", async () => {
    openHtml();
    await screen.findByTitle("prototype.html");
    expect(screen.getByRole("button", { name: "Wrap lines" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "View source" }));
    expect(screen.getByRole("button", { name: "View source" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByTitle("prototype.html")).toBeNull();
    expect(document.querySelector(".code-line")?.textContent).toBe("<h1>Prototype</h1>");
    expect(screen.getByRole("button", { name: "Phone" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Wrap lines" })).toBeEnabled();
  });
});

describe("AttachmentPreviewModal — structured data", () => {
  function openData(filename: string, text: string, contentType = "application/json") {
    getAttachmentTextContentMock.mockResolvedValue({ text, originalContentType: contentType });
    const att = makeAttachment({ filename, content_type: contentType });
    render(
      <AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />,
    );
  }

  it("shows JSON as a tree, with the source one switch away", async () => {
    openData("config.json", '{"name":"web","ports":[80,443]}');
    await screen.findByText("name");
    expect(screen.getByText('"web"')).toBeTruthy();
    expect(screen.getByRole("button", { name: "Tree" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Wrap lines" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Raw" }));
    expect(screen.queryByText("name")).toBeNull();
    expect(document.querySelector(".code-line")?.textContent).toBe(
      '{"name":"web","ports":[80,443]}',
    );
    expect(screen.getByRole("button", { name: "Wrap lines" })).toBeEnabled();
  });

  it("parses YAML into the same tree", async () => {
    openData("compose.yaml", "services:\n  web:\n    image: nginx\n", "text/plain");
    await screen.findByText("services");
  });

  it("falls back to the source, and says why, when the file does not parse", async () => {
    openData("broken.json", '{"name": ');
    await screen.findByText("Couldn't parse this file, so it's shown as text.");
    expect(document.querySelector(".code-line")?.textContent).toBe('{"name": ');
    expect(screen.getByRole("button", { name: "Tree" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Raw" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Wrap lines" })).toBeEnabled();
  });
});

describe("AttachmentPreviewModal — tables", () => {
  it("shows a CSV as a table", async () => {
    getAttachmentTextContentMock.mockResolvedValue({
      text: "name,count\nalpha,3\n",
      originalContentType: "text/csv",
    });
    const att = makeAttachment({ filename: "report.csv", content_type: "text/csv" });
    render(
      <AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />,
    );
    const table = await screen.findByTestId("table-preview");
    expect(table.querySelector("th[data-column-id='c0']")?.textContent).toBe("name");
    expect(table.querySelector("th[data-column-id='c1']")?.textContent).toBe("count");
  });
});

describe("AttachmentPreviewModal — expired cached image access", () => {
  it("refreshes a cached signed image before decoding it", async () => {
    const att = makeAttachment({
      filename: "old-design.png",
      content_type: "image/png",
      download_url: "https://cdn.example.test/design.png?Signature=expired",
    });
    let resolveMetadata!: (value: Attachment) => void;
    getAttachmentMock.mockImplementationOnce(
      () =>
        new Promise<Attachment>((resolve) => {
          resolveMetadata = resolve;
        }),
    );
    const onImageError = vi.fn();
    render(
      <AttachmentPreviewModal
        source={{ kind: "full", attachment: att }}
        open
        onClose={() => {}}
        onImageError={onImageError}
      />,
    );
    expect(getAttachmentMock).toHaveBeenCalledWith(att.id, { workspaceId: att.workspace_id });
    expect(document.querySelector('img[src*="Signature=expired"]')).toBeNull();
    expect(screen.getByText("Loading preview…")).toBeInTheDocument();
    expect(onImageError).not.toHaveBeenCalled();
    await act(async () => {
      resolveMetadata({
        ...att,
        download_url: "https://cdn.example.test/design.png?Signature=fresh",
      });
    });
    await waitFor(() =>
      expect(document.querySelector("img")?.getAttribute("src")).toBe(
        "https://cdn.example.test/design.png?Signature=fresh",
      ),
    );
    expect(onImageError).not.toHaveBeenCalled();
  });
});

describe("AttachmentPreviewModal — current image access failures", () => {
  it.each([403, 404])(
    "shows a failure and reports the current image once after metadata returns %s",
    async (status) => {
      const att = makeAttachment({
        filename: "private.png",
        content_type: "image/png",
      });
      getAttachmentMock.mockRejectedValueOnce(
        new ApiError("not available", status, "Denied"),
      );
      const onImageError = vi.fn();
      render(
        <AttachmentPreviewModal
          source={{ kind: "full", attachment: att }}
          open
          onClose={() => {}}
          onImageError={onImageError}
        />,
      );
      await waitFor(() => expect(onImageError).toHaveBeenCalledTimes(1));
      expect(screen.getByText("Couldn't load preview")).toBeInTheDocument();
      expect(document.querySelector("img")).toBeNull();
      expect(getAttachmentBlobMock).not.toHaveBeenCalled();
    },
  );
});

it.each(["pending", "denied"])(
  "does not expose the current attachment's held frame when access is %s",
  async (phase) => {
    isDesktopShellMock.mockReturnValue(true);
    const a = makeAttachment({
      id: "att-a",
      filename: "a.png",
      content_type: "image/png",
      download_url: "https://cdn.example.test/a.png?Signature=old",
    });
    const b = makeAttachment({
      id: "att-b",
      filename: "b.png",
      content_type: "image/png",
      download_url: "https://cdn.example.test/b.png?Signature=new",
    });
    let aCalls = 0;
    let deny!: (error: Error) => void;
    getAttachmentMock.mockImplementation((id: string) =>
      id === a.id
        ? ++aCalls === 1
          ? Promise.resolve(a)
          : new Promise<Attachment>((_resolve, reject) => {
              deny = reject;
            })
        : Promise.resolve(b),
    );
    Object.defineProperty(HTMLImageElement.prototype, "decode", {
      configurable: true,
      value: function (this: HTMLImageElement) {
        return this.src === a.download_url
          ? Promise.resolve()
          : new Promise<void>(() => {});
      },
    });
    function Harness() {
      const [selected, setSelected] = useState(a);
      return (
        <>
          <button onClick={() => setSelected(a)}>Select A</button>
          <button onClick={() => setSelected(b)}>Select B</button>
          <AttachmentPreviewModal
            source={{ kind: "full", attachment: selected }}
            open
            onClose={() => {}}
          />
        </>
      );
    }
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    try {
      rtlRender(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
      await screen.findByRole("img", { name: a.filename });
      fireEvent.click(screen.getByText("Select B"));
      await waitFor(() => expect(getAttachmentMock).toHaveBeenCalledWith(b.id, { workspaceId: b.workspace_id }));
      client.setQueryData(["attachment-inline-resign", a.id], a, {
        updatedAt: Date.now() - 6 * 60 * 1000,
      });
      fireEvent.click(screen.getByText("Select A"));
      await waitFor(() => expect(aCalls).toBe(2));
      if (phase === "pending") {
        expect(screen.queryByRole("img", { name: a.filename })).toBeNull();
      } else {
        await act(async () => {
          deny(new ApiError("revoked", 403, "Forbidden"));
        });
        await screen.findByText("Couldn't load preview");
        expect(
          screen.getByRole("button", { name: "Copy image" }),
        ).toBeDisabled();
        fireEvent.click(screen.getByRole("button", { name: "Copy image" }));
        expect(copyImageMock).not.toHaveBeenCalled();
      }
    } finally {
      client.clear();
      delete (HTMLImageElement.prototype as { decode?: unknown }).decode;
    }
  },
);

it.each([
  "/api/attachments/11111111-2222-3333-4444-555555555555/download",
  "/uploads/workspaces/aaaaaaaa-2222-3333-4444-555555555555/11111111-2222-3333-4444-555555555555.png",
  "https://api.example.test/uploads/workspaces/aaaaaaaa-2222-3333-4444-555555555555/11111111-2222-3333-4444-555555555555.png",
])("refreshes a pasted protected image against its owning workspace: %s", async (url) => {
  const id = "11111111-2222-3333-4444-555555555555";
  const fresh = makeAttachment({
    id,
    workspace_id: "other-workspace",
    filename: "pasted.png",
    content_type: "image/png",
  });
  getAttachmentForDownloadMock.mockResolvedValueOnce(fresh);
  render(
    <AttachmentPreviewModal
      source={{
        kind: "url",
        url,
        filename: fresh.filename,
      }}
      open
      onClose={() => {}}
    />,
  );
  expect(
    (await screen.findByRole("img", { name: fresh.filename })).getAttribute(
      "src",
    ),
  ).toBe(fresh.download_url);
  expect(getAttachmentForDownloadMock).toHaveBeenCalledWith(id);
  expect(getAttachmentMock).not.toHaveBeenCalled();
});

describe("image viewer prefetch reuse", () => {
  it.each(["full", "url", "legacy-url", "absolute-legacy-url"] as const)(
    "uses the prefetched signature without another metadata request for a %s source",
    async (kind) => {
      const att = makeAttachment({
        id: "11111111-2222-3333-4444-555555555555",
        filename: "neighbor.png",
        content_type: "image/png",
        download_url: "https://cdn.example.test/neighbor.png?Signature=expired",
      });
      const fresh = { ...att, download_url: "https://cdn.example.test/neighbor.png?Signature=prefetched" };
      if (kind === "full") getAttachmentMock.mockResolvedValue(fresh);
      getAttachmentForDownloadMock.mockResolvedValue(fresh);
      const legacyUrl = `/uploads/workspaces/aaaaaaaa-2222-3333-4444-555555555555/${att.id}.png`;
      const source = kind === "full"
        ? { kind, attachment: att }
        : {
            kind: "url" as const,
            url: kind === "url"
              ? `/api/attachments/${att.id}/download`
              : kind === "legacy-url" ? legacyUrl : `https://api.example.test${legacyUrl}`,
            filename: att.filename,
          };
      const src = vi.spyOn(HTMLImageElement.prototype, "src", "set");
      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      const view = rtlRender(
        <QueryClientProvider client={client}>
          <PreviewImagePrefetch source={source} />
        </QueryClientProvider>,
      );
      await waitFor(() => expect(src).toHaveBeenCalledWith(fresh.download_url));
      expect(src).not.toHaveBeenCalledWith(att.download_url);
      view.rerender(
        <QueryClientProvider client={client}>
          <AttachmentPreviewModal source={source} open onClose={() => {}} />
        </QueryClientProvider>,
      );
      expect((await screen.findByRole("img", { name: att.filename })).getAttribute("src"))
        .toBe(fresh.download_url);
      expect(kind === "full" ? getAttachmentMock : getAttachmentForDownloadMock).toHaveBeenCalledTimes(1);
      expect(kind === "full" ? getAttachmentForDownloadMock : getAttachmentMock).not.toHaveBeenCalled();
      view.unmount();
      client.clear();
    },
  );
});

it("keeps a bare CDN image from another workspace loadable without workspace metadata", async () => {
  const cdnDomain = configStore.getState().cdnDomain;
  configStore.setState({ cdnDomain: "cdn.example.test" });
  const url = "https://cdn.example.test/workspaces/aaaaaaaa-2222-3333-4444-555555555555/11111111-2222-3333-4444-555555555555.png";
  const onImageError = vi.fn();
  try {
    render(
      <AttachmentPreviewModal
        source={{ kind: "url", url, filename: "cross-workspace.png" }}
        open
        onClose={() => {}}
        onImageError={onImageError}
      />,
    );
    expect((await screen.findByRole("img", { name: "cross-workspace.png" })).getAttribute("src")).toBe(url);
    expect(getAttachmentMock).not.toHaveBeenCalled();
    expect(getAttachmentForDownloadMock).not.toHaveBeenCalled();
    expect(getAttachmentBlobMock).not.toHaveBeenCalled();
    expect(onImageError).not.toHaveBeenCalled();
  } finally {
    configStore.setState({ cdnDomain });
  }
});

describe("AttachmentPreviewModal — new format controls (MUL-11302)", () => {
  it("toggles SVG between image view and XML source view", async () => {
    getAttachmentTextContentMock.mockResolvedValue({
      text: '<svg xmlns="http://www.w3.org/2000/svg"><circle r="10"/></svg>',
      originalContentType: "image/svg+xml",
    });
    const att = makeAttachment({
      id: "svg-1",
      filename: "diagram.svg",
      content_type: "image/svg+xml",
    });
    getAttachmentMock.mockResolvedValueOnce(att);
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(await screen.findByRole("img", { name: "diagram.svg" })).toBeTruthy();
    const toggle = screen.getByRole("button", { name: "View source" });
    fireEvent.click(toggle);

    await waitFor(() => {
      expect(screen.getByText(/circle/)).toBeTruthy();
    });
    expect(getAttachmentTextContentMock).toHaveBeenCalledWith("svg-1", { workspaceId: "ws-1" });
    expect(screen.queryByRole("img", { name: "diagram.svg" })).toBeNull();
  });

  it("maps PreviewTooLargeError from binary preview proxy to the too-large fallback", async () => {
    getAttachmentBinaryContentMock.mockRejectedValueOnce(new FakePreviewTooLargeError());
    const att = makeAttachment({
      id: "xlsx-big",
      filename: "huge.xlsx",
      content_type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(await screen.findByText("File is too large to preview. Please download.")).toBeTruthy();
    expect(getAttachmentBinaryContentMock).toHaveBeenCalledWith("xlsx-big", { workspaceId: "ws-1" });
  });

  it("toggles unified diff between Diff view and Raw source", async () => {
    getAttachmentTextContentMock.mockResolvedValue({
      text: "diff --git a/a.ts b/a.ts\n--- a/a.ts\n+++ b/a.ts\n@@ -1 +1 @@\n-oldVal\n+newVal\n",
      originalContentType: "text/plain",
    });
    const att = makeAttachment({
      id: "diff-1",
      filename: "fix.patch",
      content_type: "text/plain",
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(await screen.findByTestId("diff-preview")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Raw" }));
    await waitFor(() => {
      expect(screen.queryByTestId("diff-preview")).toBeNull();
    });
  });

  it("falls back to raw JSON when an .ipynb file fails to parse", async () => {
    getAttachmentTextContentMock.mockResolvedValue({
      text: "{ not valid json",
      originalContentType: "application/x-ipynb+json",
    });
    const att = makeAttachment({
      id: "nb-bad",
      filename: "broken.ipynb",
      content_type: "application/x-ipynb+json",
    });
    render(<AttachmentPreviewModal source={{ kind: "full", attachment: att }} open onClose={() => {}} />);

    expect(await screen.findByText(/Couldn't parse this file/)).toBeTruthy();
  });
});
