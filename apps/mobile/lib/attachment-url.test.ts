/**
 * Pure-function tests for the mobile attachment URL resolver. We exercise
 * the with-base form because `resolveAttachmentUrl` itself is bound at
 * module load to `process.env.EXPO_PUBLIC_API_URL`, which is what we
 * intentionally don't want to mutate in tests — the with-base helper is
 * the same code path with the API base passed in explicitly.
 *
 * Coverage target: every branch the call sites in the app rely on —
 *   - `comment-attachment-list.tsx`         → file chip Linking.openURL
 *   - `markdown-image.tsx`                  → mc:// + RN image loader
 *   - `composer-attachment-row.tsx`         → completed non-image chip
 *                                             tap → Linking.openURL
 */
import { describe, expect, it, vi } from "vitest";
import {
  buildAttachmentImageSourceWithBase,
  extractOwnApiAttachmentDownloadIdWithBases,
  resolveAttachmentUrl,
  resolveAttachmentUrlWithBase,
  resolveOpenableAttachmentUrl,
} from "./attachment-url";

describe("resolveAttachmentUrlWithBase", () => {
  const BASE = "https://api.example.test";

  it("prepends the API base for a server-relative path", () => {
    expect(
      resolveAttachmentUrlWithBase("/api/attachments/att-1/download", BASE),
    ).toBe("https://api.example.test/api/attachments/att-1/download");
  });

  it("trims a trailing slash on the API base before joining", () => {
    expect(
      resolveAttachmentUrlWithBase(
        "/api/attachments/att-1/download",
        "https://api.example.test/",
      ),
    ).toBe("https://api.example.test/api/attachments/att-1/download");
  });

  it("passes an absolute https URL through unchanged (CloudFront / presigned)", () => {
    const signed =
      "https://cdn.example.test/att-1.bin?Policy=p&Signature=s&Key-Pair-Id=k";
    expect(resolveAttachmentUrlWithBase(signed, BASE)).toBe(signed);
  });

  it("passes an absolute http URL through unchanged (self-hosted dev)", () => {
    expect(
      resolveAttachmentUrlWithBase("http://localhost:8080/file.bin", BASE),
    ).toBe("http://localhost:8080/file.bin");
  });

  it("returns null for nullish or empty input", () => {
    expect(resolveAttachmentUrlWithBase(null, BASE)).toBeNull();
    expect(resolveAttachmentUrlWithBase(undefined, BASE)).toBeNull();
    expect(resolveAttachmentUrlWithBase("", BASE)).toBeNull();
  });

  it("keeps a relative path unchanged when the base is empty (web same-origin convention)", () => {
    // Mirrors `packages/core/workspace/avatar-url.ts` semantics for the
    // empty-base case — the host platform resolves the path against its
    // own document/page origin. RN doesn't have one, but exercising this
    // branch keeps the contract explicit.
    expect(
      resolveAttachmentUrlWithBase("/api/attachments/att-1/download", ""),
    ).toBe("/api/attachments/att-1/download");
  });
});

describe("composer file chip — completed non-image attachment", () => {
  // MUL-2976 (PR #3747 follow-up): when `api.uploadFile(...)` finishes on
  // a non-CloudFront deployment the returned `attachment.download_url` is
  // a server-relative path. `composer-attachment-row.tsx` taps that value
  // straight into `Linking.openURL` — and iOS rejects relative URLs with
  // "Cannot open URL". The fix wraps the value with `resolveAttachmentUrl`
  // before handing it to Linking; this test pins the behaviour we rely on.
  const BASE = "https://api.example.test";
  // Mirrors `ComposerAttachmentItem` after a successful non-image upload.
  const completedFileChip = {
    localId: "local-1",
    localUri: "file:///private/var/.../IMG_0001.pdf",
    filename: "report.pdf",
    mimeType: "application/pdf",
    status: "completed" as const,
    id: "att-42",
    url: "mc://file/att-42",
    downloadUrl: "/api/attachments/att-42/download",
  };

  it("resolves a server-relative downloadUrl against the API base", () => {
    expect(
      resolveAttachmentUrlWithBase(completedFileChip.downloadUrl, BASE),
    ).toBe("https://api.example.test/api/attachments/att-42/download");
  });

  it("preserves an absolute downloadUrl returned by CloudFront / presign", () => {
    const cloudFront = {
      ...completedFileChip,
      downloadUrl:
        "https://cdn.example.test/att-42.pdf?Signature=s&Key-Pair-Id=k",
    };
    expect(
      resolveAttachmentUrlWithBase(cloudFront.downloadUrl, BASE),
    ).toBe(cloudFront.downloadUrl);
  });

  it("returns null when the upload hasn't populated downloadUrl yet (no Linking call)", () => {
    // Mirrors a `completed` chip that arrived before the server response
    // (defensive; in practice `completed` implies downloadUrl is set).
    const partial = { ...completedFileChip, downloadUrl: undefined };
    expect(resolveAttachmentUrlWithBase(partial.downloadUrl, BASE)).toBeNull();
  });
});

