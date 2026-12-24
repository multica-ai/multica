import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";

// Hoisted mock for the API singleton: vi.mock factories cannot reference
// outside-of-scope vars, but vi.hoisted runs before the import graph.
const getAttachmentMock = vi.hoisted(() => vi.fn());
const getAttachmentForDownloadMock = vi.hoisted(() => vi.fn());
const getBaseUrlMock = vi.hoisted(() => vi.fn(() => ""));
const getAttachmentBlobMock = vi.hoisted(() => vi.fn());
const useWorkspaceSlugMock = vi.hoisted(() =>
  vi.fn<() => string | null>(() => "acme"),
);

vi.mock("@multica/core/api", () => ({
  api: {
    getAttachment: getAttachmentMock,
    getAttachmentForDownload: getAttachmentForDownloadMock,
    getAttachmentBlob: getAttachmentBlobMock,
    getBaseUrl: getBaseUrlMock,
  },
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspaceSlug: useWorkspaceSlugMock,
}));

vi.mock("sonner", () => ({
  toast: Object.assign(vi.fn(), {
    error: vi.fn(),
    success: vi.fn(),
    loading: vi.fn(() => "loading-toast"),
    dismiss: vi.fn(),
  }),
}));

const ATTACHMENT_COPY = {
  download_failed: "Couldn't fetch a download link. Try again in a moment.",
  preparing_download: "Preparing file...",
  download_ready: "{{filename}} is ready",
  save_file: "Save",
};

vi.mock("../i18n", () => ({
  useT: () => ({
    t: (
      sel: (s: { attachment: typeof ATTACHMENT_COPY }) => string,
      vars?: Record<string, string>,
    ) =>
      sel({ attachment: ATTACHMENT_COPY }).replace(
        /\{\{(\w+)\}\}/g,
        (_, key: string) => vars?.[key] ?? "",
      ),
  }),
}));

import { useDownloadAttachment } from "./use-download-attachment";
import { toast } from "sonner";

const SIGNED_URL =
  "https://static.example.test/file.md?Policy=p&Signature=s&Key-Pair-Id=k";

beforeEach(() => {
  vi.clearAllMocks();
  // Default: web with same-origin API (empty base). Each test that needs
  // a non-empty base (desktop standalone, server-relative download URL)
  // overrides via getBaseUrlMock.mockReturnValue(...).
  getBaseUrlMock.mockReturnValue("");
  useWorkspaceSlugMock.mockReturnValue("acme");
});

afterEach(() => {
  vi.restoreAllMocks();
  // Scrub the desktop bridge between tests so suites don't leak state.
  delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
});

