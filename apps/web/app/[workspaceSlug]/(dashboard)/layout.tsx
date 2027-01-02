"use client";

import { Suspense } from "react";
import { DashboardLayout } from "@multica/views/layout";
import { SearchCommand } from "@multica/views/search";
import { FloatingChat } from "@multica/views/chat/floating-chat";
import { StarPrompt } from "@multica/views/star-prompt";
import { WhatsNewDeck } from "@multica/views/whats-new";
import { LayoutTour } from "@multica/views/layout-tour";
import { ProjectsFeatureIntroModal } from "@multica/views/projects/components/projects-feature-intro-modal";
import { WebNotificationBridge } from "@/components/web-notification-bridge";
import { DashboardDesktopHandoffCard } from "@/components/desktop-handoff-card";
import { WorkspaceDocumentTitle } from "@/platform/workspace-document-title";

export default function Layout({ children }: { children: React.ReactNode }) {
  return (
    <>
      {/* useSearchParams requires a Suspense boundary in the app router. Sits
          outside DashboardLayout so the tab is named while the guard is still
          resolving the workspace. */}
      <Suspense fallback={null}>
        <WorkspaceDocumentTitle />
      </Suspense>
      <DashboardLayout
        navPreview={process.env.NEXT_PUBLIC_NAV_PREVIEW === "1"}
        extra={
          <>
            <SearchCommand />
            <WebNotificationBridge />
            <FloatingChat />
            <DashboardDesktopHandoffCard />
            <StarPrompt />
            <WhatsNewDeck />
            <LayoutTour />
            <ProjectsFeatureIntroModal />
          </>
        }
      >
        {children}
      </DashboardLayout>
    </>
  );
}
