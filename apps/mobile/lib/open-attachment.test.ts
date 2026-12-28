import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { openURLMock, getAttachmentForDownloadMock } = vi.hoisted(() => ({
  openURLMock: vi.fn<(url: string) => Promise<void>>(),
  getAttachmentForDownloadMock: vi.fn(),
}));

vi.mock("react-native", () => ({
  Linking: { openURL: openURLMock },
}));

vi.mock("@/data/api", () => ({
  api: { getAttachmentForDownload: getAttachmentForDownloadMock },
}));

import { openAttachmentUrl } from "./open-attachment";

const UUID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";

describe("openAttachmentUrl", () => {
  beforeEach(() => {
    openURLMock.mockReset().mockResolvedValue(undefined);
    getAttachmentForDownloadMock.mockReset();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("exchanges /api/attachments/<id>/download for a revocable capability URL before calling Linking.openURL", async () => {
    getAttachmentForDownloadMock.mockResolvedValueOnce({
      download_url: `/api/attachments/${UUID}/signed-download?exp=1700000060&uid=u1&sig=s1`,
    });

    const ok = await openAttachmentUrl(`/api/attachments/${UUID}/download`, {
      attachmentId: UUID,
    });

    expect(ok).toBe(true);
    expect(getAttachmentForDownloadMock).toHaveBeenCalledWith(UUID);
    expect(openURLMock).toHaveBeenCalledWith(
      expect.stringContaining(`/api/attachments/${UUID}/signed-download?exp=1700000060&uid=u1&sig=s1`),
    );
  });

  it("re-mints a fresh capability URL on a later tap (re-open after expiry)", async () => {
    getAttachmentForDownloadMock
      .mockResolvedValueOnce({
        download_url: `/api/attachments/${UUID}/signed-download?exp=1700000060&uid=u1&sig=s1`,
      })
      .mockResolvedValueOnce({
        download_url: `/api/attachments/${UUID}/signed-download?exp=1700000180&uid=u1&sig=s2`,
      });

    await openAttachmentUrl(`/api/attachments/${UUID}/download`, { attachmentId: UUID });
    await openAttachmentUrl(`/api/attachments/${UUID}/download`, { attachmentId: UUID });

    expect(getAttachmentForDownloadMock).toHaveBeenCalledTimes(2);
    expect(openURLMock.mock.calls[0]?.[0]).toContain("sig=s1");
    expect(openURLMock.mock.calls[1]?.[0]).toContain("sig=s2");
  });

  it("calls onError and never invokes Linking.openURL when access is revoked (404)", async () => {
    getAttachmentForDownloadMock.mockRejectedValueOnce(new Error("404"));
    const onError = vi.fn();

    const ok = await openAttachmentUrl(`/api/attachments/${UUID}/download`, {
      attachmentId: UUID,
      onError,
    });

    expect(ok).toBe(false);
    expect(onError).toHaveBeenCalledOnce();
    expect(openURLMock).not.toHaveBeenCalled();
  });

  it("opens already-signed ordinary-chat CloudFront URLs directly without extra metadata requests", async () => {
    const signed = "https://cdn.example.test/ordinary.pdf?Signature=abc";
    const ok = await openAttachmentUrl(signed, { attachmentId: UUID });

    expect(ok).toBe(true);
    expect(getAttachmentForDownloadMock).not.toHaveBeenCalled();
    expect(openURLMock).toHaveBeenCalledWith(signed);
  });
});
