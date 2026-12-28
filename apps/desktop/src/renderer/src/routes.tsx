import { lazy, useLayoutEffect } from "react";
import { createMemoryRouter, Outlet, useLocation } from "react-router-dom";
import type { RouteObject } from "react-router-dom";
import { CreateIssueTab } from "./components/create-issue-tab";
import { WorkspaceRouteLayout } from "./components/workspace-route-layout";
import { DesktopRouteErrorPage } from "./components/route-error-page";
import { IssueViewUrlSync } from "./platform/issue-view-tabs";
import { useRenderedRouteStore } from "./stores/rendered-route-store";
// Static on purpose: the shell (tab titles, inbox panel, search, create-issue
// modal) already imports this barrel, so a lazy import would not split it.
import { IssuesPage } from "@multica/views/issues/components";
// Static too: the page is a thin wrapper over IssueDetailRoute from the same
// barrel, so a lazy import splits nothing. It would still suspend the first
// render, and React holds the content for 300ms after a Suspense fallback
// shows, which delayed opening an issue on launch by ~140ms (MUL-11039).
import { IssueDetailPage } from "./pages/issue-detail-page";

const DocsHomePage = lazy(() => import("@multica/views/docs").then((m) => ({ default: m.DocsHomePage })));
const DocRoute = lazy(() => import("./pages/doc-pages").then((m) => ({ default: m.DocRoute })));
const DocHistoryRoute = lazy(() => import("./pages/doc-pages").then((m) => ({ default: m.DocHistoryRoute })));
const DocFolderRoute = lazy(() => import("./pages/doc-pages").then((m) => ({ default: m.DocFolderRoute })));
const ProjectDetailPage = lazy(() => import("./pages/project-detail-page").then((m) => ({ default: m.ProjectDetailPage })));
const AutopilotDetailPage = lazy(() => import("./pages/autopilot-detail-page").then((m) => ({ default: m.AutopilotDetailPage })));
const SkillDetailPage = lazy(() => import("./pages/skill-detail-page").then((m) => ({ default: m.SkillDetailPage })));
const AppDetailPage = lazy(() => import("./pages/app-detail-page").then((m) => ({ default: m.AppDetailPage })));
const AgentDetailPage = lazy(() => import("./pages/agent-detail-page").then((m) => ({ default: m.AgentDetailPage })));
const AiBuilderSessionPage = lazy(() => import("./pages/ai-builder-session-page").then((m) => ({ default: m.AiBuilderSessionPage })));
const MemberDetailPage = lazy(() => import("./pages/member-detail-page").then((m) => ({ default: m.MemberDetailPage })));
const RuntimeDetailPage = lazy(() => import("./pages/runtime-detail-page").then((m) => ({ default: m.RuntimeDetailPage })));
const RuntimeSettingsPage = lazy(() => import("./pages/runtime-detail-page").then((m) => ({ default: m.RuntimeSettingsPage })));
const AttachmentPreviewRoute = lazy(() => import("./pages/attachment-preview-page").then((m) => ({ default: m.AttachmentPreviewRoute })));
const ProjectsPage = lazy(() => import("@multica/views/projects/components").then((m) => ({ default: m.ProjectsPage })));
const DashboardPage = lazy(() => import("@multica/views/dashboard").then((m) => ({ default: m.DashboardPage })));
const AutopilotsPage = lazy(() => import("@multica/views/autopilots/components").then((m) => ({ default: m.AutopilotsPage })));
const MyIssuesPage = lazy(() => import("@multica/views/my-issues").then((m) => ({ default: m.MyIssuesPage })));
const SkillsPage = lazy(() => import("@multica/views/skills").then((m) => ({ default: m.SkillsPage })));
const AppsPage = lazy(() => import("@multica/views/apps").then((m) => ({ default: m.AppsPage })));
const DesktopRuntimesPage = lazy(() => import("./components/desktop-runtimes-page").then((m) => ({ default: m.DesktopRuntimesPage })));
const DesktopAgentsPage = lazy(() => import("./components/desktop-agents-page").then((m) => ({ default: m.DesktopAgentsPage })));
const ManualCreateAgentPage = lazy(() => import("@multica/views/agents").then((m) => ({ default: m.ManualCreateAgentPage })));
const DesktopChooseRuntimePage = lazy(() => import("./components/desktop-choose-runtime-page").then((m) => ({ default: m.DesktopChooseRuntimePage })));
const AgentCreatedPage = lazy(() => import("./pages/agent-created-page").then((m) => ({ default: m.AgentCreatedPage })));
const SquadsPage = lazy(() => import("@multica/views/squads/components").then((m) => ({ default: m.SquadsPage })));
const SquadDetailPageView = lazy(() => import("@multica/views/squads/components").then((m) => ({ default: m.SquadDetailPage })));
const WarTablePage = lazy(() => import("@multica/views/intents").then((m) => ({ default: m.WarTablePage })));
const IntentDetailPage = lazy(() => import("@multica/views/intents").then((m) => ({ default: m.IntentDetailPage })));
const AllViewsPage = lazy(() => import("@multica/views/issue-views").then((m) => ({ default: m.AllViewsPage })));
const InboxPage = lazy(() => import("@multica/views/inbox").then((m) => ({ default: m.InboxPage })));
const ChatPage = lazy(() => import("@multica/views/chat").then((m) => ({ default: m.ChatPage })));
const DesktopSettingsRoute = lazy(() => import("./pages/settings-page").then((m) => ({ default: m.DesktopSettingsRoute })));

