import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  act,
  fireEvent,
  render as rtlRender,
  screen,
  waitFor,
} from "@testing-library/react";
import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactElement } from "react";
import type { Attachment } from "@multica/core/types";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/errors";

const { downloadMock, getBaseUrlMock, getAttachmentMock, toastErrorMock } = vi.hoisted(() => ({
  downloadMock: vi.fn(),
  getBaseUrlMock: vi.fn(() => ""),
  getAttachmentMock: vi.fn(),
  toastErrorMock: vi.fn(),
}));

vi.mock("../platform", () => ({ openExternal: vi.fn() }));

vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: getBaseUrlMock,
    getAttachmentTextContent: vi.fn(),
    getAttachment: getAttachmentMock,
  },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("./use-download-attachment", () => ({
  useDownloadAttachment: () => downloadMock,
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p: string) => `https://app.example${p}`,
  }),
}));

vi.mock("./readonly-content", () => ({
  ReadonlyContent: () => null,
}));

vi.mock("sonner", () => ({ toast: { error: toastErrorMock } }));

const STRINGS: Record<string, Record<string, string>> = {
  image: {
    download: "Download",
    view: "View",
    copy_link: "Copy link",
    canvas_label: "Image canvas",
  },
  canvas: {
    zoom_in: "Zoom in",
    zoom_out: "Zoom out",
    zoom_fit: "Fit to view",
    zoom_actual: "Actual size",
  },
  code_block: { fullscreen: "Fullscreen" },
  attachment: {
    properties_and_files: "Details & files",
    back_to: "Back to {{name}}",
    write_reply: "Write a reply",
    message_to: "Message {{name}}",
    hide_reply: "Hide reply",
    resize_preview: "Resize preview",
    back_to_split: "Back to split view",
    close: "Close",
    preview_unsupported: "This file type can't be previewed.",
    structured_parse_failed: "Could not parse this file",
    preview_loading: "Loading preview…",
    preview_failed: "Couldn't load preview",
    open_in_new_tab: "Open in new tab",
    previous: "Previous",
    next: "Next",
    sequence_position: "{{index}} / {{total}}",
    overview: "All deliverables",
    info: "Info",
  },
};

vi.mock("../i18n", () => ({
  useT: () => ({
    t: (
      sel: (s: Record<string, Record<string, string>>) => string,
      params?: Record<string, string | number>,
    ) => {
      const raw = sel(STRINGS);
      if (!params) return raw;
      return raw.replace(/\{\{(\w+)\}\}/g, (_, k: string) => String(params[k]));
    },
  }),
}));

import {
  PreviewSequenceProvider,
  collectPreviewSequence,
  usePreviewSequence,
} from "./preview-sequence-context";
import { usePreviewDock } from "./preview-dock";
import { Attachment as InlineAttachment } from "./attachment";
import { AttachmentDownloadProvider } from "./attachment-download-context";

function render(ui: ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  return rtlRender(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

const UUID = (n: number) =>
  `${String(n).repeat(8)}-${String(n).repeat(4)}-4${String(n).repeat(3)}-8${String(n).repeat(3)}-${String(n).repeat(12)}`;

function imageAttachment(n: number): Attachment {
  const id = UUID(n);
  return {
    id,
    workspace_id: "ws-1",
    issue_id: null,
    comment_id: null,
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "member",
    uploader_id: "u-1",
    filename: `shot-${n}.png`,
    url: `https://cdn.example.test/${id}.png`,
    download_url: `https://cdn.example.test/${id}.png?Signature=s`,
    markdown_url: `https://cdn.example.test/${id}.png`,
    content_type: "image/png",
    size_bytes: 10,
    created_at: "2026-08-05T00:00:00Z",
  };
}

const THREE = [imageAttachment(1), imageAttachment(2), imageAttachment(3)];

// Each attachment lands in its own block, mirroring three comments each
// carrying one file.
function sequenceOf(attachments: Attachment[]) {
  return collectPreviewSequence(attachments.map((a) => ({ attachments: [a] })));
}

// jsdom has no Image.decode(); the viewer swaps images without one, so the
// decode-then-swap path only runs under a stub. Returns the restore.
function stubDecode(impl: (this: HTMLImageElement) => Promise<void>): () => void {
  Object.defineProperty(HTMLImageElement.prototype, "decode", {
    configurable: true,
    writable: true,
    value: impl,
  });
  return () => {
    delete (HTMLImageElement.prototype as { decode?: unknown }).decode;
  };
}

function fileAttachment(n: number, filename: string, contentType: string): Attachment {
  return { ...imageAttachment(n), filename, content_type: contentType };
}

function Opener({ openKey }: { openKey: string }) {
  const sequence = usePreviewSequence();
  return (
    <button type="button" onClick={() => sequence.openAt(openKey)}>
      open
    </button>
  );
}

// The "X / Y" readout is the only place the modal prints a bare count.
function expectCounter(text: string) {
  expect(screen.getByText(text)).toBeInTheDocument();
}

function prevButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: "Previous" });
}
function nextButton(): HTMLButtonElement {
  return screen.getByRole("button", { name: "Next" });
}

