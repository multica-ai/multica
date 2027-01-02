import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { ApiError } from "@multica/core/api";
import type { Attachment } from "@multica/core/types";
import type { ScrollRestorationAdapter } from "../platform";
import { ScrollRestorationProvider } from "../platform";
import { NavigationProvider } from "../navigation";
import type { NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { AttachmentPreviewPage, HTML_PREVIEW_ADDRESS_KEY } from "./attachment-preview-page";
import { hashString } from "../editor/utils/hash-string";
import { buildScrollBridge } from "../editor/utils/iframe-scroll-bridge";
import { withFragmentNavShim } from "../editor/utils/iframe-fragment-nav";
import { withWidthBridge } from "../editor/utils/iframe-width-bridge";
import { withLocationBridge } from "../editor/utils/iframe-location-bridge";

const htmlText = "<html><body><h1>Report</h1></body></html>";

const { getAttachmentMock, getAttachmentTextContentMock, standaloneMock } =
  vi.hoisted(() => ({
    getAttachmentMock: vi.fn(),
    getAttachmentTextContentMock: vi.fn(),
    standaloneMock: vi.fn(() => false),
  }));

vi.mock("../platform/standalone", () => ({
  useIsStandalonePwa: standaloneMock,
  isStandalonePwa: standaloneMock,
}));

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspaceSlug: () => "acme",
}));

vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: {
      getAttachment: getAttachmentMock,
      getAttachmentTextContent: getAttachmentTextContentMock,
      getBaseUrl: () => "",
    },
    PreviewTooLargeError: class extends Error {},
    PreviewUnsupportedError: class extends Error {},
  };
});

vi.mock("../editor/use-download-attachment", () => ({
  useDownloadAttachment: () => vi.fn(),
}));

vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: ({ count }: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: count }, (_, index) => ({
        index,
        key: index,
        start: index * 37,
        end: (index + 1) * 37,
        size: 37,
      })),
    getTotalSize: () => count * 37,
    measureElement: () => {},
  }),
}));

function makeAttachment(overrides: Partial<Attachment>): Attachment {
  return {
    id: "att-1",
    workspace_id: "ws-1",
    issue_id: null,
    comment_id: null,
    chat_session_id: null,
    chat_message_id: null,
    uploader_type: "member",
    uploader_id: "u-1",
    filename: "report.html",
    url: "https://cdn.example.test/att-1",
    download_url: "https://cdn.example.test/att-1?Signature=s",
    markdown_url: "https://cdn.example.test/att-1",
    content_type: "text/html",
    size_bytes: 1024,
    created_at: "2026-05-13T00:00:00Z",
    ...overrides,
  };
}

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/attachments/att-1/preview",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
}

function renderPage(ui: ReactElement, adapter: NavigationAdapter = makeAdapter()) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <NavigationProvider value={adapter}>
      <QueryClientProvider client={client}>{ui}</QueryClientProvider>
    </NavigationProvider>,
  );
}

beforeEach(() => {
  onlineManager.setOnline(true);
  standaloneMock.mockReturnValue(false);
  getAttachmentMock.mockReset();
  getAttachmentTextContentMock.mockReset();
  getAttachmentMock.mockResolvedValue(makeAttachment({}));
  getAttachmentTextContentMock.mockResolvedValue({
    text: htmlText,
    originalContentType: "text/html",
  });
});

afterEach(() => {
  onlineManager.setOnline(true);
});

