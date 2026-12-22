import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { isIssueUuid } from "@multica/core/issues/canonical-id";
import { flattenIssueBuckets, issueKeys, issueListOptions, issueTasksOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { useCurrentMember } from "@multica/core/permissions";
import { useParams } from "react-router-dom";
import { useLayoutEffect, useRef, type ReactNode } from "react";
import { useDefaultLayout, usePanelRef } from "react-resizable-panels";
import { ResizablePanelGroup, ResizablePanel, ResizableHandle } from "@multica/ui/components/ui/resizable";
import { useCanonicalIssue } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useT } from "@multica/views/i18n";
import { useActiveTabIdentity } from "@/stores/tab-store";
import { PagePreview } from "@/components/page-preview/page-preview";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { X } from "@multica/ui/icons";
import { IssuePageAnnotations } from "@/components/page-preview/issue-page-annotations";
import { useIssueBrowserStore } from "@/stores/issue-browser-store";
import { IssueDetailRoute } from "@multica/views/issues/components";

export function IssueDetailPage({ onDelete }: { onDelete?: () => void }) {
  // React Router hands `name` over decoded; on the plain issue route it is
  // undefined.
  const { id, name } = useParams<{ id: string; name?: string }>();

  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { role } = useCurrentMember(wsId);
  useEffect(() => {
    // Overlap a cold UUID detail read with the two requests needed for a
    // comment landing. Only speculate on a member's own workspace list.
    // Unknown links, guests and identifiers use the normal resolution path.
    if (!wsId || !role || role === "guest" || !id || !isIssueUuid(id)) return;
    if (qc.getQueryData(issueKeys.detail(wsId, id))) return;
    const issues = qc.getQueryData(issueListOptions(wsId).queryKey);
    if (!issues || !flattenIssueBuckets(issues).some((row) => row.id === id)) return;
    void qc.prefetchQuery(issueTimelineOptions(id));
    void qc.prefetchQuery(issueTasksOptions(id));
  }, [qc, wsId, role, id]);

  if (!id) return null;
  return <IssueBrowserFrame routeId={id}>{(onOpenBrowser) => <IssueDetailRoute routeId={id} onDelete={onDelete} deliverable={name} onOpenBrowser={onOpenBrowser} />}</IssueBrowserFrame>;
}

export function IssueBrowserFrame({ routeId, children }: {
  routeId: string;
  children: (onOpenBrowser: (() => void) | undefined) => ReactNode;
}) {
  const wsId = useWorkspaceId();
  const { canonicalId } = useCanonicalIssue(wsId, routeId);
  const { tabId } = useActiveTabIdentity();
  const { t } = useT("layout");
  const annotationKey = canonicalId ? `issue:${canonicalId}` : null;
  const browserKey = canonicalId && tabId ? `${tabId}:${canonicalId}` : null;
  const browserOpen = useIssueBrowserStore((s) => browserKey ? !!s.open[browserKey] : false);
  const setBrowserOpen = useIssueBrowserStore((s) => s.setOpen);
  const browserRef = usePanelRef();
  const { defaultLayout, onLayoutChanged } = useDefaultLayout({
    id: `issue-browser:${browserKey ?? routeId}`,
    panelIds: ["browser", "issue"],
  });
  const savedHeight = useRef(defaultLayout?.browser ?? 45);
  const layoutKey = useRef(browserKey);
  if (layoutKey.current !== browserKey) {
    layoutKey.current = browserKey;
    savedHeight.current = defaultLayout?.browser ?? 45;
  }
  useLayoutEffect(() => {
    browserRef.current?.resize(browserOpen ? `${savedHeight.current}%` : "0%");
  }, [browserOpen, browserKey, browserRef]);
  const closeBrowser = () => {
    if (browserKey) setBrowserOpen(browserKey, false);
  };

  // Render errors bubble to the root route errorElement (DesktopRouteErrorPage),
  // which contains the crash inside the tab content pane. No page-level boundary
  // here — a whole-page wrapper duplicates the route-level error UI.
  return (
    <ResizablePanelGroup orientation="vertical" className="min-h-0" defaultLayout={defaultLayout}
      onLayoutChanged={(layout) => { if (browserOpen && layout.browser > 0) { savedHeight.current = layout.browser; onLayoutChanged(layout); } }}>
      <ResizablePanel id="browser" panelRef={browserRef} defaultSize={browserOpen ? "45%" : "0%"}
        collapsible collapsedSize="0%" minSize="20%" maxSize="70%"
        onResize={(size, _id, previous) => {
          if (size.asPercentage === 0 && previous && browserOpen && browserKey) setBrowserOpen(browserKey, false);
        }}>
        {browserOpen && <div className="flex h-full min-h-0 flex-col overflow-hidden border-b">
          <div className="flex justify-end px-2">
            <IconButton label={t(($) => $.preview.close_browser)} onClick={closeBrowser}><X /></IconButton>
          </div>
          {canonicalId && annotationKey && <PagePreview key={annotationKey} tabId={annotationKey} issueId={canonicalId} />}
        </div>}
      </ResizablePanel>
      <ResizableHandle disabled={!browserOpen} className="z-20" />
      <ResizablePanel id="issue" minSize="30%">
        {annotationKey && canonicalId ? <IssuePageAnnotations issueId={canonicalId} annotationKey={annotationKey}>
          {children(() => { if (browserKey) setBrowserOpen(browserKey, true); })}
        </IssuePageAnnotations> : children(undefined)}
      </ResizablePanel>
    </ResizablePanelGroup>
  );
}
