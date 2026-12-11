import { useEffect } from "react";

/**
 * Module loaders for the pages most sessions open soon after launch. The
 * route table loads every page lazily so a window only pays for the page it
 * shows; these are shared with it so warming one here resolves the same
 * chunk its `lazy()` route will ask for.
 */
export const loadIssueDetailPage = () => import("./issue-detail-page");
export const loadInboxPage = () => import("@multica/views/inbox");
export const loadMyIssuesPage = () => import("@multica/views/my-issues");
export const loadChatPage = () => import("@multica/views/chat");

const COMMON_PAGES = [
  loadIssueDetailPage,
  loadInboxPage,
  loadMyIssuesPage,
  loadChatPage,
];

let warmed = false;

/**
 * Loads the common pages once per window when the renderer is idle, so the
 * first visit to one of them renders without the empty Suspense frame.
 * Mounted beside the first workspace page, so it stays off the startup path.
 */
export function WarmCommonPages() {
  useEffect(() => {
    if (warmed) return;
    const warm = () => {
      if (warmed) return;
      warmed = true;
      // A failed warm-up is the route's own first load again.
      for (const load of COMMON_PAGES) load().catch(() => undefined);
    };
    if (typeof window.requestIdleCallback === "function") {
      const id = window.requestIdleCallback(warm, { timeout: 3000 });
      return () => window.cancelIdleCallback(id);
    }
    const timer = window.setTimeout(warm, 1500);
    return () => window.clearTimeout(timer);
  }, []);
  return null;
}
