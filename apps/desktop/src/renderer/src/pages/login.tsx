import { LoginPage } from "@multica/views/auth";
import { DragStrip } from "@multica/views/platform";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { ServerPicker } from "../components/server-picker";

export function DesktopLoginPage() {
  const handleGoogleLogin = () => {
    // Ask main to mint a one-time nonce and open the web login page in the
    // default browser. The deep-link callback is accepted only with that nonce.
    void window.desktopAPI.startBrowserLogin();
  };
  // This window cannot use passkeys, so a sign-in that needs one continues in
  // the browser. Saying it is a passkey sign-in keeps the browser from handing
  // back a session it already has for what may be another account.
  const handlePasskeyLogin = () => {
    void window.desktopAPI.startBrowserLogin({ method: "passkey" });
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
        onGoogleLogin={handleGoogleLogin}
        onBrowserLogin={handlePasskeyLogin}
        extra={<ServerPicker />}
      />
    </div>
  );
}