beforeEach(() => {
  vi.clearAllMocks();
  // Navigation tests use successful metadata; retry behavior belongs to the
  // streamed-media tests, rather than delaying keyboard and paging assertions.
  getAttachmentMock.mockImplementation(async (id: string) => imageAttachment(Number(id[0])));
});

const DOCUMENTS = [1, 2, 3].map((n) => fileAttachment(n, `paper-${n}.pdf`, "application/pdf"));

function DockedSurface({ scope = "a", files = DOCUMENTS, fullscreen = false, details = true }: {
  scope?: string;
  files?: Attachment[];
  fullscreen?: boolean;
  details?: boolean;
}) {
  const dock = usePreviewDock(details);
  return (
    <PreviewSequenceProvider dock={dock} scope={scope} items={sequenceOf(files)} fullscreen={fullscreen}>
      <div ref={dock.hostRef} data-testid="surface">
        <Opener openKey={files[0]!.id} />
        <button type="button" onClick={dock.toggle}>Toggle sidebar</button>
        <textarea aria-label="Draft" />
      </div>
    </PreviewSequenceProvider>
  );
}

function openDock(width = 1000) {
  Object.defineProperty(screen.getByTestId("surface"), "clientWidth", { configurable: true, value: width });
  fireEvent.click(screen.getByText("open"));
}

