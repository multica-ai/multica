import { LoginPage } from "@multica/views/auth";
import { useConfigStore } from "@multica/core/config";
import { DragStrip } from "@multica/views/platform";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";

export function DesktopLoginPage() {
  const ssoDisplayName = useConfigStore((state) => state.ssoDisplayName);
  const emailLoginEnabled = useConfigStore((state) => state.emailLoginEnabled);
  const openBrowserLogin = () => {
    // Ask main to mint a one-time nonce and open the web login page in the
    // default browser. The deep-link callback is accepted only with that nonce.
    void window.desktopAPI.startBrowserLogin();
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
