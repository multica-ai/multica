import { act, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { connectedAppsKeys } from "@multica/core/connected-apps";
import { workspaceFeatureKeys } from "@multica/core/billing";
import enSettings from "@multica/views/locales/en/settings.json";
import enBilling from "@multica/views/locales/en/billing.json";
import type { AppConnectDeepLink } from "../../../shared/app-connect-deep-link";

const { state, authState, toastSuccess, toastError } = vi.hoisted(() => {
  const state = { authenticated: true };
  return {
    state,
    authState: () => ({
      status: state.authenticated ? "authenticated" : "unauthenticated",
      user: state.authenticated ? { id: "user-1" } : null,
    }),
    toastSuccess: vi.fn(),
    toastError: vi.fn(),
  };
});

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (value: ReturnType<typeof authState>) => unknown) =>
      selector(authState()),
    { getState: authState },
  ),
}));

vi.mock("sonner", () => ({
  toast: { success: toastSuccess, error: toastError },
}));

import { AppConnectDeepLinkBridge } from "./app-connect-deep-link-bridge";

let receive: ((payload: AppConnectDeepLink) => void) | undefined;
const unsubscribe = vi.fn();
const subscribe = vi.fn((callback: (payload: AppConnectDeepLink) => void) => {
  receive = callback;
  return unsubscribe;
});

function renderBridge(qc: QueryClient) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider
        locale="en"
        resources={{ en: { settings: enSettings, billing: enBilling } }}
      >
        <AppConnectDeepLinkBridge />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("AppConnectDeepLinkBridge", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    state.authenticated = true;
    receive = undefined;
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        onAppConnectCallback: subscribe,
      },
    });
  });

  it("does not subscribe before authentication settles", () => {
    state.authenticated = false;
    const qc = new QueryClient();
    renderBridge(qc);
    expect(subscribe).not.toHaveBeenCalled();
  });

  it("shows a success toast and invalidates connected-apps queries on connected", () => {
    const qc = new QueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    renderBridge(qc);

    act(() => {
      receive?.({
        kind: "connected",
        appSlug: "gmail",
        reason: null,
        returnTo: "/acme/apps",
        workspaceSlug: "acme",
      });
    });

    expect(toastSuccess).toHaveBeenCalledWith(
      enSettings.connected_apps.toast_connected,
    );
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: connectedAppsKeys.root(),
    });
  });

  it("shows the plan error and refreshes workspace features on feature_locked", () => {
    const qc = new QueryClient();
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");
    renderBridge(qc);

    act(() => {
      receive?.({
        kind: "error",
        appSlug: "mobbin",
        reason: "feature_locked",
        returnTo: "/acme/apps",
        workspaceSlug: "acme",
      });
    });

    expect(toastError).toHaveBeenCalledWith(enBilling.paid_feature.locked_error);
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: workspaceFeatureKeys.root(),
    });
  });

  it("shows a failure toast on generic connect errors", () => {
    const qc = new QueryClient();
    renderBridge(qc);

    act(() => {
      receive?.({
        kind: "error",
        appSlug: "gmail",
        reason: null,
        returnTo: "/acme/apps",
        workspaceSlug: "acme",
      });
    });

    expect(toastError).toHaveBeenCalledWith(
      enSettings.connected_apps.toast_connect_failed,
    );
  });
});
