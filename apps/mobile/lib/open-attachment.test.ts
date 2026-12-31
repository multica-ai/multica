import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18next from "i18next";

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

import { resources } from "@/lib/i18n/resources";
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

  it("deduplicates concurrent taps on the same attachment into one metadata request and one browser open", async () => {
    let resolveMeta!: (v: { download_url: string }) => void;
    getAttachmentForDownloadMock.mockImplementationOnce(
      () =>
        new Promise<{ download_url: string }>((resolve) => {
          resolveMeta = resolve;
        }),
    );

    const url = `/api/attachments/${UUID}/download`;
    const first = openAttachmentUrl(url);
    const second = openAttachmentUrl(url);

    resolveMeta({
      download_url: `/api/attachments/${UUID}/signed-download?exp=1700000060&uid=u1&sig=dedup`,
    });

    await expect(Promise.all([first, second])).resolves.toEqual([true, true]);
    expect(getAttachmentForDownloadMock).toHaveBeenCalledTimes(1);
    expect(openURLMock).toHaveBeenCalledTimes(1);

    // A subsequent tap after completion mints a fresh link
    getAttachmentForDownloadMock.mockResolvedValueOnce({
      download_url: `/api/attachments/${UUID}/signed-download?exp=1700000180&uid=u1&sig=fresh`,
    });
    await expect(openAttachmentUrl(url)).resolves.toBe(true);
    expect(getAttachmentForDownloadMock).toHaveBeenCalledTimes(2);
    expect(openURLMock).toHaveBeenCalledTimes(2);
  });
});

describe("mobile attachment open failure copy across locales", () => {
  it.each(["en", "zh-Hans", "zh-Hant"] as const)(
    "resolves editor:attachment.download_failed to localized copy in %s (never raw key)",
    async (lng) => {
      const instance = i18next.createInstance();
      await instance.init({
        lng,
        resources,
        defaultNS: "issues",
        ns: ["issues", "editor"],
        interpolation: { escapeValue: false },
      });

      const fromIssuesNs = instance.t("editor:attachment.download_failed");
      const fromEditorNs = instance.t("attachment.download_failed", { ns: "editor" });

      expect(fromIssuesNs).toBeTruthy();
      expect(fromIssuesNs).not.toContain("attachment.download_failed");
      expect(fromEditorNs).toBe(fromIssuesNs);
    },
  );
});