describe("resolveAttachmentUrl (env-bound)", () => {
  it("matches the with-base form for an absolute URL regardless of EXPO_PUBLIC_API_URL", () => {
    // The bound form is module-evaluation-time, but for absolute URLs the
    // base is irrelevant — guarantees pass-through stays stable.
    const absolute = "https://cdn.example.test/file.pdf?Signature=s";
    expect(resolveAttachmentUrl(absolute)).toBe(absolute);
  });

  it("returns null for empty input", () => {
    expect(resolveAttachmentUrl(undefined)).toBeNull();
    expect(resolveAttachmentUrl(null)).toBeNull();
    expect(resolveAttachmentUrl("")).toBeNull();
  });
});

describe("extractOwnApiAttachmentDownloadIdWithBases", () => {
  const API = "https://api.example.test";
  const WEB = "https://app.example.test";
  const UUID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";

  it("extracts UUID for site-relative, API-origin, and web-origin /api/attachments/<id>/download URLs", () => {
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`/api/attachments/${UUID}/download`, API, WEB),
    ).toBe(UUID);
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`${API}/api/attachments/${UUID}/download`, API, WEB),
    ).toBe(UUID);
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`${WEB}/api/attachments/${UUID}/download`, API, WEB),
    ).toBe(UUID);
  });

  it("rejects foreign origins, signed capability links, CDN URLs, and credentials-in-URL", () => {
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`https://evil.example/api/attachments/${UUID}/download`, API, WEB),
    ).toBeNull();
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`https://user:pass@api.example.test/api/attachments/${UUID}/download`, API, WEB),
    ).toBeNull();
    expect(
      extractOwnApiAttachmentDownloadIdWithBases(`/api/attachments/${UUID}/signed-download?exp=999&sig=abc`, API, WEB),
    ).toBeNull();
    expect(
      extractOwnApiAttachmentDownloadIdWithBases("https://cdn.example.test/file.png?Signature=abc", API, WEB),
    ).toBeNull();
  });
});

describe("buildAttachmentImageSourceWithBase", () => {
  const API = "https://api.example.test";
  const WEB = "https://app.example.test";
  const UUID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";

  it("attaches Bearer auth and cache=reload for own API attachment downloads", () => {
    const res = buildAttachmentImageSourceWithBase(
      `${API}/api/attachments/${UUID}/download`,
      "jwt-token-1",
      API,
      WEB,
    );
    expect(res).toEqual({
      isPrivateApiDownload: true,
      source: {
        uri: `${API}/api/attachments/${UUID}/download`,
        headers: { Authorization: "Bearer jwt-token-1" },
        cache: "reload",
      },
    });
  });

  it("rewrites web-origin attachment download URLs to the API origin before attaching Bearer auth", () => {
    const res = buildAttachmentImageSourceWithBase(
      `${WEB}/api/attachments/${UUID}/download`,
      "jwt-token-2",
      API,
      WEB,
    );
    expect(res.isPrivateApiDownload).toBe(true);
    expect(res.source.uri).toBe(`${API}/api/attachments/${UUID}/download`);
    expect(res.source.headers).toEqual({ Authorization: "Bearer jwt-token-2" });
  });

  it("keeps cache=reload without headers when signed out so private bytes are never served from cache", () => {
    const res = buildAttachmentImageSourceWithBase(
      `${API}/api/attachments/${UUID}/download`,
      null,
      API,
      WEB,
    );
    expect(res).toEqual({
      isPrivateApiDownload: true,
      source: {
        uri: `${API}/api/attachments/${UUID}/download`,
        cache: "reload",
      },
    });
  });

  it("leaves CloudFront/S3/external/local image URIs untouched without leaking auth headers", () => {
    for (const uri of [
      "https://cdn.example.test/workspaces/ws/img.png?Signature=abc",
      `https://other.multica.test/api/attachments/${UUID}/download`,
      "file:///var/mobile/photo.jpg",
    ]) {
      expect(buildAttachmentImageSourceWithBase(uri, "jwt-secret", API, WEB)).toEqual({
        isPrivateApiDownload: false,
        source: { uri },
      });
    }
  });
});

