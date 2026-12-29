import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { configStore, DEFAULT_PUBLIC_LINKS } from "@multica/core/config";
import { isDesktopShell } from "../platform/local-directory";
import { useAppOrigin } from "../navigation/use-app-origin";
import { useAbsoluteDocsBaseUrl, useDocsBaseUrl, useSupportEmail } from "./public-links";

vi.mock("../platform/local-directory", () => ({ isDesktopShell: vi.fn(() => false) }));
vi.mock("../navigation/use-app-origin", () => ({ useAppOrigin: vi.fn(() => null) }));

function setDocsUrl(docsUrl: string) {
  configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, docsUrl });
}

afterEach(() => {
  configStore.getState().setPublicLinks(DEFAULT_PUBLIC_LINKS);
  vi.mocked(isDesktopShell).mockReturnValue(false);
  vi.mocked(useAppOrigin).mockReturnValue(null);
});

describe("useDocsBaseUrl", () => {
  it("uses the official docs by default", () => {
    expect(renderHook(() => useDocsBaseUrl()).result.current).toBe("https://multica.ai/docs");
  });

  it("keeps a same-origin docs path relative on web", () => {
    setDocsUrl("/docs");
    vi.mocked(useAppOrigin).mockReturnValue("https://app.example.com");
    expect(renderHook(() => useDocsBaseUrl()).result.current).toBe("/docs");
  });

  it("resolves a same-origin docs path against the connected app URL on desktop", () => {
    setDocsUrl("/docs");
    vi.mocked(isDesktopShell).mockReturnValue(true);
    vi.mocked(useAppOrigin).mockReturnValue("https://app.example.com");
    expect(renderHook(() => useDocsBaseUrl()).result.current).toBe("https://app.example.com/docs");
  });

  it("falls back to the official docs on desktop before the app URL is known", () => {
    setDocsUrl("/docs");
    vi.mocked(isDesktopShell).mockReturnValue(true);
    expect(renderHook(() => useDocsBaseUrl()).result.current).toBe("https://multica.ai/docs");
  });

  it("uses an absolute docs root as is", () => {
    setDocsUrl("https://docs.example.com/docs");
    expect(renderHook(() => useDocsBaseUrl()).result.current).toBe("https://docs.example.com/docs");
  });
});

describe("useAbsoluteDocsBaseUrl", () => {
  it("resolves a same-origin docs path for persisted text", () => {
    setDocsUrl("/docs");
    vi.mocked(useAppOrigin).mockReturnValue("https://app.example.com");
    expect(renderHook(() => useAbsoluteDocsBaseUrl()).result.current).toBe(
      "https://app.example.com/docs",
    );
  });
});

describe("useSupportEmail", () => {
  it("falls back to the official address", () => {
    expect(renderHook(() => useSupportEmail()).result.current).toBe("support@multica.ai");
  });

  it("uses the configured address", () => {
    configStore.getState().setPublicLinks({ ...DEFAULT_PUBLIC_LINKS, supportEmail: "help@example.com" });
    expect(renderHook(() => useSupportEmail()).result.current).toBe("help@example.com");
  });
});
