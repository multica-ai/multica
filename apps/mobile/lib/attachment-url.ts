/**
 * Resolve a server-relative attachment URL against the configured API base,
 * and detect auth-gated `/api/attachments/<id>/download` URLs that belong to
 * this Multica deployment.
 *
 * Background: when an attachment uses the auth-gated API download path (e.g.
 * project-chat files across all storage modes, or proxy/non-CloudFront
 * deployments in MUL-2976), `attachment.url` and `attachment.download_url`
 * come back as `/api/attachments/{id}/download`. Native RN image loaders and
 * `Linking.openURL` do not carry the app's Bearer credential automatically:
 *
 *   - **Images** (`MarkdownImage`, `LightboxProvider`) attach
 *     `Authorization: Bearer <token>` ONLY for own-origin
 *     `/api/attachments/{id}/download` URLs (rewritten to `EXPO_PUBLIC_API_URL`)
 *     and disable disk caching so access revocations take effect immediately.
 *   - **Files opened in Safari** (`ComposerAttachmentRow`,
 *     `CommentAttachmentList`, `Markdown` links) exchange own-origin
 *     `/api/attachments/{id}/download` URLs on tap via
 *     `GET /api/attachments/{id}/download-metadata` for a fresh short-lived
 *     revocable capability link.
 *   - **Already-signed / external URLs** (e.g. CloudFront/S3 links in ordinary
 *     chats) pass through unchanged with zero extra round-trips and no auth
 *     headers attached.
 */
import { attachmentIdFromDownloadURL } from "@multica/core/types";

const API_URL = process.env.EXPO_PUBLIC_API_URL ?? "";
const WEB_URL = process.env.EXPO_PUBLIC_WEB_URL ?? "";

export interface AttachmentDownloadMetadata {
  download_url?: string;
  attachment_download_url?: string;
}

export interface AttachmentImageSourceResult {
  /** Image source suitable for both `expo-image` and RN `Image` /
   *  `react-native-image-viewing`. `headers` is populated ONLY for own-origin
   *  `/api/attachments/<id>/download` requests when a Bearer token is present. */
  source: {
    uri: string;
    headers?: Record<string, string>;
    cache?: "reload";
  };
  /** True when the URL targets this deployment's auth-gated
   *  `/api/attachments/<id>/download` endpoint (callers should bypass disk
   *  caching so revocations take effect immediately). */
  isPrivateApiDownload: boolean;
}

export function resolveAttachmentUrlWithBase(
  rawUrl: string | null | undefined,
  baseUrl: string,
): string | null {
  if (!rawUrl) return null;
  if (!rawUrl.startsWith("/")) return rawUrl;
  const trimmedBaseUrl = baseUrl.replace(/\/+$/, "");
  return `${trimmedBaseUrl}${rawUrl}`;
}

export function resolveAttachmentUrl(
  rawUrl: string | null | undefined,
): string | null {
  return resolveAttachmentUrlWithBase(rawUrl, API_URL);
}

function isOwnOriginUrl(
  rawUrl: string,
  ownBases: readonly (string | null | undefined)[],
): boolean {
  if (rawUrl.startsWith("/") && !rawUrl.startsWith("//")) return true;
  try {
    const parsed = new URL(rawUrl);
    if (parsed.username || parsed.password) return false;
    return ownBases.some((base) => {
      if (!base) return false;
      try {
        return new URL(base).origin === parsed.origin;
      } catch {
        return false;
      }
    });
  } catch {
    return false;
  }
}

/**
 * Returns the attachment UUID when `rawUrl` points to THIS deployment's
 * auth-gated `/api/attachments/<id>/download` endpoint (site-relative or on
 * `apiBase` / `webBase`); returns `null` for signed CDN/S3 URLs, capability
 * `/signed-download` URLs, external links, or foreign origins.
 */
