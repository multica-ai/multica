import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import { FEATURE_LOCKED_CODE, workspaceFeatureKeys } from "@multica/core/billing";
import { connectedAppsKeys } from "@multica/core/connected-apps";
import { useT } from "@multica/views/i18n";

/**
 * Handles `multica://apps/callback` deep links delivered when a Connect App
 * OAuth flow started from Desktop finishes in the system browser. Refreshes
 * connected-app queries and surfaces the result toast in Desktop.
 */
export function AppConnectDeepLinkBridge() {
  const { t } = useT("settings");
  const { t: tBilling } = useT("billing");
  const qc = useQueryClient();
  const authenticated = useAuthStore((s) => s.status === "authenticated");

  useEffect(() => {
    if (!authenticated || !window.desktopAPI.onAppConnectCallback) return;
    return window.desktopAPI.onAppConnectCallback((payload) => {
      if (payload.kind === "connected") {
        toast.success(t(($) => $.connected_apps.toast_connected));
        void qc.invalidateQueries({ queryKey: connectedAppsKeys.root() });
      } else if (payload.reason === FEATURE_LOCKED_CODE) {
        toast.error(tBilling(($) => $.paid_feature.locked_error));
        void qc.invalidateQueries({ queryKey: workspaceFeatureKeys.root() });
      } else {
        toast.error(t(($) => $.connected_apps.toast_connect_failed));
      }
    });
  }, [authenticated, qc, t, tBilling]);

  return null;
}
