"use client";

/**
 * AttachmentPreviewPage — any attachment on a page of its own.
 *
 * Destination for "Open in new tab" in the attachment viewer, for every kind
 * the viewer shows. It renders the viewer's own top bar and stage
 * (`AttachmentPreviewStandalone`) so a file looks and behaves the same in both
 * places — the HTML viewport switch, a table's sorting, a log's line wrapping
 * — just with the whole tab to itself.
 *
 * The attachment record is loaded by id: the URL carries nothing else but the
 * display name (`?name=`), which titles the tab until the record lands.
 *
 * HTML keeps the viewer's security posture: iframe sandbox "allow-scripts"
 * only — no allow-same-origin, no allow-top-navigation — so the document runs
 * in an opaque origin and cannot reach cookies, localStorage, parent, or
 * top-level navigation. Here the iframe also reports its scroll position so a
 * desktop tab switch puts the reader back where they were.
 *
 * The route is workspace-scoped (`/{slug}/attachments/{id}/preview`) for
 * tenancy isolation; the attachment endpoints themselves are auth-checked, so
 * the slug is purely a URL contract.
 *
 * An HTML file opens at the `loc` the viewer handed over (its address bar,
 * MUL-7737). On desktop the address the reader left is kept in the tab's
 * view state, so a tab switch comes back to the same screen.
 */

import { useCallback, useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowLeft,
  FileQuestion,
  Loader2,
  Lock,
  RefreshCw,
} from "@multica/ui/icons";
import { ApiError, api } from "@multica/core/api";
import { issueRouteRef, paths, useWorkspaceSlug } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { getPreviewKind } from "../editor/utils/preview";
import { useT } from "../i18n";
import { useBackOrReplace } from "../navigation";
import { useRestoredViewState, useViewStateWriter } from "../platform";
import { useIsStandalonePwa } from "../platform/standalone";
import {
  AttachmentPreviewStandalone,
  type HtmlFrameRenderer,
} from "../editor/attachment-preview-modal";
import type { HtmlPreviewLocation } from "../editor/hooks/use-html-preview-location";
import { normalizeHtmlPreviewAddress } from "../editor/utils/iframe-location-bridge";
import { useHtmlPreviewScrollRestore } from "./use-html-preview-scroll-restore";

/** View-state key the page keeps an HTML file's address under. */
export const HTML_PREVIEW_ADDRESS_KEY = "html-preview-address";

interface AttachmentPreviewPageProps {
  attachmentId: string;
  /** Optional display name. Titles the tab until the record has loaded. */
  filename?: string;
  /** Query and fragment an HTML file opens at (the route's `loc`). */
  initialAddress?: string;
}

export function AttachmentPreviewPage({
  attachmentId,
  filename,
  initialAddress,
}: AttachmentPreviewPageProps) {
  const { t } = useT("editor");
  const query = useQuery({
    queryKey: ["attachment-preview-page", attachmentId] as const,
    queryFn: () => api.getAttachment(attachmentId),
    // Images authenticate once per page open; loaded streams stay stable.
    staleTime: Infinity,
    refetchOnMount: (query) =>
      query.state.data && getPreviewKind(
        query.state.data.content_type, query.state.data.filename,
      ) === "image" ? "always" : false,
    refetchOnWindowFocus: false,
    retry: false,
  });
  const attachment = query.data?.id === attachmentId ? query.data : null;
  const isImage = attachment &&
    getPreviewKind(attachment.content_type, attachment.filename) === "image";
  const imagePending = isImage && query.fetchStatus !== "idle";

  // Web shows this in the browser tab; on desktop it refines the window title
  // when the URL carries no `?name=` filename.
  const title = attachment?.filename || filename;
  useEffect(() => {
    if (title) document.title = title;
  }, [title]);

  // An installed PWA has no browser back button, so the page brings its own.
  // It returns to wherever the reader came from; a cold open (shared link,
  // fresh launch) has no history, and lands on the attachment's issue instead.
  const standalonePwa = useIsStandalonePwa();
  const slug = useWorkspaceSlug();
  const backOrReplace = useBackOrReplace();
  const issueId = attachment?.issue_id;
  const leave = useCallback(() => {
    if (!slug) return;
    const workspace = paths.workspace(slug);
    backOrReplace(
      issueId ? workspace.issueDetail(issueRouteRef({ id: issueId, identifier: null })) : workspace.issues(),
    );
  }, [slug, issueId, backOrReplace]);

  const restoredAddress = useRestoredViewState(HTML_PREVIEW_ADDRESS_KEY);
  const writeViewState = useViewStateWriter();
  const keepAddress = useCallback(
    (address: string) => writeViewState(HTML_PREVIEW_ADDRESS_KEY, address),
    [writeViewState],
  );

  if (attachment && !(isImage && (imagePending || query.isError))) {
    return (
      <AttachmentPreviewStandalone
        attachment={attachment}
        currentImageMetadata={isImage ? attachment : undefined}
        renderHtmlFrame={renderPageHtmlFrame}
        initialHtmlAddress={normalizeHtmlPreviewAddress(
          restoredAddress ?? initialAddress ?? "",
        )}
        onHtmlAddressChange={keepAddress}
        onBack={standalonePwa && slug ? leave : undefined}
      />
    );
  }

  if (query.isPending || imagePending) {
    return (
      <div
        data-slot="attachment-preview-standalone"
        className="dark flex h-full w-full items-center justify-center gap-2 bg-black/95 px-4 pt-[var(--pwa-top-inset,env(safe-area-inset-top))] text-body text-muted-foreground"
      >
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
        {t(($) => $.attachment.preview_loading)}
      </div>
    );
  }

  const errorKind = classifyPreviewError(query.error);

  return (
    <div
      data-slot="attachment-preview-standalone"
      className="dark flex h-full w-full items-center justify-center bg-black/95 px-4 pt-[var(--pwa-top-inset,env(safe-area-inset-top))] text-body text-muted-foreground"
    >
      <AttachmentPreviewErrorCard
        kind={errorKind}
        filename={title}
        retrying={query.isFetching}
        onRetry={errorKind === "load_failed" ? () => void query.refetch() : undefined}
        onBack={slug ? leave : undefined}
      />
    </div>
  );
}

