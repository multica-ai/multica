"use client";

import { useCallback, useEffect, useRef } from "react";
import { recordCanonicalPathRewrite } from "@multica/core/desktop-handoff";
import { useCanonicalIssue } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { isPageShortcutEvent } from "../../common/page-shortcut";
import { hasFullscreenPreview } from "../../editor/preview-dock";
import { useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { useIssuePeekId } from "../surface/peek-context";
import { IssueDetail, IssueDetailSkeleton, IssueNotFound, IssueLoadError } from "./issue-detail";
import { IssuePeekHost } from "./issue-peek";

interface IssueDetailRouteProps {
  /**
   * Raw `/{ws}/issues/{segment}` parameter. Either a UUID (older links, and
   * anything the app itself linked before the issue row was in hand) or a
   * human-readable identifier such as `MUL-123`.
   */
  routeId: string;
  onDelete?: () => void;
  /**
   * The decoded file name of a `/{ws}/issues/{segment}/deliverables/{name}`
   * link: open the newest version of that deliverable.
   */
  deliverable?: string;
}

/**
 * Rewrite `/{ws}/issues/{uuid}` to `/{ws}/issues/{identifier}` once the issue
 * is known, so the address bar and any copied URL read as `MUL-123`.
 *
 * A replace, not a push: the UUID URL is the same page, and a history entry
 * for it would make Back bounce the user between two spellings of one issue.
 */
export function useCanonicalIssueUrl(
  routeId: string,
  identifier: string | undefined,
  hash = "",
  deliverable?: string,
) {
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  // A deliverable link keeps its `/deliverables/{name}` tail: dropping it
  // would turn the address into a plain issue link while the file is open.
  const fromRef = issueRouteRef({ id: routeId, identifier: null });
  const canonicalRef = identifier ? issueRouteRef({ id: routeId, identifier }) : null;
  const fromPathname = deliverable
    ? paths.issueDeliverable(fromRef, deliverable)
    : paths.issueDetail(fromRef);
  const canonicalPathname = canonicalRef
    ? deliverable
      ? paths.issueDeliverable(canonicalRef, deliverable)
      : paths.issueDetail(canonicalRef)
    : null;
  const canonicalHref = canonicalPathname ? `${canonicalPathname}${hash}` : null;
  // `useWorkspacePaths()` and the navigation adapter are both rebuilt on
  // render, so this ref — not the dependency array — is what guarantees the
  // replace runs once per target instead of on every commit.
  const replacedRef = useRef<string | null>(null);

  useEffect(() => {
    if (!canonicalHref || !canonicalPathname || routeId === identifier) return;
    if (replacedRef.current === canonicalHref) return;
    replacedRef.current = canonicalHref;
    recordCanonicalPathRewrite(fromPathname, canonicalPathname);
    navigation.replace(canonicalHref);
  }, [canonicalHref, canonicalPathname, fromPathname, identifier, routeId, navigation]);
}

export function parseCommentHighlightHash(hash: string): string | undefined {
  const match = /^#comment-([A-Za-z0-9_-]+)$/.exec(hash);
  return match?.[1];
}

/** `#app-request-<id>`: an app's confirmation request on the issue, as a notification links it. */
export function parseAppRequestHighlightHash(hash: string): string | undefined {
  const match = /^#app-request-([A-Za-z0-9_-]+)$/.exec(hash);
  return match?.[1];
}

function useHighlightHash(): { hash: string; commentId?: string; appRequestId?: string } {
  const { hash } = useNavigation();

  return { hash, commentId: parseCommentHighlightHash(hash), appRequestId: parseAppRequestHighlightHash(hash) };
}

/** Only the full page owns these keys, and a preview over it takes precedence. */
function IssuePageShortcuts({ path }: { path: string }) {
  const { pathname, replace } = useNavigation();
  const peekId = useIssuePeekId();
  useEffect(() => {
    if (peekId || pathname !== path) return;
    const onKeyDown = (event: KeyboardEvent) => {
      const key = event.key.toLowerCase();
      if (key !== "j" && key !== "k") return;
      if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
      if (!isPageShortcutEvent(event) || hasFullscreenPreview()) return;
      const { pageOrder } = useActiveIssueViewStore.getState();
      if (!pageOrder || pageOrder.paths[pageOrder.index] !== path) return;
      const index = pageOrder.index + (key === "j" ? 1 : -1);
      const target = pageOrder.paths[index];
      if (!target) return;
      event.preventDefault();
      // Keep Back one step away from the originating view.
      useActiveIssueViewStore.setState({ pageOrder: { ...pageOrder, index } });
      replace(target);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [path, pathname, peekId, replace]);
  return null;
}

/**
 * Route-level wrapper around `IssueDetail` for `/{ws}/issues/{id}`.
 *
 * Two jobs the panel-embedded `IssueDetail` must not do:
 *  - resolve an identifier segment to the issue's UUID before rendering, so
 *    every cache key below stays UUID-keyed and realtime updates land (see
 *    `useCanonicalIssue`);
 *  - rewrite the address bar to the canonical identifier URL. That belongs to
 *    the route and only the route — the inbox renders `IssueDetail` in a side
 *    panel, where replacing the URL would navigate the user out of the inbox.
 */
export function IssueDetailRoute({ routeId, onDelete, deliverable }: IssueDetailRouteProps) {
  const wsId = useWorkspaceId();
  const {
    canonicalId, issue, isResolving, notFound, loadFailed, isRetrying, retry,
  } = useCanonicalIssue(wsId, routeId);
  const highlight = useHighlightHash();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const { t } = useT("issues");

  useCanonicalIssueUrl(routeId, issue?.identifier, highlight.hash, deliverable);
  // A UUID or differently-cased address is about to be rewritten, which mounts
  // a new page (a new route segment on web). Landing here would scroll a page
  // that is about to go, and record the landing as done for the next one.
  const landsHere = routeId === issue?.identifier;

  // Once the link has opened its file and the viewer has closed (or the file
  // is missing), the address becomes the plain issue page. A replace: Back
  // should leave the issue, not re-open the file.
  const issueRef = issueRouteRef({ id: routeId, identifier: issue?.identifier });
  const latestNav = useRef({ paths, navigation });
  latestNav.current = { paths, navigation };
  const onDeliverableLinkDone = useCallback(() => {
    const { paths, navigation } = latestNav.current;
    navigation.replace(paths.issueDetail(issueRef));
  }, [issueRef]);

  if (loadFailed) {
    return <IssueLoadError showBackLink={!onDelete} onRetry={retry} isRetrying={isRetrying} />;
  }

  if (isResolving || (!issue && !notFound)) {
    return (
      <IssueDetailSkeleton />
    );
  }

  // Render not-found here rather than handing the unresolved segment down.
  // `IssueDetail` would mount a second observer on the query that just failed,
  // refetch it, and restart this component's resolve/remount cycle — an
  // unbounded request loop that never settles. See `CanonicalIssue.notFound`.
  if (notFound || !canonicalId) return <IssueNotFound showBackLink={!onDelete} />;

  // The page hosts a docked side preview so Shift+Click on an issue mention in
  // the description or comments opens it beside the page. Keyed so moving to
  // another issue closes the preview.
  return (
    <IssuePeekHost
      key={canonicalId}
      scopeLabel={t(($) => $.peek.issue_scope)}
      highlightStepMention
    >
      <IssuePageShortcuts path={paths.issueDetail(issueRef)} />
      <IssueDetail
        issueId={canonicalId}
        onDelete={onDelete}
        highlightCommentId={landsHere ? highlight.commentId : undefined}
        highlightAppRequestId={landsHere ? highlight.appRequestId : undefined}
        openDeliverable={deliverable}
        onDeliverableLinkDone={deliverable ? onDeliverableLinkDone : undefined}
      />
    </IssuePeekHost>
  );
}