describe("AttachmentPreviewPage", () => {
  it("has no back button in a browser tab, which has its own", async () => {
    renderPage(<AttachmentPreviewPage attachmentId="att-1" />);
    await screen.findByTitle("report.html");
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
  });

  describe("as an installed PWA", () => {
    beforeEach(() => standaloneMock.mockReturnValue(true));

    it("goes back through history when there is somewhere to go", async () => {
      const adapter = makeAdapter({ canGoBack: () => true });
      renderPage(<AttachmentPreviewPage attachmentId="att-1" />, adapter);
      fireEvent.click(await screen.findByRole("button", { name: "Back" }));
      expect(adapter.back).toHaveBeenCalledTimes(1);
      expect(adapter.replace).not.toHaveBeenCalled();
    });

    it("lands on the attachment's issue when opened cold", async () => {
      getAttachmentMock.mockResolvedValue(makeAttachment({ issue_id: "issue-9" }));
      const adapter = makeAdapter({ canGoBack: () => false });
      renderPage(<AttachmentPreviewPage attachmentId="att-1" />, adapter);
      fireEvent.click(await screen.findByRole("button", { name: "Back" }));
      expect(adapter.replace).toHaveBeenCalledWith("/acme/issues/issue-9");
      expect(adapter.back).not.toHaveBeenCalled();
    });

    it("lands on the issue list when the file belongs to no issue", async () => {
      const adapter = makeAdapter();
      renderPage(<AttachmentPreviewPage attachmentId="att-1" />, adapter);
      fireEvent.click(await screen.findByRole("button", { name: "Back" }));
      expect(adapter.replace).toHaveBeenCalledWith("/acme/issues");
    });
  });

  it("shows the viewer's bar and stage — without a close button, since the tab is the frame", async () => {
    renderPage(<AttachmentPreviewPage attachmentId="att-1" filename="report.html" />);

    expect(await screen.findByTitle("report.html")).toBeTruthy();
    expect(screen.getByText("report.html")).toBeTruthy();
    expect(screen.getByRole("textbox", { name: "Address" })).toHaveValue("");
    expect(screen.getByRole("button", { name: "Download" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Fit" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByRole("button", { name: "Close" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Open in new tab" })).toBeNull();
    expect(document.title).toBe("report.html");
  });

  it("injects the scroll bridge under the desktop adapter and keys the iframe on contentKey", async () => {
    const adapter: ScrollRestorationAdapter = {
      get: () => undefined,
      registerExternalSource: vi.fn(),
    };
    renderPage(
      <ScrollRestorationProvider adapter={adapter}>
        <AttachmentPreviewPage attachmentId="att-1" />
      </ScrollRestorationProvider>,
    );
    const iframe = await screen.findByTitle("report.html");
    expect(iframe.getAttribute("srcdoc")).toContain(buildScrollBridge(hashString(withWidthBridge(htmlText))));
    // The iframe stays inside the sandbox the viewer uses.
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts");
    expect(adapter.registerExternalSource).toHaveBeenCalledWith(
      "html-iframe",
      expect.objectContaining({ capture: expect.any(Function) }),
    );
  });

  it("does NOT inject the bridge or register a source on web (adapter without registerExternalSource)", async () => {
    const webAdapter: ScrollRestorationAdapter = { get: () => undefined };
    renderPage(
      <ScrollRestorationProvider adapter={webAdapter}>
        <AttachmentPreviewPage attachmentId="att-1" />
      </ScrollRestorationProvider>,
    );
    const iframe = await screen.findByTitle("report.html");
    // The address bridge and the fragment-nav shim, but no scroll bridge.
    expect(iframe.getAttribute("srcdoc")).toBe(
      withLocationBridge(withFragmentNavShim(withWidthBridge(htmlText)), ""),
    );
  });

  it("opens an HTML file at the route's address", async () => {
    renderPage(<AttachmentPreviewPage attachmentId="att-1" initialAddress="?s=ia" />);
    const iframe = await screen.findByTitle("report.html");
    expect(iframe.getAttribute("srcdoc")).toBe(
      withLocationBridge(withFragmentNavShim(withWidthBridge(htmlText)), "?s=ia"),
    );
    expect(screen.getByRole("textbox", { name: "Address" })).toHaveValue("?s=ia");
  });

  it("comes back to the address kept in the tab's view state, and keeps it there", async () => {
    const views = new Map<string, string | undefined>([[HTML_PREVIEW_ADDRESS_KEY, "?s=kept"]]);
    const adapter: ScrollRestorationAdapter = {
      get: () => undefined,
      getViewState: (key) => views.get(key),
      setViewState: (key, value) => views.set(key, value),
    };
    renderPage(
      <ScrollRestorationProvider adapter={adapter}>
        <AttachmentPreviewPage attachmentId="att-1" initialAddress="?s=route" />
      </ScrollRestorationProvider>,
    );
    const iframe = await screen.findByTitle("report.html");
    expect(iframe.getAttribute("srcdoc")).toBe(
      withLocationBridge(withFragmentNavShim(withWidthBridge(htmlText)), "?s=kept"),
    );

    const input = screen.getByRole("textbox", { name: "Address" });
    fireEvent.change(input, { target: { value: "?s=next" } });
    fireEvent.submit(input.closest("form")!);
    expect(views.get(HTML_PREVIEW_ADDRESS_KEY)).toBe("?s=next");
  });

  it("shows an image", async () => {
    getAttachmentMock.mockResolvedValue(
      makeAttachment({ filename: "shot.png", content_type: "image/png" }),
    );
    renderPage(<AttachmentPreviewPage attachmentId="att-1" />);
    const img = await screen.findByAltText("shot.png");
    expect(img.getAttribute("src")).toBe("https://cdn.example.test/att-1?Signature=s");
    expect(getAttachmentMock).toHaveBeenCalledTimes(1);
  });

  it("shows a CSV as a table", async () => {
    getAttachmentMock.mockResolvedValue(
      makeAttachment({ filename: "report.csv", content_type: "text/csv" }),
    );
    getAttachmentTextContentMock.mockResolvedValue({
      text: "name,count\nalpha,3\n",
      originalContentType: "text/csv",
    });
    renderPage(<AttachmentPreviewPage attachmentId="att-1" />);
    expect(await screen.findByTestId("table-preview")).toBeTruthy();
    expect(screen.getByText("alpha")).toBeTruthy();
  });

  it("titles the tab from the URL's name until the record lands", () => {
    getAttachmentMock.mockReturnValue(new Promise(() => {}));
    renderPage(<AttachmentPreviewPage attachmentId="att-1" filename="from-url.pdf" />);
    expect(screen.getByText("Loading preview...")).toBeTruthy();
    expect(document.title).toBe("from-url.pdf");
  });

  it.each([
    ["network", new Error("network down")],
    ["500", new ApiError("Internal Server Error", 500, "Internal Server Error")],
    ["401", new ApiError("Unauthorized", 401, "Unauthorized")],
  ])("shows neutral load failure copy on %s errors and lets the reader retry", async (_label, error) => {
    getAttachmentMock
      .mockRejectedValueOnce(error)
      .mockResolvedValueOnce(makeAttachment({ filename: "report.html" }));
    const adapter = makeAdapter({ canGoBack: () => true });
    renderPage(<AttachmentPreviewPage attachmentId="att-1" filename="report.html" />, adapter);

    const card = await screen.findByTestId("attachment-preview-page-error");
    expect(card).toHaveAttribute("role", "alert");
    expect(card).toHaveAttribute("data-preview-error-kind", "load_failed");
    expect(card).toHaveTextContent("Couldn't load preview");
    expect(card).toHaveTextContent("Something went wrong. Please try again.");
    expect(card).toHaveTextContent("report.html");
    expect(screen.getByRole("button", { name: "Back" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTitle("report.html")).toBeTruthy();
    expect(getAttachmentMock).toHaveBeenCalledTimes(2);
  });

  it.each([404, 403])("shows unified unavailable copy on %i errors without offering a futile retry", async (status) => {
    getAttachmentMock.mockRejectedValue(new ApiError("Not Found", status, "Not Found"));
    const adapter = makeAdapter({ canGoBack: () => false });
    renderPage(<AttachmentPreviewPage attachmentId="att-1" filename="missing-report.pdf" />, adapter);

    const card = await screen.findByTestId("attachment-preview-page-error");
    expect(card).toHaveAttribute("role", "alert");
    expect(card).toHaveAttribute("data-preview-error-kind", "not_found");
    expect(card).toHaveTextContent("File not available");
    expect(card).toHaveTextContent("This file doesn't exist or you don't have access.");
    expect(card).toHaveTextContent("missing-report.pdf");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(adapter.replace).toHaveBeenCalledWith("/acme/issues");
  });

  it("keeps Back available when retrying offline without a cached record and recovers once online", async () => {
    getAttachmentMock
      .mockRejectedValueOnce(new Error("network down"))
      .mockRejectedValueOnce(new Error("still offline"))
      .mockResolvedValueOnce(makeAttachment({ filename: "report.html" }));
    const adapter = makeAdapter({ canGoBack: () => true });
    renderPage(<AttachmentPreviewPage attachmentId="att-1" filename="report.html" />, adapter);

    await screen.findByTestId("attachment-preview-page-error");

    act(() => {
      onlineManager.setOnline(false);
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    await waitFor(() => expect(getAttachmentMock).toHaveBeenCalledTimes(2));
    expect(await screen.findByTestId("attachment-preview-page-error")).toBeTruthy();
    expect(screen.queryByText("Loading preview...")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(adapter.back).toHaveBeenCalledTimes(1);

    act(() => {
      onlineManager.setOnline(true);
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTitle("report.html")).toBeTruthy();
    expect(getAttachmentMock).toHaveBeenCalledTimes(3);
  });

  it("keeps a cached image hidden and Back available when retrying offline, then refreshes once online", async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const image = makeAttachment({
      filename: "shot.png",
      content_type: "image/png",
    });
    getAttachmentMock.mockResolvedValueOnce(image);
    const first = renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <QueryClientProvider client={client}>
          <AttachmentPreviewPage attachmentId="att-1" />
        </QueryClientProvider>
      </NavigationProvider>,
    );
    await screen.findByAltText("shot.png");
    first.unmount();

    getAttachmentMock.mockReset();
    getAttachmentMock
      .mockRejectedValueOnce(new Error("network down"))
      .mockRejectedValueOnce(new Error("still offline"))
      .mockResolvedValueOnce({
        ...image,
        download_url: "https://cdn.example.test/refreshed.png?Signature=current",
      });

    const adapter = makeAdapter({ canGoBack: () => true });
    renderWithI18n(
      <NavigationProvider value={adapter}>
        <QueryClientProvider client={client}>
          <AttachmentPreviewPage attachmentId="att-1" />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    await screen.findByTestId("attachment-preview-page-error");
    expect(screen.queryByAltText("shot.png")).toBeNull();

    act(() => {
      onlineManager.setOnline(false);
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    await waitFor(() => expect(getAttachmentMock).toHaveBeenCalledTimes(2));
    expect(await screen.findByTestId("attachment-preview-page-error")).toBeTruthy();
    expect(screen.queryByText("Loading preview...")).toBeNull();
    expect(screen.queryByAltText("shot.png")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(adapter.back).toHaveBeenCalledTimes(1);

    act(() => {
      onlineManager.setOnline(true);
    });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() =>
      expect(screen.getByAltText("shot.png").getAttribute("src")).toContain("refreshed.png"),
    );
    expect(getAttachmentMock).toHaveBeenCalledTimes(3);
  });
});


it("refreshes an image once when reopening the actual page from cache", async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const image = makeAttachment({
    filename: "shot.png",
    content_type: "image/png",
  });
  getAttachmentMock.mockResolvedValueOnce(image);
  const first = renderWithI18n(
    <NavigationProvider value={makeAdapter()}>
      <QueryClientProvider client={client}>
        <AttachmentPreviewPage attachmentId="att-1" />
      </QueryClientProvider>
    </NavigationProvider>,
  );
  await screen.findByAltText("shot.png");
  first.unmount();
  getAttachmentMock.mockReset();
  let finish!: (value: Attachment) => void;
  getAttachmentMock.mockImplementationOnce(
    () =>
      new Promise<Attachment>((resolve) => {
        finish = resolve;
      }),
  );
  renderWithI18n(
    <NavigationProvider value={makeAdapter()}>
      <QueryClientProvider client={client}>
        <AttachmentPreviewPage attachmentId="att-1" />
      </QueryClientProvider>
    </NavigationProvider>,
  );
  expect(screen.queryByAltText("shot.png")).toBeNull();
  await waitFor(() => expect(getAttachmentMock).toHaveBeenCalledTimes(1));
  finish({
    ...image,
    download_url: "https://cdn.example.test/new.png?Signature=current",
  });
  await waitFor(() =>
    expect(screen.getByAltText("shot.png").getAttribute("src")).toContain(
      "new.png",
    ),
  );
  expect(getAttachmentMock).toHaveBeenCalledTimes(1);
});
