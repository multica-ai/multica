import { beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";

// The shared page is covered in packages/views; here only what Desktop
// passes it matters.
const loginPageProps = vi.hoisted(() => ({
  current: null as null | { onGoogleLogin?: () => void; onBrowserLogin?: () => void },
}));
vi.mock("@multica/views/auth", () => ({
  LoginPage: (props: { onGoogleLogin?: () => void; onBrowserLogin?: () => void }) => {
    loginPageProps.current = props;
    return null;
  },
}));
vi.mock("@multica/views/platform", () => ({ DragStrip: () => null }));
vi.mock("@multica/ui/components/common/multica-icon", () => ({ MulticaIcon: () => null }));

import { DesktopLoginPage } from "./login";

describe("DesktopLoginPage", () => {
  const startBrowserLogin = vi.fn();

  beforeEach(() => {
    startBrowserLogin.mockReset().mockResolvedValue({ ok: true });
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: { startBrowserLogin },
    });
    render(<DesktopLoginPage />);
  });

  it("opens the browser for a Google sign-in without naming a method", () => {
    loginPageProps.current?.onGoogleLogin?.();

    expect(startBrowserLogin).toHaveBeenCalledTimes(1);
    expect(startBrowserLogin).toHaveBeenCalledWith();
  });

  // The browser may already be signed in to another account than the passkey
  // the person means to use, so it has to know this sign-in is one by passkey.
  it("says so when the sign-in that continues in the browser needs a passkey", () => {
    loginPageProps.current?.onBrowserLogin?.();

    expect(startBrowserLogin).toHaveBeenCalledTimes(1);
    expect(startBrowserLogin).toHaveBeenCalledWith({ method: "passkey" });
  });
});