describe("Attachment dock", () => {
  it("opens a resolved link alone without borrowing issue metadata", () => {
    const metadata = vi.fn();
    function LinkedSurface() {
      const dock = usePreviewDock(true);
      return (
        <PreviewSequenceProvider dock={dock} items={sequenceOf(THREE)} describeItem={metadata}>
          <div ref={dock.hostRef} data-testid="surface"><LinkedOpener /></div>
        </PreviewSequenceProvider>
      );
    }
    function LinkedOpener() {
      const { openAt } = usePreviewSequence();
      const file = fileAttachment(4, "linked.pdf", "application/pdf");
      return <button onClick={() => openAt(file.id, { linkedAttachment: file })}>open</button>;
    }
    render(<LinkedSurface />);
    openDock();
    expect(screen.getByRole("region", { name: "linked.pdf" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).toBeNull();
    expect(metadata).not.toHaveBeenCalled();
  });

  it("restores the document and its width when the whole sidebar is toggled", () => {
    render(<DockedSurface />);
    openDock();
    const viewer = screen.getByRole("region", { name: "paper-1.pdf" });
    const toggle = screen.getByText("Toggle sidebar");
    expect(screen.queryByRole("tab")).toBeNull();
    expect(screen.getByRole("button", { name: "Back to Details & files" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Close" })).toBeNull();
    fireEvent.click(nextButton());
    fireEvent.keyDown(screen.getByRole("separator"), { key: "ArrowLeft" });
    fireEvent.click(toggle);
    expect(viewer).toHaveAttribute("inert");
    fireEvent.keyDown(document, { key: "ArrowRight" });
    fireEvent.click(toggle);
    expect(viewer).not.toHaveAttribute("inert");
    expect(screen.getByRole("region", { name: "paper-2.pdf" })).toBe(viewer);
    expect(screen.getByRole("separator")).toHaveAttribute("aria-valuenow", "536");
  });

  it("keeps the same PDF under an image and gives Escape only to the image", async () => {
    const files = [DOCUMENTS[0]!, imageAttachment(2), DOCUMENTS[2]!];
    function Surface() {
      const dock = usePreviewDock(false);
      return (
        <PreviewSequenceProvider dock={dock} items={sequenceOf(files)}>
          <div ref={dock.hostRef} data-testid="surface">
            {files.map((file) => <Opener key={file.id} openKey={file.id} />)}
          </div>
        </PreviewSequenceProvider>
      );
    }
    render(<Surface />);
    Object.defineProperty(screen.getByTestId("surface"), "clientWidth", { value: 1000 });
    fireEvent.click(screen.getAllByText("open")[0]!);
    const frame = await screen.findByTitle("paper-1.pdf");
    fireEvent.click(screen.getAllByText("open")[1]!);
    expect(screen.getByRole("dialog", { name: "shot-2.png" })).toBeInTheDocument();
    expect(frame.closest("[role=region]")).toHaveAttribute("inert");
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("region")).toContainElement(frame);
    expectCounter("1 / 2");
    fireEvent.click(nextButton());
    expect(screen.getByRole("region")).toHaveAttribute("aria-label", "paper-3.pdf");
  });

  it("yields page keys to a fullscreen preview from a different surface", async () => {
    render(<DockedSurface />);
    openDock();
    const frame = await screen.findByTitle("paper-1.pdf");

    // A floating chat has its own provider, so it cannot mark the issue
    // viewer as covered via the issue's session state.
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    const draft = screen.getByRole("textbox", { name: "Draft" });
    draft.focus();
    fireEvent.click(screen.getAllByText("open")[1]!);
    expect(screen.getByRole("dialog")).toHaveFocus();
    // Clicking non-focusable content can then move focus back to the body.
    screen.getByRole("dialog").blur();
    fireEvent.keyDown(document.body, { key: "ArrowRight" });
    expect(screen.getByRole("dialog")).toHaveAttribute("aria-label", THREE[1]!.filename);
    fireEvent.keyDown(document.body, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("region")).toContainElement(frame);
  });

  it("reserves G and I for the focused preview and leaves the page its shortcuts", () => {
    const overview = vi.fn();
    function IssueSurface() {
      const dock = usePreviewDock(true);
      return (
        <PreviewSequenceProvider
          items={sequenceOf(DOCUMENTS)}
          dock={dock}
          onOpenOverview={overview}
          describeItem={() => ({ info: "Image details" })}
        >
          <div ref={dock.hostRef} data-testid="surface"><Opener openKey={DOCUMENTS[0]!.id} /></div>
        </PreviewSequenceProvider>
      );
    }
    render(<IssueSurface />);
    openDock();
    expect(screen.getByRole("region")).toHaveAttribute("aria-keyshortcuts", "G I");
    expect(fireEvent.keyDown(document.body, { key: "g" })).toBe(true);
    expect(fireEvent.keyDown(document.body, { key: "i" })).toBe(true);
    expect(overview).not.toHaveBeenCalled();
    expect(screen.queryByText("Image details")).toBeNull();
    fireEvent.keyDown(nextButton(), { key: "i" });
    expect(screen.getByText("Image details")).toBeInTheDocument();
    fireEvent.keyDown(nextButton(), { key: "g" });
    expect(overview).toHaveBeenCalledWith(THREE[0]!.id);
  });

  it("uses the page theme for loading and failure, and dark controls only over the fullscreen backdrop", async () => {
    let fail!: () => void;
    vi.mocked(api.getAttachmentTextContent).mockImplementationOnce(() => new Promise((_, reject) => {
      fail = () => reject(new Error("Unavailable"));
    }));
    render(<DockedSurface files={[fileAttachment(1, "notes.md", "text/markdown")]} />);
    openDock();
    const loading = await screen.findByText("Loading preview…");
    expect(loading.closest(".dark")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Fullscreen" }));
    expect(loading.closest(".dark")).not.toBeNull();
    fail();
    const error = await screen.findByText("Couldn't load preview");
    expect(error.closest(".dark")).not.toBeNull();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(error.closest(".dark")).toBeNull();
    expect(screen.getAllByRole("button", { name: "Download" }).at(-1)?.closest(".dark")).toBeNull();
  });

  it("keeps editing keys in the draft and lets the divider own its arrows", () => {
    render(<DockedSurface />);
    openDock();
    for (const key of ["ArrowRight", "Escape"]) fireEvent.keyDown(screen.getByRole("textbox"), { key });
    const divider = screen.getByRole("separator");
    fireEvent.keyDown(divider, { key: "ArrowLeft" });
    expect(divider).toHaveAttribute("aria-valuenow", "536");
    expectCounter("1 / 3");
    fireEvent.keyDown(nextButton(), { key: "ArrowRight" });
    expectCounter("2 / 3");
  });

  it("returns to the same PDF frame with Escape, then closes to the original layout", async () => {
    render(<DockedSurface files={[fileAttachment(1, "spec.pdf", "application/pdf")]} details={false} />);
    openDock(740);
    expect(screen.queryByText("Issue details")).toBeNull();
    const frame = await screen.findByTitle("spec.pdf");
    fireEvent.click(screen.getByRole("button", { name: "Fullscreen" }));
    expect(screen.getByRole("dialog")).toContainElement(frame);
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.getByRole("region")).toContainElement(frame);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("region")).toBeNull());
  });

  it.each([
    ["narrow", 739, DOCUMENTS, false],
    ["wide image", 1200, THREE, false],
    ["overview", 1000, DOCUMENTS, true],
    ["plain text", 1000, [fileAttachment(1, "notes.txt", "text/plain")], false],
  ] as const)("uses the ordinary modal for %s", (_, width, files, fullscreen) => {
    render(<DockedSurface files={[...files]} fullscreen={fullscreen} />);
    openDock(width);
    expect(screen.getByRole("dialog")).toHaveAttribute("aria-modal", "true");
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("discards the old issue's viewer when the surrounding issue changes in place", () => {
    function Surface() {
      const [scope, setScope] = useState("a");
      return (
        <>
          <button type="button" onClick={() => setScope("b")}>Switch</button>
          <DockedSurface scope={scope} />
        </>
      );
    }
    render(<Surface />);
    openDock();
    fireEvent.click(screen.getByText("Switch"));
    expect(screen.queryByRole("region")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("PreviewSequenceProvider", () => {
  it("opens at the clicked image's real position and reports X / Y", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[1]!.id} />
      </PreviewSequenceProvider>,
    );

    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    expectCounter("2 / 3");
    expect(screen.getByRole("dialog")).toHaveAttribute(
      "aria-label",
      "shot-2.png",
    );
  });

  it("walks forward and back without wrapping, disabling at each end", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    // First image: no previous.
    expectCounter("1 / 3");
    expect(prevButton()).toBeDisabled();
    expect(nextButton()).not.toBeDisabled();

    act(() => {
      fireEvent.click(nextButton());
    });
    expectCounter("2 / 3");
    expect(prevButton()).not.toBeDisabled();

    act(() => {
      fireEvent.click(nextButton());
    });
    // Last image: no next, and clicking it cannot wrap to the first.
    expectCounter("3 / 3");
    expect(nextButton()).toBeDisabled();

    act(() => {
      fireEvent.click(prevButton());
    });
    expectCounter("2 / 3");
  });

  it("keeps the counter between its buttons, on a strip that is not backdrop", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    const pager = screen.getByText("1 / 3").parentElement!;
    expect(pager).toContainElement(prevButton());
    expect(pager).toContainElement(nextButton());
    expect(prevButton()).toHaveAttribute("aria-keyshortcuts", "ArrowLeft");
    expect(nextButton()).toHaveAttribute("aria-keyshortcuts", "ArrowRight");

    // A click that misses both buttons must leave the viewer open: a closing
    // viewer drops its key handler, so the arrow would no longer page.
    act(() => {
      fireEvent.click(pager);
    });
    act(() => {
      fireEvent.keyDown(document, { key: "ArrowRight" });
    });
    expectCounter("2 / 3");
  });

  it("moves with the left / right arrow keys", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    act(() => {
      fireEvent.keyDown(document, { key: "ArrowRight" });
    });
    expectCounter("2 / 3");

    act(() => {
      fireEvent.keyDown(document, { key: "ArrowLeft" });
    });
    expectCounter("1 / 3");

    // At the first image ArrowLeft is inert rather than wrapping.
    act(() => {
      fireEvent.keyDown(document, { key: "ArrowLeft" });
    });
    expectCounter("1 / 3");
  });

  it("freezes the sequence at open time so later images can't shift the index", () => {
    function Harness() {
      const [items, setItems] = useState(sequenceOf(THREE));
      return (
        <PreviewSequenceProvider items={items}>
          <Opener openKey={THREE[2]!.id} />
          <button
            type="button"
            onClick={() =>
              setItems(sequenceOf([imageAttachment(9), ...THREE]))
            }
          >
            grow
          </button>
        </PreviewSequenceProvider>
      );
    }
    render(<Harness />);

    act(() => {
      fireEvent.click(screen.getByText("open"));
    });
    expectCounter("3 / 3");

    // A comment lands while the preview is open.
    act(() => {
      fireEvent.click(screen.getByText("grow"));
    });
    expectCounter("3 / 3");
  });

  it("lets the visible image load when background decoding rejects", async () => {
    const restore = stubDecode(function () {
      return this.src === THREE[1]!.download_url ? Promise.reject(new Error("decode")) : Promise.resolve();
    });
    try {
      render(
        <PreviewSequenceProvider items={sequenceOf(THREE)}>
          <Opener openKey={THREE[0]!.id} />
        </PreviewSequenceProvider>,
      );
      fireEvent.click(screen.getByText("open"));
      const first = await screen.findByRole("img", { name: THREE[0]!.filename });
      fireEvent.click(nextButton());
      await waitFor(() => expect(screen.getByRole("img")).toHaveAttribute("src", THREE[1]!.download_url));
      fireEvent.load(screen.getByRole("img"));
      fireEvent.error(first);
      expectCounter("2 / 3");
      expect(screen.queryByText("Couldn't load preview")).toBeNull();
    } finally {
      restore();
    }
  });

  it("stays on a broken image and leaves paging to the reader", async () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    fireEvent.click(screen.getByText("open"));
    const shows = (n: number) =>
      waitFor(() => expect(screen.getByRole("img")).toHaveAttribute("src", THREE[n]!.download_url));

    // Two in a row fail: neither moves the reader, and neither toasts.
    for (const n of [0, 1]) {
      await shows(n);
      fireEvent.error(screen.getByRole("img"));
      expectCounter(`${n + 1} / 3`);
      expect(screen.getByRole("dialog", { name: THREE[n]!.filename })).toBeInTheDocument();
      expect(screen.getByText("Couldn't load preview")).toBeInTheDocument();
      expect(screen.queryByRole("img")).toBeNull();
      // The stage offers its own download beside the top bar's.
      expect(screen.getAllByRole("button", { name: "Download" })).toHaveLength(2);
      fireEvent.click(nextButton());
    }
    await shows(2);
    expect(screen.queryByText("Couldn't load preview")).toBeNull();
    expect(toastErrorMock).not.toHaveBeenCalled();

    // A failed file keeps its place in the order, and coming back tries again.
    fireEvent.click(prevButton());
    expectCounter("2 / 3");
    await shows(1);
  });

  it("recovers a lone image once its metadata can be read again", async () => {
    getAttachmentMock.mockRejectedValueOnce(new ApiError("slow down", 429, "Too Many Requests"));
    render(
      <PreviewSequenceProvider items={sequenceOf([THREE[0]!])}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    fireEvent.click(screen.getByText("open"));
    expect(await screen.findByText("Couldn't load preview")).toBeInTheDocument();
    try {
      act(() => { focusManager.setFocused(false); focusManager.setFocused(true); });
      expect(await screen.findByRole("img")).toHaveAttribute("src", THREE[0]!.download_url);
      expect(screen.queryByText("Couldn't load preview")).toBeNull();
    } finally {
      focusManager.setFocused(undefined);
    }
  });

  it("shows nothing of the previous image on or after a file that failed", async () => {
    const restore = stubDecode(() => Promise.resolve());
    let resolveThird!: (value: Attachment) => void;
    getAttachmentMock.mockImplementation((id: string) => {
      if (id === THREE[1]!.id) return Promise.reject(new ApiError("gone", 404, "Not Found"));
      if (id === THREE[2]!.id) return new Promise<Attachment>((resolve) => { resolveThird = resolve; });
      return Promise.resolve(THREE[0]!);
    });
    try {
      render(
        <PreviewSequenceProvider items={sequenceOf(THREE)}>
          <Opener openKey={THREE[0]!.id} />
        </PreviewSequenceProvider>,
      );
      fireEvent.click(screen.getByText("open"));
      const first = await screen.findByRole("img");
      Object.defineProperties(first, { naturalWidth: { value: 640 }, naturalHeight: { value: 480 } });
      fireEvent.load(first);
      expect(screen.getByText(/640 × 480/)).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Zoom in" })).toBeEnabled();

      fireEvent.click(nextButton());
      expect(await screen.findByText("Couldn't load preview")).toBeInTheDocument();
      expectCounter("2 / 3");
      expect(screen.queryByText(/640 × 480/)).toBeNull();
      expect(screen.getByRole("button", { name: "Zoom in" })).toBeDisabled();

      // Leaving the failure must not bring the first image back for a moment.
      fireEvent.click(nextButton());
      expectCounter("3 / 3");
      expect(screen.queryByRole("img")).toBeNull();
      expect(screen.getByText("Loading preview…")).toBeInTheDocument();
      await act(async () => resolveThird(THREE[2]!));
      await waitFor(() => expect(screen.getByRole("img")).toHaveAttribute("src", THREE[2]!.download_url));
    } finally {
      restore();
    }
  });

  it("pages onto files that are not images", async () => {
    const mixed = [
      imageAttachment(1),
      fileAttachment(2, "spec.pdf", "application/pdf"),
      imageAttachment(3),
    ];
    render(
      <PreviewSequenceProvider items={sequenceOf(mixed)}>
        <Opener openKey={mixed[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    act(() => {
      fireEvent.click(nextButton());
    });
    expectCounter("2 / 3");
    expect((await screen.findByTitle("spec.pdf")).tagName).toBe("IFRAME");

    act(() => {
      fireEvent.click(nextButton());
    });
    expectCounter("3 / 3");
    await waitFor(() =>
      expect(screen.getByRole("dialog").querySelector("img")).not.toBeNull(),
    );
  });

  it("leaves the arrow keys to a focused video", async () => {
    const mixed = [
      fileAttachment(1, "demo.mp4", "video/mp4"),
      imageAttachment(2),
    ];
    render(
      <PreviewSequenceProvider items={sequenceOf(mixed)}>
        <Opener openKey={mixed[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });

    const video = await waitFor(() => {
      const el = screen.getByRole("dialog").querySelector("video");
      expect(el).not.toBeNull();
      return el!;
    });
    act(() => {
      fireEvent.keyDown(video, { key: "ArrowRight" });
    });
    // The player seeks; the viewer stays put.
    expectCounter("1 / 2");

    act(() => {
      fireEvent.keyDown(document, { key: "ArrowRight" });
    });
    expectCounter("2 / 2");
  });

  // Review of #8763: the panel is reused across kinds, so the frame it held
  // for a PDF must never reach the image canvas while the next image decodes.
  it("shows the image itself, not the previous file, while it decodes", async () => {
    const restoreDecode = stubDecode(() => new Promise<void>(() => {}));
    try {
      const mixed = [
        fileAttachment(1, "spec.pdf", "application/pdf"),
        imageAttachment(2),
        imageAttachment(3),
      ];
      render(
        <PreviewSequenceProvider items={sequenceOf(mixed)}>
          <Opener openKey={mixed[0]!.id} />
        </PreviewSequenceProvider>,
      );
      act(() => {
        fireEvent.click(screen.getByText("open"));
      });
      act(() => {
        fireEvent.click(nextButton());
      });

      await waitFor(() =>
        expect(
          screen.getByRole("dialog").querySelector("img")?.getAttribute("src")).toBe(mixed[1]!.download_url),
      );
      expectCounter("2 / 3");
      expect(nextButton()).not.toBeDisabled();
      expect(toastErrorMock).not.toHaveBeenCalled();
    } finally {
      restoreDecode();
    }
  });

  it("does not blame the next image for an error on the frame still held", async () => {
    const [first, second] = [imageAttachment(1), imageAttachment(2)];
    const restoreDecode = stubDecode(function (this: HTMLImageElement) {
      return this.src === first.download_url
        ? Promise.resolve()
        : new Promise<void>(() => {});
    });
    try {
      render(
        <PreviewSequenceProvider items={sequenceOf([first, second])}>
          <Opener openKey={first.id} />
        </PreviewSequenceProvider>,
      );
      act(() => {
        fireEvent.click(screen.getByText("open"));
      });
      await waitFor(() =>
        expect(
          screen.getByRole("dialog").querySelector("img")?.getAttribute("src"),
        ).toBe(first.download_url),
      );
      act(() => {
        fireEvent.click(nextButton());
      });

      // The first image stays up while the second decodes; an error from it
      // is about the first file, not the one being opened.
      const held = screen.getByRole("dialog").querySelector("img")!;
      expect(held.getAttribute("src")).toBe(first.download_url);
      act(() => {
        fireEvent.error(held);
      });
      expectCounter("2 / 2");
      expect(screen.queryByText("Couldn't load preview")).toBeNull();
    } finally {
      restoreDecode();
    }
  });

  it("reports false for an image the surface does not know", () => {
    const seen: boolean[] = [];
    function Probe() {
      const sequence = usePreviewSequence();
      return (
        <button
          type="button"
          onClick={() => seen.push(sequence.openAt("https://cdn/unknown.png"))}
        >
          try
        </button>
      );
    }
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Probe />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("try"));
    });
    expect(seen).toEqual([false]);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("leaves a lone image with no sequence chrome", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf([THREE[0]!])}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next" })).toBeNull();
  });
});

// What the issue page layers on top of the generic viewer (MUL-7649): an
// info panel, "show in comments", a way to the overview, a version switcher.
describe("host details", () => {
  function openFirst() {
    act(() => {
      fireEvent.click(screen.getByText("open"));
    });
  }

  it("toggles the info panel with I and lets its controls move the viewer", () => {
    render(
      <PreviewSequenceProvider
        items={sequenceOf(THREE)}
        describeItem={(item, controls) => ({
          info: (
            <button type="button" onClick={() => controls.goTo(THREE[2]!.id)}>
              {`about ${item.filename}`}
            </button>
          ),
        })}
      >
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();
    expect(screen.queryByRole("complementary", { name: "Info" })).toBeNull();

    act(() => {
      fireEvent.keyDown(document, { key: "i" });
    });
    expect(screen.getByRole("complementary", { name: "Info" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Info" })).toHaveAttribute("aria-pressed", "true");

    act(() => {
      fireEvent.click(screen.getByText("about shot-1.png"));
    });
    expectCounter("3 / 3");
    // The panel follows the file on screen.
    expect(screen.getByText("about shot-3.png")).toBeInTheDocument();

    act(() => {
      fireEvent.keyDown(document, { key: "I" });
    });
    expect(screen.queryByRole("complementary", { name: "Info" })).toBeNull();
  });

  it("closes the viewer, then locates", async () => {
    const onSelect = vi.fn();
    render(
      <PreviewSequenceProvider
        items={sequenceOf(THREE)}
        describeItem={() => ({ locate: { label: "Show in comments", onSelect } })}
      >
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();

    act(() => {
      fireEvent.click(screen.getByRole("button", { name: "Show in comments" }));
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("copies a link from the top bar and stays open", () => {
    const onSelect = vi.fn();
    render(
      <PreviewSequenceProvider
        items={sequenceOf(THREE)}
        describeItem={(item) =>
          item.key === THREE[0]!.id
            ? { copyLink: { label: "Copy link to latest version", onSelect } }
            : undefined
        }
      >
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();
    act(() => {
      fireEvent.click(screen.getByRole("button", { name: "Copy link to latest version" }));
    });
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    // A file the host has no link for shows no button.
    act(() => {
      fireEvent.click(nextButton());
    });
    expect(screen.queryByRole("button", { name: "Copy link to latest version" })).toBeNull();
  });

  it("reports when the viewer has finished closing, not when it moves", async () => {
    const onClosed = vi.fn();
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)} onClosed={onClosed}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();
    act(() => {
      fireEvent.click(nextButton());
    });
    expect(onClosed).not.toHaveBeenCalled();

    act(() => {
      fireEvent.keyDown(document, { key: "Escape" });
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(onClosed).toHaveBeenCalledTimes(1));
  });

  it("hands the overview the file on screen when G is pressed", async () => {
    const onOpenOverview = vi.fn();
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)} onOpenOverview={onOpenOverview}>
        <Opener openKey={THREE[1]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();
    expect(screen.getByRole("button", { name: "All deliverables" })).toHaveAttribute(
      "aria-keyshortcuts",
      "G",
    );

    act(() => {
      fireEvent.keyDown(document, { key: "g" });
    });
    expect(onOpenOverview).toHaveBeenCalledWith(THREE[1]!.id);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("offers no overview or info controls to a surface without them", () => {
    render(
      <PreviewSequenceProvider items={sequenceOf(THREE)}>
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();
    expect(screen.queryByRole("button", { name: "All deliverables" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Info" })).toBeNull();
  });

  it("leaves letter keys to a field and every key to an open menu", () => {
    const onOpenOverview = vi.fn();
    render(
      <PreviewSequenceProvider
        items={sequenceOf(THREE)}
        onOpenOverview={onOpenOverview}
        describeItem={() => ({
          titleAccessory: (
            <>
              <input aria-label="field" />
              <div role="menu">
                <button type="button">v1</button>
              </div>
            </>
          ),
        })}
      >
        <Opener openKey={THREE[0]!.id} />
      </PreviewSequenceProvider>,
    );
    openFirst();

    act(() => {
      fireEvent.keyDown(screen.getByLabelText("field"), { key: "g" });
    });
    expect(onOpenOverview).not.toHaveBeenCalled();

    const menuItem = screen.getByRole("button", { name: "v1" });
    act(() => {
      fireEvent.keyDown(menuItem, { key: "ArrowRight" });
      fireEvent.keyDown(menuItem, { key: "Escape" });
    });
    expectCounter("1 / 3");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});

// An agent that rewrites an issue body swaps the markdown image URL but does
// not register the new file as an attachment of that issue, so these images
// reach the viewer with no server metadata at all — the caption is the only
// "filename" there is. It is a caption, not a file name (MUL-7518).
describe("body images with no attachment record", () => {
  function CaptionedBody({ captions }: { captions: string[] }) {
    const urls = captions.map((_, i) => `https://cdn.example.test/chart-${i}.png`);
    const content = captions
      .map((caption, i) => `![${caption}](${urls[i]})`)
      .join("\n\n");
    return (
      <AttachmentDownloadProvider attachments={[]}>
        <PreviewSequenceProvider
          items={collectPreviewSequence([{ content, attachments: [] }])}
        >
          {captions.map((caption, i) => (
            <InlineAttachment
              key={urls[i]}
              attachment={{
                kind: "url",
                url: urls[i]!,
                filename: caption,
                forceKind: "image",
              }}
            />
          ))}
        </PreviewSequenceProvider>
      </AttachmentDownloadProvider>
    );
  }

  it.each(["报告图表", ""])(
    "zooms a body image whose caption is %j, not a filename",
    (caption) => {
      render(<CaptionedBody captions={[caption]} />);

      act(() => {
        fireEvent.click(screen.getAllByRole("button", { name: "View" })[0]!);
      });

      expect(
        screen.queryByText("This file type can't be previewed."),
      ).toBeNull();
      expect(screen.getByRole("dialog").querySelector("img")).not.toBeNull();
    },
  );

  it("still pages between captioned body images", () => {
    render(<CaptionedBody captions={["报告图表", "对比图"]} />);

    act(() => {
      fireEvent.click(screen.getAllByRole("button", { name: "View" })[0]!);
    });
    expectCounter("1 / 2");

    act(() => {
      fireEvent.click(nextButton());
    });
    expectCounter("2 / 2");
    expect(screen.getByRole("dialog").querySelector("img")).not.toBeNull();
  });
});

describe("usePreviewSequence without a provider", () => {
  it("reports false so the caller can fall back to a single preview", () => {
    const seen: boolean[] = [];
    function Probe() {
      const sequence = usePreviewSequence();
      return (
        <button type="button" onClick={() => seen.push(sequence.openAt("k"))}>
          try
        </button>
      );
    }
    render(<Probe />);
    act(() => {
      fireEvent.click(screen.getByText("try"));
    });
    expect(seen).toEqual([false]);
  });
});
