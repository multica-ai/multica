import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";
import enAuth from "@multica/views/locales/en/auth.json";
import {
  buildDesktopAppConnectCallbackUrl,
  OPEN_DESKTOP_FALLBACK_URL,
} from "./desktop-handoff";

const { searchParamsState } = vi.hoisted(() => ({
  searchParamsState: { params: new URLSearchParams() },
}));

vi.mock("next/navigation", () => ({
  useSearchParams: () => searchParamsState.params,
}));

import AppConnectReturnPage from "./page";

function renderPage() {
  return render(
    <I18nProvider locale="en" resources={{ en: RESOURCES.en }}>
      <AppConnectReturnPage />
    </I18nProvider>,
  );
}

describe("buildDesktopAppConnectCallbackUrl", () => {
  it("builds a multica://apps/callback URL for connected apps with return_to", () => {
    const params = new URLSearchParams({
      app_connected: "Gmail",
      return_to: "/acme/apps",
    });
    expect(buildDesktopAppConnectCallbackUrl(params)).toBe(
      "multica://apps/callback?app_connected=gmail&return_to=%2Facme%2Fapps",
    );
  });

  it("forwards error and feature_locked reason while dropping unsafe return_to", () => {
    const params = new URLSearchParams({
      app_connect_error: "mobbin",
      app_connect_error_reason: "feature_locked",
      return_to: "//evil.example/x",
    });
    expect(buildDesktopAppConnectCallbackUrl(params)).toBe(
      "multica://apps/callback?app_connect_error=mobbin&app_connect_error_reason=feature_locked",
    );
  });

  it("returns null when no recognized connect outcome is present", () => {
    expect(buildDesktopAppConnectCallbackUrl(new URLSearchParams())).toBeNull();
    expect(
      buildDesktopAppConnectCallbackUrl(
        new URLSearchParams({ app_connected: "javascript:alert(1)" }),
      ),
    ).toBeNull();
  });
});

describe("AppConnectReturnPage", () => {
  const hrefSetter = vi.fn();

  beforeEach(() => {
    vi.clearAllMocks();
    searchParamsState.params = new URLSearchParams();
    Object.defineProperty(window, "location", {
      configurable: true,
      value: {
        origin: "https://multica.ai",
        get href() {
          return "https://multica.ai/apps/return";
        },
        set href(val: string) {
          hrefSetter(val);
        },
      },
    });
  });

  it("automatically launches the desktop deep link and offers a retry button", async () => {
    searchParamsState.params = new URLSearchParams({
      app_connected: "gmail",
      return_to: "/acme/issues/MUL-10830",
    });

    renderPage();

    const expected =
      "multica://apps/callback?app_connected=gmail&return_to=%2Facme%2Fissues%2FMUL-10830";
    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(expected);
    });

    expect(
      screen.getByText(enAuth.web.desktop_handoff.opening_title),
    ).toBeTruthy();

    fireEvent.click(
      screen.getByRole("button", {
        name: enAuth.web.desktop_handoff.open_button,
      }),
    );
    expect(hrefSetter).toHaveBeenCalledTimes(2);
    expect(hrefSetter).toHaveBeenLastCalledWith(expected);
  });

  it("does not auto-launch without valid params and falls back to multica://open on click", () => {
    renderPage();

    expect(hrefSetter).not.toHaveBeenCalled();

    fireEvent.click(
      screen.getByRole("button", {
        name: enAuth.web.desktop_handoff.open_button,
      }),
    );
    expect(hrefSetter).toHaveBeenCalledWith(OPEN_DESKTOP_FALLBACK_URL);
  });

  it("hands a GitHub grant to Desktop and offers the same confirmation in the browser", async () => {
    searchParamsState.params = new URLSearchParams({
      github_grant: "payload.signature",
      return_to: "/acme/settings?tab=code",
    });

    renderPage();

    const confirmPath = "/acme/settings?tab=code&github_grant=payload.signature";
    await waitFor(() => {
      expect(hrefSetter).toHaveBeenCalledWith(
        `multica://open/settings?url=${encodeURIComponent(`https://multica.ai${confirmPath}`)}`,
      );
    });

    fireEvent.click(
      screen.getByRole("button", {
        name: enAuth.web.desktop_handoff.continue_in_browser,
      }),
    );
    expect(hrefSetter).toHaveBeenLastCalledWith(confirmPath);
  });

  it("ignores a GitHub grant without a safe return path", () => {
    searchParamsState.params = new URLSearchParams({
      github_grant: "payload.signature",
      return_to: "//evil.example/acme/settings",
    });

    renderPage();

    expect(hrefSetter).not.toHaveBeenCalled();
    expect(
      screen.queryByRole("button", {
        name: enAuth.web.desktop_handoff.continue_in_browser,
      }),
    ).toBeNull();
  });
});