describe("resolveOpenableAttachmentUrl", () => {
  const API = "https://api.example.test";
  const WEB = "https://app.example.test";
  const UUID = "01a2bbbd-052c-70bb-b4bd-1c4249b5d480";

  it("exchanges own /api/attachments/<id>/download for a fresh revocable capability URL on every tap", async () => {
    let call = 0;
    const fetchDownloadMetadata = vi.fn(async (id: string) => {
      call += 1;
      return {
        download_url: `/api/attachments/${id}/signed-download?exp=${1700000000 + call * 60}&uid=u1&sig=sig-${call}`,
      };
    });

    // First tap (post-upload or post-send)
    const first = await resolveOpenableAttachmentUrl(`/api/attachments/${UUID}/download`, {
      attachmentId: UUID,
      fetchDownloadMetadata,
      apiBase: API,
      webBase: WEB,
    });
    expect(first).toBe(
      `${API}/api/attachments/${UUID}/signed-download?exp=1700000060&uid=u1&sig=sig-1`,
    );

    // Second tap after expiry mints a fresh capability rather than reusing an expired URL
    const second = await resolveOpenableAttachmentUrl(`/api/attachments/${UUID}/download`, {
      attachmentId: UUID,
      fetchDownloadMetadata,
      apiBase: API,
      webBase: WEB,
    });
    expect(second).toBe(
      `${API}/api/attachments/${UUID}/signed-download?exp=1700000120&uid=u1&sig=sig-2`,
    );
    expect(fetchDownloadMetadata).toHaveBeenCalledTimes(2);
  });

  it("propagates revocation errors from fetchDownloadMetadata instead of falling back to an unauthenticated URL", async () => {
    const fetchDownloadMetadata = vi.fn(async () => {
      throw new Error("404 attachment not found");
    });

    await expect(
      resolveOpenableAttachmentUrl(`/api/attachments/${UUID}/download`, {
        attachmentId: UUID,
        fetchDownloadMetadata,
        apiBase: API,
        webBase: WEB,
      }),
    ).rejects.toThrow("404 attachment not found");
  });

  it("returns null if metadata still yields an unauthenticated /download path", async () => {
    const fetchDownloadMetadata = vi.fn(async () => ({
      download_url: `/api/attachments/${UUID}/download`,
    }));

    const res = await resolveOpenableAttachmentUrl(`/api/attachments/${UUID}/download`, {
      fetchDownloadMetadata,
      apiBase: API,
      webBase: WEB,
    });
    expect(res).toBeNull();
  });

  it("passes already-signed CloudFront/ordinary-chat URLs straight through without calling fetchDownloadMetadata", async () => {
    const signed = "https://cdn.example.test/ordinary.pdf?Signature=abc&Key-Pair-Id=K1";
    const fetchDownloadMetadata = vi.fn();

    const res = await resolveOpenableAttachmentUrl(signed, {
      attachmentId: UUID,
      fetchDownloadMetadata,
      apiBase: API,
      webBase: WEB,
    });
    expect(res).toBe(signed);
    expect(fetchDownloadMetadata).not.toHaveBeenCalled();
  });
});