describe("useDownloadAttachment (web)", () => {
  it("resolves a Markdown link without using the current workspace metadata route", async () => {
    getAttachmentForDownloadMock.mockResolvedValueOnce({
      attachment_download_url: "/api/attachments/att-1/signed-download?sig=member",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const { result } = renderHook(() => useDownloadAttachment("markdown-link"));

    await act(async () => {
      await result.current("att-1");
    });

    expect(getAttachmentForDownloadMock).toHaveBeenCalledWith("att-1");
    expect(getAttachmentMock).not.toHaveBeenCalled();
    expect(clickSpy).toHaveBeenCalledOnce();
  });

  it("clicks the unified download endpoint without opening a blank tab or buffering a Blob", async () => {
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      // CloudFront mode may still return a signed CDN URL from metadata;
      // Web download must ignore it and enter through the same-origin
      // endpoint so the server owns cloudfront/presign/proxy selection.
      download_url: SIGNED_URL,
      filename: "file.md",
    });

    const openSpy = vi.spyOn(window, "open");
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(getAttachmentMock).toHaveBeenCalledWith("att-1");
    expect(openSpy).not.toHaveBeenCalled();
    expect(clickSpy).toHaveBeenCalledOnce();

    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor).toBeDefined();
    expect(anchor!.getAttribute("href")).toBe(
      "/api/attachments/att-1/download?workspace_slug=acme",
    );
    expect(anchor!.href).toBe(
      "http://localhost:3000/api/attachments/att-1/download?workspace_slug=acme",
    );
    // Empty download attribute intentionally defers the final filename to the
    // endpoint / redirected object Content-Disposition header.
    expect(anchor!.getAttribute("download")).toBe("");
    expect(anchor!.isConnected).toBe(false);
  });

  it("resolves the unified download endpoint against a configured API base", async () => {
    getBaseUrlMock.mockReturnValue("https://api.example.test/");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att 1/slash",
      url: "https://static.example.test/file.md",
      download_url: SIGNED_URL,
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att 1/slash");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor).toBeDefined();
    expect(anchor!.href).toBe(
      "https://api.example.test/api/attachments/att%201%2Fslash/download?workspace_slug=acme",
    );
  });

  it("encodes the workspace slug into the bare navigation URL instead of relying on custom headers", async () => {
    useWorkspaceSlugMock.mockReturnValueOnce("team/space");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url: SIGNED_URL,
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor).toBeDefined();
    expect(anchor!.getAttribute("href")).toBe(
      "/api/attachments/att-1/download?workspace_slug=team%2Fspace",
    );
  });

  // #6092 mints a signed capability into `download_url` in proxy mode. A bare
  // `<a download>` navigation can authenticate to it with no Authorization
  // header and no session cookie, so the web path must prefer it over the
  // cookie-gated slug endpoint that 401s to download.txt in token-mode
  // self-hosting, where auth is a bearer token in JS and a bare navigation
  // carries no credential at all.
  it("navigates to the capability download_url in proxy mode, not the cookie-gated endpoint", async () => {
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url:
        "/api/attachments/att-1/signed-download?exp=1735689600&sig=abc123",
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor).toBeDefined();
    expect(anchor!.getAttribute("href")).toBe(
      "/api/attachments/att-1/signed-download?exp=1735689600&sig=abc123",
    );
    // The capability is itself the credential and is signed over exactly one
    // attachment id, so the workspace slug is no longer part of the URL. It is
    // not bound to a user — the signature covers (version, attachment id,
    // expiry) only — so it stays a bearer capability for its 60-second life.
    expect(anchor!.getAttribute("href")).not.toContain("workspace_slug");
  });

  it("resolves the capability download_url against a configured API base (split origin)", async () => {
    getBaseUrlMock.mockReturnValue("https://api.example.test/");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url:
        "/api/attachments/att-1/signed-download?exp=1735689600&sig=abc123",
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor!.href).toBe(
      "https://api.example.test/api/attachments/att-1/signed-download?exp=1735689600&sig=abc123",
    );
  });

  // Ordering guard, not a reachable user scenario: `api.getAttachment` resolves
  // workspace context server-side and 400s when there is none, so the preflight
  // would fail before this branch in real use. What this pins is purely the
  // client-side order — `capabilityDownloadUrl` is consulted before the
  // `workspaceSlug` guard — so a capability download never depends on the slug
  // the legacy fallback needs.
  it("consults the capability before the workspace-slug guard", async () => {
    useWorkspaceSlugMock.mockReturnValueOnce(null);
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url:
        "/api/attachments/att-1/signed-download?exp=1735689600&sig=abc123",
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("shows a toast and does not click a download link when the workspace slug is missing", async () => {
    useWorkspaceSlugMock.mockReturnValueOnce(null);
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url: SIGNED_URL,
      filename: "file.md",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).not.toHaveBeenCalled();
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
  });

  it("shows a toast and does not click a download link when the metadata preflight fails", async () => {
    getAttachmentMock.mockRejectedValueOnce(new Error("boom"));
    const openSpy = vi.spyOn(window, "open");
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(openSpy).not.toHaveBeenCalled();
    expect(clickSpy).not.toHaveBeenCalled();
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
  });

  it("prefers the forced-attachment URL over the capability and slug endpoint", async () => {
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/pic.png",
      // A proxy capability is present, but the forced-attachment URL wins.
      download_url:
        "/api/attachments/att-1/signed-download?exp=1800000060&sig=load",
      attachment_download_url:
        "/api/attachments/att-1/signed-download?exp=1800000060&sig=dl&dl=1",
      filename: "pic.png",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const appendSpy = vi.spyOn(document.body, "appendChild");

    const { result } = renderHook(() => useDownloadAttachment());
    await act(async () => {
      await result.current("att-1");
    });

    expect(clickSpy).toHaveBeenCalledOnce();
    const anchor = appendSpy.mock.calls
      .map(([node]) => node)
      .find((node): node is HTMLAnchorElement =>
        node instanceof HTMLAnchorElement,
      );
    expect(anchor).toBeDefined();
    // The forced-attachment capability is used verbatim (same-origin base).
    expect(anchor!.getAttribute("href")).toBe(
      "/api/attachments/att-1/signed-download?exp=1800000060&sig=dl&dl=1",
    );
  });

  it("uses the forced-attachment URL even when the workspace slug is missing", async () => {
    useWorkspaceSlugMock.mockReturnValueOnce(null);
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/pic.png",
      attachment_download_url:
        "/api/attachments/att-1/signed-download?exp=1800000060&sig=dl&dl=1",
      filename: "pic.png",
    });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});

    const { result } = renderHook(() => useDownloadAttachment());
    await act(async () => {
      await result.current("att-1");
    });

    // The capability carries its own credential, so a missing slug — which only
    // gates the legacy fallback — must not block it.
    expect(clickSpy).toHaveBeenCalledOnce();
    expect(toast.error).not.toHaveBeenCalled();
  });
});