const WORKSPACE_VIEW_SCOPE = { scope_type: "workspace" } as const;
const MY_VIEW_SCOPE = { scope_type: "my" } as const;

/**
 * Publishes the committed pathname. A layout effect, so the shell's update
 * lands in the same frame as the page it describes.
 */
function RenderedPathnameSync() {
  const { pathname } = useLocation();
  const setPathname = useRenderedRouteStore((s) => s.setPathname);
  useLayoutEffect(() => {
    setPathname(pathname);
  }, [pathname, setPathname]);
  return null;
}

function PageShell() {
  return (
    <>
      <RenderedPathnameSync />
      <Outlet />
    </>
  );
}

/**
 * Route definitions shared by all tabs.
 *
 * Every tab path is workspace-scoped: `/{slug}/{route}/...`. Pre-workspace
 * flows (create workspace, accept invite) are NOT routes — they render as a
 * window-level overlay via `WindowOverlay`, dispatched by the navigation
 * adapter's transition-path interception. The `activeWorkspaceSlug` in the
 * tab store decides which workspace's tabs are visible in the TabBar;
 * workspace-less state (zero-workspace user) shows the overlay instead.
 *
 * The root index route stays as a harmless safety net. With per-workspace
 * tabs, nothing should construct a tab at `/` — but if one ever slips
 * through (malformed persisted state that dodges the migration, direct
 * router.navigate from unforeseen code), the index falls back to null
 * rather than 404; App.tsx's bootstrap repoints activeWorkspaceSlug on the
 * next render pass.
 *
 * Routes carry no titles. Tab and window titles are resolved from the URL by
 * `parseTabSubject` (@multica/core/paths), so a new route segment needs a case
 * there or it renders as "Unknown page" (routes.test.ts enforces this).
 */
export const appRoutes: RouteObject[] = [
  {
    element: <PageShell />,
    errorElement: <DesktopRouteErrorPage />,
    children: [
      { index: true, element: null },
      {
        path: ":workspaceSlug",
        element: <WorkspaceRouteLayout />,
        children: [
          // A bare `/{slug}` URL is normalized to `/{slug}/issues` by
          // sanitizeTabPath before it ever becomes a session, so the index
          // route is unreachable in practice; null keeps it a harmless
          // safety net instead of an in-router <Navigate> (MUL-4741
          // invariant 1: the router never self-navigates).
          { index: true, element: null },
          {
            path: "issues",
            element: (
              <IssueViewUrlSync scope={WORKSPACE_VIEW_SCOPE}>
                <IssuesPage />
              </IssueViewUrlSync>
            ),
          },
          { path: "compose/:draftId", element: <CreateIssueTab /> },
          { path: "issues/:id", element: <IssueDetailPage /> },
          {
            // The issue, opened on the newest version of one deliverable.
            path: "issues/:id/deliverables/:name",
            element: <IssueDetailPage />,
          },
          { path: "projects", element: <ProjectsPage /> },
          { path: "projects/:id", element: <ProjectDetailPage /> },
          { path: "autopilots", element: <AutopilotsPage /> },
          { path: "autopilots/:id", element: <AutopilotDetailPage /> },
          {
            path: "my-issues",
            element: (
              <IssueViewUrlSync scope={MY_VIEW_SCOPE}>
                <MyIssuesPage />
              </IssueViewUrlSync>
            ),
          },
          { path: "runtimes", element: <DesktopRuntimesPage /> },
          { path: "runtimes/:id", element: <RuntimeDetailPage /> },
          {
            path: "runtimes/:id/runtime/:runtimeId",
            element: <RuntimeSettingsPage />,
          },
          { path: "docs", element: <DocsHomePage /> },
          { path: "docs/folders/:id", element: <DocFolderRoute /> },
          { path: "docs/:id", element: <DocRoute /> },
          { path: "docs/:id/history", element: <DocHistoryRoute /> },
          { path: "skills", element: <SkillsPage /> },
          { path: "skills/:id", element: <SkillDetailPage /> },
          { path: "apps", element: <AppsPage /> },
          { path: "apps/:slug", element: <AppDetailPage /> },
          { path: "agents", element: <DesktopAgentsPage /> },
          { path: "agents/new", element: <DesktopChooseRuntimePage /> },
          { path: "agents/new/done/:agentId", element: <AgentCreatedPage /> },
          { path: "agents/new/manual", element: <ManualCreateAgentPage /> },
          { path: "agents/new/ai/:sessionId", element: <AiBuilderSessionPage /> },
          { path: "agents/:id", element: <AgentDetailPage /> },
          { path: "members/:id", element: <MemberDetailPage /> },
          { path: "squads", element: <SquadsPage /> },
          { path: "views", element: <AllViewsPage /> },
          { path: "squads/:id", element: <SquadDetailPageView /> },
          { path: "intents", element: <WarTablePage /> },
          { path: "intents/:id", element: <IntentDetailPage /> },
          { path: "inbox", element: <InboxPage /> },
          { path: "chat", element: <ChatPage /> },
          { path: "attachments/:id/preview", element: <AttachmentPreviewRoute /> },
          { path: "usage", element: <DashboardPage /> },
          { path: "settings", element: <DesktopSettingsRoute /> },
        ],
      },
    ],
  },
];

/**
 * Create THE app router (MUL-4741 single-router session architecture).
 * There is exactly one instance, owned by the tab Coordinator; it projects
 * the active tab session's URL and is never navigated by anything else.
 */
export function createAppRouter() {
  return createMemoryRouter(appRoutes, {
    initialEntries: ["/"],
  });
}
