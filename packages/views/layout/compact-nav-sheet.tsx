"use client";

import { useEffect, type ReactNode } from "react";
import type { AppSpaceId } from "@multica/core/paths";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { useDocsEnabled } from "@multica/core/docs";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { AppRail } from "./app-rail";
import { useAppShell } from "./app-shell-context";
import { PanelScrollFadeContext } from "./panel-nav";
import { SpacePanelContent } from "./space-panel";

function CompactDocsPanel({ coarsePointer }: { coarsePointer: boolean }) {
  const docsEnabled = useDocsEnabled();
  if (!docsEnabled) return null;
  return (
    <div className="my-2 mr-2 flex w-[260px] min-w-0 flex-col overflow-hidden rounded-xl bg-page-canvas ring-hairline ring-page-border">
      <PanelScrollFadeContext.Provider value={!coarsePointer}>
        <SpacePanelContent space="docs" />
      </PanelScrollFadeContext.Provider>
    </div>
  );
}

function CompactSpacePanel({
  space,
  coarsePointer,
}: {
  space: AppSpaceId | null;
  coarsePointer: boolean;
}) {
  if (space === "docs") {
    return <CompactDocsPanel coarsePointer={coarsePointer} />;
  }
  return (
    <div className="my-2 mr-2 flex w-[260px] min-w-0 flex-col overflow-hidden rounded-xl bg-page-canvas ring-hairline ring-page-border">
      <PanelScrollFadeContext.Provider value={!coarsePointer}>
        <SpacePanelContent space={space} />
      </PanelScrollFadeContext.Provider>
    </div>
  );
}

/**
 * Below `md` the rail and the current space's panel move into one sheet,
 * opened by the page header's nav trigger.
 */
export function CompactNavSheet({ railFooterSlot }: { railFooterSlot?: ReactNode } = {}) {
  const { t } = useT("layout");
  const { isCompact, openMobile, setOpenMobile } = useSidebar();
  const { pathname } = useNavigation();
  const shell = useAppShell();

  // The sheet covers the page, so leaving through it has to dismiss it or
  // the destination renders underneath and the tap reads as nothing
  // happened. Keying on `pathname` covers every route out at once: rail
  // links, panel rows, pins, and the workspace switcher.
  useEffect(() => {
    setOpenMobile(false);
  }, [pathname, setOpenMobile]);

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
          <CompactSpacePanel
            space={shell?.space ?? null}
            coarsePointer={coarsePointer}
          />
        )}
      </SheetContent>
    </Sheet>
  );
}
