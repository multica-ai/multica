import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { RouterProvider } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { useActiveTabIdentity, useTabStore } from "@/stores/tab-store";
import {
  getAppRouter,
  initTabCoordinator,
  registerActiveHostElement,
  registerCoordinatorQueryClient,
} from "@/platform/tab-coordinator";
import { initIssueViewTabs } from "@/platform/issue-view-tabs";

// The router and workspace layout live for the workspace. The matched outlet
// owns the tab key and its scroll adapter so they change with the location.
export function TabContent() {
  const { slug, tabId } = useActiveTabIdentity();
  const generation = useTabStore((s) => s.mountGeneration);
  const qc = useQueryClient();

  // Wire the Coordinator before the first host mount so the router already
  // projects the active session's URL when RouterProvider first renders.
  // useState's initializer is the earliest once-per-tree hook slot; the call
  // is idempotent.
  useState(() => {
    initTabCoordinator();
    initIssueViewTabs();
    return true;
  });

  useEffect(() => {
    registerCoordinatorQueryClient(qc);
  }, [qc]);

  if (!slug || !tabId) return null;
  return <ActiveTabHost key={`${slug}:${generation}`} />;
}

function ActiveTabHost() {
  const hostRef = useRef<HTMLDivElement>(null);
  const router = getAppRouter();

  // The Coordinator captures the outgoing memento from this element while
  // the store notification is still synchronous (pre-unmount).
  useLayoutEffect(() => {
    registerActiveHostElement(hostRef.current);
    return () => registerActiveHostElement(null);
  }, []);

  // `display: contents` keeps the wrapper transparent to the surrounding
  // flex layout.
  return (
    <div ref={hostRef} style={{ display: "contents" }}>
      <RouterProvider router={router} unstable_useTransitions={false} />
    </div>
  );
}
