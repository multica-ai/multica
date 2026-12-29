/**
 * Block-level image with real aspect ratio + tap-to-lightbox.
 *
 *   - Aspect ratio detection uses RN's `Image.getSize` (cross-platform,
 *     network-friendly). While dimensions resolve we lay out at 16:9 as
 *     a placeholder — same width-100% so the surrounding flow is stable
 *     and only the height shifts once the real ratio lands.
 *   - Rendering uses `expo-image` for on-disk caching + smooth fade-in
 *     transition.
 *   - Tap dispatches into the global LightboxProvider for fullscreen
 *     viewing with pinch-zoom + swipe-down-to-dismiss.
 *
 * URI resolution: markdown content authored in Multica stores image
 * references using the internal `mc://file/<id>` scheme rather than
 * baking signed HTTPS URLs into the content (signed URLs expire). iOS
 * doesn't understand `mc://`, so we look the URI up in the supplied
 * `attachments` list and swap it for the matching `download_url` before
 * passing to any image API. Unmatched URIs fall through unchanged —
 * external https links and well-known schemes load directly; an
 * unknown reference fails the getSize callback and we fall back to a
 * 16:9 placeholder slot.
 *
 * Cancellation: a content re-render that swaps the URI must not let the
 * previous getSize callback overwrite state — guard with a `cancelled`
 * flag in the cleanup path.
 */
import { useEffect, useMemo, useState } from "react";
import { Image as RNImage, Pressable, View } from "react-native";
import { Image as ExpoImage } from "expo-image";
import type { Attachment } from "@multica/core/types";
import { matchAttachmentByURL } from "@multica/core/attachments/image-sequence";
import { getApiToken, subscribeApiToken } from "@/data/auth-token";
import {
  buildAttachmentImageSource,
  resolveAttachmentUrl,
} from "@/lib/attachment-url";
import { useLightbox } from "./lightbox-provider";
import { useImageSequence } from "./image-sequence";

interface Props {
  uri: string;
  alt?: string;
  attachments?: Attachment[];
}

export function MarkdownImage({ uri, attachments }: Props) {
  const { open } = useLightbox();
  const sequence = useImageSequence();
  const [token, setToken] = useState<string | null>(getApiToken());

  useEffect(() => {
    setToken(getApiToken());
    return subscribeApiToken(() => setToken(getApiToken()));
  }, []);

  const match = useMemo(
    () => matchAttachmentByURL(uri, attachments),
    [uri, attachments],
  );
  const metadataAspect =
    match?.width && match?.height && match.width > 0 && match.height > 0
      ? match.width / match.height
      : null;

  const [aspect, setAspect] = useState<number | null>(metadataAspect);

  const resolvedUri = useMemo(() => {
    // mc://file/<id> → look up the matching attachment's loadable URL.
    // No match (external link, html https URL, or unresolved mc://) falls
    // through to the original uri.
    //
    // `matchAttachmentByURL` + this URL pick are the ones the shared sequence
    // builder uses, so the URI a tap reports is byte-identical to the one
    // `ImageSequenceProvider` put in the array — otherwise the lightbox could
    // not find its position and would silently drop back to a single image.
    const candidate: string | null | undefined = match
      ? match.download_url || match.markdown_url || match.url
      : uri;
    // The backend may return a server-relative `download_url` (e.g.
    // `/api/attachments/{id}/download`) for project-chat attachments or
    // non-CloudFront deployments — see MUL-2976. RN's image loader has no
    // document origin to resolve against, so prepend `EXPO_PUBLIC_API_URL`
    // for server-relative paths and let absolute URLs / external links pass
    // through unchanged.
    return resolveAttachmentUrl(candidate) ?? uri;
  }, [uri, match]);

  const { source, isPrivateApiDownload } = useMemo(
    () => buildAttachmentImageSource(resolvedUri, token),
    [resolvedUri, token],
  );

  useEffect(() => {
    if (metadataAspect) {
      setAspect(metadataAspect);
      return;
    }
    let cancelled = false;
    const onSuccess = (w: number, h: number) => {
      if (cancelled || !w || !h) return;
      setAspect(w / h);
    };
    const onFailure = () => {
      // Network failure / decode failure / 404 / unknown URI scheme
      // (e.g. unresolved mc://) — keep the 16:9 fallback so the slot
      // still shows the muted background instead of collapsing.
      if (!cancelled) setAspect(16 / 9);
    };
    if (source.headers && typeof RNImage.getSizeWithHeaders === "function") {
      RNImage.getSizeWithHeaders(
        source.uri,
        source.headers,
        onSuccess,
        onFailure,
      );
    } else if (!isPrivateApiDownload) {
      RNImage.getSize(source.uri, onSuccess, onFailure);
    }
    return () => {
      cancelled = true;
    };
  }, [source.uri, source.headers, isPrivateApiDownload, metadataAspect]);

  return (
    <Pressable onPress={() => open(resolvedUri, sequence)}>
      <View className="rounded-lg overflow-hidden bg-muted">
        <ExpoImage
          source={source}
          cachePolicy={isPrivateApiDownload ? "none" : undefined}
          onLoad={(e) => {
            const w = e.source?.width;
            const h = e.source?.height;
            if (w && h && w > 0 && h > 0) setAspect(w / h);
          }}
          style={{ width: "100%", aspectRatio: aspect ?? 16 / 9 }}
          contentFit="contain"
          transition={150}
        />
      </View>
    </Pressable>
  );
}