export function extractOwnApiAttachmentDownloadIdWithBases(
  rawUrl: string | null | undefined,
  apiBase: string,
  webBase?: string,
): string | null {
  if (!rawUrl) return null;
  const id = attachmentIdFromDownloadURL(rawUrl);
  if (!id) return null;
  if (!isOwnOriginUrl(rawUrl, [apiBase, webBase])) return null;
  return id;
}

export function extractOwnApiAttachmentDownloadId(
  rawUrl: string | null | undefined,
): string | null {
  return extractOwnApiAttachmentDownloadIdWithBases(rawUrl, API_URL, WEB_URL);
}

/**
 * Build the image source for an attachment URI. Only own-origin
 * `/api/attachments/<id>/download` URLs get normalized to `apiBase` with the
 * app's Bearer token and `cache: "reload"`; CloudFront/S3/external/file://
 * URIs pass through untouched so credentials never leave the API origin.
 */
export function buildAttachmentImageSourceWithBase(
  resolvedUrl: string,
  token: string | null,
  apiBase: string,
  webBase?: string,
): AttachmentImageSourceResult {
  const id = extractOwnApiAttachmentDownloadIdWithBases(
    resolvedUrl,
    apiBase,
    webBase,
  );
  if (!id) {
    return {
      source: { uri: resolvedUrl },
      isPrivateApiDownload: false,
    };
  }
  const apiDownloadUrl =
    resolveAttachmentUrlWithBase(`/api/attachments/${id}/download`, apiBase) ??
    resolvedUrl;
  if (!token) {
    return {
      source: { uri: apiDownloadUrl, cache: "reload" },
      isPrivateApiDownload: true,
    };
  }
  return {
    source: {
      uri: apiDownloadUrl,
      headers: { Authorization: `Bearer ${token}` },
      cache: "reload",
    },
    isPrivateApiDownload: true,
  };
}

export function buildAttachmentImageSource(
  resolvedUrl: string,
  token: string | null,
): AttachmentImageSourceResult {
  return buildAttachmentImageSourceWithBase(resolvedUrl, token, API_URL, WEB_URL);
}

/**
 * Resolve a URL suitable for handing to `Linking.openURL` (system browser,
 * which carries no app Bearer token):
 *
 *   - Already-signed / external URLs (ordinary chat on CloudFront, regular
 *     web links) resolve immediately with zero extra network requests.
 *   - Own-origin `/api/attachments/<id>/download` URLs exchange the attachment
 *     id via `fetchDownloadMetadata` for a fresh short-lived, revocable
 *     capability link (or signed download URL) on every tap, so expired links
 *     re-mint cleanly and revoked access fails closed instead of opening a
 *     401 page.
 */
export async function resolveOpenableAttachmentUrl(
  rawUrl: string | null | undefined,
  opts: {
    attachmentId?: string;
    fetchDownloadMetadata: (id: string) => Promise<AttachmentDownloadMetadata>;
    apiBase?: string;
    webBase?: string;
  },
): Promise<string | null> {
  const apiBase = opts.apiBase ?? API_URL;
  const webBase = opts.webBase ?? WEB_URL;
  if (!rawUrl) return null;

  const apiAttachmentId = extractOwnApiAttachmentDownloadIdWithBases(
    rawUrl,
    apiBase,
    webBase,
  );
  if (!apiAttachmentId) {
    return resolveAttachmentUrlWithBase(rawUrl, apiBase);
  }

  const fresh = await opts.fetchDownloadMetadata(
    opts.attachmentId || apiAttachmentId,
  );
  const next = fresh.download_url || fresh.attachment_download_url;
  if (!next) return null;
  // Never hand an unauthenticated `/api/attachments/<id>/download` path to
  // the system browser — it would 401 without the app's Bearer token.
  if (extractOwnApiAttachmentDownloadIdWithBases(next, apiBase, webBase)) {
    return null;
  }
  return resolveAttachmentUrlWithBase(next, apiBase);
}
