/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  captureSignupSource,
  getSignupSourcePayload,
  isInternalMulticaHostname,
  safeReferrerOrigin,
  sanitizeLandingPath,
  SIGNUP_SOURCE_COOKIE,
  signupSourceCookieDomain,
} from "./signup-source";

function clearSignupCookie() {
  document.cookie = `${SIGNUP_SOURCE_COOKIE}=; path=/; max-age=0`;
  document.cookie = `${SIGNUP_SOURCE_COOKIE}=; path=/; max-age=0; domain=.multica.ai`;
}

describe("signup-source helpers", () => {
  it("detects internal Multica hostnames and scopes cookie domain accordingly", () => {
    expect(isInternalMulticaHostname("multica.ai")).toBe(true);
    expect(isInternalMulticaHostname("www.multica.ai")).toBe(true);
    expect(isInternalMulticaHostname("docs.multica.ai")).toBe(true);
    expect(isInternalMulticaHostname("evil-multica.ai")).toBe(false);
    expect(isInternalMulticaHostname("localhost")).toBe(false);

    expect(signupSourceCookieDomain("www.multica.ai")).toBe(".multica.ai");
    expect(signupSourceCookieDomain("multica.ai")).toBe(".multica.ai");
    expect(signupSourceCookieDomain("localhost")).toBe("");
    expect(signupSourceCookieDomain("192.168.1.5")).toBe("");
    expect(signupSourceCookieDomain("multica.internal.example")).toBe("");
  });

  it("sanitizes landing paths and redacts invite tokens", () => {
    expect(sanitizeLandingPath("/pricing")).toBe("/pricing");
    expect(sanitizeLandingPath("/docs/quickstart?utm_source=x#top")).toBe("/docs/quickstart");
    expect(sanitizeLandingPath("/invite/secret-token-abc")).toBe("/invite/[id]");
    expect(sanitizeLandingPath("relative/no-slash")).toBe("");
    expect(sanitizeLandingPath("")).toBe("");
  });

  it("strips referrer paths and ignores same-origin or internal Multica subdomains", () => {
    expect(
      safeReferrerOrigin("https://github.com/multica-ai/multica?tab=readme", "https://multica.ai", "multica.ai"),
    ).toBe("https://github.com");
    expect(
      safeReferrerOrigin("https://multica.ai/pricing", "https://multica.ai", "multica.ai"),
    ).toBe("");
    expect(
      safeReferrerOrigin("https://www.multica.ai/pricing", "https://multica.ai", "multica.ai"),
    ).toBe("");
    expect(
      safeReferrerOrigin("javascript:alert(1)", "https://multica.ai", "multica.ai"),
    ).toBe("");
  });
});

describe("captureSignupSource", () => {
  beforeEach(() => {
    clearSignupCookie();
    window.history.replaceState({}, "", "/");
  });

  afterEach(() => {
    clearSignupCookie();
    vi.restoreAllMocks();
  });

  it("captures UTM params, external referrer origin, and landing path on first visit", () => {
    window.history.replaceState({}, "", "/pricing?utm_source=github&utm_medium=readme&utm_campaign=launch");
    vi.spyOn(document, "referrer", "get").mockReturnValue("https://github.com/multica-ai/multica");

    captureSignupSource();

    const raw = getSignupSourcePayload();
    expect(raw).toBeDefined();
    expect(JSON.parse(raw!)).toEqual({
      utm_source: "github",
      utm_medium: "readme",
      utm_campaign: "launch",
      referrer_origin: "https://github.com",
      landing_path: "/pricing",
    });
  });

  it("records landing_path even for direct visits without UTM or referrer", () => {
    window.history.replaceState({}, "", "/docs/quickstart");
    vi.spyOn(document, "referrer", "get").mockReturnValue("");

    captureSignupSource();

    const raw = getSignupSourcePayload();
    expect(raw).toBeDefined();
    expect(JSON.parse(raw!)).toEqual({
      landing_path: "/docs/quickstart",
    });
  });

  it("is write-once and never overwrites an existing first-touch cookie", () => {
    window.history.replaceState({}, "", "/?utm_source=producthunt");
    captureSignupSource();

    window.history.replaceState({}, "", "/pricing?utm_source=twitter");
    captureSignupSource();

    expect(JSON.parse(getSignupSourcePayload()!)).toEqual({
      utm_source: "producthunt",
      landing_path: "/",
    });
  });

  it("redacts invite tokens in landing_path", () => {
    window.history.replaceState({}, "", "/invite/token-9999");
    captureSignupSource();

    expect(JSON.parse(getSignupSourcePayload()!)).toEqual({
      landing_path: "/invite/[id]",
    });
  });

  it("truncates multi-byte CJK UTM values by character, strips NULs, and preserves utm_source under byte budget", () => {
    const longCjk = "a" + "春".repeat(40);
    const ninetyCjk = "中".repeat(90);
    window.history.replaceState(
      {},
      "",
      `/pricing?utm_source=google%00&utm_campaign=${encodeURIComponent(longCjk)}&utm_content=${encodeURIComponent(ninetyCjk)}&utm_term=${encodeURIComponent(ninetyCjk)}`,
    );
    captureSignupSource();

    const raw = getSignupSourcePayload();
    expect(raw).toBeDefined();
    const parsed = JSON.parse(raw!) as Record<string, string>;
    expect(parsed.utm_source).toBe("google");
    expect(parsed.utm_campaign).toBe(longCjk);
    expect(parsed.landing_path).toBe("/pricing");
    // UTF-8 byte length stays within the shared 2048-byte limit.
    expect(new TextEncoder().encode(raw!).length).toBeLessThanOrEqual(2048);
  });
});
