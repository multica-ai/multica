"use client";

import { useEffect, type ReactNode } from "react";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { AppRail } from "./app-rail";
import { useAppShell } from "./app-shell-context";
import { PanelScrollFadeContext } from "./panel-nav";
import { SpacePanelContent } from "./space-panel";

/**
 * Below `md` the rail and the current space's panel move into one sheet,
 * opened by the page header's nav trigger.
 */
export function CompactNavSheet({ railFooterSlot }: { railFooterSlot?: ReactNode } = {}) {
  const { t } = useT("layout");
  const { isCompact, openMobile, setOpenMobile } = useSidebar();
  const { pathname, searchParams } = useNavigation();
  const shell = useAppShell();

  // Inbox rows can change the selection without changing the pathname.
  // Ignore other query changes so the drawer stays open while filtering.
  const inboxItem = /^\/[^/]+\/inbox$/.test(pathname) ? searchParams.get("issue") : null;
  const inboxView = inboxItem ? searchParams.get("view") : null;
  useEffect(() => {
    setOpenMobile(false);
  }, [pathname, inboxItem, inboxView, setOpenMobile]);

  if (!isCompact) return null;
  const hasPanel = !!shell?.hasPanel;
  const coarsePointer = window.matchMedia("(pointer: coarse)").matches;

  return (
    <Sheet open={openMobile} onOpenChange={setOpenMobile}>
      <SheetContent
        side="left"
        showCloseButton={false}
        data-slot="compact-nav-sheet"
        // Runs to the screen edge like the shell it stands in for, insetting
        // its content instead of stopping at the safe area as sheets do.
        className="flex-row gap-0 overflow-hidden bg-app-shell p-0 pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)] data-[side=left]:inset-y-0 data-[side=left]:left-0 data-[side=left]:w-auto data-[side=left]:max-w-[calc(100vw-3rem)]"
      >
        <SheetHeader className="sr-only">
          <SheetTitle>{t(($) => $.rail.label)}</SheetTitle>
          <SheetDescription>{t(($) => $.rail.sheet_description)}</SheetDescription>
        </SheetHeader>
        <AppRail showLabels footerSlot={railFooterSlot} />
        {hasPanel && (
          <div className="my-2 mr-2 flex w-[260px] min-w-0 flex-col overflow-hidden rounded-xl bg-page-canvas ring-hairline ring-page-border">
            <PanelScrollFadeContext.Provider value={!coarsePointer}>
              <SpacePanelContent space={shell?.space ?? null} />
            </PanelScrollFadeContext.Provider>
          </div>
        )}
      </SheetContent>
    </Sheet>
  );
}