describe("useDownloadAttachment (desktop)", () => {
  it("skips the placeholder tab and hands the signed URL to the desktop download bridge", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url: SIGNED_URL,
      filename: "file.md",
    });
    const openSpy = vi.spyOn(window, "open");

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    // No placeholder — Electron's setWindowOpenHandler would reject
    // about:blank, so we go straight to the platform's IPC bridge.
    expect(openSpy).not.toHaveBeenCalled();
    expect(downloadURL).toHaveBeenCalledWith(SIGNED_URL);
  });

  it("shows a toast when the API rejects on desktop", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    getAttachmentMock.mockRejectedValueOnce(new Error("network failure"));

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(downloadURL).not.toHaveBeenCalled();
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
  });

  // MUL-2976: when the backend has no CloudFront signer, `getAttachment`
  // returns a server-relative `download_url` like `/api/attachments/.../download`.
  // The Electron main-process `downloadURLSafely` requires a parsable
  // http(s) URL or it drops the request — so the renderer must resolve
  // the path against the configured API base before crossing the bridge.
  it("resolves a server-relative download_url against the API base before handing it to the desktop bridge", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url: "/api/attachments/att-1/download",
      filename: "file.md",
    });

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(downloadURL).toHaveBeenCalledWith(
      "https://api.example.test/api/attachments/att-1/download",
    );
  });

  // MUL-5292: in proxy mode the backend now answers with a capability URL —
  // still server-relative, but carrying `?exp=&sig=`. The query is what makes
  // the request authenticate itself, so it must survive the resolve step and
  // reach the native downloader intact.
  it("preserves the capability query when resolving a relative proxy-mode download_url", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/file.md",
      download_url: "/api/attachments/att-1/signed-download?exp=1800000060&sig=deadbeef",
      filename: "file.md",
    });

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(downloadURL).toHaveBeenCalledWith(
      "https://api.example.test/api/attachments/att-1/signed-download?exp=1800000060&sig=deadbeef",
    );
  });

  it("trims a trailing slash on the API base when resolving a relative download_url", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    getBaseUrlMock.mockReturnValue("https://api.example.test/");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "/api/attachments/att-1/content",
      download_url: "/api/attachments/att-1/download",
      filename: "file.md",
    });

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(downloadURL).toHaveBeenCalledWith(
      "https://api.example.test/api/attachments/att-1/download",
    );
  });

  it("passes an already-absolute download_url through unchanged when the bridge is present", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    // Even with a non-empty base configured, a CloudFront signed URL
    // must not be re-prefixed.
    getBaseUrlMock.mockReturnValue("https://api.example.test");
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://cdn.example.test/att-1.bin",
      download_url: SIGNED_URL,
      filename: "file.md",
    });

    const { result } = renderHook(() => useDownloadAttachment());

    await act(async () => {
      await result.current("att-1");
    });

    expect(downloadURL).toHaveBeenCalledWith(SIGNED_URL);
  });

  it("prefers the forced-attachment URL over download_url on desktop", async () => {
    const downloadURL = vi.fn();
    (window as unknown as { desktopAPI: { downloadURL: typeof downloadURL } }).desktopAPI = {
      downloadURL,
    };
    const forced =
      "https://cdn.example.test/att-1.png?response-content-disposition=attachment&Policy=p&Signature=s&Key-Pair-Id=k";
    getAttachmentMock.mockResolvedValueOnce({
      id: "att-1",
      url: "https://static.example.test/pic.png",
      download_url: SIGNED_URL,
      attachment_download_url: forced,
      filename: "pic.png",
    });

    const { result } = renderHook(() => useDownloadAttachment());
    await act(async () => {
      await result.current("att-1");
    });

    // The forced-attachment URL wins over the load-intent download_url.
    expect(downloadURL).toHaveBeenCalledWith(forced);
  });
});


