import { LoginPage } from "@multica/views/auth";
import { useConfigStore } from "@multica/core/config";
import { DragStrip } from "@multica/views/platform";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";

function requireRuntimeAppUrl(): string {
  const runtimeConfig = window.desktopAPI.runtimeConfig;
  if (!runtimeConfig.ok) {
    throw new Error(
      "Invariant violated: DesktopLoginPage rendered before App accepted runtime config",
    );
  }
  return runtimeConfig.config.appUrl;
}

export function DesktopLoginPage() {
  const webUrl = requireRuntimeAppUrl();
  const ssoDisplayName = useConfigStore((state) => state.ssoDisplayName);
  const emailLoginEnabled = useConfigStore((state) => state.emailLoginEnabled);
  const openBrowserLogin = () => {
    // Open web login page in the default browser with platform=desktop flag.
    // The web callback will redirect back via multica:// deep link with the token.
    window.desktopAPI.openExternal(
      `${webUrl}/login?platform=desktop`,
    );
  };

  return (
    <div className="flex h-screen flex-col">
      <DragStrip />
      <LoginPage
        logo={<MulticaIcon mode="intro" size={48} />}
        onSuccess={() => {
          // Auth store update triggers AppContent re-render → shows DesktopShell.
          // Initial workspace navigation happens in routes.tsx via IndexRedirect.
        }}
        onGoogleLogin={openBrowserLogin}
        // SSO runs in the browser too; the same deep link brings the token back.
        sso={ssoDisplayName ? { displayName: ssoDisplayName, onLogin: openBrowserLogin } : undefined}
        emailLoginEnabled={emailLoginEnabled}
      />
    </div>
  );
}
