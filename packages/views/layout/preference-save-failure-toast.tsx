"use client";

import { useCallback } from "react";
import { toast } from "sonner";
import { useIssueViewPreferenceSaveFailed } from "@multica/core/issue-views";
import { RUNTIME_QUOTA_PREFS_SCOPE } from "@multica/core/runtimes";
import { useT } from "../i18n";

/**
 * Says so when a sidebar or view layout change could not be saved. The change
 * is undone on screen, which without a word looks like it was never made.
 */
export function PreferenceSaveFailureToast() {
  const { t } = useT("layout");
  useIssueViewPreferenceSaveFailed(
    useCallback(
      (scopeType?: string) => {
        if (scopeType === RUNTIME_QUOTA_PREFS_SCOPE.scope_type) return;
        toast.error(t(($) => $.v1.save_failed), {
          id: "preference-save-failed",
        });
      },
      [t],
    ),
  );
  return null;
}