type AttachmentPreviewErrorKind = "forbidden" | "not_found" | "load_failed";

function classifyPreviewError(error: unknown): AttachmentPreviewErrorKind {
  if (error instanceof ApiError) {
    if (error.status === 401 || error.status === 403) return "forbidden";
    if (error.status === 404) return "not_found";
  }
  return "load_failed";
}

function AttachmentPreviewErrorCard({
  kind,
  filename,
  retrying,
  onRetry,
  onBack,
}: {
  kind: AttachmentPreviewErrorKind;
  filename?: string;
  retrying: boolean;
  onRetry?: () => void;
  onBack?: () => void;
}) {
  const { t } = useT("editor");
  const config =
    kind === "forbidden"
      ? {
          icon: Lock,
          badgeClass: "bg-warning-soft text-warning",
          title: t(($) => $.attachment.preview_forbidden_title),
          description: t(($) => $.attachment.preview_forbidden_description),
        }
      : kind === "not_found"
        ? {
            icon: FileQuestion,
            badgeClass: "bg-muted text-muted-foreground",
            title: t(($) => $.attachment.preview_not_found_title),
            description: t(($) => $.attachment.preview_not_found_description),
          }
        : {
            icon: AlertTriangle,
            badgeClass: "bg-destructive-soft text-destructive",
            title: t(($) => $.attachment.preview_failed),
            description: t(($) => $.attachment.preview_failed_description),
          };
  const Icon = config.icon;

  return (
    <div
      role="alert"
      data-testid="attachment-preview-page-error"
      data-preview-error-kind={kind}
      className="flex w-full max-w-md flex-col items-center rounded-xl border border-border bg-surface px-6 py-7 text-center shadow-lg"
    >
      <div
        className={cn(
          "mb-3.5 flex size-10 items-center justify-center rounded-full",
          config.badgeClass,
        )}
      >
        <Icon className="size-5" aria-hidden />
      </div>
      <h1 className="text-base font-semibold text-foreground">{config.title}</h1>
      {filename && (
        <p
          className="mt-1 max-w-full truncate text-caption text-muted-foreground"
          title={filename}
        >
          {filename}
        </p>
      )}
      <p className="mt-2 text-body text-muted-foreground">{config.description}</p>
      {(onRetry || onBack) && (
        <div className="mt-5 flex flex-wrap items-center justify-center gap-2">
          {onRetry && (
            <Button
              type="button"
              size="sm"
              onClick={onRetry}
              disabled={retrying}
            >
              <RefreshCw
                className={cn(
                  "size-3.5",
                  retrying && "animate-spin motion-reduce:animate-none",
                )}
                aria-hidden
              />
              {t(($) => $.attachment.preview_retry)}
            </Button>
          )}
          {onBack && (
            <Button
              type="button"
              variant={onRetry ? "outline" : "default"}
              size="sm"
              onClick={onBack}
            >
              <ArrowLeft className="size-3.5" aria-hidden />
              {t(($) => $.attachment.back)}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

// Scroll-position restoration across desktop tab switches (multica-ai#6405).
// No-op on web (no desktop adapter). The iframe is keyed on contentKey so a
// content change (re-upload) structurally remounts a fresh document; the
// hook reports y=0 with the new key until that document scrolls, and
// messages from the previous document are dropped by token.
function PageHtmlFrame({
  html,
  title,
  location,
}: {
  html: string;
  title: string;
  location: HtmlPreviewLocation;
}) {
  const { contentKey, buildSrcDoc, iframeRef, onLoad } =
    useHtmlPreviewScrollRestore(html);
  const { frameRef } = location;
  const setFrame = useCallback(
    (el: HTMLIFrameElement | null) => {
      iframeRef(el);
      frameRef(el);
    },
    [iframeRef, frameRef],
  );
  return (
    <iframe
      key={`${contentKey}:${location.frameKey}`}
      ref={setFrame}
      onLoad={onLoad}
      srcDoc={location.withAddress(buildSrcDoc(html))}
      sandbox="allow-scripts"
      title={title}
      className="h-full w-full border-0 bg-background"
    />
  );
}

const renderPageHtmlFrame: HtmlFrameRenderer = (props) => (
  <PageHtmlFrame {...props} />
);