describe("useDownloadAttachment (iOS home-screen app)", () => {
  const record = {
    id: "att-1",
    url: "https://static.example.test/report.pdf",
    download_url: SIGNED_URL,
    attachment_download_url: "https://static.example.test/report.pdf?dl=1",
    filename: "report.pdf",
    content_type: "application/pdf",
  };
  const shareMock = vi.fn();
  const canShareMock = vi.fn(() => true);
  const toastMock = toast as unknown as ReturnType<typeof vi.fn>;

  beforeEach(() => {
    Object.defineProperty(navigator, "standalone", {
      value: true,
      configurable: true,
    });
    Object.defineProperty(navigator, "maxTouchPoints", {
      value: 5,
      configurable: true,
    });
    Object.defineProperty(navigator, "share", {
      value: shareMock,
      configurable: true,
    });
    Object.defineProperty(navigator, "canShare", {
      value: canShareMock,
      configurable: true,
    });
    shareMock.mockReset().mockResolvedValue(undefined);
    canShareMock.mockReset().mockReturnValue(true);
    getAttachmentMock.mockResolvedValue(record);
    getAttachmentBlobMock.mockReset().mockResolvedValue(
      new Blob(["%PDF"], { type: "application/pdf" }),
    );
  });

  afterEach(() => {
    for (const key of ["standalone", "maxTouchPoints", "share", "canShare"]) {
      delete (navigator as unknown as Record<string, unknown>)[key];
    }
  });

  async function run(openResult: Window | null = {} as Window) {
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => openResult);
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});
    const { result } = renderHook(() => useDownloadAttachment());
    await act(async () => {
      await result.current("att-1");
    });
    return { openSpy, clickSpy };
  }

  // The "File is ready" toast offered when iOS refused a step; its button is
  // the reader's fresh tap. Returns the tap and a settle step, so a test can
  // check what ran synchronously inside the tap before anything is awaited.
  function readyToastTap() {
    expect(toastMock).toHaveBeenCalledWith(
      "report.pdf is ready",
      expect.objectContaining({
        duration: Number.POSITIVE_INFINITY,
        action: expect.objectContaining({ label: "Save" }),
      }),
    );
    const { action } = toastMock.mock.calls[0]![1] as {
      action: { onClick: () => void };
    };
    return action.onClick;
  }

  async function tapReadyToast() {
    const tap = readyToastTap();
    await act(async () => {
      tap();
    });
  }

  it("hands the file to the share sheet instead of navigating the window", async () => {
    const { openSpy, clickSpy } = await run();

    expect(toast.loading).toHaveBeenCalledWith("Preparing file...");
    expect(toast.dismiss).toHaveBeenCalledWith("loading-toast");
    expect(getAttachmentBlobMock).toHaveBeenCalledWith("att-1");
    expect(shareMock).toHaveBeenCalledOnce();
    const shared = (shareMock.mock.calls[0]![0] as { files: File[] }).files;
    expect(shared).toHaveLength(1);
    expect(shared[0]!.name).toBe("report.pdf");
    expect(shared[0]!.type).toBe("application/pdf");
    expect(clickSpy).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("treats dismissing the share sheet as an answer, not a failure", async () => {
    shareMock.mockRejectedValueOnce(new DOMException("cancelled", "AbortError"));
    const { openSpy, clickSpy } = await run();

    expect(clickSpy).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(toastMock).not.toHaveBeenCalled();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("offers the share sheet again behind a fresh tap when the first tap expired while the file loaded", async () => {
    shareMock.mockRejectedValueOnce(new DOMException("no activation", "NotAllowedError"));
    const { openSpy } = await run();

    expect(shareMock).toHaveBeenCalledOnce();
    // A popup needs the same expired tap, so it is not tried as a fallback.
    expect(openSpy).not.toHaveBeenCalled();

    // The tap is only fresh while its handler runs: the share sheet must be
    // requested synchronously, before anything is awaited.
    const tap = readyToastTap();
    tap();
    expect(shareMock).toHaveBeenCalledTimes(2);
    await act(async () => {});
    // The retry reuses the bytes already read.
    expect(getAttachmentBlobMock).toHaveBeenCalledOnce();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("reports a failure when the share sheet refuses the fresh tap too", async () => {
    shareMock.mockRejectedValue(new DOMException("no activation", "NotAllowedError"));
    await run();
    await tapReadyToast();

    expect(toast.error).toHaveBeenCalledOnce();
  });

  it("opens a separate window, never the app's own, when files cannot be shared", async () => {
    canShareMock.mockReturnValue(false);
    const { openSpy, clickSpy } = await run();

    expect(shareMock).not.toHaveBeenCalled();
    expect(clickSpy).not.toHaveBeenCalled();
    expect(openSpy).toHaveBeenCalledWith(
      "https://static.example.test/report.pdf?dl=1",
      "_blank",
    );
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("offers the separate window behind a fresh tap when the popup blocker refused it", async () => {
    canShareMock.mockReturnValue(false);
    const { openSpy } = await run(null);
    expect(openSpy).toHaveBeenCalledOnce();

    const opened = {} as Window;
    openSpy.mockImplementation(() => opened);
    const tap = readyToastTap();
    tap();
    expect(openSpy).toHaveBeenCalledTimes(2);
    await act(async () => {});
    expect(opened.opener).toBeNull();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("opens a separate window when the bytes cannot be fetched", async () => {
    getAttachmentBlobMock.mockRejectedValueOnce(new Error("cors"));
    const { openSpy, clickSpy } = await run();

    expect(shareMock).not.toHaveBeenCalled();
    expect(clickSpy).not.toHaveBeenCalled();
    expect(openSpy).toHaveBeenCalledOnce();
    expect(toast.dismiss).toHaveBeenCalledWith("loading-toast");
  });

  it("opens a separate window when the browser has no share API", async () => {
    delete (navigator as unknown as Record<string, unknown>).share;
    const { openSpy } = await run();

    expect(getAttachmentBlobMock).not.toHaveBeenCalled();
    expect(openSpy).toHaveBeenCalledOnce();
  });

  it("keeps the anchor download in a plain browser tab", async () => {
    Object.defineProperty(navigator, "standalone", {
      value: false,
      configurable: true,
    });
    const { openSpy, clickSpy } = await run();

    expect(shareMock).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(clickSpy).toHaveBeenCalledOnce();
  });

  it("keeps the native download in a macOS Safari web app, which sets navigator.standalone too", async () => {
    Object.defineProperty(navigator, "maxTouchPoints", {
      value: 0,
      configurable: true,
    });
    const { openSpy, clickSpy } = await run();

    expect(shareMock).not.toHaveBeenCalled();
    expect(openSpy).not.toHaveBeenCalled();
    expect(clickSpy).toHaveBeenCalledOnce();
  });

  it("keeps the native download in an installed app outside iOS (desktop, Android)", async () => {
    delete (navigator as unknown as Record<string, unknown>).standalone;
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === "(display-mode: standalone)",
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    try {
      const { openSpy, clickSpy } = await run();

      expect(shareMock).not.toHaveBeenCalled();
      expect(openSpy).not.toHaveBeenCalled();
      expect(clickSpy).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
