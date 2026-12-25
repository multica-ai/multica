"use client";

import { useCallback } from "react";
import { toast } from "sonner";
import { useV1SidebarActions } from "@multica/core/navigation";
import { useT } from "../i18n";

/**
 * `useV1SidebarActions` for controls the user clicks or drags: a change that
 * could not be saved because the sidebar never loaded says so.
 */
export function useV1SidebarEdits(wsId: string, options?: { projects?: boolean }) {
  const { t } = useT("layout");
  const onReadError = useCallback(() => {
    toast.error(t(($) => $.v1.sidebar_not_loaded), { id: "v1-sidebar-not-loaded" });
  }, [t]);
  return useV1SidebarActions(wsId, { ...options, onReadError });
}
