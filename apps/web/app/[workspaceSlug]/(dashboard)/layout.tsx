"use client";

import { Suspense } from "react";
import { DashboardLayout } from "@multica/views/layout";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { SearchCommand } from "@multica/views/search";
import { FloatingChat } from "@multica/views/chat/floating-chat";
import { StarPrompt } from "@multica/views/star-prompt";
import { WhatsNewDeck } from "@multica/views/whats-new";
import { WebNotificationBridge } from "@/components/web-notification-bridge";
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
        loadingIndicator={<MulticaIcon mode="think" size={40} />}
        extra={
          <>
            <SearchCommand />
            <WebNotificationBridge />
            <FloatingChat />
            {process.env.NEXT_PUBLIC_MULTICA_PERSONAL !== "1" && <StarPrompt />}
            <WhatsNewDeck />
          </>
        }
      >
        {children}
      </DashboardLayout>
    </>
  );
}
